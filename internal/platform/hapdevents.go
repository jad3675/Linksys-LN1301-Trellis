package platform

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Heard is a client this node's access points heard, from its probe
// requests: how strongly another node hears a client is what tells the
// steering engine where the client would be better off.
type Heard struct {
	MAC    string `json:"mac"`
	Ifname string `json:"ifname"`
	Freq   int    `json:"freq"`
	Signal int    `json:"signal"`
	Age    int    `json:"age"` // seconds since last heard
}

// BeaconSeen is one line of an 802.11k beacon report: what a client says
// it hears from a BSSID.
type BeaconSeen struct {
	MAC    string `json:"mac"`
	BSSID  string `json:"bssid"`
	Signal int    `json:"signal"` // dBm, from RCPI
	Age    int    `json:"age"`
}

const (
	heardTTL   = 90 * time.Second
	beaconTTL  = 5 * time.Minute
	maxHeard   = 400
	maxBeacons = 400
	// A subscription is renewed periodically: if hostapd restarts, the old
	// subscriber may stay attached to nothing without noticing.
	subscribeRenew = 15 * time.Minute
)

type heardRec struct {
	freq, signal int
	at           time.Time
}

type beaconRec struct {
	signal int
	at     time.Time
}

// hapdWatch keeps one `ubus subscribe` per access point running and folds
// the events into short-lived tables.
type hapdWatch struct {
	mu      sync.Mutex
	procs   map[string]context.CancelFunc
	heard   map[string]map[string]heardRec  // mac -> ifname
	beacons map[string]map[string]beaconRec // mac -> bssid
	start   func(ctx context.Context, ifname string, fn func(ev hapdEvent))
}

type hapdEvent struct {
	Type    string
	Address string `json:"address"`
	Signal  int    `json:"signal"`
	Freq    int    `json:"freq"`
	BSSID   string `json:"bssid"`
	RCPI    *int   `json:"rcpi"`
}

func newHapdWatch() *hapdWatch {
	w := &hapdWatch{procs: map[string]context.CancelFunc{}, heard: map[string]map[string]heardRec{}, beacons: map[string]map[string]beaconRec{}}
	w.start = subscribeLoop
	return w
}

// ensure runs subscribers for exactly these interfaces.
func (w *hapdWatch) ensure(ifnames []string) {
	want := map[string]bool{}
	for _, n := range ifnames {
		want[n] = true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for n, cancel := range w.procs {
		if !want[n] {
			cancel()
			delete(w.procs, n)
		}
	}
	for n := range want {
		if _, ok := w.procs[n]; ok {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		w.procs[n] = cancel
		ifname := n
		go w.start(ctx, ifname, func(ev hapdEvent) { w.record(ifname, ev, time.Now()) })
	}
}

func (w *hapdWatch) record(ifname string, ev hapdEvent, now time.Time) {
	mac := strings.ToLower(ev.Address)
	if !reMAC.MatchString(mac) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch ev.Type {
	case "probe", "auth", "assoc":
		if ev.Signal >= 0 || ev.Signal < -110 {
			return
		}
		m := w.heard[mac]
		if m == nil {
			if len(w.heard) >= maxHeard {
				w.pruneLocked(now, true)
			}
			m = map[string]heardRec{}
			w.heard[mac] = m
		}
		m[ifname] = heardRec{freq: ev.Freq, signal: ev.Signal, at: now}
	case "beacon-report":
		bssid := strings.ToLower(ev.BSSID)
		if ev.RCPI == nil || *ev.RCPI > 220 || !reMAC.MatchString(bssid) {
			return // 255 means "not measured"
		}
		m := w.beacons[mac]
		if m == nil {
			if len(w.beacons) >= maxBeacons {
				w.pruneLocked(now, true)
			}
			m = map[string]beaconRec{}
			w.beacons[mac] = m
		}
		// RCPI is 0..220 in half-dB steps from -110 dBm.
		m[bssid] = beaconRec{signal: *ev.RCPI/2 - 110, at: now}
	}
}

// pruneLocked drops expired entries; hard also drops the oldest half when
// the tables are full of chatter from passing devices.
func (w *hapdWatch) pruneLocked(now time.Time, hard bool) {
	for mac, m := range w.heard {
		for k, r := range m {
			if now.Sub(r.at) > heardTTL {
				delete(m, k)
			}
		}
		if len(m) == 0 {
			delete(w.heard, mac)
		}
	}
	for mac, m := range w.beacons {
		for k, r := range m {
			if now.Sub(r.at) > beaconTTL {
				delete(m, k)
			}
		}
		if len(m) == 0 {
			delete(w.beacons, mac)
		}
	}
	if hard && len(w.heard) >= maxHeard {
		type e struct {
			mac string
			at  time.Time
		}
		var all []e
		for mac, m := range w.heard {
			var last time.Time
			for _, r := range m {
				if r.at.After(last) {
					last = r.at
				}
			}
			all = append(all, e{mac, last})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
		for _, x := range all[:len(all)/2] {
			delete(w.heard, x.mac)
		}
	}
	if hard && len(w.beacons) >= maxBeacons {
		for mac := range w.beacons {
			delete(w.beacons, mac)
			if len(w.beacons) < maxBeacons/2 {
				break
			}
		}
	}
}

func (w *hapdWatch) snapshot(now time.Time) ([]Heard, []BeaconSeen) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pruneLocked(now, false)
	var hs []Heard
	for mac, m := range w.heard {
		for ifn, r := range m {
			hs = append(hs, Heard{MAC: mac, Ifname: ifn, Freq: r.freq, Signal: r.signal, Age: int(now.Sub(r.at).Seconds())})
		}
	}
	var bs []BeaconSeen
	for mac, m := range w.beacons {
		for bssid, r := range m {
			bs = append(bs, BeaconSeen{MAC: mac, BSSID: bssid, Signal: r.signal, Age: int(now.Sub(r.at).Seconds())})
		}
	}
	sort.Slice(hs, func(i, j int) bool { return hs[i].MAC+hs[i].Ifname < hs[j].MAC+hs[j].Ifname })
	sort.Slice(bs, func(i, j int) bool { return bs[i].MAC+bs[i].BSSID < bs[j].MAC+bs[j].BSSID })
	return hs, bs
}

// parseEvents reads `ubus subscribe` output: one JSON object per event,
// keyed by the event type.
func parseEvents(r io.Reader, fn func(hapdEvent)) {
	dec := json.NewDecoder(bufio.NewReader(r))
	for {
		var m map[string]json.RawMessage
		if err := dec.Decode(&m); err != nil {
			return
		}
		for typ, raw := range m {
			var ev hapdEvent
			if json.Unmarshal(raw, &ev) == nil {
				ev.Type = typ
				fn(ev)
			}
		}
	}
}

func subscribeLoop(ctx context.Context, ifname string, fn func(hapdEvent)) {
	for ctx.Err() == nil {
		rctx, cancel := context.WithTimeout(ctx, subscribeRenew)
		cmd := exec.CommandContext(rctx, "ubus", "subscribe", "hostapd."+ifname)
		out, err := cmd.StdoutPipe()
		if err == nil && cmd.Start() == nil {
			parseEvents(out, fn)
			_ = cmd.Wait()
		}
		cancel()
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}
