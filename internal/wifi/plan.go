package wifi

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// Net is a foreign network heard in a survey.
type Net struct {
	BSSID   string `json:"bssid"`
	SSID    string `json:"ssid,omitempty"`
	Channel int    `json:"channel"`
	Width   int    `json:"width"`
	Signal  int    `json:"signal"`
}

// ChanBusy is the measured busy share of one channel during a scan dwell.
type ChanBusy struct {
	Channel int     `json:"channel"`
	Busy    float64 `json:"busy"` // percent
}

// PlanRadio is one radio's survey and constraints.
type PlanRadio struct {
	Radio   string     `json:"radio"`
	Band    string     `json:"band"`
	Width   int        `json:"width"`
	Current int        `json:"current"` // 0 when unknown
	Allowed []int      `json:"allowed"`
	Nets    []Net      `json:"nets,omitempty"`
	Busy    []ChanBusy `json:"busy,omitempty"`
	// Radar lists channels where radar was detected recently.
	Radar []int `json:"radar,omitempty"`
}

// PlanNode is one node's client radios.
type PlanNode struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Radios []PlanRadio `json:"radios"`
}

// PlanInput is everything the planner looks at.
type PlanInput struct {
	Nodes []PlanNode
	// Coupling is the mesh signal (dBm) between node pairs, keyed by
	// PairKey: how well two nodes hear each other, and so how much they
	// interfere on a shared channel.
	Coupling map[string]int
	// Reserved spans can never be used by client radios (the backhaul).
	Reserved []Span
}

// PairKey orders a node pair.
func PairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "|" + b
}

// Move kinds.
const (
	MoveChannel = "channel"
	MovePower   = "power"
)

