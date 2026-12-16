package node

import (
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/discovery"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func TestWiredAttribution(t *testing.T) {
	const (
		gw      = "4c:5e:0c:00:00:01" // MikroTik
		nodeB   = "d8:ec:5e:94:ae:2a" // another Trellis node's br-lan
		printer = "00:11:22:33:44:55"
		nas     = "00:11:22:33:44:66"
		behindB = "00:11:22:33:44:77" // learned on the port towards node B
		laptop  = "00:11:22:33:44:88" // somewhere upstream
	)
	a := &Agent{sys: &fakeSys{}, wired: map[string]*wiredTrack{}, heard: map[string]map[string]*discovery.Heard{
		"b": {"v4": {Beacon: discovery.Beacon{BridgeMAC: nodeB}}},
	}}
	st := &platform.Status{
		BridgeMAC: "80:69:1a:1e:68:14", GatewayMAC: gw,
		Wired:     []string{"wan", "lan1", "lan2"},
		PortSpeed: map[string]int{"lan1": 1000},
		FDB: []platform.FDBEntry{
			{MAC: gw, Port: "wan"}, {MAC: laptop, Port: "wan"},
			{MAC: printer, Port: "lan1", Age: 3}, {MAC: nas, Port: "lan1", VLAN: 30},
			{MAC: nodeB, Port: "lan2"}, {MAC: behindB, Port: "lan2"},
			{MAC: "01:00:5e:00:00:fb", Port: "lan1"}, // multicast: never a client
			{MAC: "80:69:1a:1e:68:14", Port: "lan1"}, // our own MAC looped back
		},
	}
	now := time.Now()
	cs := a.updateWiredLocked(st, now)
	got := map[string]platform.Client{}
	for _, c := range cs {
		got[c.MAC] = c
	}
	if len(got) != 2 || got[printer].Ifname != "lan1" || got[nas].VLAN != 30 || got[printer].Speed != 1000 || !got[printer].Wired {
		t.Fatalf("clients %+v", cs)
	}
	if len(a.edgePorts) != 1 || a.edgePorts[0] != "lan1" {
		t.Fatalf("edge ports %v", a.edgePorts)
	}

	// Without a known gateway nothing new is attributed, but what is known
	// is kept.
	st2 := *st
	st2.GatewayMAC = ""
	st2.FDB = append(st2.FDB, platform.FDBEntry{MAC: "00:aa:00:00:00:01", Port: "wan"})
	if cs := a.updateWiredLocked(&st2, now.Add(time.Minute)); len(cs) != 2 {
		t.Fatalf("without gateway: %+v", cs)
	}

	// The printer goes quiet: idle after 5 minutes, forgotten after a day.
	st3 := *st
	st3.FDB = []platform.FDBEntry{{MAC: gw, Port: "wan"}, {MAC: nas, Port: "lan1"}}
	cs = a.updateWiredLocked(&st3, now.Add(10*time.Minute))
	for _, c := range cs {
		if c.MAC == printer && !c.Idle {
			t.Fatal("printer not idle")
		}
		if c.MAC == nas && c.Idle {
			t.Fatal("nas idle")
		}
	}
	if cs = a.updateWiredLocked(&st3, now.Add(25*time.Hour)); len(cs) != 1 || cs[0].MAC != nas {
		t.Fatalf("after a day: %+v", cs)
	}

	// The NAS port turns out to lead to another node (a switch with a node
	// behind it): what was learned there is dropped.
	st4 := *st
	st4.FDB = []platform.FDBEntry{{MAC: gw, Port: "wan"}, {MAC: nas, Port: "lan1"}, {MAC: nodeB, Port: "lan1"}}
	if cs = a.updateWiredLocked(&st4, now.Add(25*time.Hour)); len(cs) != 0 {
		t.Fatalf("shared segment attributed: %+v", cs)
	}
}

func TestIdleWiredLosesToLiveSighting(t *testing.T) {
	at := time.Now()
	idle := platform.Client{MAC: "x", Wired: true, Idle: true, Connected: 10}
	live := platform.Client{MAC: "x", Connected: 7200}
	if !assocTime(at, live).After(assocTime(at, idle)) {
		t.Fatal("idle wired entry beats a live Wi-Fi association")
	}
}
