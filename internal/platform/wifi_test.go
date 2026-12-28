package platform

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseSurveyDumpRealMesh(t *testing.T) {
	b, err := os.ReadFile("testdata/survey_mesh.txt")
	if err != nil {
		t.Fatal(err)
	}
	sv := ParseSurveyDump(string(b))
	if len(sv) != 20 {
		t.Fatalf("got %d entries", len(sv))
	}
	var use *Survey
	for i := range sv {
		if sv[i].InUse {
			use = &sv[i]
		}
	}
	if use == nil || use.Freq != 5745 || use.Active != 44778577 || use.Busy != 6907571 || use.Rx != 1028534 || use.Tx != 2736308 {
		t.Fatalf("in-use entry wrong: %+v", use)
	}
	if sv[0].Freq != 5500 || sv[0].Active != 150 || sv[0].Busy != 4 || sv[0].InUse {
		t.Errorf("first entry wrong: %+v", sv[0])
	}
}

func TestParseHostapdClientsReal(t *testing.T) {
	b, err := os.ReadFile("testdata/get_clients.json")
	if err != nil {
		t.Fatal(err)
	}
	cs := ParseHostapdClients(string(b))
	if len(cs) != 4 {
		t.Fatalf("got %d clients", len(cs))
	}
	for mac, c := range cs {
		if !c.Caps.BTM || !c.Caps.Beacon || !c.Caps.NR {
			t.Errorf("%s: all four clients advertise 802.11k/v: %+v", mac, c.Caps)
		}
	}
	weak := cs["08:00:00:00:00:04"]
	if weak.Caps.HE || !weak.Caps.VHT || weak.Caps.Streams != 1 || weak.AirUs != 24999278+21169585 {
		t.Errorf("08:00:00 parsed wrong: %+v", weak)
	}
	if cs["8c:00:00:00:00:03"].Caps.Streams != 2 || !cs["8c:00:00:00:00:03"].Caps.HE {
		t.Errorf("8c:00:00 parsed wrong: %+v", cs["8c:00:00:00:00:03"])
	}
	for mac, c := range cs {
		if c.Caps.FT != ftWant[mac] {
			t.Errorf("%s: fast roaming %v, want %v", mac, c.Caps.FT, ftWant[mac])
		}
	}
}

// Which of the four real clients associated with 802.11r.
var ftWant = map[string]bool{"b6:00:00:00:00:01": true, "2e:00:00:00:00:02": true}

func TestAssocHasIE(t *testing.T) {
	sig := "wifi4|probe:0,1,54,221(0050f2,8)|assoc:0,1,33,36,48,70,54,55,59,45,127,221(00904c,4),221(001018,2),htcap:006f,extcap:04000800"
	for _, c := range []struct {
		id   int
		want bool
	}{{54, true}, {48, true}, {0, true}, {221, false}, {4, false}, {2, false}, {191, false}} {
		if got := assocHasIE(sig, c.id); got != c.want {
			t.Errorf("IE %d: %v", c.id, got)
		}
	}
	// 54 only in the probe: not used in the association.
	if assocHasIE("wifi4|probe:0,1,54|assoc:0,1,48,htcap:00", 54) {
		t.Error("probe IE counted as association IE")
	}
	if assocHasIE("", 54) || assocHasIE("wifi4|probe:54", 54) {
		t.Error("no association part")
	}
}

const scanOut = `BSS 11:22:33:44:55:66(on tr-c6dd71-0)
	last seen: 1234.5s [boottime]
	freq: 5180.0
	beacon interval: 100 TUs
	signal: -67.00 dBm
	SSID: Neighbour
	HT operation:
		 * primary channel: 36
		 * secondary channel offset: above
		 * STA channel width: any
	VHT operation:
		 * channel width: 1 (80 MHz)
		 * center freq segment 1: 42
BSS aa:bb:cc:dd:ee:ff(on tr-c6dd71-0)
	freq: 5260
	signal: -81.00 dBm
	SSID:
	HT operation:
		 * primary channel: 52
		 * secondary channel offset: no secondary
BSS 02:11:22:33:44:55(on tr-c6dd71-0)
	freq: 5745
	signal: -40.00 dBm
	MESH ID: trellis
`

func TestParseScan(t *testing.T) {
	res := ParseScan(scanOut)
	if len(res) != 3 {
		t.Fatalf("got %d", len(res))
	}
	// Sorted strongest first.
	if !res[0].Mesh || res[0].Channel != 149 || res[0].SSID != "trellis" {
		t.Errorf("mesh entry wrong: %+v", res[0])
	}
	if res[1].BSSID != "11:22:33:44:55:66" || res[1].Channel != 36 || res[1].Width != 80 || res[1].Signal != -67 || res[1].SSID != "Neighbour" {
		t.Errorf("neighbour wrong: %+v", res[1])
	}
	if res[2].Width != 20 || res[2].Channel != 52 || res[2].SSID != "" {
		t.Errorf("hidden 20 MHz wrong: %+v", res[2])
	}
}