// Move is one proposed change to a radio: a channel, or a transmit power.
type Move struct {
	Kind     string `json:"kind"`
	Node     string `json:"node"`
	NodeName string `json:"node_name"`
	Radio    string `json:"radio"`
	Band     string `json:"band"`
	From     int    `json:"from"`
	To       int    `json:"to"`
	DFS      bool   `json:"dfs,omitempty"`
	// Before and After describe the channel as the node measured it.
	Before Quality `json:"before"`
	After  Quality `json:"after"`
	// Power moves: dBm, 0 meaning the radio's maximum, and why.
	FromPower int    `json:"from_power,omitempty"`
	ToPower   int    `json:"to_power,omitempty"`
	MaxPower  int    `json:"max_power,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Quality summarises a channel at a node.
type Quality struct {
	Networks int     `json:"networks"`         // foreign networks overlapping, heard above -82 dBm
	Strong   int     `json:"strong"`           // of which above -67 dBm
	Busy     float64 `json:"busy"`             // percent, measured
	Shared   int     `json:"shared,omitempty"` // other Trellis nodes on overlapping channels
}

// Plan is the planner's proposal.
type Plan struct {
	At       time.Time `json:"at"`
	Moves    []Move    `json:"moves"`
	CostNow  float64   `json:"cost_now"`
	CostPlan float64   `json:"cost_plan"`
	// Worth is true when the plan is a clear improvement.
	Worth bool `json:"worth"`
	// Summary is a plain-language sentence for the UI.
	Summary string `json:"summary"`
}

const (
	dfsPenalty    = 0.4
	radarPenalty  = 10
	movePenalty   = 0.15
	unknownCouple = 0.3
	worthAbs      = 0.5
	worthRel      = 0.15
)

// netWeight is how much a network at a signal level costs a channel.
func netWeight(sig int) float64 {
	return math.Max(0, math.Min(1.5, float64(sig+90)/30))
}

type cand struct {
	ch   int
	span Span
	ext  float64 // foreign interference + penalties, excluding move cost
	q    Quality
}

type slot struct {
	node    string
	name    string
	radio   PlanRadio
	cands   []cand
	current int // index into cands, -1 if current not usable
}

// candidates lists the channels a radio may use. 2.4 GHz is limited to
// 1, 6 and 11, the only non-overlapping set; 5 GHz skips weather channels.
func candidates(r PlanRadio, reserved []Span) []cand {
	radar := map[int]bool{}
	for _, c := range r.Radar {
		radar[c] = true
	}
	busy := map[int]float64{}
	for _, b := range r.Busy {
		busy[b.Channel] = b.Busy
	}
	var out []cand
	for _, ch := range r.Allowed {
		if r.Band == Band2G && ch != 1 && ch != 6 && ch != 11 {
			continue
		}
		if Weather(r.Band, ch) {
			continue
		}
		sp := SpanOf(r.Band, ch, r.Width)
		if sp == (Span{}) || !Usable(r.Band, ch, r.Width, r.Allowed) {
			continue
		}
		bad := false
		for _, rs := range reserved {
			if sp.Overlaps(rs) {
				bad = true
			}
		}
		if bad {
			continue
		}
		c := cand{ch: ch, span: sp}
		for _, n := range r.Nets {
			if n.Signal < -82 || !SpanOf(r.Band, n.Channel, max(n.Width, 20)).Overlaps(sp) {
				continue
			}
			c.ext += netWeight(n.Signal)
			c.q.Networks++
			if n.Signal >= -67 {
				c.q.Strong++
			}
		}
		// Measured busy across the 20 MHz channels the span covers.
		var sum float64
		var cnt int
		for _, a := range r.Allowed {
			if SpanOf(r.Band, a, 20).Overlaps(sp) {
				if v, ok := busy[a]; ok {
					sum += v
					cnt++
				}
			}
		}
		if cnt > 0 {
			c.q.Busy = math.Round(sum/float64(cnt)*10) / 10
			c.ext += c.q.Busy / 100 * 2
		}
		if SpanDFS(r.Band, ch, r.Width) {
			c.ext += dfsPenalty
		}
		for _, m := range Members(r.Band, ch, r.Width) {
			if radar[m] {
				c.ext += radarPenalty
				break
			}
		}
		out = append(out, c)
	}
	return out
}

// MakePlan proposes a channel for every client radio. It searches for the
// assignment with the least foreign interference and the least overlap
// between nodes that hear each other, preferring to leave radios alone.
func MakePlan(in PlanInput, now time.Time) Plan {
	var slots []*slot
	for _, n := range in.Nodes {
		for _, r := range n.Radios {
			cs := candidates(r, in.Reserved)
			if len(cs) == 0 {
				continue
			}
			s := &slot{node: n.ID, name: n.Name, radio: r, cands: cs, current: -1}
			for i, c := range cs {
				if c.ch == r.Current {
					s.current = i
				}
			}
			slots = append(slots, s)
		}
	}
	couple := func(a, b string) float64 {
		if v, ok := in.Coupling[PairKey(a, b)]; ok {
			return netWeight(v)
		}
		return unknownCouple
	}
	local := func(i int, ci int, pick []int) float64 {
		s := slots[i]
		c := s.cands[ci]
		cost := c.ext
		if ci != s.current {
			cost += movePenalty
		}
		for j, o := range slots {
			if j == i || o.radio.Band != s.radio.Band || o.node == s.node {
				continue
			}
			if o.cands[pick[j]].span.Overlaps(c.span) {
				cost += couple(s.node, o.node)
			}
		}
		return cost
	}
	total := func(pick []int) float64 {
		var t float64
		for i, s := range slots {
			c := s.cands[pick[i]]
			t += c.ext
			if pick[i] != s.current {
				t += movePenalty
			}
			for j := i + 1; j < len(slots); j++ {
				o := slots[j]
				if o.radio.Band == s.radio.Band && o.node != s.node && o.cands[pick[j]].span.Overlaps(c.span) {
					t += couple(s.node, o.node)
				}
			}
		}
		return t
	}
	descend := func(pick []int) []int {
		for pass := 0; pass < 20; pass++ {
			changed := false
			for i, s := range slots {
				best, bestCost := pick[i], local(i, pick[i], pick)
				for ci := range s.cands {
					if c := local(i, ci, pick); c < bestCost-1e-9 {
						best, bestCost = ci, c
					}
				}
				if best != pick[i] {
					pick[i], changed = best, true
				}
			}
			if !changed {
				break
			}
		}
		return pick
	}

	cur := make([]int, len(slots))
	for i, s := range slots {
		cur[i] = max(s.current, 0)
	}
	costNow := total(cur)
	best := descend(append([]int(nil), cur...))
	bestCost := total(best)
	// Restarts from every uniform assignment and a staggered one, so the
	// search is not stuck near the current layout.
	maxC := 0
	for _, s := range slots {
		maxC = max(maxC, len(s.cands))
	}
	for k := 0; k < maxC; k++ {
		for _, stagger := range []bool{false, true} {
			p := make([]int, len(slots))
			for i, s := range slots {
				v := k
				if stagger {
					v = k + i
				}
				p[i] = v % len(s.cands)
			}
			p = descend(p)
			if c := total(p); c < bestCost-1e-9 {
				best, bestCost = p, c
			}
		}
	}

	plan := Plan{At: now, Moves: []Move{}, CostNow: round2(costNow), CostPlan: round2(bestCost)}
	shared := func(pick []int, i int) int {
		n := 0
		for j, o := range slots {
			if j != i && o.radio.Band == slots[i].radio.Band && o.node != slots[i].node && o.cands[pick[j]].span.Overlaps(slots[i].cands[pick[i]].span) {
				n++
			}
		}
		return n
	}
	for i, s := range slots {
		if best[i] == s.current {
			continue
		}
		to := s.cands[best[i]]
		m := Move{Kind: MoveChannel, Node: s.node, NodeName: s.name, Radio: s.radio.Radio, Band: s.radio.Band, From: s.radio.Current, To: to.ch,
			DFS: SpanDFS(s.radio.Band, to.ch, s.radio.Width), After: to.q}
		m.After.Shared = shared(best, i)
		if s.current >= 0 {
			m.Before = s.cands[s.current].q
			m.Before.Shared = shared(cur, i)
		}
		plan.Moves = append(plan.Moves, m)
	}
	sort.Slice(plan.Moves, func(i, j int) bool {
		if plan.Moves[i].NodeName != plan.Moves[j].NodeName {
			return plan.Moves[i].NodeName < plan.Moves[j].NodeName
		}
		return plan.Moves[i].Band < plan.Moves[j].Band
	})
	gain := costNow - bestCost
	plan.Worth = len(plan.Moves) > 0 && gain >= worthAbs && gain >= worthRel*costNow
	switch {
	case len(slots) == 0:
		plan.Summary = "No survey data yet."
	case len(plan.Moves) == 0:
		plan.Summary = "The current channels are already the best found."
	case !plan.Worth:
		plan.Summary = fmt.Sprintf("%d small change%s possible; not enough gain to be worth moving.", len(plan.Moves), plural(len(plan.Moves)))
	default:
		pct := 0.0
		if costNow > 0 {
			pct = 100 * gain / costNow
		}
		plan.Summary = fmt.Sprintf("%d radio%s to move; about %.0f%% less interference overall.", len(plan.Moves), plural(len(plan.Moves)), pct)
	}
	return plan
}

// BackhaulInput is the mesh radio survey of each node.
type BackhaulInput struct {
	Width   int
	Current int
	Allowed []int // channels every node's backhaul radio can use
	Radios  []PlanRadio
}

// BackhaulAdvice recommends a backhaul channel. Every node must share it,
// so it is chosen for the whole cluster, and DFS is avoided strongly: a
// radar hit moves one node and splits the mesh.
type BackhaulAdvice struct {
	Current  int     `json:"current"`
	Best     int     `json:"best"`
	Worth    bool    `json:"worth"`
	CostNow  float64 `json:"cost_now"`
	CostBest float64 `json:"cost_best"`
	Nodes    int     `json:"nodes"` // nodes that contributed a scan
	Summary  string  `json:"summary"`
}

// AdviseBackhaul compares backhaul channels across all surveyed nodes.
func AdviseBackhaul(in BackhaulInput) BackhaulAdvice {
	adv := BackhaulAdvice{Current: in.Current, Best: in.Current, Nodes: len(in.Radios)}
	if len(in.Radios) == 0 {
		adv.Summary = "The backhaul radio has not been scanned."
		return adv
	}
	cost := map[int]float64{}
	for _, r := range in.Radios {
		r.Allowed, r.Width, r.Band = in.Allowed, in.Width, Band5G
		for _, c := range candidates(r, nil) {
			v := c.ext
			if SpanDFS(Band5G, c.ch, in.Width) {
				v += 1.0 - dfsPenalty // 1.0 in total
			}
			cost[c.ch] += v
		}
	}
	var chs []int
	for ch := range cost {
		chs = append(chs, ch)
	}
	sort.Ints(chs)
	if len(chs) == 0 {
		adv.Summary = "The backhaul radio's usable channels are not known."
		return adv
	}
	adv.CostNow = round2(cost[in.Current])
	bestCost := math.Inf(1)
	for _, ch := range chs {
		if cost[ch] < bestCost-1e-9 {
			adv.Best, bestCost = ch, cost[ch]
		}
	}
	if _, ok := cost[in.Current]; !ok {
		adv.CostNow = math.NaN()
	}
	adv.CostBest = round2(bestCost)
	gain := cost[in.Current] - bestCost
	adv.Worth = adv.Best != in.Current && gain >= 1.0 && gain >= 0.3*cost[in.Current]
	if math.IsNaN(adv.CostNow) {
		adv.CostNow = 0
	}
	switch {
	case adv.Worth:
		adv.Summary = fmt.Sprintf("Channel %d looks clearer than %d across %d node%s. Moving the backhaul is a staged change.", adv.Best, in.Current, adv.Nodes, plural(adv.Nodes))
	default:
		adv.Summary = fmt.Sprintf("Channel %d is fine for the backhaul.", in.Current)
	}
	return adv
}

func round2(x float64) float64 { return math.Round(x*100) / 100 }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
