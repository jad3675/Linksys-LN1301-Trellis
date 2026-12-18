package wifi

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Transmit power planning. Every radio at full power makes each node's cell
// as large as it can be: neighbouring cells overlap more than they need to,
// co-channel nodes hear each other, and clients see a far node "well
// enough" and never leave it. Lowering power where nodes are close shrinks
// the overlap. The limit is coverage: a client that has nowhere better to
// go must not be pushed below a usable signal.

// PowerRadio is one client radio as the power planner sees it.
type PowerRadio struct {
	Node    string
	Name    string // node name
	Radio   string
	Band    string
	Current int // configured cap in dBm, 0 = maximum
	Max     int // the radio's maximum, dBm; 0 = unknown (not planned)
	Ignored bool
}

// EdgeClient is a client's weakest recent signal on a node and band.
type EdgeClient struct {
	MAC         string
	Signal      int  // 10th percentile over the window, dBm
	Alternative bool // another node is known to hear it clearly better
}

// PowerInput is what the power planner looks at.
type PowerInput struct {
	Radios []PowerRadio
	// Coupling is the mesh signal (dBm) between node pairs (PairKey), as
	// measured on the backhaul radio.
	Coupling map[string]int
	// Edges holds the clients seen recently per "node|band".
	Edges  map[string][]EdgeClient
	Sticky int // dBm
	Names  map[string]string
}

const (
	powerMaxCut   = 9 // dB below maximum at most
	powerFloor    = 10
	powerMinStep  = 2 // smaller changes are not worth making
	coverageSlack = 3 // keep clients this far above the sticky threshold
)

// bandOffset converts a mesh signal on the 5.7 GHz backhaul into what the
// same two nodes see on another band: lower frequencies lose less over the
// same path (free-space loss difference, rounded).
func bandOffset(band string) int {
	if band == Band2G {
		return 7
	}
	return 1
}

// overlapCut is how far below maximum a radio should run given how close
// its nearest neighbours are.
func overlapCut(strongest, second int) (int, string) {
	cut := 0
	switch {
	case strongest >= -40:
		cut = 6
	case strongest >= -50:
		cut = 3
	}
	if cut > 0 && second >= -50 {
		cut += 3 // dense: two close neighbours
	}
	return min(cut, powerMaxCut), ""
}

// PlanPower proposes transmit power changes.
func PlanPower(in PowerInput) []Move {
	if in.Sticky == 0 {
		in.Sticky = -75
	}
	var out []Move
	for _, r := range in.Radios {
		if r.Max <= 0 || r.Ignored {
			continue
		}
		// Neighbour signals on this band.
		var near []struct {
			id  string
			sig int
		}
		for k, v := range in.Coupling {
			a, b, _ := strings.Cut(k, "|")
			other := ""
			if a == r.Node {
				other = b
			} else if b == r.Node {
				other = a
			}
			if other != "" {
				near = append(near, struct {
					id  string
					sig int
				}{other, v + bandOffset(r.Band)})
			}
		}
		sort.Slice(near, func(i, j int) bool { return near[i].sig > near[j].sig })
		strongest, second := -100, -100
		if len(near) > 0 {
			strongest = near[0].sig
		}
		if len(near) > 1 {
			second = near[1].sig
		}
		want, _ := overlapCut(strongest, second)

		cur := 0 // dB below maximum now
		if r.Current > 0 && r.Current < r.Max {
			cur = r.Max - r.Current
		}
		// Coverage: clients with nowhere better to go limit the cut; one
		// already too weak asks for power back. A client's signal is what
		// the node hears of it, which this node's own power does not
		// change: so it limits the total cut from maximum directly (the
		// headroom above the floor), not on top of any cut already made.
		// Uplink is usually the weaker direction, so the downlink keeps at
		// least that much margin after the cut.
		floorSig := in.Sticky + coverageSlack
		worst, worstMAC := 0, ""
		for _, e := range in.Edges[r.Node+"|"+r.Band] {
			if e.Alternative {
				continue
			}
			if worstMAC == "" || e.Signal < worst {
				worst, worstMAC = e.Signal, e.MAC
			}
		}
		limit := powerMaxCut
		if worstMAC != "" {
			limit = worst - floorSig
		}
		next := max(0, min(want, limit, powerMaxCut))
		if r.Max-next < powerFloor {
			next = max(0, r.Max-powerFloor)
		}
		if int(math.Abs(float64(next-cur))) < powerMinStep {
			continue
		}
		to := r.Max - next
		if next == 0 {
			to = 0
		}
		from := r.Current
		if cur == 0 {
			from = 0
		}
		var why string
		switch {
		case next < cur && worstMAC != "" && worst < floorSig:
			why = fmt.Sprintf("a client with no closer node is at %d dBm", worst)
		case next < cur:
			why = "neighbours are no longer close enough to need the cut"
		case len(near) > 0:
			name := in.Names[near[0].id]
			if name == "" {
				name = near[0].id
			}
			why = fmt.Sprintf("%s is close (about %d dBm on this band)", name, near[0].sig)
			if second >= -50 && len(near) > 1 {
				why += ", and another node too"
			}
			if worstMAC != "" {
				why += fmt.Sprintf("; the weakest client with no closer node has %d dB to spare", worst-floorSig)
			}
		}
		out = append(out, Move{Kind: MovePower, Node: r.Node, NodeName: r.Name, Radio: r.Radio, Band: r.Band,
			FromPower: from, ToPower: to, MaxPower: r.Max, Reason: why})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NodeName != out[j].NodeName {
			return out[i].NodeName < out[j].NodeName
		}
		return out[i].Band < out[j].Band
	})
	return out
}

// Edges returns, per "node|band", the clients seen there within the
// window with their weakest typical signal (10th percentile).
func (e *Engine) Edges(now time.Time, window time.Duration, set Settings) map[string][]EdgeClient {
	if set.Gain == 0 {
		set.Gain = 8
	}
	out := map[string][]EdgeClient{}
	for mac, t := range e.clients {
		per := map[string][]int{}
		for _, s := range t.signals {
			if now.Sub(s.At) <= window && s.Signal != 0 {
				per[s.Node+"|"+s.Band] = append(per[s.Node+"|"+s.Band], s.Signal)
			}
		}
		for k, sig := range per {
			sort.Ints(sig)
			p10 := sig[(len(sig)-1)/10]
			alt := t.target != nil && t.target.Signal >= p10+set.Gain && k == t.last.Node+"|"+t.last.Band
			out[k] = append(out[k], EdgeClient{MAC: mac, Signal: p10, Alternative: alt})
		}
	}
	return out
}
