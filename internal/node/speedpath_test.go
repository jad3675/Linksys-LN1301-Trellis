package node

import (
	"testing"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/identity"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// The speed test names the path batman chose. Under BATMAN_V a far node
// keeps hearing the uplink over a weak direct link but routes through a
// node in between; the label must say so.
func TestSpeedPathFollowsRoute(t *testing.T) {
	const gw, mid, far = "g1", "m1", "f1"
	mac := map[string]string{gw: "02:00:00:00:00:0a", mid: "02:00:00:00:00:0b", far: "02:00:00:00:00:0c"}
	nb := func(id string, sig int, tput float64) platform.Neighbor {
		return platform.Neighbor{MAC: mac[id], Signal: sig, Throughput: tput}
	}
	route := func(dst, via string) platform.Route { return platform.Route{Orig: mac[dst], Via: mac[via]} }
	self := &platform.Status{MeshMACs: []string{mac[gw]},
		Neighbors: []platform.Neighbor{nb(mid, -62, 790), nb(far, -91, 19)},
		Routes:    []platform.Route{route(mid, mid), route(far, mid)}}
	a := &Agent{id: &identity.Identity{ID: gw}, reports: map[string]*MemberReport{}}
	a.st = &State{Cluster: &config.Cluster{Nodes: []config.Node{{ID: gw, Name: "gateway"}, {ID: mid, Name: "dining"}, {ID: far, Name: "attic"}}}}
	a.reports[mid] = &MemberReport{Report: Report{Status: &platform.Status{MeshMACs: []string{mac[mid]},
		Neighbors: []platform.Neighbor{nb(gw, -61, 800), nb(far, -64, 420)},
		Routes:    []platform.Route{route(gw, gw), route(far, far)}}}}
	a.reports[far] = &MemberReport{Report: Report{Status: &platform.Status{MeshMACs: []string{mac[far]},
		Neighbors: []platform.Neighbor{nb(gw, -90, 18), nb(mid, -63, 410)},
		Routes:    []platform.Route{route(gw, mid), route(mid, mid)}}}}

	if got, want := a.pathTextLocked(self, gw, far), "via dining, 2 hops: -62 dBm, about 790 Mbit/s; -64 dBm, about 420 Mbit/s"; got != want {
		t.Errorf("gateway to attic:\n got %q\nwant %q", got, want)
	}
	if got, want := a.pathTextLocked(self, gw, mid), "direct mesh link, -62 dBm, about 790 Mbit/s"; got != want {
		t.Errorf("gateway to dining: got %q", got)
	}
	// No routes reported (older firmware): the neighbour table, not a claim
	// about the path.
	self.Routes = nil
	if got, want := a.pathTextLocked(self, gw, far), "mesh neighbours, -91 dBm, about 19 Mbit/s"; got != want {
		t.Errorf("without routes: got %q", got)
	}
}
