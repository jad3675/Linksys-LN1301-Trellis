package platform

import "testing"

// batctl's JSON as BATMAN_IV prints it: TQ on originators, nothing on
// neighbours.
func TestParseBatmanIV(t *testing.T) {
	neigh := `[{"hard_ifindex":11,"hard_ifname":"tr-mesh","neigh_address":"02:00:00:00:00:02","last_seen_msecs":930},
	           {"hard_ifindex":11,"hard_ifname":"tr-mesh","neigh_address":"02:00:00:00:00:03","last_seen_msecs":440}]`
	orig := `[{"hard_ifindex":11,"hard_ifname":"tr-mesh","orig_address":"02:00:00:00:00:03","neigh_address":"02:00:00:00:00:02","last_seen_msecs":810,"tq":161},
	          {"hard_ifindex":11,"hard_ifname":"tr-mesh","orig_address":"02:00:00:00:00:03","neigh_address":"02:00:00:00:00:03","last_seen_msecs":810,"tq":176,"best":true},
	          {"hard_ifindex":11,"hard_ifname":"tr-mesh","orig_address":"02:00:00:00:00:02","neigh_address":"02:00:00:00:00:02","last_seen_msecs":330,"tq":251,"best":true},
	          {"hard_ifindex":11,"hard_ifname":"tr-mesh","orig_address":"02:00:00:00:00:04","neigh_address":"02:00:00:00:00:02","last_seen_msecs":330,"tq":200,"best":true}]`
	ns, _ := parseBatman(neigh, "")
	ns, routes := parseBatman("", orig, ns...)
	if len(ns) != 2 || ns[0].TQ != 251 || ns[1].TQ != 176 || ns[0].Throughput != 0 || !ns[0].Routed || !ns[1].Routed {
		t.Fatalf("neighbours %+v", ns)
	}
	if len(routes) != 3 || routes[2].Orig != "02:00:00:00:00:04" || routes[2].Via != "02:00:00:00:00:02" || routes[2].TQ != 200 {
		t.Fatalf("routes %+v", routes)
	}
}

// BATMAN_V puts throughput in kbit/s on both, and no TQ anywhere.
func TestParseBatmanV(t *testing.T) {
	neigh := `[{"hard_ifindex":11,"hard_ifname":"tr-mesh","neigh_address":"02:00:00:00:00:02","last_seen_msecs":120,"throughput":800700},
	           {"hard_ifindex":11,"hard_ifname":"tr-mesh","neigh_address":"02:00:00:00:00:03","last_seen_msecs":90,"throughput":30600}]`
	orig := `[{"hard_ifindex":11,"hard_ifname":"tr-mesh","orig_address":"02:00:00:00:00:03","neigh_address":"02:00:00:00:00:02","last_seen_msecs":10,"throughput":372000,"best":true},
	          {"hard_ifindex":11,"hard_ifname":"tr-mesh","orig_address":"02:00:00:00:00:03","neigh_address":"02:00:00:00:00:03","last_seen_msecs":10,"throughput":30600}]`
	ns, _ := parseBatman(neigh, "")
	ns, routes := parseBatman("", orig, ns...)
	// The weak direct link to ...03 is heard but carries no route.
	if len(ns) != 2 || ns[0].Throughput != 800.7 || ns[1].Throughput != 30.6 || ns[0].TQ != 0 || ns[1].TQ != 0 || !ns[0].Routed || ns[1].Routed {
		t.Fatalf("neighbours %+v", ns)
	}
	if len(routes) != 1 || routes[0].Via != "02:00:00:00:00:02" || routes[0].Throughput != 372 || routes[0].TQ != 0 {
		t.Fatalf("routes %+v", routes)
	}
}

func TestParseRoutingAlgo(t *testing.T) {
	out := "Active routing protocol configuration:\n * bat0: BATMAN_V\n\nSelected routing algorithm (used when next batX interface is created):\n => BATMAN_IV\n\nAvailable routing algorithms:\n * BATMAN_IV\n * BATMAN_V\n"
	if got := parseRoutingAlgo(out, "bat0"); got != "BATMAN_V" {
		t.Fatalf("got %q", got)
	}
	if got := parseRoutingAlgo("Selected routing algorithm (used when next batX interface is created):\n => BATMAN_IV\n", "bat0"); got != "" {
		t.Fatalf("no bat0: got %q", got)
	}
}
