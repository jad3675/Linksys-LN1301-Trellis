package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// waitEvent drains n.events until one of kind arrives.
func waitEvent(t *testing.T, n *tnode, kind string, d time.Duration) Event {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case ev := <-n.events:
			if ev.Kind == kind {
				return ev
			}
		case <-deadline:
			t.Fatalf("no %s event within %s", kind, d)
		}
	}
}

func TestTelemetryAcrossCluster(t *testing.T) {
	tm := fastTimings()
	tm.Sample = 50 * time.Millisecond
	b := newBus()
	p := startWith(t, b, "", tm)
	m := startWith(t, b, "", tm)
	const pMesh, mMesh, phone = "02:00:00:00:00:01", "02:00:00:00:00:02", "aa:bb:cc:dd:ee:ff"

	p.sys.setStatus(&platform.Status{
		MeshMACs:  []string{pMesh},
		Neighbors: []platform.Neighbor{{MAC: mMesh, TQ: 250, Signal: -60}},
		Clients:   []platform.Client{{MAC: phone, Ifname: "ap0", Connected: 300, IP: "192.168.1.50", Hostname: "pixel"}},
	})
	m.sys.setStatus(&platform.Status{
		MeshMACs:  []string{mMesh},
		Neighbors: []platform.Neighbor{{MAC: pMesh, TQ: 245, Signal: -62}},
	})

	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	ev := waitEvent(t, p, EvNodeJoined, 5*time.Second)
	if ev.Node != m.ID() || ev.NodeName == "" {
		t.Fatalf("joined event %+v", ev)
	}
	eventually(t, "member online", 3*time.Second, func() bool {
		v, _ := p.View()
		for _, n := range v.Nodes {
			if n.ID == m.ID() && n.Online && len(n.Neighbors) == 1 && n.Neighbors[0].Node == p.ID() {
				return n.Neighbors[0].Signal == -62
			}
		}
		return false
	})

	cl, err := p.Clients()
	if err != nil || len(cl.Clients) != 1 || cl.Clients[0].Node != p.ID() || cl.Clients[0].Hostname != "pixel" {
		t.Fatalf("clients %+v %v", cl, err)
	}

	// The phone roams to the member: a fresh association there, gone here.
	// The member reports no IP; the primary remembers what it learned.
	p.sys.setStatus(&platform.Status{MeshMACs: []string{pMesh}, Neighbors: []platform.Neighbor{{MAC: mMesh, TQ: 250, Signal: -60}}})
	m.sys.setStatus(&platform.Status{
		MeshMACs:  []string{mMesh},
		Neighbors: []platform.Neighbor{{MAC: pMesh, TQ: 245, Signal: -62}},
		Clients:   []platform.Client{{MAC: "AA:BB:CC:DD:EE:FF", Ifname: "ap0", Connected: 1}},
	})
	eventually(t, "roam recorded", 3*time.Second, func() bool {
		cl, _ := p.Clients()
		return len(cl.Clients) == 1 && cl.Clients[0].Node == m.ID() && cl.Clients[0].Roams == 1 &&
			cl.Clients[0].IP == "192.168.1.50" && len(cl.Roams) == 1 && cl.Roams[0].From == p.ID()
	})

	// A weak link is reported once it has persisted, then recovers.
	m.sys.setStatus(&platform.Status{MeshMACs: []string{mMesh}, Neighbors: []platform.Neighbor{{MAC: pMesh, TQ: 90, Signal: -62}}})
	ev = waitEvent(t, p, EvBackhaulDegraded, 5*time.Second)
	if ev.Detail == "" || (ev.Node != m.ID() && ev.Peer != m.ID()) {
		t.Fatalf("degraded event %+v", ev)
	}
	m.sys.setStatus(&platform.Status{MeshMACs: []string{mMesh}, Neighbors: []platform.Neighbor{{MAC: pMesh, TQ: 240, Signal: -62}}})
	waitEvent(t, p, EvBackhaulRecovered, 5*time.Second)

	// History is fetched from the member through the primary.
	eventually(t, "member history", 3*time.Second, func() bool {
		met, err := p.Metrics(context.Background(), m.ID(), "1h")
		if err != nil {
			return false
		}
		pts := met.Series["link."+pMesh+".tq"]
		return len(pts) == 360 && pts[359] > 0
	})
	if _, err := p.Metrics(context.Background(), m.ID(), "7d"); err != ErrBadRange {
		t.Fatalf("bad range: %v", err)
	}
	if _, err := m.Metrics(context.Background(), p.ID(), "1h"); err != ErrNotPrimary {
		t.Fatalf("member asking for others: %v", err)
	}

	// Down and up.
	m.cancel()
	waitEvent(t, p, EvNodeDown, 5*time.Second)
	m2 := startWith(t, b, m.dir, tm)
	m2.sys.setStatus(&platform.Status{MeshMACs: []string{mMesh}})
	waitEvent(t, p, EvNodeUp, 5*time.Second)

	evs := p.Events()
	if len(evs) < 5 || evs[0].Kind != EvNodeUp {
		t.Fatalf("event log %+v", evs)
	}

	// Forget emits a removal with the name it had.
	if err := p.Forget(m2.ID()); err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(t, p, EvNodeRemoved, 2*time.Second); ev.NodeName == "" {
		t.Fatalf("removed event %+v", ev)
	}
	// Let the removed node finish resetting before the temp dirs go.
	eventually(t, "removed node seeking", 3*time.Second, func() bool { return m2.role() == RoleSeeking })
	m2.cancel()
	p.cancel()
	time.Sleep(200 * time.Millisecond)
}

