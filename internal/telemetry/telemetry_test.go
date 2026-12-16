package telemetry

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func TestHistoryTiers(t *testing.T) {
	h := NewHistory()
	base := time.Unix(1_800_000_000, 0) // multiple of 60
	for i := 0; i < 6; i++ {
		h.Add(base.Add(time.Duration(i)*10*time.Second), map[string]float64{"cpu": float64(i * 10)})
	}
	now := base.Add(50 * time.Second)
	m, _ := h.Query("1h", now)
	p := m.Series["cpu"]
	if len(p) != 360 || p[359] != 50 || p[354] != 0 || !math.IsNaN(p[353]) {
		t.Fatalf("fine tier tail: %v", p[350:])
	}
	if m.Start+int64(359*m.Step) != now.Unix() {
		t.Fatalf("start %d", m.Start)
	}
	c, _ := h.Query("24h", now)
	if got := c.Series["cpu"][1439]; got != 25 {
		t.Fatalf("coarse average %v", got)
	}
	b, _ := json.Marshal(m.Series["cpu"][355:])
	if string(b) != "[10,20,30,40,50]" {
		t.Fatalf("json %s", b)
	}
	b, _ = json.Marshal(m.Series["cpu"][352:354])
	if string(b) != "[null,null]" {
		t.Fatalf("json %s", b)
	}
	if _, ok := h.Query("7d", now); ok {
		t.Fatal("unknown range accepted")
	}
	// A series not written for a whole span is dropped.
	h.Add(now.Add(2*time.Hour), map[string]float64{"mem": 1})
	if m, _ := h.Query("1h", now.Add(2*time.Hour)); m.Series["cpu"] != nil {
		t.Fatal("stale series kept")
	}
}

func TestDerive(t *testing.T) {
	prev := &platform.Status{
		CPUBusy: 100, CPUTotal: 1000, MemTotal: 1000, MemAvail: 400,
		Wired:   []string{"wan"},
		Ifaces:  []platform.IfaceRadio{{Ifname: "ap0", Role: "ap", Band: "5g", Clients: 1}, {Ifname: "tr-mesh", Role: "mesh"}},
		Clients: []platform.Client{{MAC: "a", Ifname: "ap0", TxBytes: 1000, RxBytes: 0, Connected: 10}},
		Counters: map[string]platform.Counter{
			"ap0": {Rx: 0, Tx: 0}, "tr-mesh": {Rx: 500, Tx: 500}, "wan": {Rx: 0, Tx: 0}, "lan1": {Rx: 0, Tx: 0},
		},
	}
	cur := &platform.Status{
		CPUBusy: 300, CPUTotal: 2000, MemTotal: 1000, MemAvail: 400,
		Wired:     []string{"wan"},
		Ifaces:    []platform.IfaceRadio{{Ifname: "ap0", Role: "ap", Band: "5g", Clients: 1}, {Ifname: "tr-mesh", Role: "mesh"}},
		Clients:   []platform.Client{{MAC: "a", Ifname: "ap0", TxBytes: 11000, RxBytes: 1000, Connected: 20}},
		Neighbors: []platform.Neighbor{{MAC: "AA:BB", TQ: 255, Signal: -69, TxRate: 864.6}},
		Counters: map[string]platform.Counter{
			"ap0": {Rx: 1250, Tx: 12500}, "tr-mesh": {Rx: 625, Tx: 1750}, "wan": {Rx: 125, Tx: 0}, "lan1": {Rx: 999, Tx: 0},
		},
	}
	v := Derive(prev, cur, 10*time.Second)
	want := map[string]float64{
		"cpu": 20, "mem": 60, "clients": 1, "clients.5g": 1,
		"ap.5g.rx": 1000, "ap.5g.tx": 10000, "mesh.tx": 1000,
		"wired.rx": 100, "link.aa:bb.tq": 255, "link.aa:bb.signal": -69, "link.aa:bb.rate": 864.6,
	}
	for k, w := range want {
		if v[k] != w {
			t.Errorf("%s = %v want %v", k, v[k], w)
		}
	}
	if v["mesh.rx"] != 100 {
		t.Errorf("mesh.rx %v", v["mesh.rx"])
	}
	// A counter that goes backwards (interface recreated) gives no rate.
	reset := *cur
	reset.Clients = nil
	reset.Counters = map[string]platform.Counter{"tr-mesh": {Rx: 1, Tx: 1}}
	if r := Derive(cur, &reset, 10*time.Second); r["mesh.rx"] != 0 || r["mesh.tx"] != 0 {
		if _, ok := r["mesh.rx"]; ok {
			t.Error("counter going backwards produced a rate")
		}
	}
	for k := range v {
		if strings.HasPrefix(k, "wired") && k != "wired.rx" && k != "wired.tx" {
			t.Errorf("unexpected %s", k)
		}
	}
	if v["wired.rx"] != 100 { // lan1 has no carrier and is not counted
		t.Errorf("wired includes port without carrier")
	}
	c := cur.Clients[0]
	if c.TxBps != 8000 || c.RxBps != 800 {
		t.Fatalf("client rates %+v", c)
	}
	if cur.CPUPct != 20 {
		t.Fatalf("cpu %v", cur.CPUPct)
	}
	// Without a previous sample there are no rates, and no NaN leaks out.
	first := Derive(nil, cur, 0)
	if _, ok := first["cpu"]; ok || math.IsNaN(cur.CPUPct) {
		t.Fatal("rates without previous sample")
	}
}
