package node

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Firmware upgrades are driven by the primary:
//
//  1. An admin uploads an image to the primary, which checks it with the
//     device's own sysupgrade (board, metadata, checksum).
//  2. Members are upgraded one at a time, the ones furthest from the wired
//     network first, so no node reboots while another is downloading
//     through it. Each member is told to fetch the image from the primary
//     over the cluster API (mutual TLS), verifies its hash, checks it with
//     sysupgrade and installs it, keeping its configuration.
//  3. A member counts as upgraded once it reports again from a new boot.
//     A failure or a timeout stops the rollout; nodes already done stay
//     done and the rest are left alone.
//  4. The primary goes last, if asked to.
//
// A rollout can also be scheduled for later (overnight). The schedule lives
// in memory next to the image, which is in RAM too: a reboot of the primary
// drops both. It is checked against the wall clock, not a countdown, so a
// clock corrected by NTP after scheduling still fires at the intended time;
// a rollout more than an hour late (the clock jumped, the daemon was
// stopped) is not started at all, rather than at the wrong time of day.

// Upgrade states.
const (
	UpQueued      = "queued"
	UpDownloading = "downloading"
	UpChecking    = "checking"
	UpInstalling  = "installing"
	UpRebooting   = "rebooting"
	UpDone        = "done"
	UpFailed      = "failed"
	UpSkipped     = "skipped"
	UpCancelled   = "cancelled"
)

// Upgrade events.
const (
	EvUpgradeStarted = "upgrade_started"
	EvNodeUpgraded   = "node_upgraded"
	EvUpgradeFailed  = "upgrade_failed"
	// EvUpgradeScheduled and EvUpgradeUnscheduled mark a rollout set for
	// later and one taken off the schedule (cancelled or missed).
	EvUpgradeScheduled   = "upgrade_scheduled"
	EvUpgradeUnscheduled = "upgrade_unscheduled"
)

const (
	// maxScheduleAhead bounds how far ahead a rollout can be scheduled.
	maxScheduleAhead = 7 * 24 * time.Hour
)

// Variables so tests can shorten them.
var (
	// scheduleLead: a start time closer than this means "now".
	scheduleLead = time.Minute
	// scheduleGrace is how late a scheduled rollout may still start.
	scheduleGrace = time.Hour
)

// minSaneClock: a clock before this has not been set (the board has no
// RTC and boots with the image's build time until NTP answers).
var minSaneClock = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// Errors.
var (
	ErrNoImage          = errors.New("no firmware image uploaded")
	ErrImageInvalid     = errors.New("this firmware image was refused; see the problem shown with it")
	ErrUpgradeRunning   = errors.New("an upgrade is in progress")
	ErrUpgradeScheduled = errors.New("an upgrade is scheduled; cancel it first")
)

const maxImage = 128 << 20

