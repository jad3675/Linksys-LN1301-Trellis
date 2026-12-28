package node

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/alerts"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/render"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/telemetry"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/wifi"
)

// Errors from the telemetry views.
var (
	ErrNoHistory   = errors.New("history is not being recorded on this node")
	ErrBadRange    = errors.New("range must be 1h or 24h")
	ErrUnreachable = errors.New("node is not reachable")
)

// Event kinds. These are also the SNMP notifications.
const (
	EvNodeDown          = "node_down"
	EvNodeUp            = "node_up"
	EvBackhaulDegraded  = "backhaul_degraded"
	EvBackhaulRecovered = "backhaul_recovered"
	EvNodeJoined        = "node_joined"
	EvNodeRemoved       = "node_removed"
	EvPrimaryChanged    = "primary_changed"
)

// Event is something an operator wants to hear about.
type Event struct {
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	Node     string    `json:"node,omitempty"`
	NodeName string    `json:"node_name,omitempty"`
	Peer     string    `json:"peer,omitempty"` // the other end of a backhaul link
	PeerName string    `json:"peer_name,omitempty"`
	Detail   string    `json:"detail,omitempty"`
}

// RoamEvent records a client moving between nodes.
type RoamEvent struct {
	At       time.Time `json:"at"`
	MAC      string    `json:"mac"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	FromName string    `json:"from_name,omitempty"`
	ToName   string    `json:"to_name,omitempty"`
}

const (
	maxEvents = 200
	maxRoams  = 200
	clientTTL = 24 * time.Hour
)

type clientTrack struct {
	node  string
	assoc time.Time // when the current association started
	seen  time.Time
}

type hostInfo struct {
	ip, hostname string
	seen         time.Time
}

type linkHealth struct {
	bad     bool
	pending time.Time // when the opposite condition was first seen
	detail  string
	// Recent samples per direction (node id -> samples of its view of the
	// peer). Judged by their median, so one stray reading neither raises
	// nor clears an alert.
	samples map[string][]linkSample
	// uses is whether a route went over the link, in either direction, at
	// each look over the persistence window; usedAt is when one last did so
	// steadily (see sustainedUse). A weak link nothing routes over hurts
	// nobody: it raises no alert, and one raised earlier clears.
	uses   []useSample
	usedAt time.Time
	nodes  [2]string
	raised [2]string // the ends as the degraded event named them
	idle   string    // why it would be degraded, while unused
}

type useSample struct {
	at   time.Time
	used bool
}

// sustainedUse reports whether routes went over the link in most of the
// samples, over at least half the window. One sighting is not use: batman-adv
// moves a route to a worse next hop for a second or so when it misses several
// announcements in a row from the best one, and moves it back with the next.
func sustainedUse(us []useSample, window time.Duration) bool {
	if len(us) == 0 || us[len(us)-1].at.Sub(us[0].at) < window/2 {
		return false
	}
	n := 0
	for _, u := range us {
		if u.used {
			n++
		}
	}
	return 2*n > len(us)
}

type linkSample struct {
	at     time.Time
	signal int
	tq     int
}

// Hysteresis: a degraded link must be this much better than the threshold
// before it counts as recovered. A link sitting on the threshold otherwise
// raises and clears alerts all day.
const (
	signalRecoverMargin = 3  // dB
	tqRecoverMargin     = 10 // of 255
)

// routesVia reports whether any of the node's best routes go through the
// neighbour. Worked out from the routes rather than Neighbor.Routed, which
// nodes before 0.10.2 do not set.
func routesVia(st *platform.Status, mac string) bool {
	for _, r := range st.Routes {
		if strings.EqualFold(r.Via, mac) {
			return true
		}
	}
	return false
}

// medianNonZero is the median of the non-zero values, 0 if none.
func medianNonZero(xs []int) int {
	var v []int
	for _, x := range xs {
		if x != 0 {
			v = append(v, x)
		}
	}
	if len(v) == 0 {
		return 0
	}
	sort.Ints(v)
	if len(v)%2 == 1 {
		return v[len(v)/2]
	}
	return (v[len(v)/2-1] + v[len(v)/2]) / 2 // rounds towards zero
}

// telemetryState is the primary's view across nodes.
type telemetryState struct {
	since   time.Time // became primary; node-down needs a grace period
	clients map[string]*clientTrack
	hosts   map[string]hostInfo
	roams   []RoamEvent
	events  []Event
	nodeUp  map[string]bool
	links   map[string]*linkHealth
}

func (t *telemetryState) reset() {
	*t = telemetryState{
		since:   time.Now(),
		clients: map[string]*clientTrack{},
		hosts:   map[string]hostInfo{},
		nodeUp:  map[string]bool{},
		links:   map[string]*linkHealth{},
		events:  t.events, // the log survives a role change
		roams:   t.roams,
	}
}

// APIfnames lists the client access point interfaces currently configured.
func (a *Agent) APIfnames() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastOut == nil {
		return nil
	}
	var out []string
	for _, ap := range a.lastOut.APs {
		out = append(out, ap.Ifname)
	}
	return out
}

// collectStatus runs the platform probes and labels interfaces and clients
// with the SSID and band they belong to.
func (a *Agent) collectStatus() *platform.Status {
	a.mu.Lock()
	out := a.lastOut
	seeking := a.st.Role == RoleSeeking
	a.mu.Unlock()
	aps := map[string]render.AP{}
	var ifnames []string
	if out != nil {
		for _, ap := range out.APs {
			aps[ap.Ifname] = ap
			ifnames = append(ifnames, ap.Ifname)
		}
	}
	meshIf := ""
	if !seeking {
		meshIf = render.MeshIfname
	}
	ports, _ := a.sys.EthernetPorts()
	st := a.sys.CollectStatus(ports, ifnames, meshIf)
	if st == nil {
		st = &platform.Status{}
	}
	for i, ir := range st.Ifaces {
		if ap, ok := aps[ir.Ifname]; ok {
			st.Ifaces[i].Role, st.Ifaces[i].SSID, st.Ifaces[i].Band = "ap", ap.SSID, ap.Band
		} else if ir.Ifname == meshIf {
			st.Ifaces[i].Role, st.Ifaces[i].Band = "mesh", config.Band5G
		}
	}
	for i, c := range st.Clients {
		if ap, ok := aps[c.Ifname]; ok {
			st.Clients[i].SSID, st.Clients[i].Band = ap.SSID, ap.Band
		}
	}
	a.mu.Lock()
	if len(st.MeshMACs) > 0 {
		a.meshMAC = strings.ToLower(st.MeshMACs[0])
	}
	a.bridgeMAC = st.BridgeMAC
	if !seeking {
		st.Clients = append(st.Clients, a.updateWiredLocked(st, time.Now())...)
	}
	a.mu.Unlock()
	return st
}

// MeshPeer names a mesh MAC heard in a beacon.
type MeshPeer struct {
	MAC  string `json:"mac"`
	Node string `json:"node"`
	Name string `json:"name"`
}

// meshPeersLocked maps the mesh MACs other roster nodes announce.
func (a *Agent) meshPeersLocked() []MeshPeer {
	c := a.st.Cluster
	if c == nil {
		return nil
	}
	var out []MeshPeer
	for id, fams := range a.heard {
		n, ok := c.Node(id)
		if !ok {
			continue
		}
		for _, h := range fams {
			if h.MeshMAC != "" {
				out = append(out, MeshPeer{MAC: strings.ToLower(h.MeshMAC), Node: id, Name: n.Name})
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MAC < out[j].MAC })
	return out
}

// status returns the newest sample, collecting one if sampling is off or
// has stalled.
func (a *Agent) status() *platform.Status {
	if a.sampler != nil {
		if st := a.sampler.Latest(2 * a.t.Sample); st != nil {
			return st
		}
	}
	return a.collectStatus()
}

// ---------------------------------------------------------------- events

func (a *Agent) nodeNameLocked(id string) string {
	if c := a.st.Cluster; c != nil {
		if n, ok := c.Node(id); ok {
			return n.Name
		}
	}
	return short(id)
}

// eventLocked records an event and hands it to the notifier.
func (a *Agent) eventLocked(ev Event) {
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	if ev.Node != "" && ev.NodeName == "" {
		ev.NodeName = a.nodeNameLocked(ev.Node)
	}
	if ev.Peer != "" && ev.PeerName == "" {
		ev.PeerName = a.nodeNameLocked(ev.Peer)
	}
	a.tel.events = append(a.tel.events, ev)
	if len(a.tel.events) > maxEvents {
		a.tel.events = a.tel.events[len(a.tel.events)-maxEvents:]
	}
	who := ev.NodeName
	if ev.PeerName != "" {
		who += " <-> " + ev.PeerName
	}
	a.logf("event %s: %s %s", ev.Kind, who, ev.Detail)
	if a.alerts != nil && a.st.Cluster != nil && a.st.Role == RolePrimary {
		a.alertsConfigureLocked()
		name := ev.NodeName
		if ev.PeerName != "" {
			name += " ↔ " + ev.PeerName
		}
		a.alerts.Notify(alerts.Event{At: ev.At, Kind: ev.Kind, Node: ev.Node, NodeName: name, Detail: ev.Detail})
	}
	if a.opt.Notify != nil && a.st.Cluster != nil {
		snmp := a.st.Cluster.SNMP
		snmp.Sources = append([]string(nil), snmp.Sources...)
		snmp.Traps = append([]config.TrapTarget(nil), snmp.Traps...)
		go a.opt.Notify(ev, snmp)
	}
}

// Events returns the event log, newest first.
func (a *Agent) Events() []Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Event, len(a.tel.events))
	for i, e := range a.tel.events {
		out[len(out)-1-i] = e
	}
	return out
}

// ---------------------------------------------------------------- health

func (a *Agent) healthLoop(ctx context.Context) {
	period := a.t.Health
	if period == 0 {
		period = a.t.Report
	}
	for ctx.Err() == nil {
		a.healthOnce(time.Now())
		t := time.NewTimer(period)
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-a.hkick:
		}
		t.Stop()
	}
}

func pairKey(x, y string) string {
	if x > y {
		x, y = y, x
	}
	return x + "|" + y
}

func (a *Agent) healthOnce(now time.Time) {
	if a.role() != RolePrimary {
		return
	}
	self := a.status()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return
	}
	c := a.st.Cluster
	a.observeClientsLocked(a.id.ID, now, self.Clients)
	a.slotReportLocked(a.id.ID, a.slotInfoLocked(), self.Uptime)
	a.pruneClientsLocked(now)

	statuses := map[string]*platform.Status{a.id.ID: self}
	for _, n := range c.Nodes {
		if n.ID == a.id.ID {
			continue
		}
		r := a.reports[n.ID]
		online := r != nil && now.Sub(r.At) < a.t.Online
		if online && r.Status != nil {
			statuses[n.ID] = r.Status
		}
		was, known := a.tel.nodeUp[n.ID]
		switch {
		case !known && online:
			a.tel.nodeUp[n.ID] = true
		case !known && now.Sub(a.tel.since) > a.t.Online:
			a.tel.nodeUp[n.ID] = false
			a.eventLocked(Event{Kind: EvNodeDown, Node: n.ID, Detail: "not heard from since this node became primary"})
		case known && was && !online:
			a.tel.nodeUp[n.ID] = false
			detail := "no report"
			if r != nil {
				detail = fmt.Sprintf("last report %s ago", now.Sub(r.At).Round(time.Second))
			}
			a.eventLocked(Event{Kind: EvNodeDown, Node: n.ID, Detail: detail})
		case known && !was && online:
			a.tel.nodeUp[n.ID] = true
			a.eventLocked(Event{Kind: EvNodeUp, Node: n.ID})
		}
	}
	for id := range a.tel.nodeUp {
		if !c.IsMember(id) {
			delete(a.tel.nodeUp, id)
		}
	}
	a.devicesStepLocked(now, func(id string) bool {
		if id == a.id.ID {
			return true
		}
		r := a.reports[id]
		return r != nil && now.Sub(r.At) < a.t.Online
	})

	// Backhaul: judge each node pair by the worse of its two directions,
	// each by the median of its readings over the persistence window.
	// Degraded below a threshold; recovered only above it by a margin;
	// in between, a link keeps the state it has.
	minTQ, minSig := c.SNMP.TQThreshold(), c.SNMP.SignalThreshold()
	persist := a.t.Persist
	if persist == 0 {
		persist = a.t.Online
	}
	macNode := map[string]string{}
	for id, st := range statuses {
		for _, m := range st.MeshMACs {
			macNode[strings.ToLower(m)] = id
		}
	}
	type obs struct {
		bad, good bool // neither: in the hysteresis band
		detail    string
	}
	cur := map[string]*obs{}
	keyNodes := map[string][2]string{}
	ids := make([]string, 0, len(statuses))
	for id := range statuses {
		ids = append(ids, id)
	}
	sort.Strings(ids) // the same end is named every time
	used := map[string]bool{}
	for _, id := range ids {
		st := statuses[id]
		for _, nb := range st.Neighbors {
			peer := macNode[strings.ToLower(nb.MAC)]
			if peer == "" || peer == id {
				continue
			}
			k := pairKey(id, peer)
			if _, ok := keyNodes[k]; !ok {
				keyNodes[k] = [2]string{id, peer}
			}
			h := a.tel.links[k]
			if h == nil {
				h = &linkHealth{}
				a.tel.links[k] = h
			}
			if h.samples == nil {
				h.samples = map[string][]linkSample{}
			}
			h.nodes = [2]string{id, peer}
			// Nodes before 0.10.0 report no routes: count their links as used.
			if len(st.Routes) == 0 || routesVia(st, nb.MAC) {
				used[k] = true
			}
			ss := append(h.samples[id], linkSample{at: now, signal: nb.Signal, tq: nb.TQ})
			for len(ss) > 1 && now.Sub(ss[0].at) > persist {
				ss = ss[1:]
			}
			h.samples[id] = ss
			sigs, tqs := make([]int, len(ss)), make([]int, len(ss))
			for i, s := range ss {
				sigs[i], tqs[i] = s.signal, s.tq
			}
			sig, tq := medianNonZero(sigs), medianNonZero(tqs)

			o := cur[k]
			if o == nil {
				o = &obs{good: true}
				cur[k] = o
			}
			var why []string
			if tq > 0 && tq < minTQ {
				why = append(why, fmt.Sprintf("TQ %d < %d", tq, minTQ))
			}
			if sig != 0 && sig < minSig {
				why = append(why, fmt.Sprintf("signal %d dBm < %d", sig, minSig))
			}
			if len(why) > 0 && !o.bad {
				o.bad = true
				keyNodes[k] = [2]string{id, peer} // the end that sees it bad
				o.detail = a.nodeNameLocked(id) + ": " + strings.Join(why, ", ")
			}
			if (tq > 0 && tq < minTQ+tqRecoverMargin) || (sig != 0 && sig < minSig+signalRecoverMargin) {
				o.good = false
			}
			if !o.bad && (o.detail == "" || !o.good) {
				switch {
				case tq > 0:
					o.detail = fmt.Sprintf("TQ %d, signal %d dBm", tq, sig)
				case nb.Throughput > 0:
					o.detail = fmt.Sprintf("%.0f Mbit/s, signal %d dBm", nb.Throughput, sig)
				default:
					o.detail = fmt.Sprintf("signal %d dBm", sig)
				}
			}
		}
	}
	grace := a.t.RouteGrace
	if grace == 0 {
		grace = 10 * time.Minute
	}
	for k, o := range cur {
		h := a.tel.links[k]
		h.idle = ""
		h.uses = append(h.uses, useSample{now, used[k]})
		for len(h.uses) > 1 && now.Sub(h.uses[0].at) > persist {
			h.uses = h.uses[1:]
		}
		if sustainedUse(h.uses, persist) {
			h.usedAt = now
		}
		if now.Sub(h.usedAt) >= grace {
			if o.bad {
				h.idle = o.detail
			}
			o.bad, o.good = false, true
			o.detail = "no route uses this link"
			if h.idle != "" {
				o.detail += " (" + h.idle + ")"
			}
		}
		want := h.bad // in the band: hold
		if o.bad {
			want = true
		} else if o.good {
			want = false
		}
		if want == h.bad {
			h.pending = time.Time{}
			continue
		}
		if h.pending.IsZero() {
			h.pending = now
		}
		if now.Sub(h.pending) < persist {
			continue
		}
		h.bad, h.pending = want, time.Time{}
		kind := EvBackhaulRecovered
		if want {
			kind = EvBackhaulDegraded
		}
		n := keyNodes[k]
		if want {
			h.raised = n
		} else if h.raised[0] != "" {
			n = h.raised
		}
		a.eventLocked(Event{Kind: kind, Node: n[0], Peer: n[1], Detail: o.detail})
	}
	for k := range a.tel.links {
		if cur[k] == nil {
			delete(a.tel.links, k) // link gone: node down covers it
		}
	}
	a.wifiStepLocked(now, statuses)
	a.routingStepLocked(now, statuses)
}

// ---------------------------------------------------------------- clients

// assocTime is when a client's current attachment began. An idle wired
// entry (the device went quiet) loses to any live sighting elsewhere.
func assocTime(at time.Time, c platform.Client) time.Time {
	t := at.Add(-time.Duration(c.Connected) * time.Second)
	if c.Idle {
		t = t.Add(-72 * time.Hour)
	}
	return t
}

// observeClientsLocked updates where each client is. A client listed by two
// nodes (one report is stale) belongs to the newer association.
func (a *Agent) observeClientsLocked(node string, at time.Time, cs []platform.Client) {
	for _, c := range cs {
		mac := strings.ToLower(c.MAC)
		assoc := assocTime(at, c)
		tr := a.tel.clients[mac]
		switch {
		case tr == nil:
			a.tel.clients[mac] = &clientTrack{node: node, assoc: assoc, seen: at}
		case tr.node != node:
			// Connected-time granularity is a second and reports are
			// collected at different moments: allow some slack.
			if assoc.After(tr.assoc.Add(5 * time.Second)) {
				a.tel.roams = append(a.tel.roams, RoamEvent{
					At: assoc, MAC: mac, From: tr.node, To: node,
					FromName: a.nodeNameLocked(tr.node), ToName: a.nodeNameLocked(node),
				})
				if len(a.tel.roams) > maxRoams {
					a.tel.roams = a.tel.roams[len(a.tel.roams)-maxRoams:]
				}
				tr.node, tr.assoc = node, assoc
			}
			tr.seen = at
		default:
			tr.assoc, tr.seen = assoc, at
		}
		if c.IP != "" || c.Hostname != "" {
			h := a.tel.hosts[mac]
			if c.IP != "" {
				h.ip = c.IP
			}
			if c.Hostname != "" {
				h.hostname = c.Hostname
			}
			h.seen = at
			a.tel.hosts[mac] = h
		}
	}
	a.devicesObserveLocked(node, at, cs)
}

func (a *Agent) pruneClientsLocked(now time.Time) {
	for mac, tr := range a.tel.clients {
		if now.Sub(tr.seen) > clientTTL {
			delete(a.tel.clients, mac)
		}
	}
	for mac, h := range a.tel.hosts {
		if now.Sub(h.seen) > clientTTL {
			delete(a.tel.hosts, mac)
		}
	}
}

// ClientView is a client as the admin UI sees it.
type ClientView struct {
	platform.Client
	Node     string `json:"node"`
	NodeName string `json:"node_name"`
	Roams    int    `json:"roams"` // node changes in the last 24 h
	// Steer is the steering engine's view: sticky, target, record.
	Steer *wifi.ClientState `json:"steer,omitempty"`
}

// ClientList is the cluster-wide client table.
type ClientList struct {
	Clients []ClientView `json:"clients"`
	Roams   []RoamEvent  `json:"roams"` // newest first
}

// Clients lists every client of every online node (primary only).
func (a *Agent) Clients() (*ClientList, error) {
	if a.role() != RolePrimary {
		return nil, ErrNotPrimary
	}
	self := a.status()
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	a.observeClientsLocked(a.id.ID, now, self.Clients)
	type src struct {
		node string
		at   time.Time
		cs   []platform.Client
	}
	srcs := []src{{a.id.ID, now, self.Clients}}
	for id, r := range a.reports {
		if now.Sub(r.At) < a.t.Online && r.Status != nil && a.st.Cluster.IsMember(id) {
			srcs = append(srcs, src{id, r.At, r.Status.Clients})
		}
	}
	best := map[string]ClientView{}
	assocOf := map[string]time.Time{}
	for _, s := range srcs {
		for _, c := range s.cs {
			mac := strings.ToLower(c.MAC)
			assoc := assocTime(s.at, c)
			if old, ok := assocOf[mac]; ok && !assoc.After(old) {
				continue
			}
			assocOf[mac] = assoc
			c.MAC = mac
			best[mac] = ClientView{Client: c, Node: s.node, NodeName: a.nodeNameLocked(s.node)}
		}
	}
	roams := map[string]int{}
	for _, r := range a.tel.roams {
		if now.Sub(r.At) < 24*time.Hour {
			roams[r.MAC]++
		}
	}
	out := &ClientList{Clients: []ClientView{}, Roams: []RoamEvent{}}
	for mac, cv := range best {
		if h, ok := a.tel.hosts[mac]; ok {
			if cv.IP == "" {
				cv.IP = h.ip
			}
			if cv.Hostname == "" {
				cv.Hostname = h.hostname
			}
		}
		cv.Roams = roams[mac]
		if !cv.Wired {
			cv.Steer = a.steerStateLocked(mac, now)
		}
		out.Clients = append(out.Clients, cv)
	}
	sort.Slice(out.Clients, func(i, j int) bool {
		x, y := out.Clients[i], out.Clients[j]
		if x.NodeName != y.NodeName {
			return x.NodeName < y.NodeName
		}
		return x.MAC < y.MAC
	})
	for i := len(a.tel.roams) - 1; i >= 0; i-- {
		out.Roams = append(out.Roams, a.tel.roams[i])
	}
	return out, nil
}

// ---------------------------------------------------------------- metrics

// Metrics returns a node's history. Other nodes are asked over the cluster
// API, which only the primary may do.
func (a *Agent) Metrics(ctx context.Context, node, rng string) (*telemetry.Metrics, error) {
	if rng != "1h" && rng != "24h" {
		return nil, ErrBadRange
	}
	if node == "" || node == a.id.ID {
		if a.sampler == nil {
			return nil, ErrNoHistory
		}
		m, _ := a.sampler.Query(rng)
		return m, nil
	}
	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return nil, ErrNotPrimary
	}
	if !a.st.Cluster.IsMember(node) {
		a.mu.Unlock()
		return nil, ErrNoSuchNode
	}
	addr := a.addrLocked(node)
	a.mu.Unlock()
	if addr == "" {
		return nil, ErrUnreachable
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var m telemetry.Metrics
	if _, err := a.call(cctx, node, addr, "GET", "/v1/metrics?range="+url.QueryEscape(rng), nil, &m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	return &m, nil
}

// hMetrics serves this node's history to another member of the roster.
func (a *Agent) hMetrics(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	a.mu.Lock()
	ok := a.st.Cluster != nil && a.st.Cluster.IsMember(pid)
	a.mu.Unlock()
	if !ok {
		http.Error(w, "not a member", http.StatusForbidden)
		return
	}
	if a.sampler == nil {
		http.Error(w, ErrNoHistory.Error(), http.StatusNotFound)
		return
	}
	m, ok := a.sampler.Query(r.URL.Query().Get("range"))
	if !ok {
		http.Error(w, ErrBadRange.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// SNMPConfig returns the SNMP settings with secrets (primary only).
func (a *Agent) SNMPConfig() (config.SNMP, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return config.SNMP{}, ErrNotPrimary
	}
	return a.st.Cluster.SNMP, nil
}
