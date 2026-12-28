package node

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/discovery"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/uci"
)

// ---------------------------------------------------------------- fakes

// bus delivers beacons between in-process agents. Links can be cut to model
// a node falling off the network.
type bus struct {
	mu    sync.Mutex
	subs  map[string]func(*discovery.Heard) // node id -> receiver
	cut   map[string]bool
	ready map[*fakeDisc]bool
}

func newBus() *bus { return &bus{subs: map[string]func(*discovery.Heard){}, cut: map[string]bool{}} }

type fakeDisc struct {
	b  *bus
	id string
}

func (d *fakeDisc) Send(b discovery.Beacon) {
	d.b.mu.Lock()
	if d.b.cut[d.id] {
		d.b.mu.Unlock()
		return
	}
	var fns []func(*discovery.Heard)
	for id, fn := range d.b.subs {
		if id != d.id && !d.b.cut[id] {
			fns = append(fns, fn)
		}
	}
	d.b.mu.Unlock()
	b.V = 1
	for _, fn := range fns {
		fn(&discovery.Heard{Beacon: b, IP: net.ParseIP("127.0.0.1"), At: time.Now()})
	}
}

func (d *fakeDisc) Receive(ctx context.Context, fn func(*discovery.Heard)) {
	d.b.mu.Lock()
	d.b.subs[d.id] = fn
	d.b.mu.Unlock()
	<-ctx.Done()
}

type fakeSys struct {
	mu      sync.Mutex
	applied []string
	leds    []platform.LEDState
	reboots int
	stat    *platform.Status    // returned by CollectStatus when set
	onApply func(script string) // runs inside Apply, before it returns

	boot         string // kernel boot id; a new fakeSys is a new boot
	checkProblem string // makes FirmwareCheck refuse the image
	notTrellis   bool   // image has no Trellis marker
	imageVersion string // Trellis version in the image (default 9.9.9-r1)
	onFlash      func(path string)

	// Radio management.
	wifiCalls []string // "nr ifname n", "btm ifname mac", "beacon ...", "switch ifname freq", "quiet"
	scan      func(ifname string) ([]platform.ScanBSS, []platform.Survey, error)
	switchErr error

	// Firmware slots: slot 0 means a single-slot board.
	slot     int
	env      map[string]string
	confirms int

	unsynced bool // ntpd has not vouched for the clock
}

func (f *fakeSys) wcall(format string, a ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.wifiCalls = append(f.wifiCalls, fmt.Sprintf(format, a...))
	return nil
}

func (f *fakeSys) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.wifiCalls...)
}

func (f *fakeSys) SetNeighbors(ifname string, list []platform.NREntry) error {
	return f.wcall("nr %s %d", ifname, len(list))
}
func (f *fakeSys) BSSTransition(ifname, mac string, nrs []string) error {
	return f.wcall("btm %s %s %d", ifname, mac, len(nrs))
}
func (f *fakeSys) BeaconRequest(ifname, mac string, mode, opClass, ch int, ssid string) error {
	return f.wcall("beacon %s %s %d/%d", ifname, mac, opClass, ch)
}
func (f *fakeSys) Scan(ifname string, ap bool) ([]platform.ScanBSS, []platform.Survey, error) {
	_ = f.wcall("scan %s %v", ifname, ap)
	f.mu.Lock()
	fn := f.scan
	f.mu.Unlock()
	if fn == nil {
		return nil, nil, nil
	}
	return fn(ifname)
}
func (f *fakeSys) SwitchChannel(ifname string, sw platform.ChanSwitch) error {
	_ = f.wcall("switch %s %d/%d/%d", ifname, sw.Freq, sw.Center, sw.Width)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.switchErr
}
func (f *fakeSys) SetTxPower(ifname string, dBm int) error {
	return f.wcall("power %s %d", ifname, dBm)
}
func (f *fakeSys) Slots() (*platform.SlotInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.slot == 0 {
		return nil, nil
	}
	return platform.SlotInfoFromEnv(f.slot, f.env), nil
}
func (f *fakeSys) SetEnv(vars map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.env == nil {
		f.env = map[string]string{}
	}
	for k, v := range vars {
		if v == "" {
			delete(f.env, k)
		} else {
			f.env[k] = v
		}
	}
	return nil
}
func (f *fakeSys) SlotConfirm() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms++
	delete(f.env, "trellis_trial")
	delete(f.env, "trellis_failed")
	return nil
}
func (f *fakeSys) getenv(k string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.env[k]
}
func (f *fakeSys) ApplyQuiet(script string, keys []string) (*platform.ApplyResult, error) {
	_ = f.wcall("quiet")
	return f.Apply(script, keys)
}