// UpgradeProgress is what a member reports while upgrading.
type UpgradeProgress struct {
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// FirmwareImage is the uploaded image.
type FirmwareImage struct {
	Name     string                 `json:"name"`
	Size     int64                  `json:"size"`
	SHA256   string                 `json:"sha256"`
	Uploaded time.Time              `json:"uploaded"`
	Info     *platform.FirmwareInfo `json:"info"`
	// Warning is set for an image that is valid but worth a second look,
	// such as an older Trellis version than the primary runs.
	Warning string `json:"warning,omitempty"`
}

// NodeUpgrade is one node's place in a rollout.
type NodeUpgrade struct {
	Node     string    `json:"node"`
	Name     string    `json:"name"`
	State    string    `json:"state"`
	Detail   string    `json:"detail,omitempty"`
	From     string    `json:"from,omitempty"`
	To       string    `json:"to,omitempty"`
	Started  time.Time `json:"started,omitempty"`
	Finished time.Time `json:"finished,omitempty"`

	boot   string
	uptime int64
}

// UpgradeStatus is the firmware page.
type UpgradeStatus struct {
	Image     *FirmwareImage `json:"image"`
	Running   bool           `json:"running"`
	Cancelled bool           `json:"cancelled,omitempty"`
	Started   time.Time      `json:"started,omitempty"`
	Nodes     []NodeUpgrade  `json:"nodes"`
	Self      string         `json:"self"`
	// ScheduledAt is set while a rollout waits to start; ScheduledSelf says
	// whether it will include the primary.
	ScheduledAt   *time.Time `json:"scheduled_at,omitempty"`
	ScheduledSelf bool       `json:"scheduled_self,omitempty"`
	// Now and ClockSynced let the UI show the primary's idea of the time
	// next to a schedule, and warn when NTP has not set it.
	Now         time.Time `json:"now"`
	ClockSynced bool      `json:"clock_synced"`
	// ClockCheckedAt is when ntpd last reported on the clock; nil if it
	// has not since boot.
	ClockCheckedAt *time.Time `json:"clock_checked_at,omitempty"`
}

type fwState struct {
	image     *FirmwareImage
	running   bool
	cancelled bool
	started   time.Time
	nodes     []*NodeUpgrade

	schedAt   time.Time
	schedSelf bool
	schedStop chan struct{}
}

func (a *Agent) imagePath() string { return filepath.Join(a.opt.FirmwareDir, "image.bin") }

// ---------------------------------------------------------------- primary

// UploadFirmware stores and checks an image (primary only).
func (a *Agent) UploadFirmware(name string, r io.Reader) (*FirmwareImage, error) {
	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return nil, ErrNotPrimary
	}
	if a.fw.running {
		a.mu.Unlock()
		return nil, ErrUpgradeRunning
	}
	if !a.fw.schedAt.IsZero() {
		a.mu.Unlock()
		return nil, ErrUpgradeScheduled
	}
	a.fw.image = nil
	a.mu.Unlock()

	sum, size, err := a.receive(r, a.imagePath(), maxImage)
	if err != nil {
		return nil, err
	}
	info, err := a.sys.FirmwareCheck(a.imagePath())
	if err != nil {
		os.Remove(a.imagePath())
		return nil, err
	}
	requireTrellis(info)
	img := &FirmwareImage{Name: filepath.Base(name), Size: size, SHA256: sum, Uploaded: time.Now(), Info: info}
	if info.Valid && olderVersion(info.Trellis, a.opt.Version) {
		img.Warning = fmt.Sprintf("This image is Trellis %s, older than the %s this node runs. Nodes are downgraded; a configuration written by a newer version may not be understood.", info.Trellis, a.opt.Version)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fw.running {
		return nil, ErrUpgradeRunning
	}
	if !a.fw.schedAt.IsZero() {
		return nil, ErrUpgradeScheduled
	}
	a.fw.image = img
	a.fw.nodes = nil
	a.fw.cancelled = false
	return img, nil
}

// receive writes r to path, returning its SHA-256 and size.
func (a *Agent) receive(r io.Reader, path string, max int64) (string, int64, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", 0, err
	}
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, max+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > max {
		err = fmt.Errorf("image larger than %d MB", max>>20)
	}
	if err == nil && n == 0 {
		err = errors.New("empty file")
	}
	if err != nil {
		os.Remove(tmp)
		return "", 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// DiscardFirmware drops the uploaded image.
func (a *Agent) DiscardFirmware() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fw.running {
		return ErrUpgradeRunning
	}
	if !a.fw.schedAt.IsZero() {
		return ErrUpgradeScheduled
	}
	a.fw.image, a.fw.nodes = nil, nil
	os.Remove(a.imagePath())
	return nil
}

// UpgradeStatus reports the image and rollout.
func (a *Agent) UpgradeStatus() UpgradeStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	us := UpgradeStatus{Image: a.fw.image, Running: a.fw.running, Cancelled: a.fw.cancelled, Started: a.fw.started, Nodes: []NodeUpgrade{}, Self: a.id.ID,
		Now: time.Now().UTC().Round(time.Second)}
	if c := a.sys.Clock(); !c.At.IsZero() {
		at := c.At.UTC()
		us.ClockSynced, us.ClockCheckedAt = c.Synced, &at
	}
	if !a.fw.schedAt.IsZero() {
		at := a.fw.schedAt
		us.ScheduledAt, us.ScheduledSelf = &at, a.fw.schedSelf
	}
	for _, n := range a.fw.nodes {
		us.Nodes = append(us.Nodes, *n)
	}
	return us
}

// CancelUpgrade stops the rollout after the node being upgraded now, or
// takes a scheduled rollout off the schedule.
func (a *Agent) CancelUpgrade() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fw.running {
		a.fw.cancelled = true
	}
	if !a.fw.schedAt.IsZero() {
		a.unscheduleLocked("cancelled")
	}
}

