package node

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// The mesh's batman-adv routing algorithm is a network-wide setting. Nodes
// on different algorithms still peer over 802.11s but do not route for
// each other, so a change is a backhaul change: members switch first, the
// primary last, and each member falls back if it cannot reach the primary
// afterwards (see reconcile.go). On top of that:
//
//   - the primary watches the switch (a routing trial). Every member that
//     was online when it started must report on the new algorithm within
//     the deadline, or the primary switches the whole network back;
//   - a member that missed a switch (it was off) finds itself with 802.11s
//     peers but no batman neighbours. After a while without the primary it
//     tries the other algorithm, and keeps alternating until it gets
//     through (the routing self-heal).

const (
	// EvRoutingChanged: every node that was online runs the new algorithm.
	EvRoutingChanged = "routing_changed"
	// EvRoutingRolledBack: a switch did not complete and was undone.
	EvRoutingRolledBack = "routing_rolled_back"
)

// SrcRollback is the history source of an automatic routing rollback.
const SrcRollback = "routing rollback"

// RoutingTrial is a routing switch being watched by the primary. It is
// saved with the state so a primary restart does not forget it.
type RoutingTrial struct {
	From    string    `json:"from"` // config.RoutingIV or config.RoutingV
	To      string    `json:"to"`
	Version uint64    `json:"version"` // the document that made the switch
	Started time.Time `json:"started"`
	// PrimaryAt is when the primary itself applied the switch; only
	// reports after it prove a member reaches the primary on the new
	// algorithm.
	PrimaryAt time.Time `json:"primary_at,omitempty"`
	Deadline  time.Time `json:"deadline"`
	Expect    []string  `json:"expect"` // members online when it started
}

// RoutingResult is how the last switch ended.
type RoutingResult struct {
	At     time.Time `json:"at"`
	To     string    `json:"to"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail"`
}

// routingHeal is a member's local override of the document's algorithm.
type routingHeal struct {
	override string    // "" or the algorithm being tried
	at       time.Time // when the current choice was made
}

// ErrSwitching is returned while a routing switch is in progress.
var ErrSwitching = errors.New("a routing switch is in progress; wait for it to finish")

func algoName(routing string) string {
	if routing == config.RoutingV {
		return "BATMAN_V"
	}
	return "BATMAN_IV"
}

func storedRouting(routing string) string {
	if routing == config.RoutingV {
		return config.RoutingV
	}
	return "" // RoutingIV is stored as empty
}

