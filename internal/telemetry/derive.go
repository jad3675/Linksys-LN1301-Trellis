package telemetry

import (
	"math"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// delta returns the per-second rate of a counter, or NaN when the counter
// went backwards (interface recreated, driver reset).
func delta(prev, cur uint64, dt float64) float64 {
	if cur < prev || dt <= 0 {
		return math.NaN()
	}
	return float64(cur-prev) / dt
}

// Derive fills the derived fields of cur from prev (which may be nil) and
// returns the values to record in the history. Byte rates are in bits/s.
//
// Series names:
//
//	cpu, mem, load            percent used, percent used, 1-min load
//	clients, clients.<band>   associated Wi-Fi stations
//	clients.wired             wired clients seen in the last 5 minutes
//	ap.<band>.rx/.tx          client traffic per band (rx = from clients)
//	mesh.rx/.tx               backhaul radio traffic
//	wired.rx/.tx              all wired ports with carrier
//	link.<mac>.tq/.tput/.signal/.rate   per mesh neighbour (tput: BATMAN_V estimate)
//	air.<band>.busy/.other    client radio airtime, percent
//	air.mesh.busy/.other      backhaul radio airtime, percent
func Derive(prev, cur *platform.Status, dt time.Duration) map[string]float64 {
	sec := dt.Seconds()
	v := map[string]float64{}
	if cur.MemTotal > 0 {
		v["mem"] = 100 * float64(cur.MemTotal-cur.MemAvail) / float64(cur.MemTotal)
	}
	v["load"] = cur.Load[0]
	cur.CPUPct = math.NaN()
	if prev != nil && cur.CPUTotal > prev.CPUTotal && cur.CPUBusy >= prev.CPUBusy {
		cur.CPUPct = 100 * float64(cur.CPUBusy-prev.CPUBusy) / float64(cur.CPUTotal-prev.CPUTotal)
		v["cpu"] = cur.CPUPct
	}
	if math.IsNaN(cur.CPUPct) {
		cur.CPUPct = 0
	}

	// Per-client rates: matched by MAC and interface; a roam or reconnect
	// restarts the counters and gives no rate for one sample.
	if prev != nil {
		type key struct{ mac, ifn string }
		old := map[key]platform.Client{}
		for _, c := range prev.Clients {
			old[key{c.MAC, c.Ifname}] = c
		}
		for i := range cur.Clients {
			c := &cur.Clients[i]
			if o, ok := old[key{c.MAC, c.Ifname}]; ok && c.Connected >= o.Connected {
				if r := delta(o.TxBytes, c.TxBytes, sec); !math.IsNaN(r) {
					c.TxBps = 8 * r
				}
				if r := delta(o.RxBytes, c.RxBytes, sec); !math.IsNaN(r) {
					c.RxBps = 8 * r
				}
			}
		}
	}

	wifi, wiredN := 0, 0
	for _, c := range cur.Clients {
		switch {
		case !c.Wired:
			wifi++
		case !c.Idle:
			wiredN++
		}
	}
	v["clients"] = float64(wifi)
	v["clients.wired"] = float64(wiredN)
	bandOf := map[string]string{}
	for _, ir := range cur.Ifaces {
		if ir.Role == "ap" && ir.Band != "" {
			bandOf[ir.Ifname] = ir.Band
			if _, ok := v["clients."+ir.Band]; !ok {
				v["clients."+ir.Band] = 0
			}
			v["clients."+ir.Band] += float64(ir.Clients)
		}
	}

	cur.Rates = map[string]platform.Rate{}
	wired := map[string]bool{}
	for _, w := range cur.Wired {
		wired[w] = true
	}
	acc := map[string]*platform.Rate{}
	addTo := func(k string, r platform.Rate) {
		a := acc[k]
		if a == nil {
			a = &platform.Rate{}
			acc[k] = a
		}
		a.RxBps += r.RxBps
		a.TxBps += r.TxBps
	}
	if prev != nil {
		for dev, c := range cur.Counters {
			o, ok := prev.Counters[dev]
			if !ok {
				continue
			}
			rx, tx := delta(o.Rx, c.Rx, sec), delta(o.Tx, c.Tx, sec)
			if math.IsNaN(rx) || math.IsNaN(tx) {
				continue
			}
			r := platform.Rate{RxBps: 8 * rx, TxBps: 8 * tx}
			cur.Rates[dev] = r
			switch {
			case bandOf[dev] != "":
				addTo("ap."+bandOf[dev], r)
			case dev == meshIfname(cur):
				addTo("mesh", r)
			case wired[dev]:
				addTo("wired", r)
			}
		}
	}
	for k, r := range acc {
		v[k+".rx"] = r.RxBps
		v[k+".tx"] = r.TxBps
	}

	// Airtime: several SSIDs on one radio share its counters, so each radio
	// is recorded once, under the first interface seen for it.
	if prev != nil {
		old := map[string]*platform.Air{}
		for _, ir := range prev.Ifaces {
			if ir.Air != nil {
				old[ir.Ifname] = ir.Air
			}
		}
		done := map[string]bool{}
		for i := range cur.Ifaces {
			ir := &cur.Ifaces[i]
			o := old[ir.Ifname]
			if ir.Air == nil || o == nil {
				continue
			}
			u, ok := Utilisation(o, ir.Air)
			if !ok {
				continue
			}
			ir.Util = &u
			key := ir.Band
			if ir.Role == "mesh" {
				key = "mesh"
			}
			if key == "" || done[key] {
				continue
			}
			done[key] = true
			v["air."+key+".busy"] = u.Busy
			v["air."+key+".other"] = u.Other
		}
	}

	for _, n := range cur.Neighbors {
		k := "link." + strings.ToLower(n.MAC)
		if n.TQ > 0 {
			v[k+".tq"] = float64(n.TQ)
		}
		if n.Throughput > 0 { // BATMAN_V's estimate, Mbit/s
			v[k+".tput"] = n.Throughput
		}
		if n.Signal != 0 {
			v[k+".signal"] = float64(n.Signal)
		}
		// Only while the link carries traffic: a held rate drawn as a flat
		// line through idle hours would look like a measurement.
		if n.TxRate > 0 && !n.Idle {
			v[k+".rate"] = n.TxRate
		}
	}
	return v
}

// Utilisation compares two readings of a radio's channel counters. It fails
// when the channel changed or the counters went backwards (radio restart).
func Utilisation(prev, cur *platform.Air) (platform.Util, bool) {
	if prev.Freq != cur.Freq || cur.Active <= prev.Active || cur.Busy < prev.Busy || cur.Rx < prev.Rx || cur.Tx < prev.Tx {
		return platform.Util{}, false
	}
	act := float64(cur.Active - prev.Active)
	busy := math.Min(100, 100*float64(cur.Busy-prev.Busy)/act)
	self := math.Min(busy, 100*float64(cur.Rx-prev.Rx+cur.Tx-prev.Tx)/act)
	tx := math.Min(self, 100*float64(cur.Tx-prev.Tx)/act)
	r := func(x float64) float64 { return math.Round(x*10) / 10 }
	return platform.Util{Busy: r(busy), Self: r(self), Other: r(busy - self), Tx: r(tx)}, true
}

func meshIfname(st *platform.Status) string {
	for _, ir := range st.Ifaces {
		if ir.Role == "mesh" {
			return ir.Ifname
		}
	}
	return ""
}
