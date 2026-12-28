package wifi

import (
	"sort"
	"strings"
	"time"
)

// Steering modes (config.SteerOff etc.).
const (
	ModeOff     = "off"
	ModeObserve = "observe"
	ModeOn      = "on"
)

// AP is one access point interface somewhere in the cluster.
type AP struct {
	Node    string
	Ifname  string
	BSSID   string
	SSID    string
	Band    string
	Channel int
	NR      string // hex neighbour report element; empty when unknown
}

// Client is an associated Wi-Fi station.
type Client struct {
	MAC       string
	Node      string
	Ifname    string
	Band      string
	SSID      string
	Signal    int
	Connected int64   // seconds
	Bps       float64 // current traffic both ways, bits/s
	BTM       bool    // supports 802.11v transition requests
	Beacon    bool    // supports 802.11k beacon reports
	Measure   int     // the beacon measurement mode it supports
	VHT       bool    // VHT is 5 GHz only, so this proves 5 GHz support
}

// Hearing is a client heard (probing) by an access point.
type Hearing struct {
	MAC    string
	Node   string
	Ifname string
	Band   string
	Signal int
	Age    int // seconds
}

// Report is what a client says it hears from a BSSID.
type Report struct {
	MAC    string
	BSSID  string
	Signal int
	Age    int
}

// Snapshot is the cluster's radio picture at one moment.
type Snapshot struct {
	At      time.Time
	APs     []AP
	Clients []Client
	Heard   []Hearing
	Reports []Report
}

// Settings tune the engine.
type Settings struct {
	Mode   string
	Band   bool
	Sticky int // dBm
	Gain   int // dB
	// NoMeasure: send clients nothing at all, not even beacon report
	// requests. Decisions are still worked out and shown (hands off).
	NoMeasure bool
}

// Command kinds.
const (
	CmdTransition = "transition"
	CmdBeacon     = "beacon"
)

// Command is something a node must ask of a client.
type Command struct {
	Node    string    `json:"node"`
	Ifname  string    `json:"ifname"`
	Kind    string    `json:"kind"`
	MAC     string    `json:"mac"`
	NRs     []string  `json:"nrs,omitempty"`      // transition candidates, best first
	OpClass int       `json:"op_class,omitempty"` // beacon request
	Channel int       `json:"channel,omitempty"`
	Measure int       `json:"measure,omitempty"` // beacon measurement mode; 0 passive
	SSID    string    `json:"ssid,omitempty"`
	Expires time.Time `json:"expires"`
}

// Attempt kinds and outcomes.
const (
	KindRoam = "roam" // to a better node, same band
	KindBand = "band" // to 5 GHz on the same node

	OutPending   = "pending"
	OutMoved     = "moved"     // went where it was asked
	OutElsewhere = "elsewhere" // moved, but not to the suggested node
	OutStayed    = "stayed"    // ignored the request
	OutObserved  = "observed"  // observe mode: would have asked
	OutLeft      = "left"      // disconnected
)

// Attempt records one steering decision.
type Attempt struct {
	At       time.Time `json:"at"`
	MAC      string    `json:"mac"`
	Kind     string    `json:"kind"`
	FromNode string    `json:"from_node"`
	FromBand string    `json:"from_band"`
	ToNode   string    `json:"to_node"`
	ToBand   string    `json:"to_band"`
	ToBSSID  string    `json:"to_bssid"`
	Signal   int       `json:"signal"` // at the time, dBm
	Expected int       `json:"expected"`
	Sent     bool      `json:"sent"`
	Outcome  string    `json:"outcome"`
	Done     time.Time `json:"done,omitempty"`
}

// SignalSample is one point of a client's signal history.
type SignalSample struct {
	At     time.Time `json:"at"`
	Node   string    `json:"node"`
	Band   string    `json:"band"`
	Signal int       `json:"signal"`
}

