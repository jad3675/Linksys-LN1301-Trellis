package telemetry

import (
	"context"
	"sync"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Sampler collects status on a fixed period, derives rates and records the
// history. The latest collection is served to reports and the UI so they do
// not each run the probes again.
type Sampler struct {
	Collect func() *platform.Status
	Every   time.Duration
	// OnSample, if set, runs after each sample (outside any lock).
	OnSample func(*platform.Status)

	hist *History

	mu     sync.Mutex
	latest *platform.Status
	at     time.Time
}

// NewSampler returns a sampler; call Run to start it.
func NewSampler(collect func() *platform.Status, every time.Duration) *Sampler {
	return &Sampler{Collect: collect, Every: every, hist: NewHistory()}
}

// Run samples until ctx is cancelled.
func (s *Sampler) Run(ctx context.Context) {
	t := time.NewTicker(s.Every)
	defer t.Stop()
	s.sample(time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s.sample(now)
		}
	}
}

func (s *Sampler) sample(now time.Time) {
	cur := s.Collect()
	if cur == nil {
		return
	}
	s.mu.Lock()
	prev, prevAt := s.latest, s.at
	s.mu.Unlock()
	if prev != nil && now.Sub(prevAt) > 3*s.Every {
		prev = nil // too old to derive rates from (daemon stalled, clock jump)
	}
	vals := Derive(prev, cur, now.Sub(prevAt))
	s.hist.Add(now, vals)
	s.mu.Lock()
	s.latest, s.at = cur, now
	s.mu.Unlock()
	if s.OnSample != nil {
		s.OnSample(cur)
	}
}

// Latest returns a copy of the newest collection, or nil if it is older
// than maxAge.
func (s *Sampler) Latest(maxAge time.Duration) *platform.Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest == nil || time.Since(s.at) > maxAge {
		return nil
	}
	c := *s.latest
	c.Clients = append([]platform.Client(nil), s.latest.Clients...)
	c.Neighbors = append([]platform.Neighbor(nil), s.latest.Neighbors...)
	c.Ifaces = append([]platform.IfaceRadio(nil), s.latest.Ifaces...)
	return &c
}

// Query returns recorded history.
func (s *Sampler) Query(rng string) (*Metrics, bool) {
	return s.hist.Query(rng, time.Now())
}
