package snmp

import (
	"bufio"
	"encoding/hex"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func testData() *Data {
	now := time.Unix(1_800_000_000, 0)
	st := &platform.Status{
		CPUPct:   12.4,
		Routing:  "BATMAN_IV",
		Wired:    []string{"wan"},
		MeshMACs: []string{"02:00:00:00:00:01"},
		Ifaces:   []platform.IfaceRadio{{Ifname: "phy1-ap0", IfIndex: 12, Role: "ap", SSID: "Home\nNet", Band: "5g", Channel: 64, Width: 80, Up: true, Clients: 1}, {Ifname: "tr-mesh", IfIndex: 14, Role: "mesh", Band: "5g", Channel: 149, Width: 80, Up: true}},
		Neighbors: []platform.Neighbor{{MAC: "02:00:00:00:00:02", TQ: 255, Signal: -69, TxRate: 864.6, RxRate: 720.6, LastSeenMs: 720, Idle: true, RateAge: 3600},
			{MAC: "02:00:00:00:00:03"}}, // just appeared: no quality or signal yet
		Clients: []platform.Client{
			{MAC: "AA:BB:CC:DD:EE:0F", Ifname: "phy1-ap0", SSID: "Home\nNet", Band: "5g", Signal: -55, TxRate: 1200.9, TxBytes: 1 << 40, RxBytes: 77, Connected: 3600, IP: "192.168.1.50", Hostname: "pixel"},
			{MAC: "00:11:22:33:44:55", Ifname: "lan1", Wired: true, VLAN: 30, Speed: 1000, Connected: 600, IP: "192.168.30.9", Hostname: "printer"},
			{MAC: "00:11:22:33:44:66", Ifname: "lan1", Wired: true, Idle: true},
		},
	}
	return &Data{
		Firmware: "0.2.0-r1",
		Local: node.LocalStatus{
			Info:      node.Info{Node: "aaaa", Name: "office", Role: node.RolePrimary, Network: "Home", PrimaryName: "office"},
			Report:    node.Report{AppliedVersion: 7, Status: st},
			MeshPeers: []node.MeshPeer{{MAC: "02:00:00:00:00:02", Node: "bbbb", Name: "garage"}},
		},
		Net: &node.NetView{At: now,
			Roster: []node.RosterNode{
				{ID: "aaaa", Name: "office", Primary: true, Online: true, Clients: 3, Applied: 7, Addr: "192.168.1.2", Firmware: "0.3.0-r1", MeshMACs: []string{"02:00:00:00:00:01"}},
				{ID: "bbbb", Name: "garage", SeenAgo: 95, MeshMACs: []string{"02:00:00:00:00:02"}},
			},
			Devices: []node.DeviceSummary{
				{MAC: "aa:bb:cc:dd:ee:0f", Name: "pixel", Connected: true, NodeName: "office", Signal: -55, Roams24: 2, FT: true, Last: now},
				{MAC: "3e:00:00:00:00:08", Name: "ring-doorbell", NodeName: "garage", Drops1h: 4, Drops24: 7, Last: now.Add(-35 * time.Minute)},
			},
		},
		now: func() time.Time { return now },
	}
}

func find(t *testing.T, vs []Var, oid string) Var {
	t.Helper()
	o, _ := ParseOID(oid)
	v, ok := lookup(vs, o, false)
	if !ok {
		t.Fatalf("%s missing", oid)
	}
	return v
}

func TestBuild(t *testing.T) {
	vs := Build(testData())
	for i := 1; i < len(vs); i++ {
		if vs[i-1].OID.Compare(vs[i].OID) >= 0 {
			t.Fatalf("not sorted at %s", vs[i].OID)
		}
	}
	r := Root.String()
	cases := map[string][2]string{
		r + ".1.1.2.0":                         {"string", "office"},
		r + ".1.1.3.0":                         {"integer", "3"},
		r + ".1.1.4.0":                         {"string", "0.2.0-r1"},
		r + ".1.1.9.0":                         {"gauge", "1"},
		r + ".1.1.11.0":                        {"gauge", "12"},
		r + ".1.1.12.0":                        {"integer", "1"},
		r + ".1.2.1.3.1":                       {"integer", "12"},
		r + ".1.2.1.6.1":                       {"string", "Home Net"}, // newline flattened
		r + ".1.2.1.4.2":                       {"integer", "2"},
		r + ".1.3.1.2.2.0.0.0.0.2":             {"octet", "02 00 00 00 00 02"},
		r + ".1.3.1.3.2.0.0.0.0.2":             {"string", "garage"},
		r + ".1.3.1.7.2.0.0.0.0.2":             {"gauge", "864600"},
		r + ".1.3.1.6.2.0.0.0.0.2":             {"integer", "-69"},
		r + ".1.3.1.10.2.0.0.0.0.2":            {"integer", "1"},
		r + ".1.3.1.11.2.0.0.0.0.2":            {"gauge", "3600"},
		r + ".1.4.1.9.170.187.204.221.238.15":  {"counter64", "1099511627776"},
		r + ".1.4.1.12.170.187.204.221.238.15": {"string", "192.168.1.50"},
		r + ".1.4.1.2.170.187.204.221.238.15":  {"octet", "aa bb cc dd ee 0f"},
		r + ".1.5.1.3.2":                       {"string", "garage"},
		r + ".1.5.1.5.2":                       {"integer", "2"},
		r + ".1.5.1.9.2":                       {"gauge", "95"},
		r + ".1.5.1.4.1":                       {"integer", "3"},
		r + ".1.5.1.8.1":                       {"string", "192.168.1.2"},
		r + ".1.7.1.3.170.187.204.221.238.15":  {"string", "pixel"},
		r + ".1.7.1.4.170.187.204.221.238.15":  {"integer", "1"},
		r + ".1.7.1.6.170.187.204.221.238.15":  {"integer", "-55"},
		r + ".1.7.1.11.170.187.204.221.238.15": {"integer", "1"},
		r + ".1.7.1.4.62.0.0.0.0.8":            {"integer", "2"},
		r + ".1.7.1.5.62.0.0.0.0.8":            {"string", "garage"},
		r + ".1.7.1.7.62.0.0.0.0.8":            {"gauge", "4"},
		r + ".1.7.1.10.62.0.0.0.0.8":           {"gauge", "2100"},
	}
	for oid, want := range cases {
		v := find(t, vs, oid)
		if v.Type != want[0] || v.Value != want[1] {
			t.Errorf("%s = %s %q, want %s %q", oid, v.Type, v.Value, want[0], want[1])
		}
	}
	// A link with no data yet is left out, not shown as a dead link.
	if o, _ := ParseOID(r + ".1.3.1.5.2.0.0.0.0.3"); func() bool { _, ok := lookup(vs, o, false); return ok }() {
		t.Error("empty link row served")
	}
	if v := find(t, vs, r+".1.1.16.0"); v.Value != "1" {
		t.Errorf("routing scalar under BATMAN_IV: %+v", v)
	}
	// BATMAN_V: no TQ column, a throughput column instead.
	dv := testData()
	dv.Local.Report.Status.Routing = "BATMAN_V"
	dv.Local.Report.Status.Neighbors = []platform.Neighbor{{MAC: "02:00:00:00:00:02", Signal: -69, Throughput: 548.4}}
	dv.Local.Report.Status.Routes = []platform.Route{{Orig: "02:00:00:00:00:07", Via: "02:00:00:00:00:07"}}
	vv := Build(dv)
	if v := find(t, vv, r+".1.1.16.0"); v.Value != "2" {
		t.Errorf("routing scalar under BATMAN_V: %+v", v)
	}
	if v := find(t, vv, r+".1.3.1.12.2.0.0.0.0.2"); v.Type != "gauge" || v.Value != "548400" {
		t.Errorf("throughput column: %+v", v)
	}
	if o, _ := ParseOID(r + ".1.3.1.5.2.0.0.0.0.2"); func() bool { _, ok := lookup(vv, o, false); return ok }() {
		t.Error("TQ served under BATMAN_V")
	}
	if v := find(t, vv, r+".1.3.1.13.2.0.0.0.0.2"); v.Value != "2" {
		t.Errorf("routed column for a link no route uses: %+v", v)
	}
	if o, _ := ParseOID(r + ".1.3.1.13.2.0.0.0.0.2"); func() bool { _, ok := lookup(vs, o, false); return ok }() {
		t.Error("routed column served without route reports")
	}
	// A member without a copy of the network view serves no network tables.
	d := testData()
	d.Net = nil
	for _, v := range Build(d) {
		if v.OID.HasPrefix(clusterEntry) || v.OID.HasPrefix(deviceEntry) {
			t.Fatalf("network table without a view: %s", v.OID)
		}
	}
}

func TestServe(t *testing.T) {
	vs := Build(testData())
	in := strings.Join([]string{
		"PING",
		"get", Root.String() + ".1.1.2.0",
		"get", Root.String() + ".1.1.99.0",
		"getnext", Root.String(),
		"getnext", Root.String() + ".1.1.16.0", // last scalar -> first radio column
		"getnext", Root.String() + ".1.7.1.11.170.187.204.221.238.15", // last object
		"set", Root.String() + ".1.1.2.0", "string x",
		"get", "garbage",
		"",
	}, "\n") + "\n"
	var out strings.Builder
	if err := Serve(strings.NewReader(in), &out, func() ([]Var, error) { return vs, nil }, time.Second); err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"PONG",
		Root.String() + ".1.1.2.0", "string", "office",
		"NONE",
		Root.String() + ".1.1.1.0", "string", "aaaa",
		Root.String() + ".1.2.1.2.1", "string", "phy1-ap0",
		"NONE",
		"not-writable",
		"NONE",
	}, "\n") + "\n"
	if out.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestServeStopsAtEOF(t *testing.T) {
	r, w := io.Pipe()
	done := make(chan error)
	var out strings.Builder
	go func() { done <- Serve(r, &out, func() ([]Var, error) { return nil, nil }, time.Second) }()
	bw := bufio.NewWriter(w)
	bw.WriteString("PING\n")
	bw.Flush()
	w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestTrapV3 sends an authPriv notification to gosnmp's listener, which
// decrypts and authenticates it with the same credentials.
func TestTrapV3(t *testing.T) {
	cfg := config.SNMP{Enabled: true, User: "zabbix", AuthPass: "authpass1", PrivPass: "privpass1", Community: "s3cret", EngineID: config.NewEngineID()}
	eid, _ := hex.DecodeString(cfg.EngineID)
	got := make(chan *gosnmp.SnmpPacket, 2)
	for _, ver := range []string{config.SNMPv3, config.SNMPv2c} {
		tl := gosnmp.NewTrapListener()
		tl.OnNewTrap = func(p *gosnmp.SnmpPacket, _ *net.UDPAddr) { got <- p }
		params := gosnmp.Default
		if ver == config.SNMPv3 {
			params = &gosnmp.GoSNMP{
				Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: gosnmp.AuthPriv,
				SecurityParameters: &gosnmp.UsmSecurityParameters{
					UserName: "zabbix", AuthoritativeEngineID: string(eid),
					AuthenticationProtocol: gosnmp.SHA256, AuthenticationPassphrase: "authpass1",
					PrivacyProtocol: gosnmp.AES, PrivacyPassphrase: "privpass1",
				},
			}
		} else {
			params = &gosnmp.GoSNMP{Version: gosnmp.Version2c, Community: "s3cret"}
		}
		tl.Params = params
		ln, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		port := ln.LocalAddr().(*net.UDPAddr).Port
		ln.Close()
		go tl.Listen("127.0.0.1:" + strconv.Itoa(port))
		<-tl.Listening()
		defer tl.Close()

		c := cfg
		c.Traps = []config.TrapTarget{{Host: "127.0.0.1", Port: port, Version: ver}}
		ev := node.Event{Kind: node.EvBackhaulDegraded, Node: "aaaa", NodeName: "office", PeerName: "garage", Detail: "TQ 90 < 150"}
		if errs := Send(ev, c); len(errs) > 0 {
			t.Fatal(errs)
		}
		select {
		case p := <-got:
			if len(p.Variables) != 6 {
				t.Fatalf("%s: %d varbinds", ver, len(p.Variables))
			}
			if p.Variables[1].Value.(string) != Notifications.Append(3).String() {
				t.Fatalf("%s: trap oid %v", ver, p.Variables[1].Value)
			}
			if string(p.Variables[5].Value.([]byte)) != "TQ 90 < 150" {
				t.Fatalf("%s: detail %v", ver, p.Variables[5].Value)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: no trap received", ver)
		}
	}
}
