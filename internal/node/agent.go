// Package node is the Trellis state machine. One Agent runs per device and
// plays one of three roles:
//
//   - seeking: factory-fresh, looking for a primary with an open adoption
//     window, or waiting for an admin to create a new network on it.
//   - member: follows the primary's cluster document and applies it.
//   - primary: owns the document, serves it to members, runs the admin UI.
//
// Every node holds the full document, so any member can be promoted.
package node

import (
	"context"
	"errors"
	"fmt"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/alerts"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/diag"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/discovery"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/identity"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/render"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/telemetry"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/uci"
)

// System is the slice of platform.Platform the agent uses.
type System interface {
	ShowConfig(cfg string) (*uci.Config, error)
	Radios(wireless *uci.Config) ([]platform.Radio, error)
	EthernetPorts() ([]string, error)
	Apply(script string, keys []string) (*platform.ApplyResult, error)
	Rollback(platform.Snapshot) error
	CollectStatus(ports, ifnames []string, meshIf string) *platform.Status
	SetLED(platform.LEDState)
	Reboot()
	FirmwareCheck(path string) (*platform.FirmwareInfo, error)
	Flash(path string) error
	Diag(ctx context.Context) []platform.DiagFile
	// Clock reports what ntpd last said about the clock.
	Clock() platform.ClockState

	// Radio management.
	SetNeighbors(ifname string, list []platform.NREntry) error
	BSSTransition(ifname, mac string, nrs []string) error
	BeaconRequest(ifname, mac string, mode, opClass, ch int, ssid string) error
	Scan(ifname string, ap bool) ([]platform.ScanBSS, []platform.Survey, error)
	SwitchChannel(ifname string, sw platform.ChanSwitch) error
	SetTxPower(ifname string, dBm int) error
	// ApplyQuiet commits like Apply without restarting the radios, after
	// they were moved live by SwitchChannel.
	ApplyQuiet(script string, keys []string) (*platform.ApplyResult, error)
	// Firmware slots (dual-boot units); Slots returns nil elsewhere.
	Slots() (*platform.SlotInfo, error)
	SetEnv(vars map[string]string) error
	SlotConfirm() error
}

// Discovery is the beacon transport.
type Discovery interface {
	Send(discovery.Beacon)
	Receive(ctx context.Context, fn func(*discovery.Heard))
}

// Timings are tunable for tests.
type Timings struct {
	Beacon        time.Duration // beacon period
	Report        time.Duration // member status report period
	LongPoll      time.Duration // config long-poll hold time
	Join          time.Duration // seeking join attempt period
	Verify        time.Duration // time to reach the primary after a backhaul change
	StagedHold    time.Duration // primary waits this long for members before moving backhaul
	Online        time.Duration // a member is online if it reported within this
	PendingTTL    time.Duration // unapproved join requests expire
	Repair        time.Duration // periodic re-apply to repair drift
	Retry         time.Duration // retry after a failed apply
	ButtonAdopt   time.Duration // adoption window opened by the button
	PrimaryClaim  time.Duration // how long a primary beacon counts as a live claim
	ContactBudget time.Duration // member shows trouble after this long without the primary
	SyncRetry     time.Duration // member backoff after a failed sync attempt
	Sample        time.Duration // telemetry sampling period; 0 disables history
	Health        time.Duration // primary: node/backhaul health evaluation period
	Persist       time.Duration // a backhaul condition must last this long to count
	UpgradeNode   time.Duration // a member must come back upgraded within this
	SchedulePoll  time.Duration // how often a scheduled rollout checks the clock
	RoutingGrace  time.Duration // routing switch: slack after hold and verify (0: 2 minutes)
	HealAfter     time.Duration // member: try the other routing algorithm after this long cut off (0: 5 minutes)
	RouteGrace    time.Duration // a link unused by any route this long raises no backhaul alert (0: 10 minutes)
}

// DefaultTimings are production values.
func DefaultTimings() Timings {
	return Timings{
		Beacon:        5 * time.Second,
		Report:        30 * time.Second,
		LongPoll:      25 * time.Second,
		Join:          5 * time.Second,
		Verify:        3 * time.Minute,
		StagedHold:    60 * time.Second,
		Online:        90 * time.Second,
		PendingTTL:    10 * time.Minute,
		Repair:        10 * time.Minute,
		Retry:         30 * time.Second,
		ButtonAdopt:   2 * time.Minute,
		PrimaryClaim:  30 * time.Second,
		ContactBudget: 90 * time.Second,
		SyncRetry:     3 * time.Second,
		Sample:        10 * time.Second,
		Health:        10 * time.Second,
		Persist:       90 * time.Second,
		UpgradeNode:   15 * time.Minute,
		SchedulePoll:  15 * time.Second,
		RoutingGrace:  2 * time.Minute,
		HealAfter:     5 * time.Minute,
		RouteGrace:    10 * time.Minute,
	}
}

