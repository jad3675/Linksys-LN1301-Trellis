package node

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

// Errors surfaced to the admin API.
var (
	ErrNotPrimary = errors.New("this node is not the primary")
	ErrNotSeeking = errors.New("this node already belongs to a network")
	ErrNotMember  = errors.New("only a member can be promoted")
	ErrNoSuchNode = errors.New("no such node")
	ErrBadAuth    = errors.New("wrong password")
)

// mutateLocked applies fn to a copy of the document, bumps the version and
// publishes it. Backhaul-affecting changes start a staged rollout.
func (a *Agent) mutateLocked(fn func(*config.Cluster) error) (*config.Cluster, error) {
	return a.mutateAsLocked(SrcAdmin, fn)
}

// mutateAsLocked is mutateLocked with the source recorded in the
// configuration history.
func (a *Agent) mutateAsLocked(source string, fn func(*config.Cluster) error) (*config.Cluster, error) {
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	next := a.st.Cluster.Clone()
	if err := fn(next); err != nil {
		return nil, err
	}
	return a.commitDocLocked(next, a.st.Cluster.Version+1, source)
}

// commitDocLocked publishes next as the given version: saved, recorded in
// the history, sent to members and applied.
func (a *Agent) commitDocLocked(next *config.Cluster, version uint64, source string) (*config.Cluster, error) {
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	cur := a.st.Cluster
	next.Version = version
	next.Primary = a.id.ID
	backhaulChanged := next.BackhaulFingerprint() != cur.BackhaulFingerprint()
	if backhaulChanged {
		next.BackhaulGen = cur.BackhaulGen + 1
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}
	prev := a.st.Prev
	if backhaulChanged {
		prev = cur
	}
	old := a.st
	a.st = &State{Role: RolePrimary, Cluster: next, Prev: prev, Trial: old.Trial}
	a.routingTrialLocked(cur, next, source)
	if err := a.saveLocked(); err != nil {
		a.st = old
		return nil, fmt.Errorf("save: %w", err)
	}
	a.historyRecordLocked(cur, next, source, time.Now())
	if backhaulChanged {
		a.holdEnd = time.Now().Add(a.t.StagedHold)
		a.logf("backhaul change in version %d: members first, primary follows within %s", next.Version, a.t.StagedHold)
	}
	a.docChangedLocked()
	a.kickReconcile()
	return next.Clone(), nil
}

// Mutate is the admin entry point for document edits.
func (a *Agent) Mutate(fn func(*config.Cluster) error) (*config.Cluster, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mutateLocked(fn)
}

// CheckAdmin verifies the admin password against the replicated hash. It
// works on any node that belongs to a cluster.
func (a *Agent) CheckAdmin(pw string) bool {
	a.mu.Lock()
	h := ""
	if a.st.Cluster != nil {
		h = a.st.Cluster.AdminHash
	}
	a.mu.Unlock()
	return h != "" && config.CheckPassword(h, pw)
}

// SetupParams create a brand new network on a seeking node.
type SetupParams struct {
	Password    string `json:"password"`
	NetworkName string `json:"network_name"`
	NodeName    string `json:"node_name"`
	Country     string `json:"country"`
	SSID        string `json:"ssid"`
	Security    string `json:"security"`
	Key         string `json:"key"`
}

// CreateCluster turns a seeking node into the primary of a new network.
func (a *Agent) CreateCluster(p SetupParams) error {
	hash, err := config.HashPassword(p.Password)
	if err != nil {
		return err
	}
	doc := config.Defaults()
	doc.AdminHash = hash
	if p.NetworkName != "" {
		doc.Name = p.NetworkName
	}
	doc.Country = strings.ToUpper(strings.TrimSpace(p.Country))
	sec := p.Security
	if sec == "" {
		sec = config.SecWPA2WPA3
	}
	doc.SSIDs = []config.SSID{{
		ID: doc.NewSSIDID(), Name: p.SSID, Security: sec, Key: p.Key,
		Bands: []string{config.Band2G, config.Band5G},
	}}
	name := p.NodeName
	if name == "" {
		name = "trellis-" + a.id.Short()
	}
	doc.Nodes = []config.Node{{ID: a.id.ID, Name: name, Added: time.Now().UTC()}}
	doc.Primary = a.id.ID
	if err := doc.Validate(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RoleSeeking {
		return ErrNotSeeking
	}
	a.st = &State{Role: RolePrimary, Cluster: doc}
	if err := a.saveLocked(); err != nil {
		a.st = &State{Role: RoleSeeking}
		return err
	}
	a.logf("created network %q as primary", doc.Name)
	a.tel.reset()
	a.docChangedLocked()
	a.kickReconcile()
	return nil
}

// OpenAdoption opens (d > 0) or closes (d == 0) the adoption window. It
// returns the window end.
func (a *Agent) OpenAdoption(d time.Duration) (time.Time, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return time.Time{}, ErrNotPrimary
	}
	if d <= 0 {
		a.adoptEnd = time.Time{}
	} else {
		a.adoptEnd = time.Now().Add(d)
		a.logf("adoption window open for %s", d)
	}
	a.kickReconcile()
	return a.adoptEnd, nil
}

