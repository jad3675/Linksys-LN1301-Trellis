package node

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func TestLinkSpeedTest(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	m := start(t, b, "")
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	eventually(t, "member reported", 3*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.reports[m.ID()] != nil
	})
	// The primary's own LAN address, for the member to test against it.
	p.sys.setStatus(&platform.Status{IPv4: []string{"127.0.0.1"}})
	ctx := context.Background()

	if _, err := p.TestLink(ctx, p.ID(), p.ID(), 1); !errors.Is(err, ErrSameNode) {
		t.Fatalf("same node: %v", err)
	}
	// The primary measures the path to the member...
	r, err := p.TestLink(ctx, p.ID(), m.ID(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Error != "" || r.DownMbps <= 0 || r.UpMbps <= 0 || r.IdleMs <= 0 || r.FromName != "office" || r.ToName == "" {
		t.Fatalf("primary to member: %+v", r)
	}
	t.Logf("localhost: %.0f down, %.0f up Mbit/s, %.2f ms idle, %.2f/%.2f ms loaded", r.DownMbps, r.UpMbps, r.IdleMs, r.DownMs, r.UpMs)
	// ...and asks the member to measure the path back to it.
	r, err = p.TestLink(ctx, m.ID(), p.ID(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Error != "" || r.DownMbps <= 0 || r.UpMbps <= 0 || r.From != m.ID() {
		t.Fatalf("member to primary: %+v", r)
	}
	if got := p.LinkResults(); len(got) != 2 || got[0].From != m.ID() {
		t.Fatalf("results: %+v", got)
	}

	// One test at a time.
	done := make(chan error, 1)
	go func() {
		_, err := p.TestLink(ctx, p.ID(), m.ID(), 2)
		done <- err
	}()
	eventually(t, "first test running", 2*time.Second, func() bool { return p.speed.running.Load() })
	if _, err := p.TestLink(ctx, m.ID(), p.ID(), 1); !errors.Is(err, ErrSpeedBusy) {
		t.Fatalf("concurrent test: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSpeedTokens(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	m := start(t, b, "")
	if p.SpeedToken(m.ID(), time.Minute) != "" {
		t.Fatal("token issued outside a network")
	}
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	eventually(t, "member synced", 3*time.Second, func() bool { return m.applied() == p.version() })

	tok := p.SpeedToken(m.ID(), time.Minute)
	if !m.SpeedTokenOK(tok) {
		t.Fatal("member rejects its token")
	}
	if p.SpeedTokenOK(tok) {
		t.Fatal("a token for one node works on another")
	}
	if m.SpeedTokenOK(p.SpeedToken(m.ID(), -time.Second)) {
		t.Fatal("expired token accepted")
	}
	bad := []byte(tok)
	bad[len(bad)-1] ^= 1
	if m.SpeedTokenOK(string(bad)) || m.SpeedTokenOK("") || m.SpeedTokenOK(strings.Repeat("A", 32)) {
		t.Fatal("forged token accepted")
	}
}