// Options configure an Agent.
type Options struct {
	StateDir    string
	ClusterAddr string // listen address for the node-to-node API
	ClusterPort int    // advertised in beacons
	AdminPort   int    // advertised for UI links
	Sys         System
	Disc        Discovery
	Timings     Timings
	Logf        func(format string, a ...any)
	Warnf       func(format string, a ...any) // failures; nil: Logf
	// Version is this build's version, reported to the primary.
	Version string
	// FirmwareDir holds uploaded and downloaded images (RAM on a node).
	FirmwareDir string
	// Notify receives cluster events on the primary (for SNMP traps). It is
	// called from its own goroutine with the SNMP settings current at the
	// time of the event.
	Notify func(Event, config.SNMP)
}

// Pending is a join request awaiting approval.
type Pending struct {
	ID   string    `json:"id"`
	Name string    `json:"name"`
	Addr string    `json:"addr"`
	At   time.Time `json:"at"`
}

// MemberReport is what a member last told the primary.
type MemberReport struct {
	Report
	At   time.Time `json:"at"`
	Addr string    `json:"addr"`
}

type claim struct {
	epoch uint64
	at    time.Time
}

type verifyState struct {
	newDoc, prevDoc *config.Cluster
	usingPrev       bool
	deadline        time.Time
	flips           int
	// since is when the current candidate config finished applying. Only
	// requests started after it prove anything: an exchange that began on
	// the old link says nothing about the new one.
	since time.Time
}

// Agent is the running node.
type Agent struct {
	opt   Options
	t     Timings
	id    *identity.Identity
	sys   System
	disc  Discovery
	db    *store
	logf  func(string, ...any)
	warnf func(string, ...any) // failures

	mu       sync.Mutex
	st       *State
	heard    map[string]map[string]*discovery.Heard // node -> family -> beacon
	claims   map[string]claim                       // roster nodes claiming primary
	adoptEnd time.Time
	pending  map[string]*Pending
	reports  map[string]*MemberReport
	fetched  map[string]uint64 // member -> highest version it fetched
	reboots  map[string]bool
	holdEnd  time.Time
	contact  time.Time // member: last successful exchange with the primary
	verify   *verifyState
	heal     routingHeal // member: local routing override
	// routingLast is how the last routing switch ended (primary).
	routingLast *RoutingResult
	notify      chan struct{} // closed when the document changes
	kick        chan struct{}

	// Results of the last apply.
	lastOut    *render.Output
	applyErr   string
	appliedVer uint64
	appliedGen uint64
	appliedDoc *config.Cluster // what the radios are actually running
	failedVer  uint64

	clients map[string]*http.Client
	logged  map[string]time.Time // rate limiting for repeated errors

	sampler   *telemetry.Sampler
	tel       telemetryState // primary-side tracking, guarded by mu
	meshMAC   string         // this node's mesh interface MAC, for beacons
	bridgeMAC string         // br-lan MAC, for beacons
	wired     map[string]*wiredTrack
	edgePorts []string

	runCtx context.Context
	fw     fwState          // primary: uploaded image and rollout
	memUp  *UpgradeProgress // member: upgrade in progress

	// diagMu allows one diagnostic collection at a time; each runs a few
	// dozen commands and there is no reason to run two.
	diagMu sync.Mutex

	wf       wifiState      // radio management, guarded by mu
	hist     historyState   // configuration history (primary), guarded by mu
	alerts   *alerts.Sender // started by Run
	alertsFP string         // fingerprint of the configured targets
	hkick    chan struct{}  // wakes the health loop early
	started  time.Time      // when Run began
	slots    slotState
	devs     devState
	speed    speedState
	tools    toolState
	// toolRunner runs batctl for the mesh tools; tests replace it.
	toolRunner diag.LineRunner
	netView    netViewState
	// recovering is set while the primary fetches a newer configuration
	// from a member after its own firmware fell back.
	recovering bool
	lastGood   *render.Output // last render applied without error
}