func (a *Agent) unscheduleLocked(why string) {
	a.eventLocked(Event{Kind: EvUpgradeUnscheduled, Node: a.id.ID, Detail: fmt.Sprintf("rollout set for %s %s", a.fw.schedAt.UTC().Format("2006-01-02 15:04 UTC"), why)})
	if a.fw.schedStop != nil {
		close(a.fw.schedStop)
	}
	a.fw.schedAt, a.fw.schedSelf, a.fw.schedStop = time.Time{}, false, nil
}

// upgradeOrderLocked sorts members furthest-from-wired first.
func (a *Agent) upgradeOrderLocked(now time.Time) []string {
	c := a.st.Cluster
	status := map[string]*platform.Status{}
	for id, r := range a.reports {
		if now.Sub(r.At) < a.t.Online && r.Status != nil {
			status[id] = r.Status
		}
	}
	macNode := map[string]string{}
	for id, st := range status {
		for _, m := range st.MeshMACs {
			macNode[strings.ToLower(m)] = id
		}
	}
	adj := map[string][]string{}
	for id, st := range status {
		for _, nb := range st.Neighbors {
			if p := macNode[strings.ToLower(nb.MAC)]; p != "" {
				adj[id] = append(adj[id], p)
				adj[p] = append(adj[p], id)
			}
		}
	}
	depth := map[string]int{a.id.ID: 0}
	queue := []string{a.id.ID}
	for id, st := range status {
		if len(st.Wired) > 0 {
			depth[id] = 0
			queue = append(queue, id)
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, o := range adj[id] {
			if _, ok := depth[o]; !ok {
				depth[o] = depth[id] + 1
				queue = append(queue, o)
			}
		}
	}
	var ids []string
	for _, n := range c.Nodes {
		if n.ID != a.id.ID {
			ids = append(ids, n.ID)
		}
	}
	d := func(id string) int {
		if v, ok := depth[id]; ok {
			return v
		}
		return 1 << 20 // unknown: treat as furthest
	}
	sort.SliceStable(ids, func(i, j int) bool {
		if d(ids[i]) != d(ids[j]) {
			return d(ids[i]) > d(ids[j])
		}
		return a.nodeNameLocked(ids[i]) < a.nodeNameLocked(ids[j])
	})
	return ids
}

// StartUpgrade begins a rollout of the uploaded image now or, when at is
// set and more than a minute away, schedules it for then.
func (a *Agent) StartUpgrade(includeSelf bool, at time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return ErrNotPrimary
	}
	if a.fw.running {
		return ErrUpgradeRunning
	}
	if !a.fw.schedAt.IsZero() {
		return ErrUpgradeScheduled
	}
	img := a.fw.image
	if img == nil {
		return ErrNoImage
	}
	if img.Info == nil || !img.Info.Valid {
		return ErrImageInvalid
	}
	now := time.Now()
	if at.IsZero() || !at.After(now.Add(scheduleLead)) {
		return a.startLocked(includeSelf, now, "")
	}
	if now.Before(minSaneClock) {
		return errors.New("this node's clock has not been set from the network yet, so it cannot keep a schedule; try again in a few minutes")
	}
	if at.After(now.Add(maxScheduleAhead)) {
		return errors.New("a rollout can be scheduled at most 7 days ahead")
	}
	if !includeSelf && len(a.upgradeOrderLocked(now)) == 0 {
		return errors.New("nothing to upgrade: no other nodes, and this node was not included")
	}
	at = at.Round(0).UTC() // wall clock only: compared against time.Now() as a time of day
	stop := make(chan struct{})
	a.fw.schedAt, a.fw.schedSelf, a.fw.schedStop = at, includeSelf, stop
	a.fw.nodes, a.fw.cancelled = nil, false
	a.eventLocked(Event{Kind: EvUpgradeScheduled, Node: a.id.ID, Detail: fmt.Sprintf("%s (%s %s) at %s", img.Name, img.Info.Dist, img.Info.Version, at.Format("2006-01-02 15:04 UTC"))})
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.waitSchedule(ctx, at, stop)
	return nil
}

