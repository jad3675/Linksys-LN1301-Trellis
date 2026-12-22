package render

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/uci"
)

func load(t *testing.T, name string) *uci.Config {
	t.Helper()
	dir := "testdata"
	if d := os.Getenv("TRELLIS_FIXTURES"); d != "" {
		dir = d
	}
	b, err := os.ReadFile(dir + "/" + name + ".show")
	if err != nil {
		t.Fatal(err)
	}
	c, err := uci.ParseShow(name, string(b))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func rng(a, b, step int) []int {
	var out []int
	for i := a; i <= b; i += step {
		out = append(out, i)
	}
	return out
}

// MX4300-like tri-band: radio0 5 GHz low, radio1 2.4 GHz, radio2 5 GHz high.
func mx4300Radios() []platform.Radio {
	return []platform.Radio{
		{Name: "radio0", Index: 0, Band: "5g", HTFamily: "HE", MaxWidth: 160, Channels: rng(36, 64, 4)},
		{Name: "radio1", Index: 1, Band: "2g", HTFamily: "HE", MaxWidth: 40, Channels: rng(1, 11, 1)},
		{Name: "radio2", Index: 2, Band: "5g", HTFamily: "HE", MaxWidth: 160, Channels: append(rng(100, 144, 4), rng(149, 165, 4)...)},
	}
}

const self = "0123456789abcdef0123456789abcdef"

func doc(t *testing.T) *config.Cluster {
	c := config.Defaults()
	c.AdminHash = "pbkdf2-sha256$600000$x$y"
	c.Primary = self
	c.Nodes = []config.Node{{ID: self, Name: "office", Added: time.Now()}}
	c.SSIDs = []config.SSID{
		{ID: "aaa111", Name: "HomeNet", Security: config.SecWPA2WPA3, Key: "it's a secret", Bands: []string{"2g", "5g"}},
		{ID: "bbb222", Name: "Guests", Security: config.SecWPA2, Key: "guestguest", Bands: []string{"2g"}, VLAN: 30, Isolate: true},
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	return c
}

func input(t *testing.T) *Input {
	return &Input{
		Network:  load(t, "network"),
		Wireless: load(t, "wireless"),
		System:   load(t, "system"),
		Dropbear: load(t, "dropbear"),
		Radios:   mx4300Radios(),
		Ports:    []string{"lan1", "lan2", "lan3", "wan"},
	}
}

func lines(s string) map[string]bool {
	m := map[string]bool{}
	for _, l := range strings.Split(s, "\n") {
		m[l] = true
	}
	return m
}

func mustHave(t *testing.T, script string, want ...string) {
	t.Helper()
	l := lines(script)
	for _, w := range want {
		if !l[w] {
			t.Errorf("missing line: %s", w)
		}
	}
}

func mustNot(t *testing.T, script string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(script, b) {
			t.Errorf("unexpected: %s", b)
		}
	}
}

func TestSeeking(t *testing.T) {
	in := input(t)
	in.Seeking = true
	in.Hostname = "trellis-01234567"
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	s := out.Script
	mustHave(t, s,
		"delete network.cfg030f15", "delete network.wan", "delete network.wan6", "delete network.lan",
		"set network.lan.proto='dhcp'",
		"add_list network.tr_bridge.ports='wan'",
		"set network.trsetup.proto='none'",
		"delete wireless.default_radio0",
		"set wireless.tr_setup.device='radio1'",
		"set wireless.tr_setup.mode='sta'",
		"set wireless.tr_setup.ssid='trellis-setup'",
		"set system.cfg01e48a.hostname='trellis-01234567'",
		"set system.cfg01e48a.log_size='1024'",
	)
	mustNot(t, s, "delete network.loopback", "delete network.globals", "bat0", "PasswordAuth", "delete wireless.radio")
}

func TestMember(t *testing.T) {
	in := input(t)
	in.Cluster = doc(t)
	in.SelfID = self
	in.Hostname = "office"
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Warnings) != 0 {
		t.Errorf("warnings: %v", out.Warnings)
	}
	if out.BackhaulRadio != "radio2" || out.SharedRadio {
		t.Fatalf("backhaul %s shared %v", out.BackhaulRadio, out.SharedRadio)
	}
	s := out.Script
	mustHave(t, s,
		// bridge with bat0 and VLAN filtering because Guests uses VLAN 30
		"add_list network.tr_bridge.ports='bat0'",
		"set network.tr_bridge.vlan_filtering='1'",
		"add_list network.tr_vlan_mgmt.ports='bat0:u*'",
		"add_list network.tr_vlan_30.ports='lan1:t'",
		"add_list network.tr_vlan_30.ports='bat0:t'",
		"set network.trvlan30.device='br-lan.30'",
		"set network.trvlan30.ipv6='0'",
		"set network.lan.device='br-lan.1'",
		"set network.bat0.proto='batadv'",
		"set network.bat0.bridge_loop_avoidance='1'",
		"set network.trmesh.master='bat0'",
		"set network.tr_meshdev.mtu='1536'",
		// radios
		"set wireless.radio2.channel='149'",
		"set wireless.radio2.htmode='HE80'",
		"set wireless.radio0.channel='auto'",
		"set wireless.radio1.htmode='HE20'",
		"set wireless.radio1.country='US'",
		// mesh on the high 5 GHz radio
		"set wireless.tr_mesh.device='radio2'",
		"set wireless.tr_mesh.mode='mesh'",
		"set wireless.tr_mesh.mesh_fwding='0'",
		// main SSID on 2.4 and 5 low, never on the backhaul radio
		"set wireless.tr_ap_aaa111_0.device='radio0'",
		"set wireless.tr_ap_aaa111_1.device='radio1'",
		`set wireless.tr_ap_aaa111_0.key='it'\''s a secret'`,
		"set wireless.tr_ap_aaa111_0.encryption='sae-mixed'",
		"set wireless.tr_ap_aaa111_0.ieee80211r='1'",
		"set wireless.tr_ap_aaa111_0.mobility_domain='"+in.Cluster.MobilityDomain("aaa111")+"'",
		// guest on 2.4 only, VLAN 30, isolated, WPA2
		"set wireless.tr_ap_bbb222_1.network='trvlan30'",
		"set wireless.tr_ap_bbb222_1.isolate='1'",
		"set wireless.tr_ap_bbb222_1.encryption='psk2+ccmp'",
		// SSH locked down
		"set dropbear.main.PasswordAuth='off'",
		"set dropbear.main.RootPasswordAuth='off'",
	)
	mustNot(t, s, "tr_ap_aaa111_2", "tr_ap_bbb222_0", "tr_setup", "delete wireless.radio")
	if len(out.APs) != 3 {
		t.Fatalf("APs: %+v", out.APs)
	}
	for _, ap := range out.APs {
		if len(ap.Ifname) > 15 {
			t.Errorf("ifname %q too long", ap.Ifname)
		}
	}
}