// SetRouting switches the network to the given routing algorithm. The
// switch is staged like any backhaul change and watched: if it does not
// complete, the network goes back on its own.
func (a *Agent) SetRouting(routing string) (*config.Cluster, error) {
	if routing != config.RoutingIV && routing != config.RoutingV {
		return nil, fmt.Errorf("routing must be %q or %q", config.RoutingIV, config.RoutingV)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	from := a.st.Cluster.Backhaul.RoutingName()
	if from == routing {
		return nil, ErrNoChange
	}
	if a.st.Trial != nil {
		return nil, ErrSwitching
	}
	return a.mutateAsLocked(SrcAdmin, func(c *config.Cluster) error {
		c.Backhaul.Routing = storedRouting(routing)
		return nil
	})
}

// routingTrialLocked starts watching a routing change the document just
// made, whatever made it (the routing page, a restore, an import). An
// automatic rollback is not watched: there is nothing left to go back to.
func (a *Agent) routingTrialLocked(cur, next *config.Cluster, source string) {
	from, to := cur.Backhaul.RoutingName(), next.Backhaul.RoutingName()
	if from == to || source == SrcRollback {
		return
	}
	now := time.Now()
	var expect []string
	for _, n := range next.Nodes {
		if n.ID == a.id.ID {
			continue
		}
		if r := a.reports[n.ID]; r != nil && now.Sub(r.At) < a.t.Online {
			expect = append(expect, n.ID)
		}
	}
	a.st.Trial = &RoutingTrial{
		From: from, To: to, Version: next.Version, Started: now,
		Deadline: now.Add(a.routingWindow()), Expect: expect,
	}
	a.logf("routing switch to %s in version %d: %d member(s) must follow within %s",
		algoName(to), next.Version, len(expect), a.routingWindow().Round(time.Second))
}

// routingWindow is how long a switch may take: the primary's staged hold,
// a member's verification window, and some slack for reports to arrive.
func (a *Agent) routingWindow() time.Duration {
	grace := a.t.RoutingGrace
	if grace == 0 {
		grace = 2 * time.Minute
	}
	return a.t.StagedHold + a.t.Verify + grace
}

// routingStepLocked runs on the primary with the latest node statuses. It
// settles a routing trial as soon as every expected member reports on the
// new algorithm, and undoes the switch when the deadline passes first.
func (a *Agent) routingStepLocked(now time.Time, statuses map[string]*platform.Status) {
	t := a.st.Trial
	if t == nil {
		return
	}
	c := a.st.Cluster
	if c.Backhaul.RoutingName() != t.To {
		// Changed again (a restore, an import): this trial is moot.
		a.st.Trial = nil
		_ = a.saveLocked()
		return
	}
	want := algoName(t.To)
	if t.PrimaryAt.IsZero() && a.appliedVer >= t.Version {
		if st := statuses[a.id.ID]; st != nil && (st.Routing == "" || st.Routing == want) {
			t.PrimaryAt = now
			_ = a.saveLocked()
		}
	}
	var missing []string
	for _, id := range t.Expect {
		if !c.IsMember(id) {
			continue // removed meanwhile
		}
		r := a.reports[id]
		ok := r != nil && !t.PrimaryAt.IsZero() && r.At.After(t.PrimaryAt) &&
			r.AppliedVersion >= t.Version && r.FailedVersion != t.Version &&
			(r.Status == nil || r.Status.Routing == "" || r.Status.Routing == want)
		if !ok {
			missing = append(missing, a.nodeNameLocked(id))
		}
	}
	sort.Strings(missing)
	switch {
	case !t.PrimaryAt.IsZero() && len(missing) == 0:
		a.st.Trial = nil
		_ = a.saveLocked()
		detail := fmt.Sprintf("All %d nodes run %s.", len(t.Expect)+1, want)
		if len(t.Expect) == 0 {
			detail = fmt.Sprintf("The primary runs %s; no other node was online.", want)
		}
		a.routingLast = &RoutingResult{At: now, To: t.To, OK: true, Detail: detail}
		a.eventLocked(Event{Kind: EvRoutingChanged, Node: a.id.ID, Detail: detail})
	case now.After(t.Deadline):
		a.st.Trial = nil
		who := "The primary"
		if !t.PrimaryAt.IsZero() {
			who = strings.Join(missing, ", ")
		}
		detail := fmt.Sprintf("%s did not come back on %s within %s; switched the network back to %s.",
			who, want, t.Deadline.Sub(t.Started).Round(time.Second), algoName(t.From))
		if _, err := a.mutateAsLocked(SrcRollback, func(c *config.Cluster) error {
			c.Backhaul.Routing = storedRouting(t.From)
			return nil
		}); err != nil {
			detail = fmt.Sprintf("%s did not come back on %s, and switching back failed: %v", who, want, err)
		}
		_ = a.saveLocked()
		a.routingLast = &RoutingResult{At: now, To: t.To, OK: false, Detail: detail}
		a.eventLocked(Event{Kind: EvRoutingRolledBack, Node: a.id.ID, Detail: detail})
	}
}

// routingHealStep runs on a member. A member that missed a routing switch
// has 802.11s peers but no batman neighbours: the other nodes ignore its
// messages and it ignores theirs. After HealAfter without the primary it
// tries the other algorithm, and alternates while that persists. The
// override ends once the document it fetches agrees with it.
func (a *Agent) routingHealStep(now time.Time, st *platform.Status) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RoleMember || a.st.Cluster == nil {
		a.heal = routingHeal{}
		return
	}
	doc := a.st.Cluster.Backhaul.RoutingName()
	h := &a.heal
	if h.override != "" && h.override == doc {
		a.logf("routing self-heal: the network runs %s, as tried; back to following the document", algoName(doc))
		a.heal = routingHeal{}
		return // the render is unchanged
	}
	after := a.t.HealAfter
	if after == 0 {
		after = 5 * time.Minute
	}
	// Cut off since the last contact, or since the node started.
	since := a.contact
	if since.Before(a.started) {
		since = a.started
	}
	if a.verify != nil || now.Sub(since) < after || now.Sub(h.at) < after {
		return
	}
	if st == nil || st.MeshPeers == 0 || len(st.Neighbors) > 0 {
		return // not a routing mismatch: no peers at all, or batman works
	}
	cur := doc
	if h.override != "" {
		cur = h.override
	}
	next := config.RoutingV
	if cur == config.RoutingV {
		next = config.RoutingIV
	}
	h.at = now
	h.override = ""
	if next != doc {
		h.override = next
	}
	a.warnf("routing self-heal: %d mesh peer(s) but no batman neighbours, and no contact with the primary for %s; trying %s",
		st.MeshPeers, now.Sub(since).Round(time.Second), algoName(next))
	a.kickReconcile()
}

