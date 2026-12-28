package wifi

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestChannelMaths(t *testing.T) {
	cases := []struct {
		band              string
		ch, width, center int
		sec               int
	}{
		{Band5G, 36, 80, 5210, 1},
		{Band5G, 48, 80, 5210, -1},
		{Band5G, 44, 40, 5230, 1},
		{Band5G, 52, 80, 5290, 1},
		{Band5G, 100, 80, 5530, 1},
		{Band5G, 149, 80, 5775, 1},
		{Band5G, 157, 80, 5775, 1},
		{Band5G, 36, 160, 5250, 1},
		{Band5G, 40, 20, 5200, -1},
		{Band2G, 1, 20, 2412, 1},
		{Band2G, 11, 40, 2452, -1},
	}
	for _, c := range cases {
		if got := Center(c.band, c.ch, c.width); got != c.center {
			t.Errorf("Center(%s,%d,%d)=%d want %d", c.band, c.ch, c.width, got, c.center)
		}
		if got := SecOffset(c.band, c.ch); got != c.sec {
			t.Errorf("SecOffset(%s,%d)=%d want %d", c.band, c.ch, got, c.sec)
		}
	}
	if b, ch := Channel(5745); b != Band5G || ch != 149 {
		t.Errorf("Channel(5745)=%s %d", b, ch)
	}
	if !SpanOf(Band2G, 1, 20).Overlaps(SpanOf(Band2G, 3, 20)) || SpanOf(Band2G, 1, 20).Overlaps(SpanOf(Band2G, 6, 20)) {
		t.Error("2.4 GHz overlap rules wrong")
	}
	if SpanOf(Band5G, 36, 80).Overlaps(SpanOf(Band5G, 52, 80)) || !SpanOf(Band5G, 36, 80).Overlaps(SpanOf(Band5G, 44, 20)) {
		t.Error("5 GHz block overlap wrong")
	}
	if OpClass(Band5G, 149) != 125 || OpClass(Band2G, 6) != 81 || OpClass(Band5G, 60) != 118 {
		t.Error("op classes wrong")
	}
}

func TestPlanSpreadsNodesAndAvoidsNeighbours(t *testing.T) {
	two := func(id string, cur int, nets ...Net) PlanNode {
		return PlanNode{ID: id, Name: id, Radios: []PlanRadio{{Radio: "radio1", Band: Band2G, Width: 20, Current: cur,
			Allowed: []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}, Nets: nets}}}
	}
	// Three nodes all on channel 1, close together; a loud neighbour on 11.
	loud := Net{BSSID: "aa", Channel: 11, Width: 20, Signal: -50}
	in := PlanInput{
		Nodes:    []PlanNode{two("a", 1, loud), two("b", 1, loud), two("c", 1)},
		Coupling: map[string]int{PairKey("a", "b"): -55, PairKey("a", "c"): -60, PairKey("b", "c"): -58},
	}
	p := MakePlan(in, time.Now())
	if !p.Worth {
		t.Fatalf("expected a worthwhile plan: %+v", p)
	}
	got := map[string]int{"a": 1, "b": 1, "c": 1}
	for _, m := range p.Moves {
		got[m.Node] = m.To
	}
	if got["a"] == got["b"] || got["a"] == got["c"] || got["b"] == got["c"] {
		t.Errorf("nodes still share channels: %v", got)
	}
	if got["a"] == 11 || got["b"] == 11 {
		t.Errorf("node near the loud network put on 11: %v", got)
	}

	// Already spread out and clean: nothing to do.
	in2 := PlanInput{Nodes: []PlanNode{two("a", 1), two("b", 6), two("c", 11)}, Coupling: in.Coupling}
	if p := MakePlan(in2, time.Now()); len(p.Moves) != 0 {
		t.Errorf("unexpected moves: %+v", p.Moves)
	}
}

func TestPlanAvoidsRadarAndPrefersNonDFS(t *testing.T) {
	r := PlanRadio{Radio: "radio0", Band: Band5G, Width: 80, Current: 52, Allowed: []int{36, 40, 44, 48, 52, 56, 60, 64}, Radar: []int{52, 56, 60, 64}}
	p := MakePlan(PlanInput{Nodes: []PlanNode{{ID: "a", Name: "a", Radios: []PlanRadio{r}}}}, time.Now())
	if len(p.Moves) != 1 || p.Moves[0].To > 48 || p.Moves[0].DFS {
		t.Fatalf("want a move off radar channels to 36-48: %+v", p.Moves)
	}
	// Reserved spectrum is never used.
	r2 := PlanRadio{Radio: "radio0", Band: Band5G, Width: 20, Current: 149, Allowed: []int{36, 149}}
	p = MakePlan(PlanInput{Nodes: []PlanNode{{ID: "a", Radios: []PlanRadio{r2}}}, Reserved: []Span{SpanOf(Band5G, 149, 80)}}, time.Now())
	if len(p.Moves) != 1 || p.Moves[0].To != 36 {
		t.Errorf("reserved span used: %+v", p.Moves)
	}
}

