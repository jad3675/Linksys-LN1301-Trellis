package node

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/discovery"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func runsV(script string) bool { return strings.Contains(script, "routing_algo='BATMAN_V'") }

// algoWorld models batman-adv's routing algorithms on the test bus: a
// member hears the primary only while both render the same algorithm (and,
// with brokenV, never while it runs BATMAN_V). Everything happens inside
// Apply, so no request can slip through between an apply and the cut.
type algoWorld struct {
	b       *bus
	mu      sync.Mutex
	v       map[string]bool // node id -> renders BATMAN_V
	primary string
	members []*tnode
	brokenV bool
}

func (w *algoWorld) hook(n *tnode) {
	n.sys.mu.Lock()
	n.sys.onApply = func(script string) {
		w.mu.Lock()
		w.v[n.ID()] = runsV(script)
		w.update()
		w.mu.Unlock()
	}
	n.sys.mu.Unlock()
}

// update recomputes the cuts; w.mu is held.
func (w *algoWorld) update() {
	pv := w.v[w.primary]
	for _, m := range w.members {
		mv := w.v[m.ID()]
		cut := mv != pv || (w.brokenV && mv)
		w.b.mu.Lock()
		was := w.b.cut[m.ID()]
		w.b.cut[m.ID()] = cut
		w.b.mu.Unlock()
		if cut && !was {
			// Forget the primary's address: it can no longer be reached.
			m.mu.Lock()
			m.heard = map[string]map[string]*discovery.Heard{}
			m.mu.Unlock()
		}
	}
}

func routingTimings() Timings {
	tm := fastTimings()
	tm.StagedHold = 500 * time.Millisecond
	tm.Verify = 600 * time.Millisecond
	tm.RoutingGrace = 600 * time.Millisecond
	tm.HealAfter = 400 * time.Millisecond
	return tm
}

// startRouted starts a primary and one member that has joined and reported.
func startRouted(t *testing.T, w *algoWorld) (p, m *tnode) {
	t.Helper()
	tm := routingTimings()
	p = startWith(t, w.b, "", tm)
	setupPrimary(t, p)
	if _, err := p.OpenAdoption(time.Minute); err != nil {
		t.Fatal(err)
	}
	m = startWith(t, w.b, "", tm)
	eventually(t, "joined", 5*time.Second, func() bool { return m.role() == RoleMember && m.applied() > 0 })
	_, _ = p.OpenAdoption(0)
	eventually(t, "member reporting", 3*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		r := p.reports[m.ID()]
		return r != nil && time.Since(r.At) < 300*time.Millisecond
	})
	w.primary = p.ID()
	w.members = []*tnode{m}
	w.hook(p)
	w.hook(m)
	return p, m
}

func TestRoutingSwitchCompletes(t *testing.T) {
	w := &algoWorld{b: newBus(), v: map[string]bool{}}
	p, m := startRouted(t, w)

	doc, err := p.SetRouting(config.RoutingV)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Backhaul.Routing != config.RoutingV {
		t.Fatalf("stored routing %q", doc.Backhaul.Routing)
	}
	if _, err := p.SetRouting(config.RoutingIV); err != ErrSwitching {
		t.Fatalf("second switch during a trial: %v", err)
	}
	ev := waitEvent(t, p, EvRoutingChanged, 6*time.Second)
	if !strings.Contains(ev.Detail, "BATMAN_V") {
		t.Fatalf("event %+v", ev)
	}
	if !runsV(p.sys.last()) || !runsV(m.sys.last()) {
		t.Fatal("both nodes should render BATMAN_V")
	}
	rv, err := p.Routing()
	if err != nil || rv.Trial != nil || rv.Routing != config.RoutingV || rv.Last == nil || !rv.Last.OK {
		t.Fatalf("routing view %+v %v", rv, err)
	}
	// And back, the same way.
	if _, err := p.SetRouting(config.RoutingIV); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvRoutingChanged, 6*time.Second)
	if runsV(p.sys.last()) || runsV(m.sys.last()) {
		t.Fatal("both nodes should be back on BATMAN_IV")
	}
	p.mu.Lock()
	stored := p.st.Cluster.Backhaul.Routing
	p.mu.Unlock()
	if stored != "" {
		t.Fatalf("BATMAN_IV is stored as empty, got %q", stored)
	}
}

