package node

import (
	"encoding/json"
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
	n, _ := p.st.Cluster.Node(m.ID())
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

func TestChannelMovesOnlyForClientChannelChanges(t *testing.T) {
	radios := []platform.Radio{{Name: "radio1", Band: "2g", HTFamily: "HE", MaxWidth: 40}, {Name: "radio0", Band: "5g", HTFamily: "HE", MaxWidth: 80}}
	mk := func(ch2, ch5, extra string) *render.Output {
		return &render.Output{
			Script: "set wireless.radio1.channel='" + ch2 + "'\nset wireless.radio0.channel='" + ch5 + "'\n" + extra,
			Radios: []render.RadioOut{{Name: "radio1", Band: "2g", Role: "client", Channel: ch2, Width: 20}, {Name: "radio0", Band: "5g", Role: "client", Channel: ch5, Width: 80}},
			APs:    []render.AP{{Ifname: "ap2", Radio: "radio1", Band: "2g"}, {Ifname: "ap5", Radio: "radio0", Band: "5g"}},
		}
	}
	sws, ifs, ok := channelMoves(mk("1", "36", ""), mk("6", "44", ""), radios)
	if _, _, ok := channelMoves(nil, mk("6", "44", ""), radios); ok {
		t.Error("no previous render: restart")
	}
	if !ok || len(sws) != 2 || ifs[0] != "ap2" || sws[0].Freq != 2437 || sws[1].Freq != 5220 || sws[1].Center != 5210 || sws[1].Width != 80 {
		t.Fatalf("moves wrong: %+v %v %v", sws, ifs, ok)
	}
	if _, _, ok := channelMoves(mk("1", "36", ""), mk("6", "36", "set wireless.x.ssid='new'\n"), radios); ok {
		t.Error("other changes must restart normally")
	}
	if _, _, ok := channelMoves(mk("1", "36", ""), mk("1", "52", ""), radios); ok {
		t.Error("DFS target must restart normally")
	}
	if _, _, ok := channelMoves(mk("auto", "36", ""), mk("6", "36", ""), radios); ok {
		t.Error("from auto must restart normally")
	}
	if _, _, ok := channelMoves(mk("1", "36", ""), mk("1", "36", ""), radios); ok {
		t.Error("no change is not a move")
	}
}