func TestBackhaulAdvice(t *testing.T) {
	noisy := PlanRadio{Nets: []Net{{BSSID: "x", Channel: 149, Width: 80, Signal: -45}, {BSSID: "y", Channel: 153, Width: 80, Signal: -50}}}
	adv := AdviseBackhaul(BackhaulInput{Width: 80, Current: 149, Allowed: []int{100, 104, 108, 112, 149, 153, 157, 161}, Radios: []PlanRadio{noisy, noisy}})
	if !adv.Worth || adv.Best == 149 {
		t.Fatalf("expected advice to move: %+v", adv)
	}
	if none := AdviseBackhaul(BackhaulInput{Width: 80, Current: 149, Radios: []PlanRadio{{}}}); none.Worth || math.IsInf(none.CostBest, 0) {
		t.Errorf("no channels must not produce advice: %+v", none)
	}
	clean := AdviseBackhaul(BackhaulInput{Width: 80, Current: 149, Allowed: []int{100, 149}, Radios: []PlanRadio{{}}})
	if clean.Worth || clean.Best != 149 {
		t.Errorf("clean channel should stay (DFS avoided): %+v", clean)
	}
}

func steerSetup() ([]AP, Settings) {
	aps := []AP{
		{Node: "main", Ifname: "a5", BSSID: "02:00:00:00:00:05", SSID: "home", Band: Band5G, Channel: 36, NR: "020000000005ef0900007309060300"},
		{Node: "main", Ifname: "a2", BSSID: "02:00:00:00:00:02", SSID: "home", Band: Band2G, Channel: 1, NR: "020000000002ef0900005109060300"},
		{Node: "den", Ifname: "b5", BSSID: "02:00:00:00:01:05", SSID: "home", Band: Band5G, Channel: 48, NR: "020000000105ef0900007309060300"},
	}
	return aps, Settings{Mode: ModeOn, Sticky: -75, Gain: 8}
}

func TestSteerRoamsStickyClientAfterPersisting(t *testing.T) {
	aps, set := steerSetup()
	e := NewEngine()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	c := Client{MAC: "AA:BB:CC:00:00:01", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -80, Connected: 600, BTM: true, Beacon: true}
	snap := func(at time.Time, cl Client, heard ...Hearing) Snapshot {
		return Snapshot{At: at, APs: aps, Clients: []Client{cl}, Heard: heard}
	}
	// No view of other nodes yet: ask for a beacon report on its own
	// channel (the baseline) and the other node's, no transition.
	cmds := e.Step(snap(t0, c), set)
	if len(cmds) != 2 || cmds[0].Kind != CmdBeacon || cmds[0].Channel != 36 || cmds[1].Channel != 48 || cmds[1].OpClass != 115 {
		t.Fatalf("want beacon requests on 36 and 48: %+v", cmds)
	}
	// Den hears it well; the condition must persist 30 s.
	h := Hearing{MAC: "aa:bb:cc:00:00:01", Node: "den", Ifname: "b5", Band: Band5G, Signal: -60}
	if cmds := e.Step(snap(t0.Add(10*time.Second), c, h), set); hasKind(cmds, CmdTransition) {
		t.Fatal("transition before persistence")
	}
	cmds = e.Step(snap(t0.Add(45*time.Second), c, h), set)
	if !hasKind(cmds, CmdTransition) {
		t.Fatalf("want a transition: %+v", cmds)
	}
	tr := find(cmds, CmdTransition)
	if tr.Node != "main" || tr.Ifname != "a5" || tr.NRs[0] != aps[2].NR {
		t.Errorf("bad transition: %+v", tr)
	}
	// It moves: success.
	c2 := c
	c2.Node, c2.Ifname, c2.Signal = "den", "b5", -58
	e.Step(snap(t0.Add(55*time.Second), c2), set)
	st, _ := e.State(c.MAC, t0.Add(55*time.Second), true)
	if st.Moved != 1 || len(st.Attempts) != 1 || st.Attempts[0].Outcome != OutMoved {
		t.Errorf("want one successful attempt: %+v", st)
	}
}