func (f *fakeSys) FirmwareCheck(path string) (*platform.FirmwareInfo, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	fi := &platform.FirmwareInfo{Dist: "OpenWrt", Version: "25.12.6", Devices: []string{"linksys,mx4300"}, Valid: f.checkProblem == "", Trellis: "9.9.9-r1"}
	if f.notTrellis {
		fi.Trellis = ""
	} else if f.imageVersion != "" {
		fi.Trellis = f.imageVersion
	}
	fi.Problem = f.checkProblem
	return fi, nil
}

func (f *fakeSys) Clock() platform.ClockState {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.unsynced {
		return platform.ClockState{}
	}
	return platform.ClockState{Synced: true, Stratum: 2, Event: "periodic", At: time.Now().Add(-time.Minute)}
}

func (f *fakeSys) Diag(context.Context) []platform.DiagFile {
	return []platform.DiagFile{{Name: "logs/logread.txt", Data: []byte("fake log\n")}}
}

func (f *fakeSys) Flash(path string) error {
	f.mu.Lock()
	h := f.onFlash
	f.mu.Unlock()
	if h != nil {
		h(path)
	}
	return nil
}

func (f *fakeSys) setStatus(st *platform.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stat = st
}

const wirelessShow = `wireless.radio0=wifi-device
wireless.radio0.band='5g'
wireless.radio0.path='p0'
wireless.radio1=wifi-device
wireless.radio1.band='2g'
wireless.radio1.path='p1'
wireless.radio2=wifi-device
wireless.radio2.band='5g'
wireless.radio2.path='p2'
`

func (f *fakeSys) ShowConfig(cfg string) (*uci.Config, error) {
	switch cfg {
	case "wireless":
		return uci.ParseShow(cfg, wirelessShow)
	case "system":
		return uci.ParseShow(cfg, "system.s=system\nsystem.s.hostname='OpenWrt'\n")
	default:
		return &uci.Config{Name: cfg}, nil
	}
}

func chans(a, b int) []int {
	var out []int
	for i := a; i <= b; i += 4 {
		out = append(out, i)
	}
	return out
}

var highBand = append(chans(100, 144), chans(149, 165)...)

func (f *fakeSys) Radios(*uci.Config) ([]platform.Radio, error) {
	return []platform.Radio{
		{Name: "radio0", Index: 0, Band: "5g", HTFamily: "HE", MaxWidth: 160, Channels: chans(36, 64)},
		{Name: "radio1", Index: 1, Band: "2g", HTFamily: "HE", MaxWidth: 40, MaxPower: 23},
		{Name: "radio2", Index: 2, Band: "5g", HTFamily: "HE", MaxWidth: 160, Channels: highBand},
	}, nil
}

func (f *fakeSys) EthernetPorts() ([]string, error) { return []string{"lan1", "wan"}, nil }

func (f *fakeSys) Apply(script string, keys []string) (*platform.ApplyResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	changed := len(f.applied) == 0 || f.applied[len(f.applied)-1] != script
	if changed {
		f.applied = append(f.applied, script)
	}
	if f.onApply != nil {
		f.onApply(script)
	}
	return &platform.ApplyResult{Changed: changed}, nil
}