// ButtonPressed handles a short press of the WPS button.
func (a *Agent) ButtonPressed() (string, error) {
	switch a.role() {
	case RolePrimary:
		_, err := a.OpenAdoption(a.t.ButtonAdopt)
		return "adoption window opened", err
	default:
		return "", ErrNotPrimary
	}
}

// Approve admits a pending node.
func (a *Agent) Approve(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.pending[id]
	if p == nil {
		return ErrNoSuchNode
	}
	return a.admitLocked(id, p.Name)
}

// Dismiss drops a pending request.
func (a *Agent) Dismiss(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.pending, id)
}

// Forget removes a node from the roster. The node notices on its next
// contact and returns to seeking.
func (a *Agent) Forget(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if id == a.id.ID {
		return errors.New("the primary cannot remove itself; promote another node first")
	}
	name := a.nodeNameLocked(id)
	_, err := a.mutateAsLocked(SrcAdoption, func(c *config.Cluster) error {
		if !c.RemoveNode(id) {
			return ErrNoSuchNode
		}
		return nil
	})
	if err == nil {
		delete(a.reports, id)
		delete(a.fetched, id)
		a.eventLocked(Event{Kind: EvNodeRemoved, Node: id, NodeName: name})
	}
	return err
}

// NodeUpdate edits one roster entry. Nil fields are left alone.
type NodeUpdate struct {
	Name          *string `json:"name"`
	Channel2G     *string `json:"channel_2g"`
	Channel5G     *string `json:"channel_5g"`
	BackhaulRadio *string `json:"backhaul_radio"`
}

// UpdateNode applies a NodeUpdate.
func (a *Agent) UpdateNode(id string, u NodeUpdate) error {
	_, err := a.Mutate(func(c *config.Cluster) error {
		n, ok := c.Node(id)
		if !ok {
			return ErrNoSuchNode
		}
		if u.Name != nil {
			for _, o := range c.Nodes {
				if o.ID != id && strings.EqualFold(o.Name, *u.Name) {
					return fmt.Errorf("name %q is already used", *u.Name)
				}
			}
			n.Name = *u.Name
		}
		if u.Channel2G != nil {
			n.Channel2G = *u.Channel2G
		}
		if u.Channel5G != nil {
			n.Channel5G = *u.Channel5G
		}
		if u.BackhaulRadio != nil {
			n.BackhaulRadio = *u.BackhaulRadio
		}
		return nil
	})
	return err
}

// Reboot reboots a node: itself immediately, a member on its next report.
func (a *Agent) Reboot(id string) error {
	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return ErrNotPrimary
	}
	if id == a.id.ID {
		a.mu.Unlock()
		go func() {
			time.Sleep(time.Second) // let the HTTP response go out
			a.sys.Reboot()
		}()
		return nil
	}
	if !a.st.Cluster.IsMember(id) {
		a.mu.Unlock()
		return ErrNoSuchNode
	}
	a.reboots[id] = true
	a.mu.Unlock()
	return nil
}

// ChangePassword replaces the admin password everywhere.
func (a *Agent) ChangePassword(current, next string) error {
	if !a.CheckAdmin(current) {
		return ErrBadAuth
	}
	hash, err := config.HashPassword(next)
	if err != nil {
		return err
	}
	_, err = a.Mutate(func(c *config.Cluster) error {
		c.AdminHash = hash
		return nil
	})
	return err
}