func TestSteerBacksOffAndGivesUp(t *testing.T) {
	aps, set := steerSetup()
	e := NewEngine()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	c := Client{MAC: "aa:bb:cc:00:00:02", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -82, Connected: 600, BTM: true}
	h := Hearing{MAC: c.MAC, Node: "den", Ifname: "b5", Band: Band5G, Signal: -62}
	sent := 0
	now := t0
	for i := 0; i < 2000 && now.Before(t0.Add(6*time.Hour)); i++ {
		cmds := e.Step(Snapshot{At: now, APs: aps, Clients: []Client{c}, Heard: []Hearing{h}}, set)
		if hasKind(cmds, CmdTransition) {
			sent++
		}
		now = now.Add(10 * time.Second)
	}
	if sent != refuseLimit {
		t.Errorf("sent %d requests to a client that ignores them, want %d", sent, refuseLimit)
	}
	st, _ := e.State(c.MAC, now, false)
	if !st.WontSteer || !st.Sticky {
		t.Errorf("want sticky and won't-steer: %+v", st)
	}
}

func TestSteerLeavesBusyAndUnsupportedClientsAlone(t *testing.T) {
	aps, set := steerSetup()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	h := Hearing{MAC: "aa:bb:cc:00:00:03", Node: "den", Ifname: "b5", Band: Band5G, Signal: -60}
	for _, c := range []Client{
		{MAC: "aa:bb:cc:00:00:03", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -80, Connected: 600, BTM: true, Bps: 20e6},
		{MAC: "aa:bb:cc:00:00:03", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -80, Connected: 600, BTM: false},
		{MAC: "aa:bb:cc:00:00:03", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -80, Connected: 5, BTM: true},
	} {
		e := NewEngine()
		for i := 0; i < 20; i++ {
			if cmds := e.Step(Snapshot{At: t0.Add(time.Duration(i) * 10 * time.Second), APs: aps, Clients: []Client{c}, Heard: []Hearing{h}}, set); hasKind(cmds, CmdTransition) {
				t.Errorf("steered %+v", c)
				break
			}
		}
	}
}

func TestSteerObserveSendsNothing(t *testing.T) {
	aps, set := steerSetup()
	set.Mode = ModeObserve
	e := NewEngine()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	c := Client{MAC: "aa:bb:cc:00:00:04", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -80, Connected: 600, BTM: true}
	h := Hearing{MAC: c.MAC, Node: "den", Ifname: "b5", Band: Band5G, Signal: -60}
	for i := 0; i < 30; i++ {
		if cmds := e.Step(Snapshot{At: t0.Add(time.Duration(i) * 10 * time.Second), APs: aps, Clients: []Client{c}, Heard: []Hearing{h}}, set); hasKind(cmds, CmdTransition) {
			t.Fatal("observe mode sent a transition")
		}
	}
	if s := e.Summary(t0.Add(5 * time.Minute)); s.Observed != 1 || s.Asked != 0 {
		t.Errorf("want one observed decision: %+v", s)
	}
}

func TestBandSteer(t *testing.T) {
	aps, set := steerSetup()
	set.Band = true
	e := NewEngine()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	c := Client{MAC: "aa:bb:cc:00:00:05", Node: "main", Ifname: "a2", Band: Band2G, SSID: "home", Signal: -45, Connected: 600, BTM: true, VHT: true}
	var got []Command
	for i := 0; i < 10; i++ {
		got = append(got, e.Step(Snapshot{At: t0.Add(time.Duration(i) * 10 * time.Second), APs: aps, Clients: []Client{c}}, set)...)
	}
	tr := find(got, CmdTransition)
	if tr == nil || tr.NRs[0] != aps[0].NR {
		t.Fatalf("want band steer to main 5 GHz: %+v", got)
	}
	// A 2.4-only client (no VHT, never heard on 5 GHz) is never touched.
	e2 := NewEngine()
	c.VHT, c.MAC = false, "aa:bb:cc:00:00:06"
	for i := 0; i < 20; i++ {
		if cmds := e2.Step(Snapshot{At: t0.Add(time.Duration(i) * 10 * time.Second), APs: aps, Clients: []Client{c}}, set); len(cmds) > 0 {
			t.Fatalf("touched a 2.4-only client: %+v", cmds)
		}
	}
}