// Tuning. Most of these follow what OpenWrt's usteer learned the hard way:
// act on sustained conditions, never on one sample, leave busy clients
// alone and back off from clients that ignore requests.
const (
	persistRoam   = 30 * time.Second
	persistBand   = 60 * time.Second
	stickyFor     = 2 * time.Minute // before a client is flagged
	minConnected  = 30              // seconds associated before acting
	busyBps       = 2e6             // above this the client is left alone
	resolveAfter  = 20 * time.Second
	backoffFirst  = 2 * time.Minute
	backoffMax    = time.Hour
	observeEvery  = 10 * time.Minute
	refuseLimit   = 3
	wontSteerFor  = 24 * time.Hour
	beaconEvery   = time.Minute
	beaconMax     = time.Hour // between requests to a client that never answers
	reportFresh   = 120       // seconds
	heardFresh    = 60
	cmdTTL        = 60 * time.Second
	bandStrong    = -60 // a 2.4 GHz client this strong is wasted there
	bandTarget    = -70
	bandRest      = time.Hour        // after a band move, before another
	roamBack      = 30 * time.Minute // after a move, not sent back to the node it left
	keepSignals   = 360
	signalEvery   = time.Minute
	keepAttempts  = 300
	forgetClients = 24 * time.Hour
)

type track struct {
	seen        time.Time
	stickySince time.Time
	roamSince   time.Time // a better node has been known since
	bandSince   time.Time
	beaconAt    time.Time     // last asked for a beacon report
	beaconWait  time.Duration // before asking again; grows while it stays silent
	reportAt    time.Time     // last beacon report received from it
	nextTry     time.Time
	backoff     time.Duration
	refusals    int
	wontUntil   time.Time
	bandRestTil time.Time
	movedFrom   string    // node a request moved it away from
	movedAt     time.Time //
	pending     *Attempt
	signals     []SignalSample
	last        Client
	target      *Target
}

// Target is where the engine thinks a client would be better off.
type Target struct {
	Node  string `json:"node"`
	Band  string `json:"band"`
	BSSID string `json:"bssid"`
	// Signal is the estimate on the same footing as the client's signal at
	// its current node (what that node hears): its current signal plus the
	// difference the evidence shows.
	Signal int    `json:"signal"` // dBm
	Source string `json:"source"` // "report" (the client said) or "probe" (we heard it)
}

// Engine holds per-client steering state. It is not safe for concurrent
// use; the caller serialises.
type Engine struct {
	clients  map[string]*track
	attempts []Attempt
}

// NewEngine returns an empty engine.
func NewEngine() *Engine { return &Engine{clients: map[string]*track{}} }

func (e *Engine) record(a Attempt) {
	e.attempts = append(e.attempts, a)
	if len(e.attempts) > keepAttempts {
		e.attempts = e.attempts[len(e.attempts)-keepAttempts:]
	}
}

func (e *Engine) finish(t *track, outcome string, now time.Time) {
	p := t.pending
	t.pending = nil
	for i := len(e.attempts) - 1; i >= 0; i-- {
		a := &e.attempts[i]
		if a.MAC == p.MAC && a.At.Equal(p.At) {
			a.Outcome, a.Done = outcome, now
			break
		}
	}
	switch outcome {
	case OutMoved, OutElsewhere:
		t.refusals, t.backoff = 0, 0
		t.nextTry = now.Add(backoffFirst)
		t.movedFrom, t.movedAt = p.FromNode, now
		if p.Kind == KindBand {
			t.bandRestTil = now.Add(bandRest)
		}
	case OutStayed:
		t.refusals++
		if t.backoff == 0 {
			t.backoff = backoffFirst
		} else if t.backoff *= 2; t.backoff > backoffMax {
			t.backoff = backoffMax
		}
		t.nextTry = now.Add(t.backoff)
		if t.refusals >= refuseLimit {
			t.wontUntil = now.Add(wontSteerFor)
			t.refusals = 0
		}
	}
}