// A member that cannot run BATMAN_V never reports on it; the primary puts
// the whole network back.
func TestRoutingSwitchRollsBack(t *testing.T) {
	w := &algoWorld{b: newBus(), v: map[string]bool{}, brokenV: true}
	p, m := startRouted(t, w)

	if _, err := p.SetRouting(config.RoutingV); err != nil {
		t.Fatal(err)
	}
	ev := waitEvent(t, p, EvRoutingRolledBack, 8*time.Second)
	if !strings.Contains(ev.Detail, "BATMAN_IV") {
		t.Fatalf("event %+v", ev)
	}
	p.mu.Lock()
	routing, trial := p.st.Cluster.Backhaul.RoutingName(), p.st.Trial
	p.mu.Unlock()
	if routing != config.RoutingIV || trial != nil {
		t.Fatalf("after rollback: routing %s trial %+v", routing, trial)
	}
	eventually(t, "both on BATMAN_IV and in contact", 6*time.Second, func() bool {
		if runsV(p.sys.last()) || runsV(m.sys.last()) || m.version() != p.version() {
			return false
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		r := p.reports[m.ID()]
		return r != nil && time.Since(r.At) < 300*time.Millisecond && r.AppliedVersion == p.st.Cluster.Version
	})
	h, _ := p.History()
	if len(h) == 0 || h[0].Source != SrcRollback {
		t.Fatalf("history should record the rollback: %+v", h)
	}
}

// A member that was off during a switch comes back on the old algorithm.
// It peers over 802.11s but has no batman neighbours, so it tries the other
// algorithm, gets through, and follows the document from then on.
func TestRoutingSelfHeal(t *testing.T) {
	w := &algoWorld{b: newBus(), v: map[string]bool{}}
	p, m := startRouted(t, w)
	dir := m.dir
	m.cancel()
	w.mu.Lock()
	w.members = nil
	w.mu.Unlock()
	p.mu.Lock()
	p.t.Online = 100 * time.Millisecond // the member is gone, not to be waited for
	p.mu.Unlock()
	time.Sleep(200 * time.Millisecond)

	if _, err := p.SetRouting(config.RoutingV); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvRoutingChanged, 6*time.Second) // nobody to wait for
	p.mu.Lock()
	p.t.Online = time.Second
	p.mu.Unlock()

	// Back on its old document: BATMAN_IV, one 802.11s peer, no neighbours.
	m = startWith(t, w.b, dir, routingTimings(), func(f *fakeSys) {
		f.stat = &platform.Status{MeshMACs: []string{"02:00:00:00:00:02"}, MeshPeers: 1}
	})
	w.mu.Lock()
	w.members = []*tnode{m}
	w.mu.Unlock()
	w.hook(m)
	eventually(t, "member stranded on BATMAN_IV", 3*time.Second, func() bool {
		return m.applied() > 0 && !runsV(m.sys.last())
	})
	eventually(t, "member heals onto BATMAN_V and catches up", 8*time.Second, func() bool {
		return runsV(m.sys.last()) && m.version() == p.version()
	})
	eventually(t, "override dropped once the document agrees", 3*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.heal.override == ""
	})
	if !runsV(m.sys.last()) {
		t.Fatal("member should stay on BATMAN_V, now from the document")
	}
}

// No peers at all, or batman neighbours present, is not a routing mismatch.
func TestRoutingHealOnlyOnMismatch(t *testing.T) {
	a := &Agent{t: routingTimings(), logf: func(string, ...any) {}, warnf: func(string, ...any) {}, kick: make(chan struct{}, 1)}
	doc := &config.Cluster{}
	a.st = &State{Role: RoleMember, Cluster: doc}
	now := time.Now()
	a.contact = now.Add(-time.Hour)

	a.routingHealStep(now, &platform.Status{MeshPeers: 0})
	a.routingHealStep(now, &platform.Status{MeshPeers: 3, Neighbors: []platform.Neighbor{{MAC: "02:00:00:00:00:09"}}})
	if a.heal.override != "" {
		t.Fatalf("no mismatch, but override %q", a.heal.override)
	}
	a.routingHealStep(now, &platform.Status{MeshPeers: 3})
	if a.heal.override != config.RoutingV {
		t.Fatalf("mismatch: override %q", a.heal.override)
	}
	// Too soon to try again; then back to the document's.
	a.routingHealStep(now.Add(100*time.Millisecond), &platform.Status{MeshPeers: 3})
	if a.heal.override != config.RoutingV {
		t.Fatal("alternated too soon")
	}
	a.routingHealStep(now.Add(time.Second), &platform.Status{MeshPeers: 3})
	if a.heal.override != "" {
		t.Fatalf("should be back on the document's algorithm, override %q", a.heal.override)
	}
	// Recent contact: nothing to heal.
	a.heal = routingHeal{}
	a.contact = now
	a.routingHealStep(now, &platform.Status{MeshPeers: 3})
	if a.heal.override != "" {
		t.Fatal("healed while in contact")
	}
}