// waitSchedule starts the rollout once the wall clock reaches at.
func (a *Agent) waitSchedule(ctx context.Context, at time.Time, stop chan struct{}) {
	tk := time.NewTicker(a.t.SchedulePoll)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-tk.C:
		}
		now := time.Now()
		if now.Before(at) {
			continue
		}
		a.mu.Lock()
		if a.fw.schedStop != stop { // cancelled meanwhile
			a.mu.Unlock()
			return
		}
		self := a.fw.schedSelf
		if now.After(at.Add(scheduleGrace)) {
			a.unscheduleLocked(fmt.Sprintf("not started: it was %s late (the clock changed or the service was stopped)", now.Sub(at).Round(time.Minute)))
			a.mu.Unlock()
			return
		}
		a.fw.schedAt, a.fw.schedSelf, a.fw.schedStop = time.Time{}, false, nil
		if err := a.startLocked(self, now, "scheduled, "); err != nil {
			a.eventLocked(Event{Kind: EvUpgradeFailed, Node: a.id.ID, Detail: "scheduled rollout did not start: " + err.Error()})
		}
		a.mu.Unlock()
		return
	}
}

// startLocked begins a rollout now; the caller has checked the image.
func (a *Agent) startLocked(includeSelf bool, now time.Time, note string) error {
	if a.st.Role != RolePrimary {
		return ErrNotPrimary
	}
	img := a.fw.image
	if img == nil {
		return ErrNoImage
	}
	a.fw.nodes = nil
	for _, id := range a.upgradeOrderLocked(now) {
		a.fw.nodes = append(a.fw.nodes, &NodeUpgrade{Node: id, Name: a.nodeNameLocked(id), State: UpQueued})
	}
	if includeSelf {
		a.fw.nodes = append(a.fw.nodes, &NodeUpgrade{Node: a.id.ID, Name: a.nodeNameLocked(a.id.ID), State: UpQueued, From: a.opt.Version})
	}
	if len(a.fw.nodes) == 0 {
		return errors.New("nothing to upgrade: no other nodes, and this node was not included")
	}
	a.fw.running, a.fw.cancelled, a.fw.started = true, false, now
	a.eventLocked(Event{Kind: EvUpgradeStarted, Node: a.id.ID, Detail: fmt.Sprintf("%s%s (%s %s), %d node(s)", note, img.Name, img.Info.Dist, img.Info.Version, len(a.fw.nodes))})
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	go a.rollout(ctx)
	return nil
}

func (a *Agent) setNodeLocked(nu *NodeUpgrade, state, detail string) {
	nu.State, nu.Detail = state, detail
	switch state {
	case UpDone, UpFailed, UpSkipped, UpCancelled:
		nu.Finished = time.Now()
	}
}

func (a *Agent) rollout(ctx context.Context) {
	defer func() {
		a.mu.Lock()
		a.fw.running = false
		a.mu.Unlock()
	}()
	a.mu.Lock()
	nodes := append([]*NodeUpgrade(nil), a.fw.nodes...)
	img := *a.fw.image
	a.mu.Unlock()

	stopRest := func(from int, why string) {
		a.mu.Lock()
		for _, n := range nodes[from:] {
			if n.State == UpQueued {
				a.setNodeLocked(n, UpCancelled, why)
			}
		}
		a.mu.Unlock()
	}
	for i, nu := range nodes {
		a.mu.Lock()
		cancelled := a.fw.cancelled
		a.mu.Unlock()
		if cancelled {
			stopRest(i, "cancelled")
			return
		}
		if nu.Node == a.id.ID {
			a.upgradeSelf(nu)
			return
		}
		if !a.upgradeMember(ctx, nu, img) {
			stopRest(i+1, "stopped after a failure")
			return
		}
	}
}