func TestPrimaryAdoptingAddsSetupAP(t *testing.T) {
	in := input(t)
	in.Cluster = doc(t)
	in.SelfID = self
	in.Hostname = "office"
	in.SetupAP = true
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	mustHave(t, out.Script,
		"set wireless.tr_setup.mode='ap'",
		"set wireless.tr_setup.device='radio1'",
		"set wireless.tr_setup.network='trsetup'",
		"set network.trsetup.proto='none'",
	)
}

func TestDualBandSharesBackhaul(t *testing.T) {
	in := input(t)
	in.Cluster = doc(t)
	in.SelfID = self
	in.Hostname = "office"
	in.Radios = []platform.Radio{
		{Name: "radio0", Index: 0, Band: "2g", HTFamily: "HE", MaxWidth: 40},
		{Name: "radio1", Index: 1, Band: "5g", HTFamily: "VHT", MaxWidth: 80},
	}
	in.Wireless = load(t, "wireless") // radio2 present in config but not detected: must be left alone
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	if !out.SharedRadio || out.BackhaulRadio != "radio1" {
		t.Fatalf("expected shared radio1, got %+v", out)
	}
	mustHave(t, out.Script,
		"set wireless.tr_ap_aaa111_1.device='radio1'",
		"set wireless.tr_mesh.device='radio1'",
		"set wireless.radio1.htmode='VHT80'",
	)
}

func TestNoVLANsMeansNoFiltering(t *testing.T) {
	in := input(t)
	in.Cluster = doc(t)
	in.Cluster.SSIDs = in.Cluster.SSIDs[:1]
	in.SelfID = self
	in.Hostname = "office"
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	mustHave(t, out.Script, "set network.lan.device='br-lan'")
	mustNot(t, out.Script, "vlan_filtering", "bridge-vlan")
}