// New loads state and identity. It does not start anything.
func New(opt Options) (*Agent, error) {
	if opt.Sys == nil || opt.Disc == nil {
		return nil, errors.New("Sys and Disc are required")
	}
	if opt.Timings == (Timings{}) {
		opt.Timings = DefaultTimings()
	}
	if opt.Timings.SchedulePoll <= 0 { // tests set only the timings they care about
		opt.Timings.SchedulePoll = DefaultTimings().SchedulePoll
	}
	if opt.Logf == nil {
		opt.Logf = log.Printf
	}
	if opt.Warnf == nil {
		opt.Warnf = opt.Logf
	}
	if opt.FirmwareDir == "" {
		opt.FirmwareDir = filepath.Join(os.TempDir(), "trellis-fw")
	}
	id, err := identity.LoadOrCreate(opt.StateDir)
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	db := newStore(opt.StateDir)
	st, err := db.load()
	if err != nil {
		return nil, err
	}
	if st.Cluster != nil {
		if err := st.Cluster.Validate(); err != nil {
			return nil, fmt.Errorf("stored cluster document invalid: %w", err)
		}
		if !st.Cluster.IsMember(id.ID) {
			opt.Logf("stored cluster does not list this node; returning to seeking")
			st = &State{Role: RoleSeeking}
		}
	}
	a := &Agent{
		opt: opt, t: opt.Timings, id: id, sys: opt.Sys, disc: opt.Disc, db: db, logf: opt.Logf, warnf: opt.Warnf,
		st:      st,
		heard:   map[string]map[string]*discovery.Heard{},
		claims:  map[string]claim{},
		pending: map[string]*Pending{},
		reports: map[string]*MemberReport{},
		fetched: map[string]uint64{},
		reboots: map[string]bool{},
		notify:  make(chan struct{}),
		kick:    make(chan struct{}, 1),
		hkick:   make(chan struct{}, 1),
		clients: map[string]*http.Client{},
		logged:  map[string]time.Time{},
	}
	a.tel.reset()
	a.wired = map[string]*wiredTrack{}
	if a.t.Sample > 0 {
		a.sampler = telemetry.NewSampler(a.collectStatus, a.t.Sample)
	}
	return a, nil
}

// ID returns this node's identity hash.
func (a *Agent) ID() string { return a.id.ID }

// Identity exposes the TLS identity (the admin server uses the same cert).
func (a *Agent) Identity() *identity.Identity { return a.id }

// Run starts every loop and blocks until ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	a.mu.Lock()
	a.runCtx = ctx
	a.started = time.Now()
	a.alerts = alerts.New(ctx, a.warnf)
	a.mu.Unlock()
	ln, err := net.Listen("tcp", a.opt.ClusterAddr)
	if err != nil {
		return fmt.Errorf("cluster listener: %w", err)
	}
	if a.opt.ClusterPort == 0 {
		a.mu.Lock()
		a.opt.ClusterPort = ln.Addr().(*net.TCPAddr).Port
		a.mu.Unlock()
	}
	srv := a.clusterServer()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	go func() {
		if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.warnf("cluster server: %v", err)
		}
	}()

	go a.disc.Receive(ctx, a.onBeacon)
	go a.beaconLoop(ctx)
	go a.reconcileLoop(ctx)
	go a.roleLoop(ctx)
	go a.ledLoop(ctx)
	if a.sampler != nil {
		go a.sampler.Run(ctx)
	}
	go a.healthLoop(ctx)
	go a.slotLoop(ctx)
	a.kickReconcile()
	<-ctx.Done()
	a.mu.Lock()
	a.devicesSaveLocked(time.Now())
	a.mu.Unlock()
	return nil
}

func (a *Agent) kickReconcile() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

// docChangedLocked wakes long-pollers. Caller holds mu.
func (a *Agent) docChangedLocked() {
	close(a.notify)
	a.notify = make(chan struct{})
}

// saveLocked persists state. Caller holds mu.
func (a *Agent) saveLocked() error {
	return a.db.save(a.st)
}

// ---------------------------------------------------------------- beacons

func (a *Agent) beacon() discovery.Beacon {
	a.mu.Lock()
	defer a.mu.Unlock()
	b := discovery.Beacon{Node: a.id.ID, APIPort: a.opt.ClusterPort, AdminPort: a.opt.AdminPort}
	switch a.st.Role {
	case RoleSeeking:
		b.Kind = discovery.KindSeeking
		b.Name = a.hostnameLocked()
	case RoleMember, RolePrimary:
		c := a.st.Cluster
		b.Kind = discovery.KindMember
		if a.st.Role == RolePrimary {
			b.Kind = discovery.KindPrimary
			b.Adopting = time.Now().Before(a.adoptEnd)
		}
		b.Cluster, b.Epoch, b.Version, b.Network = c.ID, c.Epoch, c.Version, c.Name
		b.Name = a.hostnameLocked()
		b.MeshMAC = a.meshMAC
		b.BridgeMAC = a.bridgeMAC
	}
	return b
}