// upgradeMember drives one member; false stops the rollout.
func (a *Agent) upgradeMember(ctx context.Context, nu *NodeUpgrade, img FirmwareImage) bool {
	a.mu.Lock()
	r := a.reports[nu.Node]
	online := r != nil && time.Since(r.At) < a.t.Online
	addr := a.addrLocked(nu.Node)
	if !online || addr == "" {
		a.setNodeLocked(nu, UpSkipped, "offline")
		a.mu.Unlock()
		return true // an offline node does not stop the others
	}
	nu.From = r.Firmware
	if r.Status != nil {
		nu.boot, nu.uptime = r.Status.BootID, r.Status.Uptime
	}
	nu.Started = time.Now()
	a.setNodeLocked(nu, UpDownloading, "")
	a.mu.Unlock()

	fail := func(detail string) bool {
		a.mu.Lock()
		a.setNodeLocked(nu, UpFailed, detail)
		a.eventLocked(Event{Kind: EvUpgradeFailed, Node: nu.Node, Detail: detail})
		a.mu.Unlock()
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	_, err := a.call(cctx, nu.Node, addr, "POST", "/v1/upgrade", UpgradeRequest{SHA256: img.SHA256, Size: img.Size}, nil)
	cancel()
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return fail("this node's firmware cannot be upgraded remotely (it predates remote upgrades); upgrade it by hand once")
		}
		return fail(err.Error())
	}

	limit := a.t.UpgradeNode
	if limit == 0 {
		limit = 15 * time.Minute
	}
	poll := a.t.Report / 4
	if poll > 2*time.Second || poll == 0 {
		poll = 2 * time.Second
	}
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return fail("primary shutting down")
		}
		sleep(ctx, poll)
		a.mu.Lock()
		r := a.reports[nu.Node]
		var (
			done   bool
			failed string
		)
		if r != nil && r.At.After(nu.Started) {
			rebooted := false
			if st := r.Status; st != nil {
				if nu.boot != "" {
					rebooted = st.BootID != "" && st.BootID != nu.boot
				} else {
					rebooted = st.Uptime < nu.uptime || time.Duration(st.Uptime)*time.Second < time.Since(nu.Started)
				}
			}
			switch {
			case rebooted:
				done = true
				nu.To = r.Firmware
			case r.Upgrade != nil && r.Upgrade.State == UpFailed:
				failed = r.Upgrade.Detail
			case r.Upgrade != nil:
				a.setNodeLocked(nu, r.Upgrade.State, r.Upgrade.Detail)
			}
		}
		if !done && failed == "" && nu.State == UpInstalling && r != nil && time.Since(r.At) > 3*a.t.Report {
			a.setNodeLocked(nu, UpRebooting, "")
		}
		if done {
			a.setNodeLocked(nu, UpDone, "")
			a.eventLocked(Event{Kind: EvNodeUpgraded, Node: nu.Node, Detail: versionChange(nu.From, nu.To)})
		}
		a.mu.Unlock()
		if done {
			return true
		}
		if failed != "" {
			return fail(failed)
		}
	}
	return fail(fmt.Sprintf("no report from a new boot within %s", limit))
}

func versionChange(from, to string) string {
	if from == "" {
		from = "unknown"
	}
	if to == "" {
		to = "unknown"
	}
	return from + " -> " + to
}

func (a *Agent) upgradeSelf(nu *NodeUpgrade) {
	a.mu.Lock()
	ver := ""
	if a.fw.image != nil && a.fw.image.Info != nil {
		ver = a.fw.image.Info.Trellis
	}
	nu.Started = time.Now()
	a.setNodeLocked(nu, UpInstalling, "this node reboots now; reload the page in a few minutes")
	a.mu.Unlock()
	// Give the admin UI a poll to show the state before the daemon stops.
	time.Sleep(a.t.Report / 10)
	a.prepareTrial(ver)
	if err := a.sys.Flash(a.imagePath()); err != nil {
		a.cancelTrial()
		a.mu.Lock()
		a.setNodeLocked(nu, UpFailed, err.Error())
		a.eventLocked(Event{Kind: EvUpgradeFailed, Node: a.id.ID, Detail: err.Error()})
		a.mu.Unlock()
	}
}

// hFirmware serves the uploaded image to roster members during a rollout.
func (a *Agent) hFirmware(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	a.mu.Lock()
	ok := a.st.Role == RolePrimary && a.st.Cluster.IsMember(pid) && a.fw.running && a.fw.image != nil
	var sum string
	if ok {
		sum = a.fw.image.SHA256
	}
	a.mu.Unlock()
	if !ok {
		http.Error(w, "no rollout in progress", http.StatusNotFound)
		return
	}
	f, err := os.Open(a.imagePath())
	if err != nil {
		http.Error(w, "image missing", http.StatusNotFound)
		return
	}
	defer f.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
	w.Header().Set("X-Trellis-SHA256", sum)
	http.ServeContent(w, r, "image.bin", time.Time{}, f)
}

// ---------------------------------------------------------------- member