// Promote makes this member the primary with a higher epoch. Other nodes
// switch when they hear its beacon; a returning old primary steps down.
func (a *Agent) Promote() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RoleMember {
		return ErrNotMember
	}
	cur := a.st.Cluster
	maxEpoch := cur.Epoch
	for _, cl := range a.claims {
		if cl.epoch > maxEpoch {
			maxEpoch = cl.epoch
		}
	}
	next := cur.Clone()
	next.Epoch = maxEpoch + 1
	next.Primary = a.id.ID
	next.Version = cur.Version + 1
	if err := next.Validate(); err != nil {
		return err
	}
	old := a.st
	a.st = &State{Role: RolePrimary, Cluster: next, Prev: old.Prev}
	if err := a.saveLocked(); err != nil {
		a.st = old
		return err
	}
	a.verify = nil
	a.failedVer = 0
	a.reports = map[string]*MemberReport{}
	a.fetched = map[string]uint64{}
	a.logf("promoted to primary at epoch %d", next.Epoch)
	a.tel.reset()
	a.eventLocked(Event{Kind: EvPrimaryChanged, Node: a.id.ID, Detail: fmt.Sprintf("promoted at epoch %d", next.Epoch)})
	a.docChangedLocked()
	a.kickReconcile()
	return nil
}

// Leave forgets the cluster locally and returns to seeking. The primary
// keeps the roster entry until an admin removes it.
func (a *Agent) Leave() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role == RoleSeeking {
		return nil
	}
	a.resetLocked()
	return nil
}

// ---------------------------------------------------------------- views

