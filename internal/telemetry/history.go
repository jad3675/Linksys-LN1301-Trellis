// Package telemetry keeps a node's recent history: derived rates from
// consecutive status collections, and fixed-size time series at two
// resolutions (10 s for the last hour, 1 min for the last day).
package telemetry

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Tier is one resolution of the history.
type Tier struct {
	Name  string
	Step  time.Duration
	Slots int
}

// Tiers are the stored resolutions. The fine tier is fed directly; the
// coarse one averages the fine samples that fall into each minute.
var Tiers = []Tier{
	{Name: "1h", Step: 10 * time.Second, Slots: 360},
	{Name: "24h", Step: time.Minute, Slots: 1440},
}

// series is a ring indexed by slot number (unix time / step).
type series struct {
	slot []int64 // slot id stored at each position, -1 = empty
	sum  []float64
	n    []uint32
	last int64 // newest slot written
}

func newSeries(slots int) *series {
	s := &series{slot: make([]int64, slots), sum: make([]float64, slots), n: make([]uint32, slots), last: -1}
	for i := range s.slot {
		s.slot[i] = -1
	}
	return s
}

func (s *series) add(slot int64, v float64) {
	i := int(slot % int64(len(s.slot)))
	if s.slot[i] != slot {
		s.slot[i], s.sum[i], s.n[i] = slot, 0, 0
	}
	s.sum[i] += v
	s.n[i]++
	if slot > s.last {
		s.last = slot
	}
}

func (s *series) get(slot int64) float64 {
	i := int(slot % int64(len(s.slot)))
	if s.slot[i] != slot || s.n[i] == 0 {
		return math.NaN()
	}
	return s.sum[i] / float64(s.n[i])
}

// History is a set of named series. Safe for concurrent use.
type History struct {
	mu     sync.Mutex
	tiers  []Tier
	series []map[string]*series // per tier
}

// NewHistory returns an empty history.
func NewHistory() *History {
	h := &History{tiers: Tiers}
	for range h.tiers {
		h.series = append(h.series, map[string]*series{})
	}
	return h
}

// Add records one sample of each value at time t. NaN values are skipped.
func (h *History) Add(t time.Time, vals map[string]float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ti, tier := range h.tiers {
		slot := t.Unix() / int64(tier.Step/time.Second)
		for k, v := range vals {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				continue
			}
			s := h.series[ti][k]
			if s == nil {
				s = newSeries(tier.Slots)
				h.series[ti][k] = s
			}
			s.add(slot, v)
		}
		// Drop series that have not been written for a whole tier span
		// (a mesh neighbour that went away, a removed band).
		for k, s := range h.series[ti] {
			if slot-s.last >= int64(tier.Slots) {
				delete(h.series[ti], k)
			}
		}
	}
}

// Points is a series with gaps; NaN marshals as null.
type Points []float64

// MarshalJSON writes null for missing points and rounds to 3 decimals.
func (p Points) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, len(p)*6+2)
	b = append(b, '[')
	for i, v := range p {
		if i > 0 {
			b = append(b, ',')
		}
		if math.IsNaN(v) || math.IsInf(v, 0) {
			b = append(b, "null"...)
		} else {
			b = strconv.AppendFloat(b, math.Round(v*1000)/1000, 'f', -1, 64)
		}
	}
	return append(b, ']'), nil
}

// UnmarshalJSON reads nulls back as NaN.
func (p *Points) UnmarshalJSON(b []byte) error {
	var raw []*float64
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*p = make(Points, len(raw))
	for i, v := range raw {
		if v == nil {
			(*p)[i] = math.NaN()
		} else {
			(*p)[i] = *v
		}
	}
	return nil
}

// Metrics is a window of history, oldest point first.
type Metrics struct {
	Range  string            `json:"range"`
	Step   int               `json:"step"`  // seconds
	Start  int64             `json:"start"` // unix time of the first point
	Series map[string]Points `json:"series"`
}

// Query returns the window for the named tier ("1h" or "24h") ending at now.
func (h *History) Query(rng string, now time.Time) (*Metrics, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ti := -1
	for i, t := range h.tiers {
		if t.Name == rng {
			ti = i
		}
	}
	if ti < 0 {
		return nil, false
	}
	tier := h.tiers[ti]
	step := int64(tier.Step / time.Second)
	end := now.Unix() / step
	first := end - int64(tier.Slots) + 1
	m := &Metrics{Range: rng, Step: int(step), Start: first * step, Series: map[string]Points{}}
	keys := make([]string, 0, len(h.series[ti]))
	for k := range h.series[ti] {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s := h.series[ti][k]
		pts := make(Points, tier.Slots)
		for i := range pts {
			pts[i] = s.get(first + int64(i))
		}
		m.Series[k] = pts
	}
	return m, true
}