func (f *fakeSys) Rollback(platform.Snapshot) error { return nil }

func (f *fakeSys) CollectStatus(ports, ifnames []string, meshIf string) *platform.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stat != nil {
		c := *f.stat
		c.Clients = append([]platform.Client(nil), f.stat.Clients...)
		c.Neighbors = append([]platform.Neighbor(nil), f.stat.Neighbors...)
		if c.BootID == "" {
			c.BootID = f.boot
		}
		return &c
	}
	return &platform.Status{Uptime: 42, BootID: f.boot}
}

func (f *fakeSys) SetLED(s platform.LEDState) {
	f.mu.Lock()
	f.leds = append(f.leds, s)
	f.mu.Unlock()
}

func (f *fakeSys) Reboot() {
	f.mu.Lock()
	f.reboots++
	f.mu.Unlock()
}

func (f *fakeSys) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.applied) == 0 {
		return ""
	}
	return f.applied[len(f.applied)-1]
}

func (f *fakeSys) history() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.applied...)
}

// ---------------------------------------------------------------- harness

type tnode struct {
	*Agent
	sys    *fakeSys
	cancel context.CancelFunc
	dir    string
	events chan Event // from Options.Notify
}

func fastTimings() Timings {
	return Timings{
		Beacon:        30 * time.Millisecond,
		Report:        100 * time.Millisecond,
		LongPoll:      300 * time.Millisecond,
		Join:          50 * time.Millisecond,
		Verify:        800 * time.Millisecond,
		StagedHold:    2 * time.Second,
		Online:        time.Second,
		PendingTTL:    time.Minute,
		Repair:        time.Hour,
		Retry:         200 * time.Millisecond,
		ButtonAdopt:   time.Minute,
		PrimaryClaim:  500 * time.Millisecond,
		ContactBudget: time.Second,
		SyncRetry:     50 * time.Millisecond,
	}
}

func start(t *testing.T, b *bus, dir string) *tnode {
	t.Helper()
	return startWith(t, b, dir, fastTimings())
}

func startWith(t *testing.T, b *bus, dir string, tm Timings, setup ...func(*fakeSys)) *tnode {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	sys := &fakeSys{boot: fmt.Sprintf("boot-%d", time.Now().UnixNano())}
	for _, fn := range setup {
		fn(sys)
	}
	tmp := &fakeDisc{b: b}
	events := make(chan Event, 64)
	a, err := New(Options{
		StateDir:    dir,
		ClusterAddr: "127.0.0.1:0",
		Sys:         sys,
		Disc:        tmp,
		Timings:     tm,
		Version:     "test-" + filepath.Base(dir),
		FirmwareDir: filepath.Join(dir, "fw"),
		Logf: func(f string, args ...any) {
			t.Logf("%s %s: "+f, append([]any{time.Now().Format("05.000"), dir[len(dir)-3:]}, args...)...)
		},
		Notify: func(ev Event, _ config.SNMP) { events <- ev },
	})
	if err != nil {
		t.Fatal(err)
	}
	tmp.id = a.ID()
	ctx, cancelCtx := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.Run(ctx)
	}()
	// Stopping waits for Run to return: it saves state on the way out,
	// which must not race a restart on the same directory or its removal.
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			cancelCtx()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Errorf("agent did not stop")
			}
		})
	}
	n := &tnode{Agent: a, sys: sys, cancel: cancel, dir: dir, events: events}
	t.Cleanup(cancel)
	return n
}

func eventually(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func (n *tnode) version() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.st.Cluster == nil {
		return 0
	}
	return n.st.Cluster.Version
}

func (n *tnode) applied() uint64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.appliedVer
}

func setupPrimary(t *testing.T, n *tnode) {
	t.Helper()
	err := n.CreateCluster(SetupParams{
		Password: "correct horse battery", NetworkName: "Home", NodeName: "office",
		Country: "US", SSID: "HomeNet", Key: "hunter2hunter2",
	})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "primary applies", 3*time.Second, func() bool { return n.applied() == n.version() })
}

