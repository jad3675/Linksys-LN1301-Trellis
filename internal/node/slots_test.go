package node

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

func dualBoot(slot int, env map[string]string) func(*fakeSys) {
	return func(f *fakeSys) {
		f.slot = slot
		f.env = map[string]string{"boot_part": "1", "auto_recovery": "yes"}
		for k, v := range env {
			f.env[k] = v
		}
	}
}

func (n *tnode) confirms() int {
	n.sys.mu.Lock()
	defer n.sys.mu.Unlock()
	return n.sys.confirms
}

func TestTrialBootConfirmedOnceHealthy(t *testing.T) {
	b := newBus()
	p := startWith(t, b, "", fastTimings(), dualBoot(2, map[string]string{"boot_part": "2", "trellis_trial": "2:0.9.0"}))
	m := startWith(t, b, "", fastTimings(), dualBoot(1, map[string]string{"trellis_trial": "1:0.9.0"}))

	// Not in a network yet: a seeking node proves nothing for a minute.
	time.Sleep(300 * time.Millisecond)
	if p.confirms() != 0 || m.confirms() != 0 {
		t.Fatal("confirmed before doing anything")
	}
	if got := p.sys.getenv("trellis_v2"); got != p.opt.Version {
		t.Fatalf("running version not recorded for slot 2: %q", got)
	}
	setupPrimary(t, p)
	// A primary with no members yet is healthy once it applied.
	eventually(t, "primary confirmed", 3*time.Second, func() bool { return p.confirms() == 1 })
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	eventually(t, "member confirmed after rejoining", 3*time.Second, func() bool { return m.confirms() == 1 })
	if m.sys.getenv("trellis_trial") != "" {
		t.Fatal("trial still set")
	}
	time.Sleep(300 * time.Millisecond)
	if p.confirms() != 1 || m.confirms() != 1 {
		t.Fatal("confirmed more than once")
	}
}

func TestHealthRules(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	m := start(t, b, "")
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	eventually(t, "both applied, member reported", 3*time.Second, func() bool {
		if m.applied() != p.version() || p.applied() != p.version() {
			return false
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.reports[m.ID()] != nil
	})

	now := time.Now()
	m.mu.Lock()
	m.started = now // as if just booted: no contact since
	m.contact = now.Add(-time.Second)
	if m.healthyLocked(now) {
		t.Error("member healthy without contact since boot")
	}
	m.contact = now.Add(time.Second)
	if !m.healthyLocked(now) {
		t.Error("member not healthy after contact")
	}
	m.appliedVer--
	if m.healthyLocked(now) {
		t.Error("member healthy without the current configuration applied")
	}
	m.appliedVer++
	m.mu.Unlock()

	p.mu.Lock()
	p.started = time.Now().Add(time.Hour) // no member report since
	if p.healthyLocked(time.Now()) {
		t.Error("primary healthy with members but no report from any")
	}
	p.started = time.Time{}
	if !p.healthyLocked(time.Now()) {
		t.Error("primary not healthy with member reports")
	}
	p.mu.Unlock()
}

func TestSwitchSlotAndPrepare(t *testing.T) {
	b := newBus()
	p := startWith(t, b, "", fastTimings(), dualBoot(1, map[string]string{"trellis_v2": "0.9.0"}))
	m := startWith(t, b, "", fastTimings(), dualBoot(1, nil))
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	ctx := context.Background()

	if err := p.SwitchSlot(ctx, p.ID(), 1, false); !errors.Is(err, ErrSlotRunning) {
		t.Fatalf("switch to the running slot: %v", err)
	}
	// The member's slot 2 holds nothing known: refused unless forced.
	if err := p.SwitchSlot(ctx, m.ID(), 2, false); !errors.Is(err, ErrSlotUnknown) {
		t.Fatalf("unknown slot: %v", err)
	}
	if err := p.SwitchSlot(ctx, m.ID(), 2, true); err != nil {
		t.Fatal(err)
	}
	eventually(t, "member reboots", 3*time.Second, func() bool {
		m.sys.mu.Lock()
		defer m.sys.mu.Unlock()
		return m.sys.reboots == 1
	})
	if m.sys.getenv("boot_part") != "2" || m.sys.getenv("trellis_trial") != "" {
		t.Fatalf("member env: %v", m.sys.env)
	}

	// The primary's slot 2 runs a version that knows trials: the switch
	// itself is a trial.
	if err := p.SwitchSlot(ctx, p.ID(), 2, false); err != nil {
		t.Fatal(err)
	}
	if p.sys.getenv("boot_part") != "2" || p.sys.getenv("trellis_trial") != "2:0.9.0" {
		t.Fatalf("primary env: %v", p.sys.env)
	}

	// Installing firmware: the slot not running gets the version, and a
	// trial if that version can end one.
	p.sys.SetEnv(map[string]string{"boot_part": "1", "trellis_trial": ""})
	p.prepareTrial("0.9.1-r1")
	if p.sys.getenv("trellis_v2") != "0.9.1-r1" || p.sys.getenv("trellis_trial") != "2:0.9.1-r1" {
		t.Fatalf("after prepare: %v", p.sys.env)
	}
	p.cancelTrial()
	if p.sys.getenv("trellis_trial") != "" {
		t.Fatal("cancel left the trial")
	}
	p.prepareTrial("0.8.1-r1")
	if p.sys.getenv("trellis_v2") != "0.8.1-r1" || p.sys.getenv("trellis_trial") != "" {
		t.Fatalf("older firmware got a trial it cannot end: %v", p.sys.env)
	}
}

func TestFallbackEventAndConfigRecovery(t *testing.T) {
	b := newBus()
	p := startWith(t, b, "", fastTimings(), dualBoot(1, nil))
	m := startWith(t, b, "", fastTimings(), dualBoot(1, map[string]string{"trellis_failed": "2:0.9.1-r1", "trellis_v2": "0.9.1-r1"}))
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	ev := waitEvent(t, p, EvFirmwareFallback, 3*time.Second)
	if ev.Node != m.ID() || !strings.Contains(ev.Detail, "0.9.1-r1") {
		t.Fatalf("event: %+v", ev)
	}

	// The members are on version N with roaming off. The primary then comes
	// back on a fallback slot whose saved configuration is N-1.
	doc, err := p.Mutate(func(c *config.Cluster) error { c.Roaming = false; return nil })
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "member applied", 3*time.Second, func() bool { return m.applied() == doc.Version })
	p.mu.Lock()
	old := p.st.Cluster.Clone()
	old.Version--
	old.Roaming = true
	p.st.Cluster = old
	p.slots.fellBack = time.Now()
	p.mu.Unlock()

	eventually(t, "primary takes the members' newer configuration back", 3*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.st.Cluster.Version == doc.Version+1 && !p.st.Cluster.Roaming
	})
	eventually(t, "member follows", 3*time.Second, func() bool { return m.applied() == doc.Version+1 })
	h, err := p.History()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h[0].Source, "recovered from") {
		t.Fatalf("history: %+v", h[0])
	}

	// Outside a fallback, a member never pushes its configuration.
	p.mu.Lock()
	cur := p.st.Cluster.Clone()
	cur.Version--
	p.st.Cluster = cur
	p.mu.Unlock()
	time.Sleep(500 * time.Millisecond)
	p.mu.Lock()
	v := p.st.Cluster.Version
	p.mu.Unlock()
	if v != doc.Version {
		t.Fatalf("configuration taken from a member outside a fallback: v%d", v)
	}
}