// UpgradeRequest tells a member to fetch and install the primary's image.
type UpgradeRequest struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func (a *Agent) hUpgrade(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	var req UpgradeRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || len(req.SHA256) != 64 || req.Size <= 0 || req.Size > maxImage {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	if a.st.Role != RoleMember || pid != a.currentPrimaryLocked() {
		a.mu.Unlock()
		http.Error(w, "only the primary may ask", http.StatusForbidden)
		return
	}
	if a.memUp != nil && a.memUp.State != UpFailed {
		a.mu.Unlock()
		http.Error(w, "already upgrading", http.StatusConflict)
		return
	}
	a.memUp = &UpgradeProgress{State: UpDownloading}
	ctx := a.runCtx
	a.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	go a.memberUpgrade(ctx, pid, req)
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte("{}"))
}

func (a *Agent) setProgress(ctx context.Context, state, detail string) {
	a.mu.Lock()
	a.memUp = &UpgradeProgress{State: state, Detail: detail}
	a.mu.Unlock()
	a.logf("upgrade: %s %s", state, detail)
	a.reportOnce(ctx) // tell the primary now, not at the next report
}

func (a *Agent) memberUpgrade(ctx context.Context, primary string, req UpgradeRequest) {
	path := a.imagePath()
	fail := func(detail string) {
		os.Remove(path)
		a.setProgress(ctx, UpFailed, detail)
	}
	// sysupgrade copies the image into RAM again before flashing.
	if st := a.status(); st != nil && st.MemAvail > 0 && st.MemAvail < uint64(2*req.Size)+(32<<20) {
		fail(fmt.Sprintf("not enough free memory (%d MB) for a %d MB image", st.MemAvail>>20, req.Size>>20))
		return
	}
	a.setProgress(ctx, UpDownloading, "")
	a.mu.Lock()
	addr := a.addrLocked(primary)
	a.mu.Unlock()
	if addr == "" {
		fail("cannot reach the primary")
		return
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	sum, size, err := a.download(dctx, primary, addr, "/v1/firmware", path, req.Size)
	cancel()
	switch {
	case err != nil:
		fail("download: " + err.Error())
		return
	case size != req.Size || sum != req.SHA256:
		fail("downloaded image does not match the primary's (size or SHA-256)")
		return
	}
	a.setProgress(ctx, UpChecking, "")
	info, err := a.sys.FirmwareCheck(path)
	if err != nil {
		fail(err.Error())
		return
	}
	requireTrellis(info) // checked on the primary too; a member does not trust that
	if !info.Valid {
		fail(info.Problem)
		return
	}
	a.setProgress(ctx, UpInstalling, "")
	a.prepareTrial(info.Trellis)
	if err := a.sys.Flash(path); err != nil {
		a.cancelTrial()
		fail("sysupgrade: " + err.Error())
	}
}

// notTrellis explains a refused image. Leaving Trellis is still possible,
// on purpose, over SSH.
const notTrellis = "not a Trellis image: it carries no Trellis marker in its metadata, so a node that installs it leaves the network and has to be set up by hand. Use the *-sysupgrade.bin from a Trellis release. To go back to plain OpenWrt on purpose, run sysupgrade on the node over SSH."

// requireTrellis marks an image without the Trellis build's metadata
// marker as invalid, whatever sysupgrade thought of it.
func requireTrellis(fi *platform.FirmwareInfo) {
	if fi.Trellis != "" {
		return
	}
	fi.Valid = false
	if fi.Problem == "" {
		fi.Problem = notTrellis
	} else {
		fi.Problem = notTrellis + " Also: " + fi.Problem
	}
}

// olderVersion reports whether Trellis version a is older than b. Versions
// look like 0.5.0-r1; anything unparseable compares as not older.
func olderVersion(a, b string) bool {
	pa, oka := parseVersion(a)
	pb, okb := parseVersion(b)
	if !oka || !okb {
		return false
	}
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func parseVersion(v string) ([4]int, bool) {
	var out [4]int
	main, rel, _ := strings.Cut(strings.TrimPrefix(v, "v"), "-r")
	parts := strings.Split(main, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	if rel != "" {
		n, err := strconv.Atoi(rel)
		if err != nil {
			return out, false
		}
		out[3] = n
	}
	return out, true
}

// download fetches path from a peer into file.
func (a *Agent) download(ctx context.Context, server, addr, path, file string, max int64) (string, int64, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", requestURL(addr, path), nil)
	if err != nil {
		return "", 0, err
	}
	resp, err := a.client(server).Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return "", 0, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return a.receive(resp.Body, file, max)
}