// Info is the unauthenticated summary used by the UI and CLI.
type Info struct {
	Node        string `json:"node"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Network     string `json:"network,omitempty"`
	Version     uint64 `json:"version,omitempty"`
	Primary     string `json:"primary,omitempty"`
	PrimaryName string `json:"primary_name,omitempty"`
	PrimaryURL  string `json:"primary_url,omitempty"`
	Adopting    bool   `json:"adopting,omitempty"`
}

// Info returns the summary.
func (a *Agent) Info() Info {
	a.mu.Lock()
	defer a.mu.Unlock()
	in := Info{Node: a.id.ID, Name: a.hostnameLocked(), Role: a.st.Role}
	if c := a.st.Cluster; c != nil {
		in.Network, in.Version = c.Name, c.Version
		p := c.Primary
		if a.st.Role == RoleMember {
			p = a.currentPrimaryLocked()
		}
		in.Primary = p
		if n, ok := c.Node(p); ok {
			in.PrimaryName = n.Name
		}
		if p != a.id.ID {
			if h := a.heard[p]["v4"]; h != nil {
				in.PrimaryURL = fmt.Sprintf("https://%s:%d/", h.IP, a.opt.AdminPort)
			}
		}
		in.Adopting = a.st.Role == RolePrimary && time.Now().Before(a.adoptEnd)
	}
	return in
}

// NeighborView is a mesh neighbour resolved to a node where possible.
type NeighborView struct {
	MAC    string  `json:"mac"`
	Node   string  `json:"node,omitempty"`
	Name   string  `json:"name,omitempty"`
	TQ     int     `json:"tq,omitempty"`
	Signal int     `json:"signal,omitempty"`
	TxRate float64 `json:"tx_rate,omitempty"`
	RxRate float64 `json:"rx_rate,omitempty"`
	// Idle: not carrying traffic now; the rates are from RateAge seconds ago.
	Idle    bool   `json:"idle,omitempty"`
	RateAge int64  `json:"rate_age,omitempty"`
	Iface   string `json:"iface"`
	// Throughput is BATMAN_V's estimate of the link (Mbit/s), its
	// routing metric; zero under BATMAN_IV.
	Throughput float64 `json:"throughput,omitempty"`
	// Unused: none of this node's routes go through the neighbour (known
	// only when the node reports its routes).
	Unused bool `json:"unused,omitempty"`
}

// NodeView is one node as the admin UI sees it.
type NodeView struct {
	config.Node
	Primary   bool           `json:"primary"`
	Self      bool           `json:"self"`
	Online    bool           `json:"online"`
	LastSeen  time.Time      `json:"last_seen,omitempty"`
	Addr      string         `json:"addr,omitempty"`
	Report    *Report        `json:"report,omitempty"`
	Neighbors []NeighborView `json:"neighbors,omitempty"`
	Reboot    bool           `json:"reboot_pending,omitempty"`
}

// View is the full admin dashboard state.
type View struct {
	Self      string          `json:"self"`
	Cluster   *config.Cluster `json:"cluster"`
	Nodes     []NodeView      `json:"nodes"`
	Pending   []Pending       `json:"pending"`
	AdoptLeft int             `json:"adopt_left"`
	Staging   bool            `json:"staging"`
}

// View assembles the dashboard. The local report is collected fresh.
func (a *Agent) View() (*View, error) {
	if a.role() != RolePrimary {
		return nil, ErrNotPrimary
	}
	selfRep := a.buildReport()

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	c := a.st.Cluster.Clone()
	c.AdminHash = "" // never leaves the node through the UI
	// SNMP secrets are write-only from the UI: blank means "keep".
	c.SNMP.AuthPass, c.SNMP.PrivPass, c.SNMP.Community = "", "", ""
	// Empty lists, not null, so strict JSON clients need no special case.
	v := &View{Self: a.id.ID, Cluster: c, Nodes: []NodeView{}, Pending: []Pending{}}
	if left := time.Until(a.adoptEnd); left > 0 {
		v.AdoptLeft = int(left.Seconds())
	}
	v.Staging = a.appliedGen != 0 && c.BackhaulGen != a.appliedGen

	// MAC -> node name, from every node's reported mesh MACs.
	macName := map[string]string{}
	macNode := map[string]string{}
	reports := map[string]*Report{a.id.ID: &selfRep}
	seen := map[string]time.Time{a.id.ID: time.Now()}
	addrs := map[string]string{}
	for id, r := range a.reports {
		rr := r.Report
		reports[id] = &rr
		seen[id] = r.At
		addrs[id] = r.Addr
	}
	for id, r := range reports {
		if r.Status == nil {
			continue
		}
		if n, ok := c.Node(id); ok {
			for _, m := range r.Status.MeshMACs {
				macName[strings.ToLower(m)] = n.Name
				macNode[strings.ToLower(m)] = id
			}
		}
	}
	for _, n := range c.Nodes {
		nv := NodeView{Node: n, Primary: n.ID == c.Primary, Self: n.ID == a.id.ID, Reboot: a.reboots[n.ID]}
		if r := reports[n.ID]; r != nil {
			nv.Report = r
			nv.LastSeen = seen[n.ID]
			nv.Online = nv.Self || time.Since(seen[n.ID]) < a.t.Online
			nv.Addr = addrs[n.ID]
			if r.Status != nil {
				for _, nb := range r.Status.Neighbors {
					m := strings.ToLower(nb.MAC)
					nv.Neighbors = append(nv.Neighbors, NeighborView{
						MAC: nb.MAC, Node: macNode[m], Name: macName[m], TQ: nb.TQ,
						Signal: nb.Signal, TxRate: nb.TxRate, RxRate: nb.RxRate, Iface: nb.Iface,
						Idle: nb.Idle, RateAge: nb.RateAge, Throughput: nb.Throughput,
						Unused: len(r.Status.Routes) > 0 && !routesVia(r.Status, nb.MAC),
					})
				}
			}
		}
		v.Nodes = append(v.Nodes, nv)
	}
	a.prunePendingLocked()
	for _, p := range a.pending {
		v.Pending = append(v.Pending, *p)
	}
	sort.Slice(v.Pending, func(i, j int) bool { return v.Pending[i].At.Before(v.Pending[j].At) })
	return v, nil
}

// LocalStatus is what a member (or any node) shows about itself.
type LocalStatus struct {
	Info
	Report      Report     `json:"report"`
	LastContact time.Time  `json:"last_contact,omitempty"`
	Heard       []string   `json:"heard,omitempty"`
	MeshPeers   []MeshPeer `json:"mesh_peers,omitempty"`
}

// Local returns this node's own status.
func (a *Agent) Local() LocalStatus {
	rep := a.buildReport()
	info := a.Info()
	a.mu.Lock()
	defer a.mu.Unlock()
	ls := LocalStatus{Info: info, Report: rep, LastContact: a.contact, MeshPeers: a.meshPeersLocked()}
	for id, fams := range a.heard {
		for _, h := range fams {
			ls.Heard = append(ls.Heard, fmt.Sprintf("%s %s %s (%s)", short(id), h.Kind, h.HostPort(), time.Since(h.At).Round(time.Second)))
		}
	}
	sort.Strings(ls.Heard)
	return ls
}
