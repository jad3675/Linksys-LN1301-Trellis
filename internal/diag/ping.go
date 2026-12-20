package diag

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"syscall"
	"time"
)

// PingOpts are a ping's settings; zero values take the defaults.
type PingOpts struct {
	Count    int
	Interval time.Duration
	Size     int  // ICMP payload bytes
	DF       bool // don't fragment: find the path MTU
}

// Check validates the options and fills in defaults.
func (o *PingOpts) Check() error {
	if o.Count == 0 {
		o.Count = DefaultCount
	}
	if o.Interval == 0 {
		o.Interval = time.Second
	}
	if o.Size == 0 {
		o.Size = DefaultSize
	}
	switch {
	case o.Count < 1 || o.Count > MaxCount:
		return fmt.Errorf("count must be 1 to %d", MaxCount)
	case o.Interval < MinInterval || o.Interval > MaxInterval:
		return fmt.Errorf("interval must be %.1f to %.0f seconds", MinInterval.Seconds(), MaxInterval.Seconds())
	case o.Size < 0 || o.Size > MaxSize:
		return fmt.Errorf("size must be 0 to %d bytes", MaxSize)
	}
	return nil
}

// PingStats summarise a ping. Times are in milliseconds; Jitter is the
// mean difference between consecutive round trips.
type PingStats struct {
	Address string  `json:"address"`
	Sent    int     `json:"sent"`
	Recv    int     `json:"recv"`
	Loss    float64 `json:"loss"` // percent
	Min     float64 `json:"min,omitempty"`
	Avg     float64 `json:"avg,omitempty"`
	Max     float64 `json:"max,omitempty"`
	Jitter  float64 `json:"jitter,omitempty"`
	Errors  int     `json:"errors,omitempty"` // unreachable, too big
}

type pingStats struct {
	PingStats
	rtts []float64
}

func (s *pingStats) add(rtt float64) {
	s.rtts = append(s.rtts, rtt)
	s.Recv++
	if s.Min == 0 || rtt < s.Min {
		s.Min = rtt
	}
	s.Max = math.Max(s.Max, rtt)
	sum, jit := 0.0, 0.0
	for i, r := range s.rtts {
		sum += r
		if i > 0 {
			jit += math.Abs(r - s.rtts[i-1])
		}
	}
	s.Avg = round2(sum / float64(len(s.rtts)))
	if len(s.rtts) > 1 {
		s.Jitter = round2(jit / float64(len(s.rtts)-1))
	}
}

func (s *pingStats) finish() {
	if s.Sent > 0 {
		s.Loss = round2(float64(s.Sent-s.Recv) * 100 / float64(s.Sent))
	}
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// Ping sends echo requests to host on a schedule, like ping(8), emitting a
// line per reply or loss, and stats after each.
func Ping(ctx context.Context, host string, o PingOpts, emit Emit, stats func(PingStats)) (PingStats, error) {
	if err := ValidHost(host); err != nil {
		return PingStats{}, err
	}
	if err := o.Check(); err != nil {
		return PingStats{}, err
	}
	ip, err := resolve(ctx, host)
	if err != nil {
		return PingStats{}, err
	}
	ic, err := openICMP(ip, o.DF)
	if err != nil {
		return PingStats{}, err
	}
	defer ic.Close()

	st := &pingStats{PingStats: PingStats{Address: ip.String()}}
	report := func() {
		s := st.PingStats
		if stats != nil {
			stats(s)
		}
	}
	df := ""
	if o.DF {
		df = ", don't fragment"
	}
	emit(fmt.Sprintf("PING %s (%s): %d data bytes%s", host, ip, o.Size, df))

	replies := make(chan *reply, 16)
	rctx, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		for rctx.Err() == nil {
			r, err := ic.recv(time.Now().Add(200 * time.Millisecond))
			if err == nil {
				select {
				case replies <- r:
				case <-rctx.Done():
				}
			}
		}
	}()

	sent := map[int]time.Time{}
	settled := map[int]bool{}
	next := 1
	tick := time.NewTimer(0)
	defer tick.Stop()
	check := time.NewTicker(100 * time.Millisecond)
	defer check.Stop()
	for {
		if next > o.Count && len(settled) == len(sent) {
			break
		}
		select {
		case <-ctx.Done():
			emit("stopped")
			st.finish()
			report()
			summary(emit, host, st)
			return st.PingStats, ctx.Err()
		case <-tick.C:
			seq := next
			next++
			sent[seq] = time.Now()
			st.Sent++
			if err := ic.send(ip, seq, 0, o.Size); err != nil {
				settled[seq] = true
				st.Errors++
				if errors.Is(err, syscall.EMSGSIZE) {
					emit(fmt.Sprintf("icmp_seq=%d: too big to send without fragmenting (the local link's MTU is smaller)", seq))
				} else {
					emit(fmt.Sprintf("icmp_seq=%d: send failed: %v", seq, err))
				}
			}
			if next <= o.Count {
				tick.Reset(o.Interval)
			}
			report()
		case r := <-replies:
			t0, ok := sent[r.seq]
			if !ok || settled[r.seq] {
				continue
			}
			settled[r.seq] = true
			switch r.kind {
			case kindEcho:
				rtt := ms(r.at.Sub(t0))
				st.add(rtt)
				ttl := ""
				if r.ttl > 0 {
					ttl = fmt.Sprintf(" ttl=%d", r.ttl)
				}
				emit(fmt.Sprintf("%d bytes from %s: icmp_seq=%d%s time=%.2f ms", o.Size+8, r.from, r.seq, ttl, rtt))
			case kindExceeded:
				st.Errors++
				emit(fmt.Sprintf("From %s: icmp_seq=%d time to live exceeded", r.from, r.seq))
			case kindUnreach:
				st.Errors++
				emit(fmt.Sprintf("From %s: icmp_seq=%d %s", r.from, r.seq, unreachText(r, ic.v6)))
			}
			report()
		case now := <-check.C:
			for seq, t0 := range sent {
				if !settled[seq] && now.Sub(t0) > replyTimeout {
					settled[seq] = true
					emit(fmt.Sprintf("icmp_seq=%d: no reply", seq))
					report()
				}
			}
		}
	}
	st.finish()
	report()
	summary(emit, host, st)
	return st.PingStats, nil
}

func summary(emit Emit, host string, st *pingStats) {
	emit("")
	emit(fmt.Sprintf("--- %s ping statistics ---", host))
	emit(fmt.Sprintf("%d packets transmitted, %d received, %.0f%% packet loss", st.Sent, st.Recv, st.Loss))
	if st.Recv > 0 {
		emit(fmt.Sprintf("round-trip min/avg/max/jitter = %.2f/%.2f/%.2f/%.2f ms", st.Min, st.Avg, st.Max, st.Jitter))
	}
}

// ipString is an address for display, empty for none.
func ipString(ip net.IP) string {
	if ip == nil {
		return ""
	}
	return ip.String()
}
