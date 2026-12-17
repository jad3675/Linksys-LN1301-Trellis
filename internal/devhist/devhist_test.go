package devhist

import (
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

func kinds(d *Device) []string {
	var out []string
	for _, e := range d.Events {
		out = append(out, e.Kind)
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func always(string) bool { return true }

func TestLifecycle(t *testing.T) {
	s := New()
	mac := "AA:BB:CC:00:00:01"
	o := Obs{MAC: mac, Node: "n1", Band: "5g", Signal: -60, Assoc: at(0), RxBytes: 1000, TxBytes: 5000, Name: "phone"}
	s.Observe(o, at(10))
	o.RxBytes, o.TxBytes, o.Signal = 3000, 9000, -64
	s.Observe(o, at(20))
	d := s.Devices["aa:bb:cc:00:00:01"]
	if d == nil || d.Name != "phone" || !d.Connected() {
		t.Fatalf("device: %+v", d)
	}
	if h := d.Hours[0]; h.N != 2 || h.Avg() != -62 || h.SigMin != -64 || h.Rx != 2000 || h.Tx != 4000 || h.Node != "n1" {
		t.Fatalf("hour: %+v", h)
	}
	// A stale listing from another node does not move it.
	s.Observe(Obs{MAC: mac, Node: "n2", Band: "5g", Signal: -80, Assoc: at(0)}, at(25))
	// Roam with fast roaming.
	s.Observe(Obs{MAC: mac, Node: "n2", Band: "5g", Signal: -55, Assoc: at(30), FT: true, RxBytes: 100}, at(40))
	// The old node's stale report of the earlier association: ignored.
	s.Observe(Obs{MAC: mac, Node: "n1", Band: "5g", Signal: -75, Assoc: at(0)}, at(41))
	// Band change on the same node.
	s.Observe(Obs{MAC: mac, Node: "n2", Band: "2g", Signal: -50, Assoc: at(60)}, at(70))
	// New association in place: a drop.
	s.Observe(Obs{MAC: mac, Node: "n2", Band: "2g", Signal: -50, Assoc: at(100)}, at(110))
	if got := kinds(d); !eq(got, []string{Connect, Roam, BandChange, Reconnect}) {
		t.Fatalf("events: %v", got)
	}
	if e := d.Events[1]; e.From != "n1" || e.Node != "n2" || !e.FT || e.At != at(30) {
		t.Fatalf("roam: %+v", e)
	}
	if h := d.Hours[0]; h.Roams != 1 || h.Drops != 1 {
		t.Fatalf("hour counts: %+v", h)
	}

	// Gone: disconnect after absentAfter, then back within dropWindow:
	// one reconnect event replaces the disconnect.
	s.Sweep(at(140), always)
	if !d.Connected() {
		t.Fatal("disconnected too early")
	}
	s.Sweep(at(110+46), always)
	if d.Connected() || d.Events[len(d.Events)-1].Kind != Disconnect {
		t.Fatalf("not disconnected: %v", kinds(d))
	}
	s.Observe(Obs{MAC: mac, Node: "n1", Band: "5g", Signal: -60, Assoc: at(170)}, at(175))
	if got := kinds(d); !eq(got, []string{Connect, Roam, BandChange, Reconnect, Reconnect}) {
		t.Fatalf("events after drop: %v", got)
	}
	if e := d.Events[4]; e.Gap != 60 {
		t.Fatalf("gap: %+v", e)
	}
	if n := d.Drops(at(0)); n != 2 {
		t.Fatalf("drops: %d", n)
	}

	// Gone for good: a disconnect stays a disconnect.
	s.Sweep(at(175+50), always)
	s.Observe(Obs{MAC: mac, Node: "n1", Band: "5g", Signal: -60, Assoc: at(1000)}, at(1005))
	if got := kinds(d); got[len(got)-2] != Disconnect || got[len(got)-1] != Connect {
		t.Fatalf("departure: %v", got)
	}
}

func TestOfflineNodeNotJudged(t *testing.T) {
	s := New()
	s.Observe(Obs{MAC: "m", Node: "n1", Band: "5g", Signal: -60, Assoc: at(0)}, at(5))
	off := func(string) bool { return false }
	s.Sweep(at(300), off)
	d := s.Devices["m"]
	if !d.Connected() || len(d.Events) != 1 {
		t.Fatalf("judged on a silent node: %v", kinds(d))
	}
	// Node back, device still there: nothing happened.
	s.Observe(Obs{MAC: "m", Node: "n1", Band: "5g", Signal: -60, Assoc: at(0)}, at(310))
	if len(d.Events) != 1 {
		t.Fatalf("events: %v", kinds(d))
	}
	s.Sweep(at(310+int(offlineGrace/time.Second)+1), off)
	if d.Connected() || len(d.Events) != 1 {
		t.Fatalf("after grace: connected=%v %v", d.Connected(), kinds(d))
	}
}

func TestSteerOrderAndPruneAndLimits(t *testing.T) {
	s := New()
	s.Observe(Obs{MAC: "m", Node: "n1", Band: "5g", Signal: -78, Assoc: at(0)}, at(5))
	s.Observe(Obs{MAC: "m", Node: "n2", Band: "5g", Signal: -60, Assoc: at(40)}, at(45))
	s.AddSteer("m", at(30), "n1", "5g", "asked to move to n2: moved")
	d := s.Devices["m"]
	if got := kinds(d); !eq(got, []string{Connect, Steer, Roam}) {
		t.Fatalf("order: %v", got)
	}
	s.AddSteer("unknown", at(30), "n1", "5g", "x")
	if len(s.Devices) != 1 {
		t.Fatal("steer created a device")
	}

	// Two weeks later the old day is gone; an idle device goes entirely.
	s.Sweep(at(200), always)
	later := t0.AddDate(0, 0, KeepDays).Add(time.Hour)
	s.Observe(Obs{MAC: "x", Node: "n1", Band: "5g", Signal: -60, Assoc: later}, later)
	s.Prune(later)
	if _, ok := s.Devices["m"]; ok {
		t.Fatal("old device kept")
	}

	for i := 0; i < MaxEvents+50; i++ {
		s.Observe(Obs{MAC: "x", Node: "n1", Band: "5g", Signal: -60, Assoc: later.Add(time.Duration(i) * 10 * time.Second)}, later.Add(time.Duration(i)*10*time.Second+time.Second))
	}
	if n := len(s.Devices["x"].Events); n != MaxEvents {
		t.Fatalf("events kept: %d", n)
	}
	for i := 0; i < MaxDevices+20; i++ {
		mac := fmt.Sprintf("d%03d", i)
		s.Observe(Obs{MAC: mac, Node: "n1", Band: "5g", Signal: -60, Assoc: later}, later)
		s.Sweep(later.Add(time.Hour), always)
	}
	if len(s.Devices) > MaxDevices {
		t.Fatalf("devices: %d", len(s.Devices))
	}
}

func TestEncodeDecodeAndBudget(t *testing.T) {
	s := New()
	// 60 devices, a reading every 10 s for 14 days would be millions of
	// samples; the store keeps hourly summaries and events only.
	for dev := 0; dev < 60; dev++ {
		mac := fmt.Sprintf("02:00:00:00:00:%02x", dev)
		assoc := t0
		for i := 0; i < KeepDays*24*6; i++ { // every 10 minutes
			now := t0.Add(time.Duration(i) * 10 * time.Minute)
			if i%36 == 0 { // a roam every six hours
				assoc = now
			}
			node := []string{"n1", "n2", "n3"}[(i/36)%3]
			s.Observe(Obs{MAC: mac, Node: node, Band: "5g", Signal: -50 - i%30, Assoc: assoc, RxBytes: uint64(i) * 1e6, TxBytes: uint64(i) * 4e6, Name: "device"}, now)
		}
	}
	now := t0.AddDate(0, 0, KeepDays)
	b, err := s.Encode(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > MaxBytes {
		t.Fatalf("encoded %d bytes", len(b))
	}
	t.Logf("60 devices, 14 days: %d KB compressed", len(b)>>10)
	r, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Devices) != 60 {
		t.Fatalf("decoded %d devices", len(r.Devices))
	}
	d := r.Devices["02:00:00:00:00:00"]
	if d.Connected() || len(d.Hours) == 0 || d.Hours[0].N == 0 || d.Name != "device" {
		t.Fatalf("decoded device: %+v", d)
	}
	u := r.Usage(len(b))
	if u.Devices != 60 || u.Bytes != len(b) || u.Oldest.IsZero() {
		t.Fatalf("usage: %+v", u)
	}
	// After a restart the device reconnects as a fresh connect.
	r.Observe(Obs{MAC: "02:00:00:00:00:00", Node: "n1", Band: "5g", Signal: -60, Assoc: now}, now)
	if k := kinds(d); k[len(k)-1] != Connect {
		t.Fatalf("after restart: %v", k[len(k)-3:])
	}
}
