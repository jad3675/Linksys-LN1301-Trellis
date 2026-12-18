package node

import (
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// A member serves the network-wide SNMP tables from a copy of the
// primary's, fetched in the background, so a poll never waits.
func TestMemberServesNetView(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	m := start(t, b, "")
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	p.sys.setStatus(&platform.Status{IPv4: []string{"192.168.88.20/24"}})
	eventually(t, "member reported", 3*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.reports[m.ID()] != nil
	})

	pv := p.NetView()
	if pv == nil || len(pv.Roster) != 2 {
		t.Fatalf("primary view: %+v", pv)
	}
	for _, r := range pv.Roster {
		if r.ID == p.ID() && (!r.Primary || r.Addr != "192.168.88.20") {
			t.Fatalf("primary row (address without prefix length): %+v", r)
		}
	}
	// The first ask starts a fetch and returns at once with nothing.
	start := time.Now()
	if v := m.NetView(); v != nil {
		t.Fatalf("member had a view before fetching: %+v", v)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("NetView blocked on the network")
	}
	eventually(t, "member has the primary's view", 3*time.Second, func() bool {
		v := m.NetView()
		return v != nil && len(v.Roster) == 2
	})
	v := m.NetView()
	primaries := 0
	for _, r := range v.Roster {
		if r.Primary {
			primaries++
		}
	}
	if primaries != 1 {
		t.Fatalf("member's copy: %+v", v.Roster)
	}
}
