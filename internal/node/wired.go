package node

import (
	"sort"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Wired clients are the addresses the bridge learned on this node's edge
// ports. Every bridge also learns half the LAN (everything upstream, other
// nodes and their clients), so attribution matters more than collection:
//
//   - a port where the default gateway is learned is the uplink;
//   - a port where another Trellis node is learned leads to backhaul;
//   - every other port with carrier is an edge port, and what it learned
//     is this node's.
//
// Devices sharing a segment with another node (a switch both nodes plug
// into) are not attributed to either. Bridge entries age out after five
// minutes of silence; the node keeps remembering a device for a day and
// marks it idle.

const (
	wiredIdleAfter = 5 * time.Minute
	wiredForget    = 24 * time.Hour
	maxWired       = 512
)

type wiredTrack struct {
	port  string
	vlan  int
	first time.Time // first seen on this port
	last  time.Time
}

type hostLookup interface {
	LookupHost(mac string) (platform.Host, bool)
}

// trellisMACsLocked returns this node's own MACs and those other Trellis
// nodes announce. Only the latter mark a port as leading to backhaul.
func (a *Agent) trellisMACsLocked(st *platform.Status) (self, others map[string]bool) {
	self, others = map[string]bool{}, map[string]bool{}
	add := func(m map[string]bool, x string) {
		if x != "" {
			m[strings.ToLower(x)] = true
		}
	}
	add(self, st.BridgeMAC)
	for _, x := range st.MeshMACs {
		add(self, x)
	}
	for _, fams := range a.heard {
		for _, h := range fams {
			add(others, h.BridgeMAC)
			add(others, h.MeshMAC)
		}
	}
	for x := range self {
		delete(others, x)
	}
	return self, others
}

// edgePorts classifies the ports of st; nodeMACs are other nodes' MACs. ok is false when the gateway is
// unknown: without it the uplink cannot be told apart, and guessing would
// report the whole LAN as this node's clients.
func edgePorts(st *platform.Status, nodeMACs map[string]bool) (edge map[string]bool, ok bool) {
	gw := strings.ToLower(st.GatewayMAC)
	if gw == "" {
		return nil, false
	}
	carrier := map[string]bool{}
	for _, p := range st.Wired {
		carrier[p] = true
	}
	notEdge := map[string]bool{}
	for _, e := range st.FDB {
		mac := strings.ToLower(e.MAC)
		if mac == gw || nodeMACs[mac] {
			notEdge[e.Port] = true
		}
		if mac == gw && carrier[e.Port] {
			st.Uplink = true
		}
	}
	edge = map[string]bool{}
	for p := range carrier {
		if !notEdge[p] {
			edge[p] = true
		}
	}
	return edge, true
}

// updateWiredLocked folds the bridge table into the tracks and returns the
// node's wired clients.
func (a *Agent) updateWiredLocked(st *platform.Status, now time.Time) []platform.Client {
	self, others := a.trellisMACsLocked(st)
	isNode := func(m string) bool { return self[m] || others[m] }
	if edge, ok := edgePorts(st, others); ok {
		a.edgePorts = a.edgePorts[:0]
		for p := range edge {
			a.edgePorts = append(a.edgePorts, p)
		}
		sort.Strings(a.edgePorts)
		for _, e := range st.FDB {
			mac := strings.ToLower(e.MAC)
			if !edge[e.Port] || isNode(mac) || isMulticastMAC(mac) {
				continue
			}
			seen := now.Add(-time.Duration(e.Age) * time.Second)
			tr := a.wired[mac]
			if tr == nil || tr.port != e.Port {
				if tr == nil && len(a.wired) >= maxWired {
					continue
				}
				tr = &wiredTrack{port: e.Port, first: seen}
				a.wired[mac] = tr
			}
			tr.vlan = e.VLAN
			if seen.After(tr.last) {
				tr.last = seen
			}
		}
		// A port that turned out to lead to the gateway or another node
		// was never an edge: forget what was learned there.
		for mac, tr := range a.wired {
			if !edge[tr.port] && containsPort(st.Wired, tr.port) {
				delete(a.wired, mac)
			}
		}
	}
	var out []platform.Client
	look, _ := a.sys.(hostLookup)
	for mac, tr := range a.wired {
		if now.Sub(tr.last) > wiredForget || isNode(mac) {
			delete(a.wired, mac)
			continue
		}
		c := platform.Client{
			MAC: mac, Ifname: tr.port, Wired: true, VLAN: tr.vlan,
			Speed:     st.PortSpeed[tr.port],
			Connected: int64(now.Sub(tr.first).Seconds()),
			Inactive:  int(now.Sub(tr.last).Milliseconds()),
			Idle:      now.Sub(tr.last) > wiredIdleAfter,
		}
		if look != nil {
			if h, ok := look.LookupHost(mac); ok {
				c.IP, c.Hostname = h.IP, h.Hostname
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MAC < out[j].MAC })
	return out
}

func containsPort(ports []string, p string) bool {
	for _, x := range ports {
		if x == p {
			return true
		}
	}
	return false
}

func isMulticastMAC(mac string) bool {
	if len(mac) < 2 {
		return true
	}
	var b byte
	for _, c := range mac[:2] {
		b <<= 4
		switch {
		case c >= '0' && c <= '9':
			b |= byte(c - '0')
		case c >= 'a' && c <= 'f':
			b |= byte(c-'a') + 10
		}
	}
	return b&1 == 1
}

// SniffIfnames lists the interfaces whose clients are learned passively:
// the access points and the current edge ports.
func (a *Agent) SniffIfnames() []string {
	out := a.APIfnames()
	a.mu.Lock()
	out = append(out, a.edgePorts...)
	a.mu.Unlock()
	return out
}