// ---------------------------------------------------------------- tests

func TestAdoptSyncForgetPromote(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	m := start(t, b, "")
	eventually(t, "seeking render", 3*time.Second, func() bool { return strings.Contains(m.sys.last(), "mode='sta'") })

	setupPrimary(t, p)
	if !strings.Contains(p.sys.last(), "ssid='HomeNet'") {
		t.Fatal("primary did not render the SSID")
	}

	// Without an adoption window the member only becomes pending.
	eventually(t, "pending request", 3*time.Second, func() bool {
		v, _ := p.View()
		return v != nil && len(v.Pending) == 1 && v.Pending[0].ID == m.ID()
	})
	if m.role() != RoleSeeking {
		t.Fatal("joined without approval")
	}

	// Button press opens the window and the member is adopted.
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "setup AP while adopting", 3*time.Second, func() bool { return strings.Contains(p.sys.last(), "tr_setup.mode='ap'") })
	eventually(t, "member joins", 5*time.Second, func() bool { return m.role() == RoleMember })
	eventually(t, "member applies", 3*time.Second, func() bool {
		return m.applied() == p.version() && strings.Contains(m.sys.last(), "mesh_id=")
	})
	eventually(t, "member online in view", 3*time.Second, func() bool {
		v, _ := p.View()
		for _, n := range v.Nodes {
			if n.ID == m.ID() && n.Online {
				return true
			}
		}
		return false
	})

	// An SSID edit reaches the member.
	if _, err := p.Mutate(func(c *config.Cluster) error {
		c.SSIDs[0].Name = "HomeNet 2"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "member gets SSID change", 3*time.Second, func() bool {
		return strings.Contains(m.sys.last(), "ssid='HomeNet 2'")
	})

	// Member state survives a restart.
	m.cancel()
	time.Sleep(100 * time.Millisecond)
	m2 := start(t, b, m.dir)
	if m2.role() != RoleMember || m2.ID() != m.ID() {
		t.Fatal("member state or identity not persisted")
	}
	eventually(t, "restarted member applies", 3*time.Second, func() bool { return m2.applied() == p.version() })

	// Promote the member. The old primary must step down and follow.
	if err := m2.Promote(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "old primary steps down", 3*time.Second, func() bool { return p.role() == RoleMember })
	eventually(t, "old primary follows new primary", 3*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.st.Cluster.Primary == m2.ID() && p.st.Cluster.Epoch == 2
	})

	// The new primary removes the old one, which resets itself.
	if err := m2.Forget(p.ID()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "forgotten node returns to seeking", 3*time.Second, func() bool { return p.role() == RoleSeeking })
	eventually(t, "forgotten node renders seeking config", 3*time.Second, func() bool {
		return strings.Contains(p.sys.last(), "mode='sta'")
	})
	if _, err := os.Stat(p.dir + "/node.key"); err != nil {
		t.Fatal("identity should survive leaving a cluster")
	}
}

func TestApproveFromUI(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	setupPrimary(t, p)
	m := start(t, b, "")
	eventually(t, "pending", 3*time.Second, func() bool {
		v, _ := p.View()
		return v != nil && len(v.Pending) == 1
	})
	if err := p.Approve(m.ID()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "approved node joins", 3*time.Second, func() bool { return m.role() == RoleMember })
	if err := p.UpdateNode(m.ID(), NodeUpdate{Name: ptr("kitchen")}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "rename reaches node hostname", 3*time.Second, func() bool {
		return strings.Contains(m.sys.last(), "hostname='kitchen'")
	})
	if err := p.UpdateNode(m.ID(), NodeUpdate{Name: ptr("office")}); err == nil {
		t.Fatal("duplicate node name accepted")
	}
}

func ptr[T any](v T) *T { return &v }

