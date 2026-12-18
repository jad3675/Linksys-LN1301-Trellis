// Package alerts sends Trellis events to phones and chat: ntfy (push
// notifications), Discord, Slack-style incoming webhooks and plain JSON
// webhooks. Sending never blocks the caller: events are queued per target
// and retried with backoff.
package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

// Event is what gets sent.
type Event struct {
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	Node     string    `json:"node,omitempty"`
	NodeName string    `json:"node_name,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	Network  string    `json:"network"`
	Test     bool      `json:"test,omitempty"`
}

// Status is a target's delivery record.
type Status struct {
	Sent     int       `json:"sent"`
	Failed   int       `json:"failed"`
	Dropped  int       `json:"dropped"`
	LastOK   time.Time `json:"last_ok,omitempty"`
	LastErr  string    `json:"last_error,omitempty"`
	LastFail time.Time `json:"last_fail,omitempty"`
	Queued   int       `json:"queued"`
}

// Titles give each event kind a short heading.
var Titles = map[string]string{
	"node_down": "Node down", "node_up": "Node back up",
	"backhaul_degraded": "Backhaul degraded", "backhaul_recovered": "Backhaul recovered",
	"node_joined": "Node joined", "node_removed": "Node removed", "primary_changed": "Primary changed",
	"upgrade_started": "Firmware rollout started", "node_upgraded": "Node upgraded", "upgrade_failed": "Firmware upgrade failed",
	"firmware_fallback":        "Firmware fell back",
	"backhaul_channel_changed": "Backhaul channel changed",
	"radar_detected":           "Radar detected", "channel_plan_applied": "Radio changes applied",
	"survey_done": "Channel survey done", "config_restored": "Configuration restored",
	"routing_changed": "Mesh routing switched", "routing_rolled_back": "Mesh routing switched back",
	"test": "Test alert",
}

// urgent kinds get high priority where the service has one.
var urgent = map[string]bool{"node_down": true, "backhaul_degraded": true, "upgrade_failed": true, "firmware_fallback": true, "routing_rolled_back": true}

const (
	queueMax = 50
	perHour  = 30 // per target; beyond this events are counted, not sent
	sendTO   = 15 * time.Second
	attempts = 5
)

var backoff = []time.Duration{10 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute}

type item struct {
	ev    Event
	tries int
	next  time.Time
}

type target struct {
	cfg    config.AlertTarget
	queue  []item
	sentAt []time.Time
	held   int // events over the hourly limit, reported with the next send
	st     Status
}

// Sender delivers events. Configure is called whenever the configuration
// changes; Notify queues an event for every target that wants it.
type Sender struct {
	mu      sync.Mutex
	targets map[string]*target
	network string
	client  *http.Client
	wake    chan struct{}
	now     func() time.Time
	logf    func(string, ...any)
}

// New starts a sender. It runs until ctx ends.
func New(ctx context.Context, logf func(string, ...any)) *Sender {
	s := &Sender{targets: map[string]*target{}, client: &http.Client{Timeout: sendTO}, wake: make(chan struct{}, 1), now: time.Now, logf: logf}
	go s.loop(ctx)
	return s
}

// Configure replaces the targets, keeping queues and records of those
// that remain.
func (s *Sender) Configure(network string, list []config.AlertTarget) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.network = network
	next := map[string]*target{}
	for _, c := range list {
		t := s.targets[c.ID]
		if t == nil {
			t = &target{}
		}
		if t.cfg.URL != c.URL || t.cfg.Kind != c.Kind {
			t.queue = nil // different destination: don't deliver old events there
		}
		t.cfg = c
		if c.Disabled {
			t.queue = nil
		}
		next[c.ID] = t
	}
	s.targets = next
}

// Notify queues an event.
func (s *Sender) Notify(ev Event) {
	s.mu.Lock()
	ev.Network = s.network
	if ev.At.IsZero() {
		ev.At = s.now()
	}
	queued := false
	for _, t := range s.targets {
		if t.cfg.Disabled || !t.cfg.Wants(ev.Kind) {
			continue
		}
		if len(t.queue) >= queueMax {
			t.queue = t.queue[1:]
			t.st.Dropped++
		}
		t.queue = append(t.queue, item{ev: ev})
		queued = true
	}
	s.mu.Unlock()
	if queued {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

// Statuses returns each target's delivery record.
func (s *Sender) Statuses() map[string]Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]Status{}
	for id, t := range s.targets {
		st := t.st
		st.Queued = len(t.queue)
		out[id] = st
	}
	return out
}

// Test sends a test message to a target now and reports the result.
func (s *Sender) Test(ctx context.Context, c config.AlertTarget) error {
	s.mu.Lock()
	ev := Event{At: s.now(), Kind: "test", Network: s.network, Detail: "Alerts from this Trellis network reach you here.", Test: true}
	s.mu.Unlock()
	return s.send(ctx, c, ev, 0)
}

func (s *Sender) loop(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
		s.flush(ctx)
	}
}

// flush sends what is due, one event per target per pass, in order.
func (s *Sender) flush(ctx context.Context) {
	type job struct {
		id   string
		cfg  config.AlertTarget
		it   item
		held int
	}
	s.mu.Lock()
	now := s.now()
	var jobs []job
	for id, t := range s.targets {
		if len(t.queue) == 0 || now.Before(t.queue[0].next) {
			continue
		}
		recent := t.sentAt[:0]
		for _, at := range t.sentAt {
			if now.Sub(at) < time.Hour {
				recent = append(recent, at)
			}
		}
		t.sentAt = recent
		if len(t.sentAt) >= perHour {
			// Over the limit: count instead of sending, so a flapping node
			// cannot flood a phone. The count goes out with the next send.
			t.held += len(t.queue)
			t.queue = nil
			continue
		}
		jobs = append(jobs, job{id, t.cfg, t.queue[0], t.held})
	}
	s.mu.Unlock()

	for _, j := range jobs {
		err := s.send(ctx, j.cfg, j.it.ev, j.held)
		s.mu.Lock()
		t := s.targets[j.id]
		if t == nil || len(t.queue) == 0 || t.queue[0].ev != j.it.ev {
			s.mu.Unlock()
			continue
		}
		now := s.now()
		if err == nil {
			t.queue = t.queue[1:]
			t.sentAt = append(t.sentAt, now)
			t.held = 0
			t.st.Sent++
			t.st.LastOK = now
		} else {
			t.st.LastErr, t.st.LastFail = err.Error(), now
			it := &t.queue[0]
			it.tries++
			if it.tries >= attempts {
				t.queue = t.queue[1:]
				t.st.Failed++
				if s.logf != nil {
					s.logf("alert %s: giving up on %s after %d tries: %v", j.cfg.Name, j.it.ev.Kind, attempts, err)
				}
			} else {
				it.next = now.Add(backoff[min(it.tries-1, len(backoff)-1)])
			}
		}
		s.mu.Unlock()
	}
}

// Title is the one-line heading for an event.
func Title(ev Event) string {
	t := Titles[ev.Kind]
	if t == "" {
		t = ev.Kind
	}
	if ev.NodeName != "" {
		t += ": " + ev.NodeName
	}
	return t
}

func (s *Sender) send(ctx context.Context, c config.AlertTarget, ev Event, held int) error {
	title := Title(ev)
	body := ev.Detail
	if held > 0 {
		body += fmt.Sprintf("\n(%d more alerts were held back by the hourly limit)", held)
	}
	net := ev.Network
	if net == "" {
		net = "Trellis"
	}
	var req *http.Request
	var err error
	jsonReq := func(v any) (*http.Request, error) {
		b, _ := json.Marshal(v)
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(b))
		if err == nil {
			r.Header.Set("Content-Type", "application/json")
		}
		return r, err
	}
	switch c.Kind {
	case config.AlertNtfy:
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, c.URL, strings.NewReader(strings.TrimSpace(body)))
		if err == nil {
			req.Header.Set("Title", net+" · "+title)
			req.Header.Set("Tags", tag(ev.Kind))
			if urgent[ev.Kind] {
				req.Header.Set("Priority", "high")
			}
			if c.Token != "" {
				req.Header.Set("Authorization", "Bearer "+c.Token)
			}
		}
	case config.AlertDiscord:
		req, err = jsonReq(map[string]any{"username": "Trellis", "content": fmt.Sprintf("**%s · %s**\n%s", net, title, body)})
	case config.AlertSlack:
		req, err = jsonReq(map[string]any{"text": fmt.Sprintf("*%s · %s*\n%s", net, title, body)})
	default:
		req, err = jsonReq(map[string]any{"title": title, "event": ev, "held": held})
	}
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Trellis")
	resp, err := s.client.Do(req)
	if err != nil {
		return cleanErr(err, c.URL)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("the service answered %s", resp.Status)
	}
	return nil
}

// cleanErr removes the URL (which holds credentials) from an error.
func cleanErr(err error, url string) error {
	msg := strings.ReplaceAll(err.Error(), url, "<url>")
	msg = strings.ReplaceAll(msg, fmt.Sprintf("%q", url), "<url>")
	return fmt.Errorf("%s", msg)
}

func tag(kind string) string {
	switch kind {
	case "node_down", "backhaul_degraded", "upgrade_failed", "firmware_fallback", "routing_rolled_back":
		return "warning"
	case "node_up", "backhaul_recovered", "node_upgraded":
		return "white_check_mark"
	case "radar_detected":
		return "satellite"
	case "test":
		return "wave"
	}
	return "signal_strength"
}