// Step looks at a snapshot and returns the requests to send. In observe
// mode it still asks clients for beacon reports (a harmless measurement)
// but never asks one to move.
func (e *Engine) Step(s Snapshot, set Settings) []Command {
	now := s.At
	if set.Sticky == 0 {
		set.Sticky = -75
	}
	if set.Gain == 0 {
		set.Gain = 8
	}
	apsBySSID := map[string][]AP{}
	apAt := map[string]AP{} // node|ifname
	for _, ap := range s.APs {
		apsBySSID[ap.SSID] = append(apsBySSID[ap.SSID], ap)
		apAt[ap.Node+"|"+ap.Ifname] = ap
	}
	heard := map[string][]Hearing{}
	for _, h := range s.Heard {
		if h.Age <= heardFresh {
			heard[h.MAC] = append(heard[h.MAC], h)
		}
	}
	reports := map[string]map[string]int{}
	reportAt := map[string]time.Time{}
	for _, r := range s.Reports {
		if at := now.Add(-time.Duration(r.Age) * time.Second); at.After(reportAt[r.MAC]) {
			reportAt[r.MAC] = at
		}
		if r.Age <= reportFresh {
			if reports[r.MAC] == nil {
				reports[r.MAC] = map[string]int{}
			}
			reports[r.MAC][r.BSSID] = r.Signal
		}
	}

	var cmds []Command
	present := map[string]bool{}
	for _, c := range s.Clients {
		mac := strings.ToLower(c.MAC)
		present[mac] = true
		t := e.clients[mac]
		if t == nil {
			t = &track{}
			e.clients[mac] = t
		}
		t.seen, t.last = now, c
		if at := reportAt[mac]; at.After(t.reportAt) {
			t.reportAt = at
			t.beaconWait = beaconEvery // it answers
		}
		if n := len(t.signals); n == 0 || now.Sub(t.signals[n-1].At) >= signalEvery || t.signals[n-1].Node != c.Node || t.signals[n-1].Band != c.Band {
			t.signals = append(t.signals, SignalSample{At: now, Node: c.Node, Band: c.Band, Signal: c.Signal})
			if len(t.signals) > keepSignals {
				t.signals = t.signals[len(t.signals)-keepSignals:]
			}
		}

		// Resolve an outstanding request.
		if p := t.pending; p != nil {
			switch {
			case c.Node == p.ToNode && c.Band == p.ToBand:
				e.finish(t, OutMoved, now)
			case c.Node != p.FromNode || c.Band != p.FromBand:
				e.finish(t, OutElsewhere, now)
			case now.Sub(p.At) >= resolveAfter:
				e.finish(t, OutStayed, now)
			}
		}

		src, ok := apAt[c.Node+"|"+c.Ifname]
		if !ok || c.Signal == 0 {
			t.stickySince, t.roamSince, t.bandSince, t.target = time.Time{}, time.Time{}, time.Time{}, nil
			continue
		}
		sticky := c.Signal <= set.Sticky
		if sticky {
			if t.stickySince.IsZero() {
				t.stickySince = now
			}
		} else {
			t.stickySince = time.Time{}
		}

		// Where else could this client be? Every estimate is a difference
		// measured one way, added to the client's signal here, so nothing
		// compares what a node hears with what a client hears (nodes
		// transmit several dB stronger than phones). From the client's
		// beacon report: the other node against this one, both as the
		// client heard them, used only when it reported both. Otherwise from
		// probes: the other node hearing the client against this node
		// hearing it.
		curRep, haveCur := reports[mac][src.BSSID]
		est := func(ap AP) (int, string, bool) {
			if v, ok := reports[mac][ap.BSSID]; ok && haveCur {
				return c.Signal + v - curRep, "report", true
			}
			for _, h := range heard[mac] {
				if h.Node == ap.Node && h.Band == ap.Band {
					return h.Signal, "probe", true
				}
			}
			return 0, "", false
		}
		var best *Target
		var bestAP AP
		var others []AP
		for _, ap := range apsBySSID[src.SSID] {
			if ap.Node == src.Node || ap.Band != src.Band {
				continue
			}
			others = append(others, ap)
			if v, how, ok := est(ap); ok && (best == nil || v > best.Signal) {
				best = &Target{Node: ap.Node, Band: ap.Band, BSSID: ap.BSSID, Signal: v, Source: how}
				bestAP = ap
			}
		}
		// Not straight back to the node a request just moved it from.
		back := best != nil && best.Node == t.movedFrom && now.Sub(t.movedAt) < roamBack
		roamOK := sticky && best != nil && !back && best.Signal >= c.Signal+set.Gain && best.Signal > set.Sticky+2 && bestAP.NR != ""
		if roamOK {
			t.target = best
			if t.roamSince.IsZero() {
				t.roamSince = now
			}
		} else {
			t.target, t.roamSince = nil, time.Time{}
			if sticky && best != nil && best.Signal > c.Signal {
				t.target = best // shown, not acted on
			}
		}

		// Ask a sticky client what it hears, when we lack a fresh view of the
		// other nodes. One request per channel in use by candidates, plus
		// its own channel, so the report has this node to compare with.
		if sticky && c.Beacon && set.Mode != ModeOff && !set.NoMeasure && now.Sub(t.beaconAt) >= t.beaconWait && (best == nil || best.Source != "report") && len(others) > 0 {
			// Some clients advertise beacon reports and never send one: ask
			// those less and less often. Any report resets it. (Ages are
			// whole seconds, hence the slack.)
			switch {
			case t.beaconWait == 0 || t.reportAt.After(t.beaconAt.Add(-2*time.Second)):
				t.beaconWait = beaconEvery
			default:
				t.beaconWait = min(2*t.beaconWait, beaconMax)
			}
			t.beaconAt = now
			chs := map[int]bool{}
			if !haveCur && src.Channel > 0 {
				chs[src.Channel] = true
				cmds = append(cmds, Command{Node: c.Node, Ifname: c.Ifname, Kind: CmdBeacon, MAC: mac, Measure: c.Measure,
					OpClass: OpClass(src.Band, src.Channel), Channel: src.Channel, SSID: src.SSID, Expires: now.Add(cmdTTL)})
			}
			for _, ap := range others {
				if ap.Channel > 0 && !chs[ap.Channel] {
					chs[ap.Channel] = true
					cmds = append(cmds, Command{Node: c.Node, Ifname: c.Ifname, Kind: CmdBeacon, MAC: mac, Measure: c.Measure,
						OpClass: OpClass(ap.Band, ap.Channel), Channel: ap.Channel, SSID: src.SSID, Expires: now.Add(cmdTTL)})
				}
			}
		}

		if set.Mode == ModeOff || t.pending != nil || now.Before(t.nextTry) || now.Before(t.wontUntil) ||
			c.Connected < minConnected || c.Bps > busyBps || !c.BTM {
			continue
		}

		// Roam to a better node.
		if roamOK && now.Sub(t.roamSince) >= persistRoam {
			nrs := []string{bestAP.NR}
			for _, ap := range others {
				if ap.BSSID != bestAP.BSSID && ap.NR != "" {
					if v, _, ok := est(ap); ok && v >= c.Signal+set.Gain {
						nrs = append(nrs, ap.NR)
					}
				}
			}
			cmds = append(cmds, e.attempt(t, set, Attempt{At: now, MAC: mac, Kind: KindRoam, FromNode: c.Node, FromBand: c.Band,
				ToNode: best.Node, ToBand: best.Band, ToBSSID: best.BSSID, Signal: c.Signal, Expected: best.Signal}, c, nrs)...)
			continue
		}

		// Band steering: a strong 2.4 GHz client with a same-SSID 5 GHz
		// access point on this node and evidence it can use 5 GHz.
		if !set.Band || c.Band != Band2G || c.Signal < bandStrong || now.Before(t.bandRestTil) {
			t.bandSince = time.Time{}
			continue
		}
		var five *AP
		for _, ap := range apsBySSID[src.SSID] {
			if ap.Node == c.Node && ap.Band == Band5G && ap.NR != "" {
				a := ap
				five = &a
				break
			}
		}
		if five == nil {
			t.bandSince = time.Time{}
			continue
		}
		v, _, ok := est(*five)
		if !ok && c.VHT {
			v, ok = c.Signal-10, true // 5 GHz fades faster through walls
		}
		if !ok || v < bandTarget {
			t.bandSince = time.Time{}
			continue
		}
		if t.bandSince.IsZero() {
			t.bandSince = now
		}
		if now.Sub(t.bandSince) < persistBand {
			continue
		}
		t.bandSince = time.Time{}
		cmds = append(cmds, e.attempt(t, set, Attempt{At: now, MAC: mac, Kind: KindBand, FromNode: c.Node, FromBand: c.Band,
			ToNode: five.Node, ToBand: Band5G, ToBSSID: five.BSSID, Signal: c.Signal, Expected: v}, c, []string{five.NR})...)
	}

	// Clients that disappeared.
	for mac, t := range e.clients {
		if present[mac] {
			continue
		}
		if t.pending != nil && now.Sub(t.pending.At) >= resolveAfter {
			e.finish(t, OutLeft, now)
		}
		t.stickySince, t.roamSince, t.bandSince, t.target = time.Time{}, time.Time{}, time.Time{}, nil
		if now.Sub(t.seen) > forgetClients {
			delete(e.clients, mac)
		}
	}
	return cmds
}