func TestBadChannelOverrideFallsBack(t *testing.T) {
	in := input(t)
	in.Cluster = doc(t)
	in.Cluster.Nodes[0].Channel5G = "149" // not on the low radio
	in.SelfID = self
	in.Hostname = "office"
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	mustHave(t, out.Script, "set wireless.radio0.channel='auto'")
	if len(out.Warnings) == 0 {
		t.Fatal("expected a warning")
	}
}

func TestKeepsPortMACs(t *testing.T) {
	in := input(t)
	extra := "network.cfgaa=device\nnetwork.cfgaa.name='wan'\nnetwork.cfgaa.macaddr='02:00:00:00:00:01'\n" +
		"network.cfgbb=device\nnetwork.cfgbb.name='br-lan'\nnetwork.cfgbb.type='bridge'\nnetwork.cfgbb.macaddr='02:00:00:00:00:02'\n"
	b, _ := os.ReadFile("testdata/network.show")
	n, err := uci.ParseShow("network", string(b)+extra)
	if err != nil {
		t.Fatal(err)
	}
	in.Network = n
	in.Seeking = true
	in.Hostname = "trellis-01234567"
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	mustHave(t, out.Script, "delete network.cfgbb", "set network.tr_bridge.macaddr='02:00:00:00:00:02'")
	mustNot(t, out.Script, "delete network.cfgaa")
}

func TestDeterministic(t *testing.T) {
	a, _ := Render(func() *Input {
		in := input(t)
		in.Cluster = doc(t)
		in.SelfID = self
		in.Hostname = "office"
		return in
	}())
	b, _ := Render(func() *Input {
		in := input(t)
		in.Cluster = doc(t)
		in.SelfID = self
		in.Hostname = "office"
		return in
	}())
	// Defaults() makes a new random cluster ID and mesh key each call, so
	// compare structure only: same number of lines, same commands modulo values.
	if len(strings.Split(a.Script, "\n")) != len(strings.Split(b.Script, "\n")) {
		t.Fatal("render not deterministic in shape")
	}
}

