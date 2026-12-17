package alerts

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

type hit struct {
	header http.Header
	body   string
}

func server(t *testing.T, status *int) (*httptest.Server, func() []hit) {
	var mu sync.Mutex
	var hits []hit
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, hit{r.Header.Clone(), string(b)})
		code := *status
		mu.Unlock()
		w.WriteHeader(code)
	}))
	t.Cleanup(ts.Close)
	return ts, func() []hit { mu.Lock(); defer mu.Unlock(); return append([]hit(nil), hits...) }
}

func newSender(now *time.Time) *Sender {
	s := &Sender{targets: map[string]*target{}, client: &http.Client{Timeout: 5 * time.Second}, wake: make(chan struct{}, 1)}
	s.now = func() time.Time { return *now }
	return s
}

func TestFormats(t *testing.T) {
	ok := 200
	ts, hits := server(t, &ok)
	now := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	s := newSender(&now)
	s.Configure("Home", []config.AlertTarget{
		{ID: "n", Name: "phone", Kind: config.AlertNtfy, URL: ts.URL + "/trellis", Token: "tk"},
		{ID: "d", Kind: config.AlertDiscord, URL: ts.URL + "/discord"},
		{ID: "s", Kind: config.AlertSlack, URL: ts.URL + "/slack"},
		{ID: "w", Kind: config.AlertWebhook, URL: ts.URL + "/hook"},
		{ID: "x", Kind: config.AlertWebhook, URL: ts.URL + "/off", Disabled: true},
		{ID: "q", Kind: config.AlertWebhook, URL: ts.URL + "/quiet", Events: []string{"survey_done"}},
	})
	s.Notify(Event{Kind: "node_down", Node: "abc", NodeName: "Office", Detail: "no report for 45 s"})
	s.flush(context.Background())
	h := hits()
	if len(h) != 4 {
		t.Fatalf("want 4 deliveries (disabled and uninterested skipped), got %d", len(h))
	}
	byPath := map[string]hit{}
	for _, x := range h {
		byPath[x.header.Get("X-Path")] = x
	}
	var ntfy, disc, slack, hook hit
	for _, x := range h {
		switch {
		case x.header.Get("Title") != "":
			ntfy = x
		case strings.Contains(x.body, `"username"`):
			disc = x
		case strings.Contains(x.body, `"text"`):
			slack = x
		default:
			hook = x
		}
	}
	if ntfy.header.Get("Title") != "Home · Node down: Office" || ntfy.header.Get("Priority") != "high" || ntfy.header.Get("Authorization") != "Bearer tk" || ntfy.body != "no report for 45 s" {
		t.Errorf("ntfy: %v %q", ntfy.header, ntfy.body)
	}
	if !strings.Contains(disc.body, `**Home · Node down: Office**`) {
		t.Errorf("discord: %s", disc.body)
	}
	if !strings.Contains(slack.body, `*Home · Node down: Office*`) {
		t.Errorf("slack: %s", slack.body)
	}
	var w struct {
		Title string `json:"title"`
		Event Event  `json:"event"`
	}
	if json.Unmarshal([]byte(hook.body), &w) != nil || w.Event.Kind != "node_down" || w.Event.Network != "Home" || w.Title != "Node down: Office" {
		t.Errorf("webhook: %s", hook.body)
	}
	if st := s.Statuses()["n"]; st.Sent != 1 || st.Queued != 0 {
		t.Errorf("status: %+v", st)
	}
}

func TestRetryBackoffAndGiveUp(t *testing.T) {
	code := 503
	ts, hits := server(t, &code)
	now := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	s := newSender(&now)
	s.Configure("Home", []config.AlertTarget{{ID: "w", Kind: config.AlertWebhook, URL: ts.URL}})
	s.Notify(Event{Kind: "node_down"})
	s.flush(context.Background())
	s.flush(context.Background()) // not due yet
	if len(hits()) != 1 {
		t.Fatalf("retried before backoff: %d", len(hits()))
	}
	st := s.Statuses()["w"]
	if !strings.Contains(st.LastErr, "503") || st.Queued != 1 {
		t.Errorf("status: %+v", st)
	}
	for i := 0; i < 10; i++ {
		now = now.Add(time.Hour)
		s.flush(context.Background())
	}
	if len(hits()) != attempts {
		t.Errorf("tries: %d, want %d", len(hits()), attempts)
	}
	if st := s.Statuses()["w"]; st.Failed != 1 || st.Queued != 0 {
		t.Errorf("after giving up: %+v", st)
	}
	// Recovery: the next event goes through.
	code = 200
	s.Notify(Event{Kind: "node_up"})
	s.flush(context.Background())
	if st := s.Statuses()["w"]; st.Sent != 1 {
		t.Errorf("after recovery: %+v", st)
	}
}

func TestHourlyLimitHoldsAndReports(t *testing.T) {
	ok := 200
	ts, hits := server(t, &ok)
	now := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	s := newSender(&now)
	s.Configure("Home", []config.AlertTarget{{ID: "n", Kind: config.AlertNtfy, URL: ts.URL}})
	for i := 0; i < perHour+5; i++ {
		s.Notify(Event{Kind: "node_down", Detail: "flap"})
		s.flush(context.Background())
		now = now.Add(time.Second)
	}
	if len(hits()) != perHour {
		t.Fatalf("sent %d in an hour, limit %d", len(hits()), perHour)
	}
	now = now.Add(time.Hour)
	s.Notify(Event{Kind: "node_up", Detail: "back"})
	s.flush(context.Background())
	h := hits()
	if last := h[len(h)-1].body; !strings.Contains(last, "5 more alerts were held back") {
		t.Errorf("held count not reported: %q", last)
	}
}

func TestErrorsHideURLAndTestSends(t *testing.T) {
	now := time.Now()
	s := newSender(&now)
	secret := "http://127.0.0.1:1/hooks/SECRETTOKEN"
	err := s.Test(context.Background(), config.AlertTarget{ID: "w", Kind: config.AlertWebhook, URL: secret})
	if err == nil || strings.Contains(err.Error(), "SECRETTOKEN") {
		t.Errorf("error leaks the URL or no error: %v", err)
	}
	ok := 200
	ts, hits := server(t, &ok)
	if err := s.Test(context.Background(), config.AlertTarget{ID: "n", Kind: config.AlertNtfy, URL: ts.URL}); err != nil || hits()[0].header.Get("Title") != "Trellis · Test alert" {
		t.Errorf("test send: %v %v", err, hits())
	}
}