func (e *Engine) attempt(t *track, set Settings, a Attempt, c Client, nrs []string) []Command {
	if set.Mode != ModeOn {
		a.Outcome = OutObserved
		e.record(a)
		t.nextTry = a.At.Add(observeEvery)
		if a.Kind == KindRoam {
			t.roamSince = time.Time{}
		}
		return nil
	}
	a.Sent, a.Outcome = true, OutPending
	e.record(a)
	p := a
	t.pending = &p
	t.roamSince = time.Time{}
	return []Command{{Node: c.Node, Ifname: c.Ifname, Kind: CmdTransition, MAC: a.MAC, NRs: nrs, Expires: a.At.Add(cmdTTL)}}
}

// ClientState is the engine's view of one client, for the UI.
type ClientState struct {
	Sticky    bool           `json:"sticky"`
	Since     time.Time      `json:"sticky_since,omitempty"`
	Target    *Target        `json:"target,omitempty"`
	WontSteer bool           `json:"wont_steer,omitempty"` // ignored repeated requests
	Steerable bool           `json:"steerable"`            // supports 802.11v
	Asked     int            `json:"asked"`                // requests sent (or that observe mode would have sent)
	Moved     int            `json:"moved"`
	Attempts  []Attempt      `json:"attempts,omitempty"` // newest first
	Signals   []SignalSample `json:"signals,omitempty"`
}