// TestDump writes rendered scripts for checking against a real uci binary:
//
//	TRELLIS_DUMP=/tmp/dump go test ./internal/render -run TestDump
func TestDump(t *testing.T) {
	dir := os.Getenv("TRELLIS_DUMP")
	if dir == "" {
		t.Skip("TRELLIS_DUMP not set")
	}
	write := func(name string, in *Input) {
		out, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/"+name+".batch", []byte(out.Script), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	in := input(t)
	in.Seeking, in.Hostname = true, "trellis-01234567"
	write("seeking", in)
	in = input(t)
	c := doc(t)
	// Fixed secrets so two renders of the same document compare equal.
	c.ID, c.Backhaul.Key, c.Backhaul.MeshID = "0123456789abcdef", "meshkeymeshkeymeshkey", "trellis-01234567"
	in.Cluster, in.SelfID, in.Hostname, in.SetupAP = c, self, "office", true
	write("primary", in)
}

func snmpDoc(t *testing.T) *config.Cluster {
	c := doc(t)
	c.SNMP = config.SNMP{
		Enabled: true, Location: "Mt. Washington", Contact: "noc@example.com",
		User: "zabbix", AuthPass: "auth pass 1", PrivPass: "priv'pass2",
		V2c: true, Community: "s3cret", Sources: []string{"192.168.1.10", "10.1.2.3/8", "fd00::/8"},
		EngineID: config.NewEngineID(),
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSNMPRender(t *testing.T) {
	in := input(t)
	in.Snmpd = load(t, "snmpd")
	in.Cluster, in.SelfID, in.Hostname = snmpDoc(t), self, "office"
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	mustHave(t, out.Script,
		"delete snmpd.public",
		"delete snmpd.private6",
		"set snmpd.general=snmpd",
		"set snmpd.general.enabled='1'",
		"set snmpd.general.snmp_version='v1/v2c/v3'",
		"set snmpd.system.sysName='office'",
		"set snmpd.system.sysLocation='Mt. Washington'",
		"set snmpd.v3user.auth_type='SHA-256'",
		"set snmpd.v3user.privacy_pass='priv'\\''pass2'",
		"set snmpd.v2c_src0=com2sec",
		"set snmpd.v2c_src0.source='192.168.1.10/32'",
		"set snmpd.v2c_src1.source='10.0.0.0/8'",
		"set snmpd.v2c_src2=com2sec6",
		"set snmpd.v2c_src2.community='s3cret'",
		"set snmpd.v2c_access.version='v2c'",
		"set snmpd.trellis.miboid='"+TrellisOID+"'",
		"set snmpd.trellis.persist='1'",
	)
	mustNot(t, out.Script, "community='public'", "community='private'", "rwuser", "write='all'")

	// v3 only: no communities at all.
	in.Cluster.SNMP.V2c = false
	out, _ = Render(in)
	mustHave(t, out.Script, "set snmpd.general.snmp_version='v3'")
	mustNot(t, out.Script, "com2sec", "s3cret")

	// Seeking or disabled: everything removed and the daemon off.
	for _, seeking := range []bool{false, true} {
		in := input(t)
		in.Snmpd = load(t, "snmpd")
		in.Hostname = "office"
		if seeking {
			in.Seeking = true
		} else {
			in.Cluster, in.SelfID = doc(t), self
		}
		out, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		mustHave(t, out.Script, "delete snmpd.public", "set snmpd.general.enabled='0'")
		mustNot(t, out.Script, "snmpd.agent", "v3user", "snmpd.trellis")
	}

	// Package absent: snmpd is left alone.
	in = input(t)
	in.Cluster, in.SelfID, in.Hostname = snmpDoc(t), self, "office"
	out, _ = Render(in)
	mustNot(t, out.Script, "snmpd")
}

func TestFastRoamingPerNetwork(t *testing.T) {
	in := input(t)
	in.Cluster = doc(t)
	in.SelfID = self
	in.Hostname = "office"
	// Guests (WPA2) gets 802.11k/v but not 802.11r.
	for i := range in.Cluster.SSIDs {
		if in.Cluster.SSIDs[i].ID == "bbb222" {
			in.Cluster.SSIDs[i].NoFastRoaming = true
		}
	}
	out, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	mustHave(t, out.Script,
		"set wireless.tr_ap_aaa111_0.ieee80211r='1'",
		"set wireless.tr_ap_bbb222_1.ieee80211k='1'",
		"set wireless.tr_ap_bbb222_1.bss_transition='1'",
	)
	mustNot(t, out.Script, "tr_ap_bbb222_1.ieee80211r", "tr_ap_bbb222_1.mobility_domain")
}

func TestRoutingAlgo(t *testing.T) {
	render := func(routing, override string) string {
		in := input(t)
		in.Cluster = doc(t)
		in.Cluster.Backhaul.Routing = routing
		in.SelfID = self
		in.Hostname = "office"
		in.RoutingOverride = override
		out, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		return out.Script
	}
	mustHave(t, render("", ""), "set network.bat0.routing_algo='BATMAN_IV'")
	mustHave(t, render(config.RoutingV, ""), "set network.bat0.routing_algo='BATMAN_V'")
	mustHave(t, render("", config.RoutingV), "set network.bat0.routing_algo='BATMAN_V'")
	mustHave(t, render(config.RoutingV, config.RoutingIV), "set network.bat0.routing_algo='BATMAN_IV'")
}

// 802.11b compatibility: 2.4 GHz radios get the rates the setting picks
// (5.5/11 Mbps CCK by default, for devices that only see 802.11b beacons);
// 5 GHz radios never offer 802.11b rates.
func TestLegacyRates(t *testing.T) {
	render := func(mode string) string {
		in := input(t)
		in.Cluster = doc(t)
		in.Cluster.Radios.Legacy2G = mode
		in.SelfID = self
		in.Hostname = "office"
		out, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		return out.Script
	}
	for _, c := range []struct{ mode, legacy, density string }{
		{config.Legacy11bCCK, "1", "1"},
		{config.Legacy11bFull, "1", "0"},
		{config.Legacy11bOff, "0", "0"},
	} {
		s := render(c.mode)
		mustHave(t, s, "set wireless.radio1.legacy_rates='"+c.legacy+"'", "set wireless.radio1.cell_density='"+c.density+"'")
		for _, r := range []string{"radio0", "radio2"} {
			mustHave(t, s, "set wireless."+r+".legacy_rates='0'", "set wireless."+r+".cell_density='0'")
		}
	}
	// A node not yet in a cluster uses the default too.
	sin := input(t)
	sin.Seeking = true
	sin.Hostname = "trellis-01234567"
	seek, err := Render(sin)
	if err != nil {
		t.Fatal(err)
	}
	mustHave(t, seek.Script, "set wireless.radio1.legacy_rates='1'", "set wireless.radio1.cell_density='1'")
	bad := doc(t)
	bad.Radios.Legacy2G = "1mbps"
	if err := bad.Validate(); err == nil {
		t.Fatal("unknown 802.11b mode accepted")
	}
}