// routingInsightsLocked reports a switch in progress, and nodes running a
// different algorithm than the network's outside of one.
func (a *Agent) routingInsightsLocked(now time.Time, statuses map[string]*platform.Status, add func(level, title, detail, action string)) {
	want := algoName(a.st.Cluster.Backhaul.RoutingName())
	if t := a.st.Trial; t != nil {
		add("info", fmt.Sprintf("Switching mesh routing to %s", algoName(t.To)),
			fmt.Sprintf("Every node that was online must report on %s by %s, or the network goes back to %s.",
				algoName(t.To), t.Deadline.Local().Format("15:04:05"), algoName(t.From)), "routing")
		return
	}
	var odd []string
	for id, st := range statuses {
		if st.Routing != "" && st.Routing != want {
			odd = append(odd, a.nodeNameLocked(id))
		}
	}
	if len(odd) > 0 {
		sort.Strings(odd)
		add("warn", fmt.Sprintf("%s not on the network's routing algorithm", strings.Join(odd, ", ")),
			fmt.Sprintf("The network runs %s. A node on the other algorithm still peers over the mesh but routes for no one. It usually settles within minutes; if not, reboot it.", want), "routing")
	}
}

// idleLinkInsightsLocked lists weak mesh links that no route uses. They
// raise no alerts, but they are worth knowing about when placing nodes.
func (a *Agent) idleLinkInsightsLocked(add func(level, title, detail, action string)) {
	var list []string
	for _, h := range a.tel.links {
		if h.idle != "" {
			list = append(list, fmt.Sprintf("%s to %s (%s)", a.nodeNameLocked(h.nodes[0]), a.nodeNameLocked(h.nodes[1]), h.idle))
		}
	}
	if len(list) == 0 {
		return
	}
	sort.Strings(list)
	title := "1 weak mesh link carries no traffic"
	if len(list) > 1 {
		title = fmt.Sprintf("%d weak mesh links carry no traffic", len(list))
	}
	add("info", title, strings.Join(list, "; ")+
		". The mesh routes around them, so they raise no alerts. They only matter if a stronger link fails.", "")
}

// routingOverrideLocked is what the renderer should use instead of the
// document's algorithm, if anything.
func (a *Agent) routingOverrideLocked() string {
	if a.st.Role != RoleMember {
		return ""
	}
	return a.heal.override
}

// ---------------------------------------------------------------- view

// RoutingNode is one node's routing state.
type RoutingNode struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Online  bool   `json:"online"`
	Running string `json:"running,omitempty"` // BATMAN_IV, BATMAN_V, or unknown
}

// RoutingView is the routing page.
type RoutingView struct {
	Routing string          `json:"routing"` // the network's setting
	Nodes   []RoutingNode   `json:"nodes"`
	Trial   *RoutingTrial   `json:"trial,omitempty"`
	Last    *RoutingResult  `json:"last,omitempty"`
	Preview *RoutingPreview `json:"preview,omitempty"`
}

// Routing returns the routing view with a preview of the paths under each
// algorithm.
func (a *Agent) Routing() (*RoutingView, error) {
	if a.role() != RolePrimary {
		return nil, ErrNotPrimary
	}
	self := a.status()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	c := a.st.Cluster
	v := &RoutingView{Routing: c.Backhaul.RoutingName(), Nodes: []RoutingNode{}, Last: a.routingLast}
	if t := a.st.Trial; t != nil {
		tc := *t
		v.Trial = &tc
	}
	statuses := map[string]*platform.Status{a.id.ID: self}
	now := time.Now()
	for _, n := range c.Nodes {
		rn := RoutingNode{ID: n.ID, Name: n.Name}
		if n.ID == a.id.ID {
			rn.Online, rn.Running = true, self.Routing
		} else if r := a.reports[n.ID]; r != nil {
			rn.Online = now.Sub(r.At) < a.t.Online
			if r.Status != nil {
				rn.Running = r.Status.Routing
				if rn.Online {
					statuses[n.ID] = r.Status
				}
			}
		}
		v.Nodes = append(v.Nodes, rn)
	}
	sort.Slice(v.Nodes, func(i, j int) bool { return v.Nodes[i].Name < v.Nodes[j].Name })
	v.Preview = buildPreview(c, statuses)
	return v, nil
}