// State returns one client's state; full adds history.
func (e *Engine) State(mac string, now time.Time, full bool) (ClientState, bool) {
	mac = strings.ToLower(mac)
	t := e.clients[mac]
	if t == nil {
		return ClientState{}, false
	}
	cs := ClientState{
		Sticky:    !t.stickySince.IsZero() && now.Sub(t.stickySince) >= stickyFor,
		Target:    t.target,
		WontSteer: now.Before(t.wontUntil),
		Steerable: t.last.BTM,
	}
	if cs.Sticky {
		cs.Since = t.stickySince
	}
	for i := len(e.attempts) - 1; i >= 0; i-- {
		a := e.attempts[i]
		if a.MAC != mac {
			continue
		}
		cs.Asked++
		if a.Outcome == OutMoved || a.Outcome == OutElsewhere {
			cs.Moved++
		}
		if full {
			cs.Attempts = append(cs.Attempts, a)
		}
	}
	if full {
		cs.Signals = append([]SignalSample(nil), t.signals...)
	}
	return cs, true
}

// Attempts returns recent decisions, newest first.
func (e *Engine) Attempts(limit int) []Attempt {
	var out []Attempt
	for i := len(e.attempts) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, e.attempts[i])
	}
	return out
}

// Stats summarises the last day.
type Stats struct {
	Asked     int `json:"asked"`
	Moved     int `json:"moved"`
	Stayed    int `json:"stayed"`
	Observed  int `json:"observed"`
	Sticky    int `json:"sticky"`
	WontSteer int `json:"wont_steer"`
}

// Summary counts decisions in the last 24 hours and current sticky clients.
func (e *Engine) Summary(now time.Time) Stats {
	var st Stats
	for _, a := range e.attempts {
		if now.Sub(a.At) > 24*time.Hour {
			continue
		}
		switch a.Outcome {
		case OutObserved:
			st.Observed++
		case OutMoved, OutElsewhere:
			st.Asked++
			st.Moved++
		case OutStayed:
			st.Asked++
			st.Stayed++
		case OutPending, OutLeft:
			st.Asked++
		}
	}
	macs := make([]string, 0, len(e.clients))
	for m := range e.clients {
		macs = append(macs, m)
	}
	sort.Strings(macs)
	for _, m := range macs {
		if cs, _ := e.State(m, now, false); cs.Sticky {
			st.Sticky++
		}
		if now.Before(e.clients[m].wontUntil) {
			st.WontSteer++
		}
	}
	return st
}