// The case that motivated BATMAN_V: a far node reaches the uplink over a
// weak direct link that delivers well (so BATMAN_IV keeps it) while a
// strong two-hop path through a middle node carries many times more.
func TestRoutingPreview(t *testing.T) {
	const gw, mid, far = "g", "m", "f"
	mac := map[string]string{gw: "02:00:00:00:00:0a", mid: "02:00:00:00:00:0b", far: "02:00:00:00:00:0c"}
	c := &config.Cluster{Nodes: []config.Node{{ID: gw, Name: "gateway"}, {ID: mid, Name: "office"}, {ID: far, Name: "attic"}}}
	nb := func(peer string, sig int, rate float64) platform.Neighbor {
		return platform.Neighbor{MAC: mac[peer], Signal: sig, TxRate: rate, TQ: 200}
	}
	statuses := map[string]*platform.Status{
		gw: {MeshMACs: []string{mac[gw]}, Uplink: true,
			Neighbors: []platform.Neighbor{nb(mid, -80, 432.3), nb(far, -89, 36)}},
		mid: {MeshMACs: []string{mac[mid]},
			Neighbors: []platform.Neighbor{nb(gw, -79, 432.3), nb(far, -61, 0)}, // never carried data: from signal
			Routes:    []platform.Route{{Orig: mac[gw], Via: mac[gw], TQ: 202}}},
		far: {MeshMACs: []string{mac[far]},
			Neighbors: []platform.Neighbor{nb(gw, -87, 34.4), nb(mid, -60, 972.8)},
			Routes:    []platform.Route{{Orig: mac[gw], Via: mac[gw], TQ: 176}, {Orig: mac[mid], Via: mac[mid], TQ: 251}}},
	}
	pv := buildPreview(c, statuses)
	if len(pv.Uplinks) != 1 || pv.Uplinks[0] != "gateway" || len(pv.Paths) != 2 {
		t.Fatalf("preview %+v", pv)
	}
	attic := pv.Paths[0]
	if attic.Node != "attic" || strings.Join(attic.Now, ">") != "attic>gateway" || strings.Join(attic.V, ">") != "attic>office>gateway" || !attic.Changed {
		t.Fatalf("attic %+v", attic)
	}
	// Now: the 34 Mbit/s link. V: min(972.8, 432.3/2) at 0.82 of PHY.
	if attic.NowMbps < 28 || attic.NowMbps > 29 || attic.VMbps < 177 || attic.VMbps > 178 {
		t.Fatalf("estimates now %.1f, V %.1f", attic.NowMbps, attic.VMbps)
	}
	office := pv.Paths[1]
	if office.Changed || strings.Join(office.V, ">") != "office>gateway" {
		t.Fatalf("office %+v", office)
	}
	if pv.Changes != 1 || pv.Basis["rate"] != 5 || pv.Basis["signal"] != 1 {
		t.Fatalf("changes %d basis %v", pv.Changes, pv.Basis)
	}
	// Under BATMAN_V the preview uses its own metric.
	statuses[far].Neighbors[1].Throughput = 650
	if l := buildPreview(c, statuses).Links; l[0].From != "attic" || l[1].Basis != "batman_v" || l[1].Mbps != 650 {
		t.Fatalf("links %+v", l)
	}
	// No uplink known: nothing to compare.
	statuses[gw].Uplink = false
	if pv := buildPreview(c, statuses); pv.Note == "" || len(pv.Paths) != 0 {
		t.Fatalf("no uplink: %+v", pv)
	}
}