// The primary must not move the backhaul before online members have
// fetched the new document.
func TestStagedBackhaulChange(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	setupPrimary(t, p)
	if _, err := p.OpenAdoption(time.Minute); err != nil {
		t.Fatal(err)
	}
	m := start(t, b, "")
	eventually(t, "joined", 5*time.Second, func() bool { return m.role() == RoleMember })
	if _, err := p.OpenAdoption(0); err != nil {
		t.Fatal(err)
	}
	eventually(t, "member online", 3*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.reports[m.ID()] != nil
	})

	// Stop the member outright. Cutting beacons is not enough: a long-poll
	// already in flight would still deliver the new document. It reported
	// moments ago, so the primary still counts it as online and must hold.
	p.mu.Lock()
	p.t.Online = 5 * time.Second
	p.mu.Unlock()
	m.cancel()
	time.Sleep(50 * time.Millisecond)

	doc, err := p.Mutate(func(c *config.Cluster) error {
		c.Backhaul.Channel = 157
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(p.sys.last(), "radio2.channel='157'") {
		t.Fatal("primary moved backhaul before the member fetched")
	}

	// The member comes back, fetches, applies; then the primary follows.
	m = start(t, b, m.dir)
	defer func() {
		if t.Failed() {
			pv, _ := m.RenderPreview()
			for _, l := range strings.Split(pv, "\n") {
				if strings.Contains(l, "radio2.channel") {
					t.Logf("preview now: %s", l)
				}
			}
			m.mu.Lock()
			t.Logf("verify=%+v failed=%d prev=%v", m.verify, m.failedVer, m.st.Prev != nil)
			m.mu.Unlock()
			ls := m.Local()
			t.Logf("member local: role=%s ver=%d applied=%d contact=%v primary=%s err=%q", ls.Role, m.version(), m.applied(), ls.LastContact, ls.Primary, ls.Report.ApplyError)
			for i, h := range m.sys.history() {
				for _, l := range strings.Split(h, "\n") {
					if strings.Contains(l, "radio2.channel") {
						t.Logf("member apply %d: %s", i, l)
					}
				}
			}
		}
	}()
	t.Logf("%s waiting for member", time.Now().Format("05.000"))
	eventually(t, "member on new channel", 3*time.Second, func() bool {
		return strings.Contains(m.sys.last(), "radio2.channel='157'")
	})
	eventually(t, "primary follows", 3*time.Second, func() bool {
		return strings.Contains(p.sys.last(), "radio2.channel='157'") && p.applied() == doc.Version
	})
	eventually(t, "member verified", 3*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.verify == nil && m.failedVer == 0
	})
}

// A member that cannot reach the primary after a backhaul change falls back
// to the previous backhaul, and marks the version failed if the primary is
// reachable there.
func TestBackhaulRollback(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	setupPrimary(t, p)
	if _, err := p.OpenAdoption(time.Minute); err != nil {
		t.Fatal(err)
	}
	m := start(t, b, "")
	eventually(t, "joined", 5*time.Second, func() bool { return m.role() == RoleMember && m.applied() > 0 })
	_, _ = p.OpenAdoption(0)

	// Make the primary unable to apply anything (it stays on the old
	// backhaul) by holding its staged rollout forever.
	p.mu.Lock()
	p.t.StagedHold = time.Hour
	p.mu.Unlock()

	// The member will only be able to reach the primary while rendering the
	// previous version. Model that by cutting the member whenever its last
	// apply has the new channel; done inside Apply so no request can slip
	// through between the apply and the cut.
	m.sys.mu.Lock()
	m.sys.onApply = func(script string) {
		onNew := strings.Contains(script, "radio2.channel='157'")
		b.mu.Lock()
		b.cut[m.ID()] = onNew
		b.mu.Unlock()
		if onNew { // Apply runs without the agent lock held
			m.mu.Lock()
			m.heard = map[string]map[string]*discovery.Heard{}
			m.mu.Unlock()
		}
	}
	m.sys.mu.Unlock()

	doc, err := p.Mutate(func(c *config.Cluster) error {
		c.Backhaul.Channel = 157
		c.Backhaul.Width = 80
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "member marks the version failed and holds the old backhaul", 6*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.failedVer == doc.Version && m.verify == nil
	})
	if strings.Contains(m.sys.last(), "radio2.channel='157'") {
		t.Fatal("member should be back on the old channel")
	}
	eventually(t, "failure reported to primary", 3*time.Second, func() bool {
		v, _ := p.View()
		for _, n := range v.Nodes {
			if n.ID == m.ID() && n.Report != nil && n.Report.FailedVersion == doc.Version {
				return true
			}
		}
		return false
	})
}