// ---------------------------------------------------------------- preview

// RoutingPreview compares each node's path to the wired uplink as it is
// now with what BATMAN_V would choose. Link throughput is estimated: from
// BATMAN_V's own metric when it runs, otherwise from the rate the link
// last carried data at, otherwise from its signal.
type RoutingPreview struct {
	Uplinks []string       `json:"uplinks"` // node names
	Paths   []PreviewPath  `json:"paths"`
	Links   []PreviewLink  `json:"links"`
	Note    string         `json:"note,omitempty"`
	Changes int            `json:"changes"` // paths BATMAN_V would route differently
	Basis   map[string]int `json:"basis"`   // how many links were estimated each way
}

// PreviewPath is one node's way to the nearest uplink.
type PreviewPath struct {
	Node    string   `json:"node"`
	Now     []string `json:"now"`      // node names, source first
	NowMbps float64  `json:"now_mbps"` // estimated end-to-end throughput
	V       []string `json:"v"`
	VMbps   float64  `json:"v_mbps"`
	Changed bool     `json:"changed"`
}

// PreviewLink is one direction of a mesh link.
type PreviewLink struct {
	From  string  `json:"from"`
	To    string  `json:"to"`
	Mbps  float64 `json:"mbps"`
	Basis string  `json:"basis"` // "batman_v", "rate" or "signal"
}

// expectedFromPHY converts a PHY rate to expected throughput. The ratio is
// what ath11k reports on this hardware (0.77 to 0.88 across MCS rates).
const expectedFromPHY = 0.82

// throughputFromSignal is a conservative expected throughput (Mbit/s) for
// an 80 MHz HE link at a given signal, for links that have carried no
// data since the node started. Taken from the rates the mesh's own links
// ran at.
func throughputFromSignal(dbm int) float64 {
	switch {
	case dbm == 0:
		return 0
	case dbm >= -55:
		return 1100
	case dbm >= -62:
		return 800
	case dbm >= -66:
		return 600
	case dbm >= -70:
		return 450
	case dbm >= -75:
		return 350
	case dbm >= -80:
		return 250
	case dbm >= -84:
		return 120
	case dbm >= -88:
		return 40
	default:
		return 15
	}
}

type pnode struct {
	id, name string
	uplink   bool
	link     map[string]PreviewLink // by peer node id
	via      map[string]string      // routes now: destination id -> next hop id
}