// A link hovering on the signal threshold raises one alert, not one every
// few minutes: it must clear the threshold by a margin to recover, and a
// single stray reading moves neither way.
func TestBackhaulHysteresis(t *testing.T) {
	tm := fastTimings()
	tm.Persist = 400 * time.Millisecond
	b := newBus()
	p := startWith(t, b, "", tm)
	m := startWith(t, b, "", tm)
	const pMesh, mMesh = "02:00:00:00:00:01", "02:00:00:00:00:02"
	set := func(sig int) {
		p.sys.setStatus(&platform.Status{MeshMACs: []string{pMesh}, Neighbors: []platform.Neighbor{{MAC: mMesh, TQ: 250, Signal: -60}}})
		m.sys.setStatus(&platform.Status{MeshMACs: []string{mMesh}, Neighbors: []platform.Neighbor{{MAC: pMesh, TQ: 250, Signal: sig}}})
	}
	set(-60)
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)

	set(-85)
	waitEvent(t, p, EvBackhaulDegraded, 5*time.Second)

	// Sitting just above the threshold (-80), well past the persistence
	// time: still inside the margin, so still degraded.
	set(-79)
	time.Sleep(1500 * time.Millisecond)
	for drained := false; !drained; {
		select {
		case ev := <-p.events:
			if ev.Kind == EvBackhaulRecovered || ev.Kind == EvBackhaulDegraded {
				t.Fatalf("flapped: %+v", ev)
			}
		default:
			drained = true
		}
	}

	// A clear recovery counts, even with the odd bad reading in it: the
	// median carries it.
	stop := time.Now().Add(3 * time.Second)
	go func() {
		for i := 0; time.Now().Before(stop); i++ {
			if i%4 == 3 {
				set(-88)
			} else {
				set(-70)
			}
			time.Sleep(60 * time.Millisecond)
		}
	}()
	ev := waitEvent(t, p, EvBackhaulRecovered, 5*time.Second)
	if ev.Detail == "" {
		t.Fatalf("recovered %+v", ev)
	}
}

