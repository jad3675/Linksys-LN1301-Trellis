package node

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/render"
)

func apsOf(n *tnode) []render.AP {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.lastOut == nil {
		return nil
	}
	return append([]render.AP(nil), n.lastOut.APs...)
}

func hasCall(n *tnode, prefix string) bool {
	for _, c := range n.sys.calls() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// radioStatus builds a status with the node's APs up on the given channels.
func radioStatus(n *tnode, idx byte, mesh string, peerMesh string, ch2, ch5 int, clients ...platform.Client) *platform.Status {
	st := &platform.Status{MeshMACs: []string{mesh}, Neighbors: []platform.Neighbor{{MAC: peerMesh, TQ: 250, Signal: -50}}, Clients: clients}
	for i, ap := range apsOf(n) {
		ch := ch5
		if ap.Band == config.Band2G {
			ch = ch2
		}
		bssid := []byte("02:00:00:00:00:00")
		bssid[13], bssid[16] = '0'+idx, '0'+byte(i)
		st.Ifaces = append(st.Ifaces, platform.IfaceRadio{Ifname: ap.Ifname, Up: true, Channel: ch, Width: 20,
			NR: &platform.NREntry{BSSID: string(bssid), SSID: ap.SSID, NR: strings.ReplaceAll(string(bssid), ":", "") + "ef0900007309060300"}})
	}
	return st
}

func TestWifiAcrossCluster(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	m := start(t, b, "")
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	// Fast roaming on, steering on, both 2.4 GHz radios pinned to channel 1.
	if _, err := p.Mutate(func(c *config.Cluster) error {
		c.Roaming = true
		c.Wifi.Steer = config.SteerOn
		for i := range c.Nodes {
			c.Nodes[i].Channel2G = "1"
			c.Nodes[i].Channel5G = "36"
			if c.Nodes[i].ID == m.ID() {
				c.Nodes[i].Channel5G = "52"
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "both applied", 5*time.Second, func() bool { return m.applied() == p.version() && p.applied() == p.version() })

	const pMesh, mMesh, phone = "02:00:00:00:10:01", "02:00:00:00:10:02", "aa:bb:cc:00:00:01"
	p.sys.setStatus(radioStatus(p, 1, pMesh, mMesh, 1, 36))
	// A sticky phone on the member's 5 GHz with no view of other nodes.
	var m5 string
	for _, ap := range apsOf(m) {
		if ap.Band == config.Band5G {
			m5 = ap.Ifname
		}
	}
	m.sys.setStatus(radioStatus(m, 2, mMesh, pMesh, 1, 52, platform.Client{MAC: phone, Ifname: m5, Signal: -82, Connected: 600,
		Caps: &platform.ClientCaps{BTM: true, Beacon: true}}))

	// Neighbour lists reach both nodes; the member is asked to get a
	// beacon report from the phone.
	eventually(t, "neighbour lists applied", 5*time.Second, func() bool { return hasCall(p, "nr ") && hasCall(m, "nr ") })
	for _, c := range m.sys.calls() {
		if strings.HasPrefix(c, "nr ") && !strings.HasSuffix(c, " 3") {
			t.Errorf("each AP should list the 3 others of its SSID: %s", c)
		}
	}
	eventually(t, "beacon request at member", 5*time.Second, func() bool { return hasCall(m, "beacon "+m5+" "+phone) })

	// Survey: a loud neighbour network on channel 1 at the member.
	m.sys.mu.Lock()
	m.sys.scan = func(ifname string) ([]platform.ScanBSS, []platform.Survey, error) {
		return []platform.ScanBSS{{BSSID: "11:22:33:44:55:66", SSID: "Loud", Freq: 2412, Channel: 1, Width: 20, Signal: -45}}, nil, nil
	}
	m.sys.mu.Unlock()
	if err := p.StartSurvey(); err != nil {
		t.Fatal(err)
	}
	if err := p.StartSurvey(); err != ErrSurveyRunning {
		t.Errorf("second survey: %v", err)
	}
	ev := waitEvent(t, p, EvSurveyDone, 10*time.Second)
	if !strings.Contains(ev.Detail, "radio") {
		t.Errorf("survey event: %+v", ev)
	}
	v, err := p.Wifi()
	if err != nil {
		t.Fatal(err)
	}
	if v.Plan == nil || !v.Plan.Worth || len(v.Plan.Moves) == 0 {
		t.Fatalf("expected a plan: %+v", v.Plan)
	}
	var mv *struct{ from, to int }
	for _, x := range v.Plan.Moves {
		if x.Kind == "power" {
			continue // power planning is tested on its own
		}
		if x.Node == m.ID() && x.Band == config.Band2G {
			mv = &struct{ from, to int }{x.From, x.To}
		}
		if x.Node == p.ID() || x.Band == config.Band5G {
			t.Errorf("only the member's 2.4 GHz should move: %+v", x)
		}
	}
	if mv == nil || mv.from != 1 || mv.to == 1 {
		t.Fatalf("expected the member's 2.4 GHz to move: %+v", v.Plan.Moves)
	}
	var sawLoud bool
	for _, nr := range v.Nodes {
		for _, r := range nr.Radios {
			for _, n := range r.Nets {
				sawLoud = sawLoud || n.SSID == "Loud"
			}
		}
	}
	if !sawLoud {
		t.Error("survey networks missing from the view")
	}

	// Applying moves the member's radio live: channel switch, no restart.
	if err := p.ApplyPlan(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "member applies the plan", 5*time.Second, func() bool { return m.applied() == p.version() })
	if !hasCall(m, "switch ") || !hasCall(m, "quiet") {
		t.Errorf("member should switch channel live: %v", m.sys.calls())
	}
	if hasCall(p, "switch ") {
		t.Errorf("primary's channels did not change: %v", p.sys.calls())
	}
	p.mu.Lock()
	n, _ := p.st.Cluster.Clone().Node(m.ID())
	p.mu.Unlock()
	if n.Channel2G != "6" && n.Channel2G != "11" {
		t.Errorf("member channel not set: %q", n.Channel2G)
	}
	if err := p.ApplyPlan(); err != ErrNoPlan {
		t.Errorf("plan applied twice: %v", err)
	}
	cl, err := p.Client(phone)
	if err != nil || cl.NodeName == "" {
		t.Fatalf("client detail: %+v %v", cl, err)
	}
	// TRELLIS_DUMP=dir writes the views as fixtures for the Android tests.
	if dir := os.Getenv("TRELLIS_DUMP"); dir != "" {
		v, _ := p.Wifi()
		for name, x := range map[string]any{"wifi.json": v, "client.json": cl} {
			b, _ := json.MarshalIndent(x, "", "  ")
			_ = os.WriteFile(filepath.Join(dir, name), b, 0o644)
		}
	}
}

func TestLiveChangesOnlyForClientChannelAndPower(t *testing.T) {
	radios := []platform.Radio{{Name: "radio1", Band: "2g", HTFamily: "HE", MaxWidth: 40}, {Name: "radio0", Band: "5g", HTFamily: "HE", MaxWidth: 80}}
	mk := func(ch2, ch5 string, p2 int, extra string) *render.Output {
		pw := ""
		if p2 > 0 {
			pw = fmt.Sprintf("set wireless.radio1.txpower='%d'\n", p2)
		}
		return &render.Output{
			Script: "set wireless.radio1.channel='" + ch2 + "'\n" + pw + "set wireless.radio0.channel='" + ch5 + "'\n" + extra,
			Radios: []render.RadioOut{{Name: "radio1", Band: "2g", Role: "client", Channel: ch2, Width: 20, TxPower: p2}, {Name: "radio0", Band: "5g", Role: "client", Channel: ch5, Width: 80}},
			APs:    []render.AP{{Ifname: "ap2", Radio: "radio1", Band: "2g"}, {Ifname: "ap5", Radio: "radio0", Band: "5g"}},
		}
	}
	ops, ok := liveChanges(mk("1", "36", 0, ""), mk("6", "44", 0, ""), radios)
	if !ok || len(ops) != 2 || ops[0].ifname != "ap2" || ops[0].sw.Freq != 2437 || ops[1].sw.Freq != 5220 || ops[1].sw.Center != 5210 || ops[1].sw.Width != 80 || ops[0].sw.VHT {
		t.Fatalf("channel moves wrong: %+v %v", ops, ok)
	}
	// Power down, then back to maximum.
	ops, ok = liveChanges(mk("1", "36", 0, ""), mk("1", "36", 17, ""), radios)
	if !ok || len(ops) != 1 || ops[0].power == nil || *ops[0].power != 17 || ops[0].ifname != "ap2" {
		t.Fatalf("power change wrong: %+v %v", ops, ok)
	}
	ops, ok = liveChanges(mk("1", "36", 17, ""), mk("6", "36", 0, ""), radios)
	if !ok || len(ops) != 2 || ops[0].sw == nil || ops[1].power == nil || *ops[1].power != 0 {
		t.Fatalf("channel plus power wrong: %+v %v", ops, ok)
	}
	for name, c := range map[string][2]*render.Output{
		"other changes":      {mk("1", "36", 0, ""), mk("6", "36", 0, "set wireless.x.ssid='new'\n")},
		"DFS target":         {mk("1", "36", 0, ""), mk("1", "52", 0, "")},
		"from auto":          {mk("auto", "36", 0, ""), mk("6", "36", 0, "")},
		"no change":          {mk("1", "36", 0, ""), mk("1", "36", 0, "")},
		"no previous render": {nil, mk("6", "44", 0, "")},
	} {
		if _, ok := liveChanges(c[0], c[1], radios); ok {
			t.Errorf("%s: must use a normal apply", name)
		}
	}
}

func TestPowerPlanAppliedLive(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	m := start(t, b, "")
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	// Pinned channels, so the only proposals are about power.
	if _, err := p.Mutate(func(c *config.Cluster) error {
		for i := range c.Nodes {
			c.Nodes[i].Channel2G, c.Nodes[i].Channel5G = "1", "36"
			if c.Nodes[i].ID == m.ID() {
				c.Nodes[i].Channel2G, c.Nodes[i].Channel5G = "11", "52"
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "applied", 5*time.Second, func() bool { return m.applied() == p.version() && p.applied() == p.version() })
	const pMesh, mMesh = "02:00:00:00:10:01", "02:00:00:00:10:02"
	// The two nodes hear each other at -42 dBm on the backhaul.
	ps, ms := radioStatus(p, 1, pMesh, mMesh, 1, 36), radioStatus(m, 2, mMesh, pMesh, 11, 52)
	ps.Neighbors[0].Signal, ms.Neighbors[0].Signal = -42, -42
	p.sys.setStatus(ps)
	m.sys.setStatus(ms)
	// The primary must have the member's report before surveying it.
	eventually(t, "member radios known", 5*time.Second, func() bool {
		v, err := p.Wifi()
		if err != nil {
			return false
		}
		for _, n := range v.Nodes {
			if n.Node == m.ID() && n.Online && len(n.Radios) > 0 {
				return true
			}
		}
		return false
	})
	// The primary's 2.4 GHz radio was measured running at 20 dBm uncapped
	// on its channel (the board limit, below the regulatory 23): its cut
	// is taken from 20. The member has no measurement and uses 23.
	p.mu.Lock()
	p.wifiInitLocked()
	p.wf.saved.PowerMax = map[string]map[int]int{p.ID() + "|" + config.Band2G: {1: 20}}
	p.mu.Unlock()
	if err := p.StartSurvey(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvSurveyDone, 10*time.Second)
	v, _ := p.Wifi()
	var power int
	for _, mv := range v.Plan.Moves {
		if mv.Kind == "power" {
			power++
			want, max := 17, 23
			if mv.Node == p.ID() {
				want, max = 14, 20
			}
			if mv.Band != config.Band2G || mv.ToPower != want || mv.FromPower != 0 || mv.MaxPower != max {
				t.Errorf("power move: %+v", mv)
			}
		} else {
			t.Errorf("unexpected channel move: %+v", mv)
		}
	}
	if power != 2 || !v.Plan.Worth || !strings.Contains(v.Plan.Summary, "2 transmit power changes") {
		t.Fatalf("want two 2.4 GHz power cuts: %+v", v.Plan)
	}
	if err := p.ApplyPlan(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "applied", 5*time.Second, func() bool { return m.applied() == p.version() && p.applied() == p.version() })
	for _, n := range []*tnode{p, m} {
		if !hasCall(n, "power ") || !hasCall(n, "quiet") {
			t.Errorf("power not set live: %v", n.sys.calls())
		}
	}
	p.mu.Lock()
	nd, _ := p.st.Cluster.Clone().Node(m.ID())
	p.mu.Unlock()
	if nd.TxPower2G != 17 {
		t.Errorf("member 2.4 GHz cap: %d", nd.TxPower2G)
	}
	// Reset returns everything to maximum, also live.
	if err := p.ResetPower(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "member back at maximum", 5*time.Second, func() bool {
		return m.applied() == p.version() && func() bool {
			for _, c := range m.sys.calls() {
				if strings.HasPrefix(c, "power ") && strings.HasSuffix(c, " 0") {
					return true
				}
			}
			return false
		}()
	})
}

func TestPowerCeiling(t *testing.T) {
	for _, c := range []struct {
		measured   map[int]int
		ch, reg, w int
	}{
		{nil, 1, 30, 30},                          // nothing measured: regulatory
		{map[int]int{1: 27}, 1, 30, 27},           // measured on this channel
		{map[int]int{36: 27}, 52, 24, 24},         // other channel, lower regulatory limit
		{map[int]int{36: 22, 44: 23}, 52, 30, 23}, // other channels: the best seen
		{map[int]int{1: 27}, 1, 0, 27},            // regulatory unknown
		{map[int]int{1: 31}, 1, 30, 30},           // never above regulatory
	} {
		if got := powerCeiling(c.measured, c.ch, c.reg); got != c.w {
			t.Errorf("powerCeiling(%v, %d, %d) = %d, want %d", c.measured, c.ch, c.reg, got, c.w)
		}
	}
}

func TestObservePowerMax(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wifiInitLocked()
	k := "n|" + config.Band2G
	t0 := time.Now()
	get := func() int { return p.wf.saved.PowerMax[k][1] }
	p.observePowerMaxLocked(k, 1, 27.0, t0)
	p.observePowerMaxLocked(k, 1, 27.0, t0.Add(30*time.Second))
	if get() != 0 {
		t.Fatal("recorded before the reading held")
	}
	p.observePowerMaxLocked(k, 1, 27.0, t0.Add(powerMaxConfirm))
	if get() != 27 {
		t.Fatalf("want 27, got %d", get())
	}
	// A brief dip (channel change, restart) does not stick.
	p.observePowerMaxLocked(k, 1, 12.0, t0.Add(2*time.Minute))
	p.observePowerMaxLocked(k, 1, 27.0, t0.Add(3*time.Minute))
	p.observePowerMaxLocked(k, 1, 12.0, t0.Add(4*time.Minute))
	if get() != 27 {
		t.Fatalf("dip recorded: %d", get())
	}
	// A lasting change does; 23.99 dBm reads as 24, not 23.
	p.observePowerMaxLocked(k, 1, 23.99, t0.Add(5*time.Minute))
	p.observePowerMaxLocked(k, 1, 24.0, t0.Add(6*time.Minute))
	if get() != 24 {
		t.Fatalf("want 24, got %d", get())
	}
}

// Seven nodes share the backhaul channel, so each hears the others talk.
// That is the mesh, not the neighbours' networks.
func TestMeshShareOfBackhaulAirtime(t *testing.T) {
	util := func(busy, self, tx float64) *platform.Util {
		return &platform.Util{Busy: busy, Self: self, Other: busy - self, Tx: tx}
	}
	ub, um, uu := util(80, 8, 3), util(70, 45, 40), util(60, 35, 30)
	node := func(id string, u *platform.Util) NodeRadios {
		return NodeRadios{Node: id, Name: id, Radios: []RadioView{{Role: "mesh", Band: "5g", Util: u}}}
	}
	st := func(mac string, u *platform.Util, heard ...string) *platform.Status {
		s := &platform.Status{MeshMACs: []string{mac}, Ifaces: []platform.IfaceRadio{{Role: "mesh", Util: u}}}
		for _, h := range heard {
			s.Neighbors = append(s.Neighbors, platform.Neighbor{MAC: h})
		}
		return s
	}
	// basement is 80% busy, 8% its own (3% sending, 5% receiving) and
	// hears main and upstairs, which send 40% and 30% of the time.
	sts := map[string]*platform.Status{
		"basement": st("02:00:00:00:00:0b", ub, "02:00:00:00:00:0a", "02:00:00:00:00:0c"),
		"main":     st("02:00:00:00:00:0a", um, "02:00:00:00:00:0b"),
		"upstairs": st("02:00:00:00:00:0c", uu, "02:00:00:00:00:0b"),
	}
	v := &WifiView{Nodes: []NodeRadios{node("basement", ub), node("main", um), node("upstairs", uu)}}
	meshShare(v, sts)
	b := v.Nodes[0].Radios[0]
	// heard 70, less its own 5% receive = 65 of its 72% "other": 7% left.
	if b.MeshOther == nil || *b.MeshOther != 65 {
		t.Fatalf("basement mesh share: %v", b.MeshOther)
	}
	if ext := b.Util.Other - *b.MeshOther; ext >= busyOther {
		t.Fatalf("basement would still warn: %.0f%%", ext)
	}
	if m := v.Nodes[1].Radios[0]; m.MeshOther == nil || *m.MeshOther > m.Util.Other {
		t.Fatalf("main: %v of %v", m.MeshOther, m.Util.Other)
	}

	// A neighbour on older firmware reports no transmit time: no estimate,
	// and so no warning built on a guess.
	um.Tx = 0
	v = &WifiView{Nodes: []NodeRadios{node("basement", ub), node("main", um), node("upstairs", uu)}}
	meshShare(v, sts)
	if v.Nodes[0].Radios[0].MeshOther != nil {
		t.Fatal("estimated without the neighbour's transmit time")
	}
}

// The nightly survey waits for ntpd to vouch for the clock: without a
// battery-backed clock, the time after a power cut can be hours off.
func TestNightlySurveyWaitsForNTP(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	setupPrimary(t, p)
	now := time.Now().UTC()
	if _, err := p.Mutate(func(c *config.Cluster) error {
		c.Wifi.SurveyAt = now.Format("15:04")
		c.Wifi.TZ = "UTC"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p.sys.mu.Lock()
	p.sys.unsynced = true
	p.sys.mu.Unlock()
	p.mu.Lock()
	p.surveyStepLocked(now, map[string]*platform.Status{})
	started := p.wf.saved.Nightly != ""
	p.mu.Unlock()
	if started {
		t.Fatal("nightly survey started on an unconfirmed clock")
	}
	p.sys.mu.Lock()
	p.sys.unsynced = false
	p.sys.mu.Unlock()
	p.mu.Lock()
	p.surveyStepLocked(now, map[string]*platform.Status{})
	started = p.wf.saved.Nightly == now.Format("2006-01-02")
	p.mu.Unlock()
	if !started {
		t.Fatal("nightly survey did not start once ntpd confirmed the clock")
	}
}
