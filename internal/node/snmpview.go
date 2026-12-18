package node

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The network-wide tables SNMP serves (every node, its devices) are known to
// the primary. Members serve them too, from a copy they fetch from the
// primary, so a monitoring system can poll any node for them and keeps
// working when another node becomes primary. The copy is refreshed in the
// background: an SNMP request never waits on the network.

const (
	netViewFresh = 30 * time.Second // refresh in the background after this
	netViewStale = 5 * time.Minute  // serve nothing rather than older than this
)

// RosterNode is one node of the network, as SNMP shows it.
type RosterNode struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Primary  bool     `json:"primary,omitempty"`
	Online   bool     `json:"online,omitempty"`
	Clients  int      `json:"clients"`
	Applied  uint64   `json:"applied"`
	Addr     string   `json:"addr,omitempty"` // LAN IPv4, no prefix length
	Firmware string   `json:"firmware,omitempty"`
	SeenAgo  int64    `json:"seen_ago"` // seconds since the primary last heard from it
	MeshMACs []string `json:"mesh_macs,omitempty"`
}

// NetView is the network-wide part of the SNMP tree.
type NetView struct {
	At      time.Time       `json:"at"` // when the primary produced it
	Roster  []RosterNode    `json:"roster"`
	Devices []DeviceSummary `json:"devices"`
}

type netViewState struct {
	mu         sync.Mutex
	view       *NetView
	fetched    time.Time
	refreshing bool
}

// netViewPrimary builds the view on the primary.
func (a *Agent) netViewPrimary() (*NetView, error) {
	v, err := a.View()
	if err != nil {
		return nil, err
	}
	out := &NetView{At: time.Now(), Roster: []RosterNode{}, Devices: []DeviceSummary{}}
	for _, n := range v.Nodes {
		r := RosterNode{ID: n.ID, Name: n.Name, Primary: n.Primary, Online: n.Online}
		if !n.Self && !n.LastSeen.IsZero() {
			r.SeenAgo = int64(time.Since(n.LastSeen).Seconds())
		}
		if rep := n.Report; rep != nil {
			r.Applied, r.Firmware = rep.AppliedVersion, rep.Firmware
			if st := rep.Status; st != nil {
				r.Clients = len(st.Clients)
				r.MeshMACs = st.MeshMACs
				for _, ip := range st.IPv4 {
					if ip, _, _ = strings.Cut(ip, "/"); ip != "" {
						r.Addr = ip
						break
					}
				}
			}
		}
		out.Roster = append(out.Roster, r)
	}
	if dv, err := a.Devices(); err == nil {
		out.Devices = dv.Devices
	}
	return out, nil
}

// NetView returns the network-wide tables: built on the primary, the
// latest copy from the primary on a member (nil when there is none fresh
// enough). It never blocks on the network.
func (a *Agent) NetView() *NetView {
	if a.role() == RolePrimary {
		v, err := a.netViewPrimary()
		if err != nil {
			return nil
		}
		return v
	}
	s := &a.netView
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if now.Sub(s.fetched) > netViewFresh && !s.refreshing && a.role() == RoleMember {
		s.refreshing = true
		go a.refreshNetView()
	}
	if s.view == nil || now.Sub(s.fetched) > netViewStale {
		return nil
	}
	cp := *s.view
	// Ages count on from when the copy was made.
	extra := int64(now.Sub(s.view.At).Seconds())
	cp.Roster = append([]RosterNode(nil), s.view.Roster...)
	for i := range cp.Roster {
		if !cp.Roster[i].Primary && cp.Roster[i].SeenAgo >= 0 {
			cp.Roster[i].SeenAgo += extra
		}
	}
	return &cp
}

func (a *Agent) refreshNetView() {
	defer func() {
		a.netView.mu.Lock()
		a.netView.refreshing = false
		a.netView.mu.Unlock()
	}()
	a.mu.Lock()
	target := a.currentPrimaryLocked()
	addr := a.addrLocked(target)
	ctx := a.runCtx
	a.mu.Unlock()
	if addr == "" || ctx == nil || target == a.id.ID {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var v NetView
	if _, err := a.call(cctx, target, addr, "GET", "/v1/netview", nil, &v); err != nil {
		a.logEvery("netview", time.Hour, "network tables for SNMP from the primary: %v", err)
		return
	}
	v.At = time.Now() // ages are relative to now
	a.netView.mu.Lock()
	a.netView.view, a.netView.fetched = &v, time.Now()
	a.netView.mu.Unlock()
}

// hNetView serves the view to members.
func (a *Agent) hNetView(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	a.mu.Lock()
	ok := a.st.Role == RolePrimary && a.st.Cluster.IsMember(pid)
	a.mu.Unlock()
	if !ok {
		http.Error(w, "not a member of this network", http.StatusForbidden)
		return
	}
	v, err := a.netViewPrimary()
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, v)
}