func hasKind(cs []Command, k string) bool { return find(cs, k) != nil }

func find(cs []Command, k string) *Command {
	for i := range cs {
		if cs[i].Kind == k {
			return &cs[i]
		}
	}
	return nil
}

func TestPlanPower(t *testing.T) {
	names := map[string]string{"a": "Office", "b": "Den", "c": "Garage"}
	radios := func(cur int) []PowerRadio {
		return []PowerRadio{{Node: "a", Name: "Office", Radio: "radio1", Band: Band2G, Current: cur, Max: 23}}
	}
	// Den is very close: 2.4 GHz sees -42+7 = -35 dBm: cut 6 dB; no clients.
	in := PowerInput{Radios: radios(0), Coupling: map[string]int{PairKey("a", "b"): -42, PairKey("a", "c"): -70}, Names: names, Edges: map[string][]EdgeClient{}}
	m := PlanPower(in)
	if len(m) != 1 || m[0].ToPower != 17 || m[0].FromPower != 0 || !strings.Contains(m[0].Reason, "Den") {
		t.Fatalf("want 23 → 17 near Den: %+v", m)
	}
	// A client with nowhere else to go at -68 limits the cut to 4 dB
	// (floor is sticky -75 + 3 = -72).
	in.Edges["a|2g"] = []EdgeClient{{MAC: "x", Signal: -68}, {MAC: "y", Signal: -80, Alternative: true}}
	m = PlanPower(in)
	if len(m) != 1 || m[0].ToPower != 19 {
		t.Fatalf("want 23 → 19 for coverage: %+v", m)
	}
	// Already cut to 17 and a client is now at -76 with nowhere to go:
	// back to full power. Its signal is what the node hears of it, which
	// raising the node's power would not improve, so there is no "just
	// enough" to compute.
	in.Radios = radios(17)
	in.Edges["a|2g"] = []EdgeClient{{MAC: "x", Signal: -76}}
	m = PlanPower(in)
	if len(m) != 1 || m[0].ToPower != 0 || m[0].FromPower != 17 || !strings.Contains(m[0].Reason, "-76") {
		t.Fatalf("want power restored: %+v", m)
	}
	// Cut to 19 for a client at -68 (4 dB of headroom): the next plan sees
	// the same -68 and keeps 19. The old sum (cut so far + headroom) let
	// each plan cut a little further.
	in.Radios = radios(19)
	in.Edges["a|2g"] = []EdgeClient{{MAC: "x", Signal: -68}}
	if m := PlanPower(in); len(m) != 0 {
		t.Fatalf("coverage-limited cut kept growing: %+v", m)
	}
	// Neighbours gone far away: back to maximum.
	in.Coupling = map[string]int{PairKey("a", "b"): -80}
	in.Edges = nil
	if m := PlanPower(in); len(m) != 1 || m[0].ToPower != 0 {
		t.Fatalf("want maximum again: %+v", m)
	}
	// Far neighbours on 5 GHz: nothing to do; driver ignoring power: skip.
	in = PowerInput{Radios: []PowerRadio{{Node: "a", Band: Band5G, Max: 24}, {Node: "b", Band: Band2G, Max: 23, Ignored: true}}, Coupling: map[string]int{PairKey("a", "b"): -62}}
	if m := PlanPower(in); len(m) != 0 {
		t.Errorf("unexpected: %+v", m)
	}
	// Two close neighbours on 2.4: 9 dB, but never below the floor.
	in = PowerInput{Radios: []PowerRadio{{Node: "a", Band: Band2G, Max: 16}}, Coupling: map[string]int{PairKey("a", "b"): -45, PairKey("a", "c"): -50}}
	if m := PlanPower(in); len(m) != 1 || m[0].ToPower != 10 {
		t.Errorf("want floor 10 dBm: %+v", m)
	}
}

func TestEngineEdges(t *testing.T) {
	aps, set := steerSetup()
	e := NewEngine()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	for i := 0; i < 30; i++ {
		sig := -60
		if i%10 == 0 {
			sig = -78
		}
		c := Client{MAC: "aa:00:00:00:00:01", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: sig, Connected: 600}
		e.Step(Snapshot{At: t0.Add(time.Duration(i) * time.Minute), APs: aps, Clients: []Client{c}}, set)
	}
	ed := e.Edges(t0.Add(30*time.Minute), time.Hour, set)
	if len(ed["main|5g"]) != 1 || ed["main|5g"][0].Signal != -78 {
		t.Errorf("edges: %+v", ed)
	}
}