func TestHostapdEvents(t *testing.T) {
	ev := `{ "probe": {
	"address": "AA:BB:CC:00:00:01",
	"target": "ff:ff:ff:ff:ff:ff",
	"signal": -61,
	"freq": 5240
} }
{ "beacon-report": { "address": "aa:bb:cc:00:00:01", "op-class": 115, "channel": 48, "rcpi": 100, "rsni": 40, "bssid": "02:00:00:00:01:05" } }
{ "beacon-report": { "address": "aa:bb:cc:00:00:01", "rcpi": 255, "bssid": "02:00:00:00:01:06" } }
{ "probe": { "address": "not-a-mac", "signal": -50 } }
`
	hw := newHapdWatch()
	now := time.Now()
	parseEvents(strings.NewReader(ev), func(e hapdEvent) { hw.record("tr-x-0", e, now) })
	hs, bs := hw.snapshot(now.Add(5 * time.Second))
	if len(hs) != 1 || hs[0].MAC != "aa:bb:cc:00:00:01" || hs[0].Signal != -61 || hs[0].Freq != 5240 || hs[0].Age != 5 {
		t.Errorf("heard wrong: %+v", hs)
	}
	if len(bs) != 1 || bs[0].BSSID != "02:00:00:00:01:05" || bs[0].Signal != -60 {
		t.Errorf("beacons wrong: %+v", bs)
	}
	if hs, _ := hw.snapshot(now.Add(2 * time.Minute)); len(hs) != 0 {
		t.Errorf("heard entries should expire: %+v", hs)
	}
}

func TestNREntryValidation(t *testing.T) {
	good := NREntry{BSSID: "02:00:00:00:01:05", SSID: "home", NR: "020000000105ef0900007309060300"}
	if !good.Valid() {
		t.Error("valid entry rejected")
	}
	for _, e := range []NREntry{
		{BSSID: "02:00:00:00:01:05", SSID: "", NR: good.NR},
		{BSSID: "bad", SSID: "home", NR: good.NR},
		{BSSID: good.BSSID, SSID: "home", NR: "zz"},
	} {
		if e.Valid() {
			t.Errorf("invalid entry accepted: %+v", e)
		}
	}
}

func TestParsePower(t *testing.T) {
	phy := `	Band 1:
		Frequencies:
			* 2412.0 MHz [1] (30.0 dBm)
			* 2467.0 MHz [12] (disabled)
	Band 2:
		Frequencies:
			* 5180.0 MHz [36] (24.0 dBm)
			* 5260.0 MHz [52] (24.0 dBm) (radar detection)
			* 5745.0 MHz [149] (30.0 dBm)
`
	if got := parseIWMaxPower(phy, "2g"); got != 30 {
		t.Errorf("2g max %d", got)
	}
	if got := parseIWMaxPower(phy, "5g"); got != 30 {
		t.Errorf("5g max %d", got)
	}
	if m := reIWTx.FindStringSubmatch("\ttype AP\n\tchannel 1 (2412 MHz), width: 20 MHz, center1: 2412 MHz\n\ttxpower 23.00 dBm\n"); m == nil || m[1] != "23.00" {
		t.Errorf("txpower parse: %v", m)
	}
}

func TestSurveyDuringScan(t *testing.T) {
	before := []Survey{{Freq: 5180, InUse: true, Active: 9_000_000, Busy: 4_000_000, Rx: 1_000_000, Tx: 500_000}}
	after := []Survey{
		{Freq: 5180, InUse: true, Active: 9_002_000, Busy: 4_000_300, Rx: 1_000_100, Tx: 500_050},
		{Freq: 5200, Active: 110, Busy: 4},
	}
	got := SurveyDuringScan(before, after)
	if len(got) != 2 || got[0].Active != 2000 || got[0].Busy != 300 || got[0].Rx != 100 || got[0].Tx != 50 || got[1].Busy != 4 {
		t.Fatalf("%+v", got)
	}
	// Since boot that channel was 44% busy; during the scan 15%. The
	// planner now sees the 15%, as it sees the other channels' dwell.
	if b := float64(got[0].Busy) / float64(got[0].Active); b != 0.15 {
		t.Fatal(b)
	}
	// No earlier reading, a reset, or too short a window: left out.
	for _, b := range [][]Survey{nil, {{Freq: 5180, InUse: true, Active: 10_000_000}}, {{Freq: 5180, InUse: true, Active: 9_001_950}}} {
		if got := SurveyDuringScan(b, after); len(got) != 1 || got[0].Freq != 5200 {
			t.Fatalf("before %v: %+v", b, got)
		}
	}
}

func TestBeaconMode(t *testing.T) {
	for _, c := range []struct {
		rrm, mode int
		beacon    bool
	}{{0x72, BeaconPassive, true}, {0x62, BeaconActive, true}, {0x40, BeaconTable, true}, {0x02, 0, false}} {
		cs := ParseHostapdClients(fmt.Sprintf(`{"clients":{"02:00:00:00:00:01":{"rrm":[%d,0,0,0,0]}}}`, c.rrm))
		if got := cs["02:00:00:00:00:01"].Caps; got.Beacon != c.beacon || got.BeaconMode != c.mode {
			t.Errorf("rrm %#x: %+v", c.rrm, got)
		}
	}
	p := &Platform{}
	if p.BeaconRequest("wlan0", "02:00:00:00:00:01", 3, 115, 36, "x") == nil {
		t.Error("unknown measurement mode accepted")
	}
}