func buildPreview(c *config.Cluster, statuses map[string]*platform.Status) *RoutingPreview {
	macNode := map[string]string{}
	for id, st := range statuses {
		for _, m := range st.MeshMACs {
			macNode[strings.ToLower(m)] = id
		}
	}
	name := func(id string) string {
		if n, ok := c.Node(id); ok {
			return n.Name
		}
		return short(id)
	}
	nodes := map[string]*pnode{}
	for id, st := range statuses {
		p := &pnode{id: id, name: name(id), uplink: st.Uplink, link: map[string]PreviewLink{}, via: map[string]string{}}
		for _, nb := range st.Neighbors {
			peer := macNode[strings.ToLower(nb.MAC)]
			if peer == "" || peer == id {
				continue
			}
			l := PreviewLink{From: p.name, To: name(peer)}
			switch {
			case nb.Throughput > 0:
				l.Mbps, l.Basis = nb.Throughput, "batman_v"
			case nb.TxRate > 0:
				l.Mbps, l.Basis = nb.TxRate*expectedFromPHY, "rate"
			case nb.Signal != 0:
				l.Mbps, l.Basis = throughputFromSignal(nb.Signal), "signal"
			default:
				continue
			}
			p.link[peer] = l
		}
		for _, r := range st.Routes {
			dst, hop := macNode[strings.ToLower(r.Orig)], macNode[strings.ToLower(r.Via)]
			if dst != "" && hop != "" {
				p.via[dst] = hop
			}
		}
		nodes[id] = p
	}
	pv := &RoutingPreview{Uplinks: []string{}, Paths: []PreviewPath{}, Links: []PreviewLink{}, Basis: map[string]int{}}
	var uplinks []string
	for id, p := range nodes {
		if p.uplink {
			uplinks = append(uplinks, id)
			pv.Uplinks = append(pv.Uplinks, p.name)
		}
		for _, l := range p.link {
			pv.Links = append(pv.Links, l)
			pv.Basis[l.Basis]++
		}
	}
	sort.Strings(pv.Uplinks)
	sort.Slice(pv.Links, func(i, j int) bool {
		if pv.Links[i].From != pv.Links[j].From {
			return pv.Links[i].From < pv.Links[j].From
		}
		return pv.Links[i].To < pv.Links[j].To
	})
	if len(uplinks) == 0 {
		pv.Note = "No node reports a wired uplink yet, so there is nothing to compare paths to."
		return pv
	}
	for id, p := range nodes {
		if p.uplink {
			continue
		}
		pp := PreviewPath{Node: p.name}
		// Now: follow each node's actual next hop towards every uplink and
		// keep the best estimate (that is the uplink traffic will use).
		for _, u := range uplinks {
			path := followRoutes(nodes, id, u)
			if m := pathMbps(nodes, path); path != nil && m >= pp.NowMbps {
				pp.Now, pp.NowMbps = names(nodes, path), m
			}
		}
		for _, u := range uplinks {
			path, m := bestV(nodes, id, u)
			if path != nil && m >= pp.VMbps {
				pp.V, pp.VMbps = names(nodes, path), m
			}
		}
		pp.Changed = pp.Now != nil && pp.V != nil && strings.Join(pp.Now, ">") != strings.Join(pp.V, ">")
		if pp.Changed {
			pv.Changes++
		}
		pv.Paths = append(pv.Paths, pp)
	}
	sort.Slice(pv.Paths, func(i, j int) bool { return pv.Paths[i].Node < pv.Paths[j].Node })
	return pv
}

func names(nodes map[string]*pnode, path []string) []string {
	out := make([]string, len(path))
	for i, id := range path {
		out[i] = nodes[id].name
	}
	return out
}

// followRoutes follows batman's next hops from src towards dst.
func followRoutes(nodes map[string]*pnode, src, dst string) []string {
	path := []string{src}
	seen := map[string]bool{src: true}
	for cur := src; cur != dst; {
		p := nodes[cur]
		if p == nil {
			return nil
		}
		next := p.via[dst]
		if next == "" || seen[next] || len(path) > 8 {
			return nil
		}
		path = append(path, next)
		seen[next] = true
		cur = next
	}
	return path
}

// pathMbps estimates a path's throughput the way BATMAN_V does: the
// weakest link, halved for every node that forwards on the same radio it
// received on.
func pathMbps(nodes map[string]*pnode, path []string) float64 {
	if len(path) < 2 {
		return 0
	}
	m := math.Inf(1)
	for i := len(path) - 2; i >= 0; i-- {
		l, ok := nodes[path[i]].link[path[i+1]]
		if !ok {
			return 0
		}
		if i < len(path)-2 {
			m = m / 2 // path[i+1] forwards
		}
		m = math.Min(m, l.Mbps)
	}
	return m
}

// bestV is BATMAN_V's choice from src to dst: the neighbour whose own path
// (halved, as it forwards) and link give the most throughput. Computed by
// relaxation from dst outwards, like the OGMs travel.
func bestV(nodes map[string]*pnode, src, dst string) ([]string, float64) {
	best := map[string]float64{dst: math.Inf(1)}
	next := map[string]string{}
	for range nodes {
		changed := false
		for id, p := range nodes {
			if id == dst {
				continue
			}
			for peer, l := range p.link {
				b, ok := best[peer]
				if !ok {
					continue
				}
				if peer != dst {
					b /= 2
				}
				if m := math.Min(l.Mbps, b); m > best[id] {
					best[id], next[id] = m, peer
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	if _, ok := best[src]; !ok || src == dst {
		return nil, 0
	}
	path := []string{src}
	for cur := src; cur != dst; {
		cur = next[cur]
		if cur == "" || len(path) > len(nodes) {
			return nil, 0
		}
		path = append(path, cur)
	}
	return path, best[src]
}