func (a *Agent) beaconLoop(ctx context.Context) {
	tk := time.NewTicker(a.t.Beacon)
	defer tk.Stop()
	for {
		a.disc.Send(a.beacon())
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

func family(h *discovery.Heard) string {
	if h.IP.To4() != nil {
		return "v4"
	}
	return "v6"
}

func (a *Agent) onBeacon(h *discovery.Heard) {
	if h.Node == a.id.ID || !config.ValidNodeID(h.Node) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	m := a.heard[h.Node]
	if m == nil {
		m = map[string]*discovery.Heard{}
		a.heard[h.Node] = m
	}
	m[family(h)] = h

	if h.Kind != discovery.KindPrimary || a.st.Cluster == nil || h.Cluster != a.st.Cluster.ID {
		return
	}
	if !a.st.Cluster.IsMember(h.Node) {
		return
	}
	a.claims[h.Node] = claim{epoch: h.Epoch, at: h.At}
	if a.st.Role == RolePrimary && beats(h.Epoch, h.Node, a.st.Cluster.Epoch, a.id.ID) {
		a.warnf("node %s claims primary at epoch %d (ours %d); stepping down", short(h.Node), h.Epoch, a.st.Cluster.Epoch)
		a.st.Role = RoleMember
		a.contact = time.Time{}
		if err := a.saveLocked(); err != nil {
			a.warnf("save: %v", err)
		}
		a.docChangedLocked()
		a.kickReconcile()
	}
}

// beats reports whether claim (e1,id1) outranks (e2,id2).
func beats(e1 uint64, id1 string, e2 uint64, id2 string) bool {
	if e1 != e2 {
		return e1 > e2
	}
	return id1 < id2
}

// addrLocked returns the best known API address for node, preferring
// link-local IPv6 (independent of DHCP) when recently heard.
func (a *Agent) addrLocked(node string) string {
	m := a.heard[node]
	if m == nil {
		return ""
	}
	cutoff := time.Now().Add(-3 * a.t.Beacon)
	if h := m["v6"]; h != nil && h.At.After(cutoff) {
		return h.HostPort()
	}
	if h := m["v4"]; h != nil && h.At.After(cutoff) {
		return h.HostPort()
	}
	// Stale is better than nothing; the request will fail fast if wrong.
	for _, f := range []string{"v6", "v4"} {
		if h := m[f]; h != nil {
			return h.HostPort()
		}
	}
	return ""
}

// currentPrimaryLocked picks the primary a member should follow: the best
// live claim from a roster node, else the document's primary.
func (a *Agent) currentPrimaryLocked() string {
	c := a.st.Cluster
	best, bestEpoch := c.Primary, c.Epoch
	cutoff := time.Now().Add(-a.t.PrimaryClaim)
	ids := make([]string, 0, len(a.claims))
	for id := range a.claims {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		cl := a.claims[id]
		if cl.at.Before(cutoff) || !c.IsMember(id) || cl.epoch < c.Epoch {
			continue
		}
		if id == best {
			continue
		}
		if beats(cl.epoch, id, bestEpoch, best) {
			best, bestEpoch = id, cl.epoch
		}
	}
	return best
}

func (a *Agent) hostnameLocked() string {
	if a.st.Cluster != nil {
		if n, ok := a.st.Cluster.Node(a.id.ID); ok {
			return n.Name
		}
	}
	return "trellis-" + a.id.Short()
}

// ---------------------------------------------------------------- LEDs

func (a *Agent) ledState() platform.LEDState {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.st.Role == RoleSeeking:
		return platform.LEDSeeking
	case a.st.Role == RolePrimary && time.Now().Before(a.adoptEnd):
		return platform.LEDAdopting
	case a.applyErr != "":
		return platform.LEDTrouble
	case a.st.Role == RoleMember && time.Since(a.contact) > a.t.ContactBudget:
		return platform.LEDTrouble
	default:
		return platform.LEDHealthy
	}
}

func (a *Agent) ledLoop(ctx context.Context) {
	tk := time.NewTicker(2 * time.Second)
	defer tk.Stop()
	last := platform.LEDState(-1)
	for {
		if s := a.ledState(); s != last {
			a.sys.SetLED(s)
			last = s
		}
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// logEvery logs at most once per interval for a given key, so a failure
// that repeats every few seconds is visible without flooding the log.
func (a *Agent) logEvery(key string, every time.Duration, format string, args ...any) {
	a.mu.Lock()
	last := a.logged[key]
	if time.Since(last) < every {
		a.mu.Unlock()
		return
	}
	a.logged[key] = time.Now()
	a.mu.Unlock()
	a.warnf(format, args...)
}