func TestMedianNonZero(t *testing.T) {
	for _, c := range []struct {
		in   []int
		want int
	}{{nil, 0}, {[]int{0, 0}, 0}, {[]int{-81}, -81}, {[]int{-79, 0, -81, -60}, -79}, {[]int{-80, -81}, -80}} {
		if got := medianNonZero(c.in); got != c.want {
			t.Errorf("median(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

// A weak link that no route uses raises no alert; once routes use it, it
// does; once they stop, its alert clears.
func TestBackhaulOnlyRoutedLinks(t *testing.T) {
	tm := fastTimings()
	tm.Persist = 300 * time.Millisecond
	tm.RouteGrace = 600 * time.Millisecond
	b := newBus()
	p := startWith(t, b, "", tm)
	m := startWith(t, b, "", tm)
	const pMesh, mMesh, other = "02:00:00:00:00:01", "02:00:00:00:00:02", "02:00:00:00:00:09"
	set := func(sig int, routed bool) {
		// Both nodes report routes, so whether one goes over the link is
		// known. Like a node before 0.10.2, they never set Neighbor.Routed:
		// the primary works it out from the routes.
		routes := []platform.Route{{Orig: other, Via: other}}
		if routed {
			routes = append(routes, platform.Route{Orig: "02:00:00:00:00:0f", Via: mMesh}, platform.Route{Orig: "02:00:00:00:00:0e", Via: pMesh})
		}
		routed = false
		p.sys.setStatus(&platform.Status{MeshMACs: []string{pMesh}, Routes: routes,
			Neighbors: []platform.Neighbor{{MAC: mMesh, Throughput: 400, Signal: -60, Routed: routed}}})
		m.sys.setStatus(&platform.Status{MeshMACs: []string{mMesh}, Routes: routes,
			Neighbors: []platform.Neighbor{{MAC: pMesh, Throughput: 15, Signal: sig, Routed: routed}}})
	}
	set(-60, false)
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)

	set(-89, false)
	time.Sleep(2 * time.Second)
	for drained := false; !drained; {
		select {
		case ev := <-p.events:
			if ev.Kind == EvBackhaulDegraded {
				t.Fatalf("alert for a link no route uses: %+v", ev)
			}
		default:
			drained = true
		}
	}
	v, err := p.Wifi()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, in := range v.Insights {
		found = found || strings.Contains(in.Title, "weak mesh link carries no traffic")
	}
	if !found {
		t.Fatalf("no insight for the idle weak link: %+v", v.Insights)
	}

	set(-89, true) // now a route goes over it
	waitEvent(t, p, EvBackhaulDegraded, 5*time.Second)

	set(-89, false) // and stops: the alert clears after the grace time
	ev := waitEvent(t, p, EvBackhaulRecovered, 5*time.Second)
	if !strings.Contains(ev.Detail, "no route uses this link") {
		t.Fatalf("recovered %+v", ev)
	}
}

// A route that touches a weak link for a moment, over and over, raises no
// alert: batman-adv does that when it misses announcements from the best
// next hop, and moves back with the next one.
func TestBackhaulBriefDetoursDoNotAlert(t *testing.T) {
	tm := fastTimings()
	tm.Persist = 600 * time.Millisecond
	tm.RouteGrace = 1500 * time.Millisecond
	b := newBus()
	p := startWith(t, b, "", tm)
	m := startWith(t, b, "", tm)
	const pMesh, mMesh, other = "02:00:00:00:00:01", "02:00:00:00:00:02", "02:00:00:00:00:09"
	set := func(sig int, routed bool) {
		routes := []platform.Route{{Orig: other, Via: other}}
		pr := routes
		if routed {
			pr = append([]platform.Route{{Orig: mMesh, Via: mMesh}}, routes...)
		}
		p.sys.setStatus(&platform.Status{MeshMACs: []string{pMesh}, Routes: pr, Neighbors: []platform.Neighbor{{MAC: mMesh, Throughput: 15, Signal: sig}}})
		m.sys.setStatus(&platform.Status{MeshMACs: []string{mMesh}, Routes: routes, Neighbors: []platform.Neighbor{{MAC: pMesh, Throughput: 15, Signal: sig}}})
	}
	set(-60, false)
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	set(-89, false)
	time.Sleep(time.Second)
	for i := 0; i < 5; i++ {
		set(-89, true)
		time.Sleep(120 * time.Millisecond)
		set(-89, false)
		time.Sleep(700 * time.Millisecond)
	}
	for drained := false; !drained; {
		select {
		case ev := <-p.events:
			if ev.Kind == EvBackhaulDegraded {
				t.Fatalf("alert for brief detours: %+v", ev)
			}
		default:
			drained = true
		}
	}
	// Steady use does alert, and recovery names the same ends.
	set(-89, true)
	bad := waitEvent(t, p, EvBackhaulDegraded, 5*time.Second)
	set(-89, false)
	ok := waitEvent(t, p, EvBackhaulRecovered, 8*time.Second)
	if bad.Node != ok.Node || bad.Peer != ok.Peer {
		t.Fatalf("degraded named %s-%s, recovered %s-%s", bad.Node, bad.Peer, ok.Node, ok.Peer)
	}
}

func TestSustainedUse(t *testing.T) {
	t0 := time.Now()
	mk := func(pattern string) (us []useSample) {
		for i, c := range pattern { // one look every 10 s
			us = append(us, useSample{t0.Add(time.Duration(i) * 10 * time.Second), c == '1'})
		}
		return
	}
	for _, c := range []struct {
		pattern string
		want    bool
	}{{"", false}, {"1", false}, {"111", false}, {"0000100000", false}, {"0001001000", false}, {"0000111111", true}, {"1111111111", true}, {"1101101111", true}} {
		if got := sustainedUse(mk(c.pattern), 90*time.Second); got != c.want {
			t.Errorf("%q: %v", c.pattern, got)
		}
	}
}
