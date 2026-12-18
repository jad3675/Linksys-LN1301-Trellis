package config

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func validDoc(t *testing.T) *Cluster {
	t.Helper()
	c := Defaults()
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	c.AdminHash = h
	c.Primary = strings.Repeat("a", 32)
	c.Nodes = []Node{{ID: c.Primary, Name: "living-room", Added: time.Now()}}
	c.SSIDs = []SSID{{ID: "abc123", Name: "Home", Security: SecWPA2WPA3, Key: "hunter2hunter2", Bands: []string{Band2G, Band5G}}}
	return c
}

func TestDefaultsValidate(t *testing.T) {
	if err := validDoc(t).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidateCatches(t *testing.T) {
	cases := map[string]func(*Cluster){
		"short key":        func(c *Cluster) { c.SSIDs[0].Key = "short" },
		"open with key":    func(c *Cluster) { c.SSIDs[0].Security = SecOpen },
		"vlan 1":           func(c *Cluster) { c.SSIDs[0].VLAN = 1 },
		"no bands":         func(c *Cluster) { c.SSIDs[0].Bands = nil },
		"control char":     func(c *Cluster) { c.SSIDs[0].Name = "a\nb" },
		"bad country":      func(c *Cluster) { c.Country = "usa" },
		"primary missing":  func(c *Cluster) { c.Primary = strings.Repeat("b", 32) },
		"dup node name":    func(c *Cluster) { c.Nodes = append(c.Nodes, Node{ID: strings.Repeat("c", 32), Name: "Living-Room"}) },
		"bad hostname":     func(c *Cluster) { c.Nodes[0].Name = "-bad" },
		"backhaul 2g":      func(c *Cluster) { c.Backhaul.Channel = 6 },
		"160 on 2g":        func(c *Cluster) { c.Radios.Width2G = 80 },
		"bad ssh key":      func(c *Cluster) { c.SSHKeys = []string{"not a key"} },
		"ssh key newline":  func(c *Cluster) { c.SSHKeys = []string{"ssh-ed25519 AAAA x\nssh-rsa AAAA"} },
		"hex psk on wpa3":  func(c *Cluster) { c.SSIDs[0].Security = SecWPA3; c.SSIDs[0].Key = strings.Repeat("ab", 32) },
		"too many ssids":   func(c *Cluster) { s := c.SSIDs[0]; c.SSIDs = []SSID{s, s, s, s, s} },
		"no admin":         func(c *Cluster) { c.AdminHash = "" },
		"mesh id too long": func(c *Cluster) { c.Backhaul.MeshID = strings.Repeat("m", 33) },
	}
	for name, mut := range cases {
		c := validDoc(t)
		mut(c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestHexPSKOnWPA2(t *testing.T) {
	c := validDoc(t)
	c.SSIDs[0].Security = SecWPA2
	c.SSIDs[0].Key = strings.Repeat("ab", 32)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestPassword(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	h, err := HashPassword("a long enough password")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "a long enough password") || CheckPassword(h, "a long enough passwore") {
		t.Fatal("password check wrong")
	}
	if CheckPassword("pbkdf2-sha256$1$AA$AA", "x") {
		t.Fatal("weak iteration count accepted")
	}
}

func TestBackhaulFingerprint(t *testing.T) {
	c := validDoc(t)
	fp := c.BackhaulFingerprint()
	d := c.Clone()
	d.SSIDs[0].Name = "Other"
	if d.BackhaulFingerprint() != fp {
		t.Fatal("SSID change counted as backhaul change")
	}
	d.Country = "DE"
	if d.BackhaulFingerprint() == fp {
		t.Fatal("country change not counted")
	}
}

func TestMobilityDomainStable(t *testing.T) {
	c := validDoc(t)
	md := c.MobilityDomain("abc123")
	if len(md) != 4 || md != c.MobilityDomain("abc123") || md == c.MobilityDomain("def456") {
		t.Fatalf("mobility domain %q not stable/distinct", md)
	}
}

func TestSNMPValidation(t *testing.T) {
	ok := SNMP{Enabled: true, User: "zabbix", AuthPass: "authpass1", PrivPass: "privpass1", EngineID: NewEngineID()}
	if errs := ok.validate(); len(errs) != 0 {
		t.Fatalf("valid rejected: %v", errs)
	}
	bad := []func(s *SNMP){
		func(s *SNMP) { s.AuthPass = "short" },
		func(s *SNMP) { s.PrivPass = `has"quote` },
		func(s *SNMP) { s.PrivPass = s.AuthPass },
		func(s *SNMP) { s.User = "bad user" },
		func(s *SNMP) { s.V2c, s.Community = true, "secret" },                                    // no sources
		func(s *SNMP) { s.V2c, s.Community, s.Sources = true, "public", []string{"10.0.0.0/8"} }, // public
		func(s *SNMP) { s.V2c, s.Community, s.Sources = true, "secret", []string{"10.0.0.0/33"} },
		func(s *SNMP) { s.Traps = []TrapTarget{{Host: "zbx", Version: "v1"}} },
		func(s *SNMP) { s.Traps = []TrapTarget{{Host: "zbx", Version: "v2c"}} }, // v2c trap without community
		func(s *SNMP) { s.Traps = []TrapTarget{{Host: "bad host!", Version: "v3"}} },
		func(s *SNMP) { s.EngineID = "xyz" },
		func(s *SNMP) { s.Location = "a\nb" },
		func(s *SNMP) { s.MinSignal = -5 },
	}
	for i, f := range bad {
		s := ok
		f(&s)
		if len(s.validate()) == 0 {
			t.Errorf("case %d accepted: %+v", i, s)
		}
	}
	good := ok
	good.V2c, good.Community, good.Sources = true, "s3cret", []string{"192.168.1.10", "10.0.0.0/8", "fd00::/8"}
	good.Traps = []TrapTarget{{Host: "zabbix.lan", Version: "v3"}, {Host: "192.168.1.10", Port: 1162, Version: "v2c"}}
	if errs := good.validate(); len(errs) != 0 {
		t.Fatalf("valid rejected: %v", errs)
	}
	// Disabled SNMP needs no credentials.
	if errs := (SNMP{}).validate(); len(errs) != 0 {
		t.Fatalf("disabled: %v", errs)
	}
	if p, _ := ParseSource("192.168.1.77/24"); p.String() != "192.168.1.0/24" {
		t.Fatalf("prefix not masked: %v", p)
	}
	if (SNMP{}).TQThreshold() != DefaultMinTQ || (SNMP{MinSignal: -70}).SignalThreshold() != -70 {
		t.Fatal("thresholds")
	}
}

func TestRoutingSetting(t *testing.T) {
	c := validDoc(t)
	before := c.BackhaulFingerprint()
	if c.Backhaul.RoutingName() != RoutingIV || KernelAlgo(c.Backhaul.Routing) != "BATMAN_IV" {
		t.Fatalf("default routing %q", c.Backhaul.RoutingName())
	}
	// Documents from before the setting keep their fingerprint: no staged
	// rollout just for upgrading.
	b, _ := json.Marshal(c.Backhaul)
	if strings.Contains(string(b), "routing") {
		t.Fatalf("empty routing serialised: %s", b)
	}
	c.Backhaul.Routing = RoutingV
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.BackhaulFingerprint() == before || KernelAlgo(c.Backhaul.Routing) != "BATMAN_V" {
		t.Fatal("BATMAN_V must change the backhaul fingerprint")
	}
	c.Backhaul.Routing = "batman_iii"
	if err := c.Validate(); err == nil {
		t.Fatal("bad routing accepted")
	}
}