// Hands off: the engine still works out what it would do, and sends
// nothing at all, not even a beacon report request.
func TestSteerNoMeasureSendsNothing(t *testing.T) {
	aps, set := steerSetup()
	set.Mode, set.NoMeasure = ModeObserve, true
	e := NewEngine()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	c := Client{MAC: "AA:BB:CC:00:00:01", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -80, Connected: 600, BTM: true, Beacon: true}
	h := Hearing{MAC: "aa:bb:cc:00:00:01", Node: "den", Ifname: "b5", Band: Band5G, Signal: -60}
	for i := 0; i < 10; i++ {
		at := t0.Add(time.Duration(i) * 15 * time.Second)
		if cmds := e.Step(Snapshot{At: at, APs: aps, Clients: []Client{c}, Heard: []Hearing{h}}, set); len(cmds) != 0 {
			t.Fatalf("step %d sent %+v", i, cmds)
		}
	}
	st, ok := e.State("aa:bb:cc:00:00:01", t0.Add(3*time.Minute), true)
	if !ok || !st.Sticky || st.Target == nil {
		t.Fatalf("decisions still worked out: %+v", st)
	}
	if got := e.Attempts(10); len(got) == 0 || got[0].Outcome != OutObserved {
		t.Fatalf("would-have-asked not recorded: %+v", got)
	}
}

func TestWideChannelsAreWhole(t *testing.T) {
	us := []int{149, 153, 157, 161, 165}
	if got := Members(Band5G, 165, 80); len(got) != 4 || got[0] != 165 || got[3] != 177 {
		t.Fatalf("165 at 80 MHz: %v", got)
	}
	if Usable(Band5G, 165, 80, us) || !Usable(Band5G, 157, 80, us) || !Usable(Band5G, 165, 20, us) {
		t.Fatal("usable")
	}
	if !SpanDFS(Band5G, 36, 160) || SpanDFS(Band5G, 36, 80) || !SpanDFS(Band5G, 64, 80) {
		t.Fatal("radar across the span")
	}
	// The backhaul advice never recommends a block the radio cannot use:
	// 165 at 80 MHz would look clear because the networks sit on 149-161.
	nets := []Net{{Channel: 149, Width: 80, Signal: -60}, {Channel: 157, Width: 80, Signal: -62}}
	adv := AdviseBackhaul(BackhaulInput{Width: 80, Current: 149, Allowed: us, Radios: []PlanRadio{{Nets: nets}, {Nets: nets}}})
	if adv.Best == 165 {
		t.Fatalf("recommended an unusable block: %+v", adv)
	}
}

// The backhaul's own channel carries the mesh; with that taken off (the
// node package subtracts its estimate), a quiet channel elsewhere is no
// longer a reason to move.
func TestBackhaulAdviceWithMeshRemoved(t *testing.T) {
	// Six nodes. Before: the channel in use is 55% busy with mesh traffic,
	// the alternative (on 36-48, at 80 MHz) measured 3% at the dwell.
	allowed := []int{36, 40, 44, 48, 149, 153, 157, 161}
	in := func(busyNow float64) BackhaulInput {
		var rs []PlanRadio
		for i := 0; i < 6; i++ {
			rs = append(rs, PlanRadio{Busy: []ChanBusy{{149, busyNow}, {153, busyNow}, {157, busyNow}, {161, busyNow}, {36, 3}, {40, 3}, {44, 3}, {48, 3}}})
		}
		return BackhaulInput{Width: 80, Current: 149, Allowed: allowed, Radios: rs}
	}
	if adv := AdviseBackhaul(in(55)); !adv.Worth || adv.Best != 36 {
		t.Fatalf("the old comparison should have chased the quiet channel: %+v", adv)
	}
	if adv := AdviseBackhaul(in(4)); adv.Worth {
		t.Fatalf("with the mesh taken off, no reason to move: %+v", adv)
	}
}

