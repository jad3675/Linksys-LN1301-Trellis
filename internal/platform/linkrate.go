package platform

import (
	"sync"
	"time"
)

// Mesh link rates.
//
// `iw station dump` reports the rate of the last frame exchanged with a
// peer. On a mesh link with no traffic that is a management frame or the
// routing protocol's broadcast, sent at a basic legacy rate (6 Mbit/s), so
// a perfect idle link looks like the worst link in the house. The tracker
// keeps, per peer, the last HT/VHT/HE rate seen (which only data frames
// use) and decides from the packet counter whether the link is carrying
// traffic now.

// linkActivePPS is the unicast packet rate above which a link counts as
// carrying traffic. The routing protocol's own messages are broadcast and
// do not count towards a peer's unicast packets.
const linkActivePPS = 5

// linkMinInterval is the shortest window over which activity is judged;
// status is collected more often than this from several places.
const linkMinInterval = 2 * time.Second

type linkState struct {
	pkts   uint64
	pktsAt time.Time
	active bool
	tx, rx float64
	txAt   time.Time
	rxAt   time.Time
}

type linkTracker struct {
	mu    sync.Mutex
	peers map[string]*linkState
}

// LinkRate is the tracker's view of one peer.
type LinkRate struct {
	Tx, Rx float64 // last data rates, 0 if never seen
	Idle   bool    // not carrying traffic now
	Age    int64   // seconds since Tx was measured; 0 if measured now or never
}

func (t *linkTracker) observe(s Station, now time.Time) LinkRate {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.peers == nil {
		t.peers = map[string]*linkState{}
	}
	st := t.peers[s.MAC]
	if st == nil {
		st = &linkState{pkts: s.TxPackets, pktsAt: now}
		t.peers[s.MAC] = st
	}
	if s.TxMCS && s.TxRate > 0 {
		st.tx, st.txAt = s.TxRate, now
	}
	if s.RxMCS && s.RxRate > 0 {
		st.rx, st.rxAt = s.RxRate, now
	}
	switch dt := now.Sub(st.pktsAt); {
	case s.TxPackets < st.pkts:
		// Counter went backwards: the peer reconnected. Start over.
		st.pkts, st.pktsAt = s.TxPackets, now
	case dt >= linkMinInterval:
		pps := float64(s.TxPackets-st.pkts) / dt.Seconds()
		st.active = pps >= linkActivePPS
		st.pkts, st.pktsAt = s.TxPackets, now
	}
	lr := LinkRate{Tx: st.tx, Rx: st.rx, Idle: !st.active}
	if !st.txAt.IsZero() {
		lr.Age = int64(now.Sub(st.txAt) / time.Second)
	}
	return lr
}

// forget drops peers not seen since before cutoff.
func (t *linkTracker) forget(cutoff time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for mac, st := range t.peers {
		if st.pktsAt.Before(cutoff) && st.txAt.Before(cutoff) {
			delete(t.peers, mac)
		}
	}
}