func TestForgedPrimaryIgnored(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	setupPrimary(t, p)
	_, _ = p.OpenAdoption(time.Minute)
	m := start(t, b, "")
	eventually(t, "joined", 5*time.Second, func() bool { return m.role() == RoleMember })

	// A stranger (not in the roster) claims to be primary of our cluster at
	// a huge epoch. Nobody may follow it.
	p.mu.Lock()
	cid := p.st.Cluster.ID
	p.mu.Unlock()
	stranger := strings.Repeat("f", 32)
	for i := 0; i < 5; i++ {
		m.onBeacon(&discovery.Heard{Beacon: discovery.Beacon{V: 1, Kind: discovery.KindPrimary, Node: stranger, Cluster: cid, Epoch: 99, APIPort: 1}, IP: net.ParseIP("127.0.0.1"), At: time.Now()})
		p.onBeacon(&discovery.Heard{Beacon: discovery.Beacon{V: 1, Kind: discovery.KindPrimary, Node: stranger, Cluster: cid, Epoch: 99, APIPort: 1}, IP: net.ParseIP("127.0.0.1"), At: time.Now()})
	}
	if p.role() != RolePrimary {
		t.Fatal("primary stepped down for a non-member")
	}
	m.mu.Lock()
	cur := m.currentPrimaryLocked()
	m.mu.Unlock()
	if cur != p.ID() {
		t.Fatal("member follows a non-member claim")
	}
}

func TestAdminPassword(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	setupPrimary(t, p)
	if !p.CheckAdmin("correct horse battery") || p.CheckAdmin("wrong") {
		t.Fatal("password check")
	}
	if err := p.ChangePassword("wrong", "another good password"); err == nil {
		t.Fatal("changed password without the current one")
	}
	if err := p.ChangePassword("correct horse battery", "another good password"); err != nil {
		t.Fatal(err)
	}
	if !p.CheckAdmin("another good password") {
		t.Fatal("new password not active")
	}
	v, _ := p.View()
	if v.Cluster.AdminHash != "" {
		t.Fatal("admin hash leaked into the view")
	}
}

var _ = fmt.Sprintf

// Regression: a link-local address with a zone (how nodes reach each other
// over the setup network and br-lan) must survive URL construction. String
// concatenation produced "invalid URL escape" and joins silently failed.
func TestRequestURLWithZone(t *testing.T) {
	for _, tc := range []struct{ addr, path, host, query string }{
		{"[fe80::8069:1aff:fe1e:6814%tr-setup]:4748", "/v1/join", "[fe80::8069:1aff:fe1e:6814%tr-setup]:4748", ""},
		{"[fe80::1%br-lan]:4748", "/v1/config?have=3&epoch=1", "[fe80::1%br-lan]:4748", "have=3&epoch=1"},
		{"192.168.1.58:4748", "/v1/report", "192.168.1.58:4748", ""},
	} {
		raw := requestURL(tc.addr, tc.path)
		req, err := http.NewRequest("GET", raw, nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.addr, err)
		}
		if req.URL.Host != tc.host || req.URL.RawQuery != tc.query {
			t.Fatalf("%s: got host %q query %q", tc.addr, req.URL.Host, req.URL.RawQuery)
		}
	}
}