// A client's report of another node is weighed against its report of this
// one, never against what this node hears of the client: nodes transmit
// several dB stronger than phones, so mixing the two makes every other
// node look better than it is.
func TestSteerComparesLikeWithLike(t *testing.T) {
	aps, set := steerSetup()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	c := Client{MAC: "aa:bb:cc:00:00:05", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -78, Connected: 600, BTM: true, Beacon: true}
	run := func(reps []Report) bool {
		e := NewEngine()
		moved := false
		for i := 0; i < 8; i++ {
			at := t0.Add(time.Duration(i) * 10 * time.Second)
			if hasKind(e.Step(Snapshot{At: at, APs: aps, Clients: []Client{c}, Reports: reps}, set), CmdTransition) {
				moved = true
			}
		}
		return moved
	}
	// The client hears den at -70 and main at -69: equal really. The old
	// comparison (den's -70 against main hearing the client at -78) saw an
	// 8 dB gain and moved it.
	equal := []Report{{MAC: c.MAC, BSSID: aps[2].BSSID, Signal: -70}, {MAC: c.MAC, BSSID: aps[0].BSSID, Signal: -69}}
	if run(equal) {
		t.Fatal("moved a client between two equally good nodes")
	}
	// Only den in the report: no baseline, no move on that evidence.
	if run(equal[:1]) {
		t.Fatal("moved on a report with nothing to compare it with")
	}
	// Den really is 12 dB better, as the client hears both.
	better := []Report{{MAC: c.MAC, BSSID: aps[2].BSSID, Signal: -57}, {MAC: c.MAC, BSSID: aps[0].BSSID, Signal: -69}}
	if !run(better) {
		t.Fatal("did not move a client to a clearly better node")
	}
}

// A client between two nodes is not bounced back and forth: after a move,
// the node it left is off the table for a while.
func TestSteerDoesNotBounce(t *testing.T) {
	aps, set := steerSetup()
	e := NewEngine()
	t0 := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	mac := "aa:bb:cc:00:00:06"
	atMain := Client{MAC: mac, Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -80, Connected: 600, BTM: true}
	atDen := Client{MAC: mac, Node: "den", Ifname: "b5", Band: Band5G, SSID: "home", Signal: -80, Connected: 600, BTM: true}
	// Wherever it is, the other node hears its probes 10 dB better: the
	// recipe for a bounce.
	denHears := Hearing{MAC: mac, Node: "den", Ifname: "b5", Band: Band5G, Signal: -70}
	mainHears := Hearing{MAC: mac, Node: "main", Ifname: "a5", Band: Band5G, Signal: -70}
	cur, moves := atMain, 0
	now := t0
	for i := 0; i < 180; i++ { // 30 minutes, every 10 s
		h := denHears
		if cur.Node == "den" {
			h = mainHears
		}
		if hasKind(e.Step(Snapshot{At: now, APs: aps, Clients: []Client{cur}, Heard: []Hearing{h}}, set), CmdTransition) {
			// It obeys.
			moves++
			if cur.Node == "main" {
				cur = atDen
			} else {
				cur = atMain
			}
		}
		now = now.Add(10 * time.Second)
	}
	if moves != 1 {
		t.Fatalf("moved %d times in 30 minutes, want 1", moves)
	}
}

// Beacon requests use the measurement the client supports, and a client that
// never answers is asked less and less; one that answers is asked as before.
func TestBeaconRequestsModeAndBackoff(t *testing.T) {
	aps, set := steerSetup()
	t0 := time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC)
	run := func(answers bool, d time.Duration) (asks []time.Duration) {
		e := NewEngine()
		c := Client{MAC: "aa:bb:cc:00:00:01", Node: "main", Ifname: "a5", Band: Band5G, SSID: "home", Signal: -80, Connected: 600, Beacon: true, Measure: 1}
		var last time.Duration = -1
		for at := time.Duration(0); at < d; at += 10 * time.Second {
			s := Snapshot{At: t0.Add(at), APs: aps, Clients: []Client{c}}
			if answers && last >= 0 {
				// It hears only its own node, so the view stays incomplete.
				s.Reports = []Report{{MAC: c.MAC, BSSID: aps[0].BSSID, Signal: -80, Age: int((at - last) / time.Second)}}
			}
			cmds := e.Step(s, set)
			if hasKind(cmds, CmdBeacon) {
				if m := find(cmds, CmdBeacon).Measure; m != 1 {
					t.Fatalf("measurement mode %d, want the client's (1)", m)
				}
				asks, last = append(asks, at), at
			}
		}
		return
	}
	silent, talks := run(false, 6*time.Hour), run(true, 6*time.Hour)
	if len(silent) > 14 || len(silent) < 8 {
		t.Errorf("silent client asked %d times in 6 h: %v", len(silent), silent)
	}
	if len(silent) > 2 && silent[len(silent)-1]-silent[len(silent)-2] != time.Hour {
		t.Errorf("back-off should level at an hour: %v", silent)
	}
	if len(talks) < 300 {
		t.Errorf("answering client asked only %d times", len(talks))
	}
}
