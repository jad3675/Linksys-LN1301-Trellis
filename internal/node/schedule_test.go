package node

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func eventDetail(p *tnode, kind string) string {
	for _, e := range p.Events() {
		if e.Kind == kind {
			return e.Detail
		}
	}
	return ""
}

func TestScheduledRollout(t *testing.T) {
	defer func(l, g time.Duration) { scheduleLead, scheduleGrace = l, g }(scheduleLead, scheduleGrace)
	scheduleLead = 100 * time.Millisecond

	_, p, m := twoNodes(t)
	image := bytes.Repeat([]byte("trellis-firmware "), 1000)
	if _, err := p.UploadFirmware("trellis-0.5.0-sysupgrade.bin", bytes.NewReader(image)); err != nil {
		t.Fatal(err)
	}
	flashed := make(chan struct{}, 1)
	m.sys.mu.Lock()
	m.sys.onFlash = func(string) { flashed <- struct{}{} }
	m.sys.mu.Unlock()

	// Guards.
	if err := p.StartUpgrade(false, time.Now().Add(8*24*time.Hour)); err == nil || !strings.Contains(err.Error(), "7 days") {
		t.Fatalf("8 days ahead: %v", err)
	}

	at := time.Now().Add(1500 * time.Millisecond)
	if err := p.StartUpgrade(false, at); err != nil {
		t.Fatal(err)
	}
	st := p.UpgradeStatus()
	if st.Running || st.ScheduledAt == nil || !st.ScheduledAt.Equal(at.Round(0)) || st.ScheduledSelf || !st.ClockSynced || st.Now.IsZero() {
		t.Fatalf("scheduled status: %+v", st)
	}
	if !strings.Contains(eventDetail(p, EvUpgradeScheduled), "trellis-0.5.0") {
		t.Errorf("no upgrade_scheduled event: %+v", p.Events())
	}
	// While scheduled the image cannot be swapped or dropped, and a second
	// rollout cannot be started.
	if _, err := p.UploadFirmware("other.bin", bytes.NewReader(image)); err != ErrUpgradeScheduled {
		t.Errorf("upload while scheduled: %v", err)
	}
	if err := p.DiscardFirmware(); err != ErrUpgradeScheduled {
		t.Errorf("discard while scheduled: %v", err)
	}
	if err := p.StartUpgrade(false, time.Time{}); err != ErrUpgradeScheduled {
		t.Errorf("start while scheduled: %v", err)
	}
	if time.Until(at) < 500*time.Millisecond {
		t.Fatal("test too slow to check that it waits")
	}
	time.Sleep(300 * time.Millisecond)
	if p.UpgradeStatus().Running {
		t.Fatal("started before its time")
	}

	// At the time, the rollout starts by itself and reaches the member.
	eventually(t, "scheduled rollout starts", 3*time.Second, func() bool {
		return strings.HasPrefix(eventDetail(p, EvUpgradeStarted), "scheduled, ")
	})
	if p.UpgradeStatus().ScheduledAt != nil {
		t.Error("schedule still set after starting")
	}
	select {
	case <-flashed:
	case <-time.After(5 * time.Second):
		t.Fatalf("member never flashed: %+v", p.UpgradeStatus())
	}
}

func TestScheduledRolloutCancelledAndLate(t *testing.T) {
	defer func(l, g time.Duration) { scheduleLead, scheduleGrace = l, g }(scheduleLead, scheduleGrace)
	scheduleLead = 100 * time.Millisecond

	_, p, _ := twoNodes(t)
	if _, err := p.UploadFirmware("trellis-0.5.0-sysupgrade.bin", bytes.NewReader([]byte("img"))); err != nil {
		t.Fatal(err)
	}

	// Cancelled: never starts.
	if err := p.StartUpgrade(true, time.Now().Add(400*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	p.CancelUpgrade()
	if p.UpgradeStatus().ScheduledAt != nil || !strings.Contains(eventDetail(p, EvUpgradeUnscheduled), "cancelled") {
		t.Fatalf("cancel: %+v %+v", p.UpgradeStatus(), p.Events())
	}
	time.Sleep(700 * time.Millisecond)
	if eventDetail(p, EvUpgradeStarted) != "" || p.UpgradeStatus().Running {
		t.Fatal("a cancelled schedule started")
	}

	// Late (no grace at all here): dropped with an event, not started at
	// the wrong time.
	scheduleGrace = 0
	if err := p.StartUpgrade(true, time.Now().Add(300*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "late schedule dropped", 3*time.Second, func() bool {
		return strings.Contains(eventDetail(p, EvUpgradeUnscheduled), "late")
	})
	if eventDetail(p, EvUpgradeStarted) != "" || p.UpgradeStatus().Running || p.UpgradeStatus().ScheduledAt != nil {
		t.Fatalf("late schedule ran or stuck: %+v", p.UpgradeStatus())
	}
}
