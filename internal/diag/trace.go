package diag

import (
	"context"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"time"
)

// TraceOpts are a trace's settings; zero values take the defaults.
type TraceOpts struct {
	Rounds  int // probes per hop
	MaxHops int
}

// Check validates the options and fills in defaults.
func (o *TraceOpts) Check() error {
	if o.Rounds == 0 {
		o.Rounds = DefaultRounds
	}
	if o.MaxHops == 0 {
		o.MaxHops = MaxHops
	}
	if o.Rounds < 1 || o.Rounds > MaxRounds {
		return fmt.Errorf("rounds must be 1 to %d", MaxRounds)
	}
	if o.MaxHops < 1 || o.MaxHops > MaxHops {
		return fmt.Errorf("hops must be 1 to %d", MaxHops)
	}
	return nil
}

// Hop is one line of an mtr-style trace. Times are in milliseconds.
type Hop struct {
	TTL   int     `json:"ttl"`
	Addr  string  `json:"addr,omitempty"` // empty: nothing answered
	Name  string  `json:"name,omitempty"` // reverse DNS
	Sent  int     `json:"sent"`
	Recv  int     `json:"recv"`
	Loss  float64 `json:"loss"`
	Last  float64 `json:"last,omitempty"`
	Best  float64 `json:"best,omitempty"`
	Avg   float64 `json:"avg,omitempty"`
	Worst float64 `json:"worst,omitempty"`
	Note  string  `json:"note,omitempty"` // e.g. "host unreachable"
	sum   float64
}

const (
	roundGap   = time.Second             // between rounds
	probeGap   = 15 * time.Millisecond   // between probes of a round
	roundGrace = 1200 * time.Millisecond // wait for answers after the last probe
)

// Trace probes every hop towards host once per round, like mtr, so loss
// and latency per hop build up over the rounds. hops is called with the
// table after every round.
func Trace(ctx context.Context, host string, o TraceOpts, emit Emit, hops func([]Hop)) ([]Hop, error) {
	if err := ValidHost(host); err != nil {
		return nil, err
	}
	if err := o.Check(); err != nil {
		return nil, err
	}
	ip, err := resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	ic, err := openICMP(ip, false)
	if err != nil {
		return nil, err
	}
	defer ic.Close()
	emit(fmt.Sprintf("Tracing %s (%s), %d hops max, %d rounds", host, ip, o.MaxHops, o.Rounds))

	names := newNamer()
	table := make([]Hop, o.MaxHops)
	for i := range table {
		table[i].TTL = i + 1
	}
	last := o.MaxHops // the destination's hop, once known
	reached := false
	snapshot := func() []Hop {
		out := make([]Hop, 0, last)
		for _, h := range table[:last] {
			h.Name = names.get(h.Addr)
			out = append(out, h)
		}
		return out
	}

	for round := 0; round < o.Rounds; round++ {
		if round > 0 {
			select {
			case <-ctx.Done():
				return snapshot(), ctx.Err()
			case <-time.After(roundGap):
			}
		}
		sent := map[int]time.Time{}
		base := round * 64 // sequence numbers: round*64 + ttl
		for ttl := 1; ttl <= last; ttl++ {
			seq := base + ttl
			if err := ic.send(ip, seq, ttl, 32); err != nil {
				return snapshot(), fmt.Errorf("sending: %w", err)
			}
			sent[seq] = time.Now()
			table[ttl-1].Sent++
			time.Sleep(probeGap)
		}
		deadline := time.Now().Add(roundGrace)
		for len(sent) > 0 && time.Now().Before(deadline) && ctx.Err() == nil {
			r, err := ic.recv(deadline)
			if err != nil {
				break
			}
			t0, ok := sent[r.seq]
			if !ok {
				continue
			}
			delete(sent, r.seq)
			ttl := r.seq - base
			if r.kind != kindExceeded {
				// The destination (or an error) answers for every
				// probe beyond it too: stop waiting for those.
				for s := range sent {
					if s-base > ttl {
						delete(sent, s)
					}
				}
			}
			if ttl < 1 || ttl > len(table) {
				continue
			}
			h := &table[ttl-1]
			h.Addr = ipString(r.from)
			names.lookup(ctx, h.Addr)
			rtt := ms(r.at.Sub(t0))
			h.Recv++
			h.Last = rtt
			h.sum += rtt
			h.Avg = round2(h.sum / float64(h.Recv))
			if h.Best == 0 || rtt < h.Best {
				h.Best = rtt
			}
			h.Worst = math.Max(h.Worst, rtt)
			switch r.kind {
			case kindEcho:
				reached = true
				if ttl < last { // the destination is this close
					last = ttl
				}
			case kindUnreach:
				h.Note = unreachText(r, ic.v6)
				if ttl < last {
					last = ttl
				}
			}
		}
		for i := range table[:last] {
			h := &table[i]
			h.Loss = round2(float64(h.Sent-h.Recv) * 100 / float64(max(h.Sent, 1)))
		}
		if hops != nil {
			hops(snapshot())
		}
	}
	out := snapshot()
	emit("")
	emit(fmt.Sprintf("%3s  %-40s %6s %5s %8s %8s %8s %8s", "", "Host", "Loss%", "Sent", "Last", "Avg", "Best", "Worst"))
	for _, h := range out {
		host := "???"
		if h.Addr != "" {
			host = h.Addr
			if h.Name != "" {
				host = h.Name + " (" + h.Addr + ")"
			}
		}
		line := fmt.Sprintf("%3d. %-40s %5.1f%% %5d", h.TTL, trunc(host, 40), h.Loss, h.Sent)
		if h.Recv > 0 {
			line += fmt.Sprintf(" %8.1f %8.1f %8.1f %8.1f", h.Last, h.Avg, h.Best, h.Worst)
		}
		if h.Note != "" {
			line += "  " + h.Note
		}
		emit(line)
	}
	if !reached {
		emit(fmt.Sprintf("%s did not answer within %d hops", ip, last))
	}
	return out, nil
}

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// namer looks up reverse DNS names in the background, once per address.
type namer struct {
	mu    sync.Mutex
	names map[string]string
}

func newNamer() *namer { return &namer{names: map[string]string{}} }

func (n *namer) lookup(ctx context.Context, addr string) {
	if addr == "" {
		return
	}
	n.mu.Lock()
	_, seen := n.names[addr]
	if !seen {
		n.names[addr] = ""
	}
	n.mu.Unlock()
	if seen {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if names, err := net.DefaultResolver.LookupAddr(ctx, addr); err == nil && len(names) > 0 {
			n.mu.Lock()
			n.names[addr] = strings.TrimSuffix(names[0], ".")
			n.mu.Unlock()
		}
	}()
}

func (n *namer) get(addr string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.names[addr]
}
