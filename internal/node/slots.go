package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Firmware slots (dual-boot units). The mechanics live in
// platform/slots.go and /usr/libexec/trellis-slot; this side records which
// version runs in which slot, confirms trial boots once the node is
// healthy, switches slots on request and, on the primary, raises an event
// when a node fell back.

// EvFirmwareFallback: a node's new firmware did not come up and the node
// went back to its previous slot.
const EvFirmwareFallback = "firmware_fallback"

// trialSince is the first Trellis version whose image carries the trial
// boot logic. Older images reset the boot counter on every boot, so a
// trial pointed at one would never be confirmed or expired.
const trialSince = "0.9.0"

// recoverWindow is how long after starting on a fallback slot the primary
// takes back a newer configuration from its members.
const recoverWindow = 30 * time.Minute

var (
	ErrNoSlots      = errors.New("this node has only one firmware slot")
	ErrSlotRunning  = errors.New("that slot is already running")
	ErrSlotUnknown  = errors.New("that slot holds no known Trellis firmware")
	ErrNoSuchSlot   = errors.New("no such slot")
	ErrSlotNotReady = errors.New("firmware slots are not known yet")
)

type slotState struct {
	info      *platform.SlotInfo
	loaded    bool
	trial     bool      // this boot is on probation
	confirmed bool      //
	fellBack  time.Time // primary: started on a slot after a failed one
	failSeen  map[string]string
}

func supportsTrial(v string) bool { return v != "" && !olderVersion(v, trialSince) }

func (a *Agent) slotLoop(ctx context.Context) {
	for ctx.Err() == nil {
		a.slotStep(time.Now())
		t := time.NewTimer(a.t.Report)
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
}

func (a *Agent) slotStep(now time.Time) {
	a.mu.Lock()
	loaded := a.slots.loaded
	a.mu.Unlock()
	if !loaded {
		a.slotLoad(now)
		return
	}
	a.mu.Lock()
	trial := a.slots.trial && !a.slots.confirmed && a.healthyLocked(now)
	a.mu.Unlock()
	if !trial {
		return
	}
	if err := a.sys.SlotConfirm(); err != nil {
		a.warnf("firmware: confirming the trial boot: %v", err)
		return
	}
	info, _ := a.sys.Slots()
	a.mu.Lock()
	a.slots.confirmed = true
	if info != nil {
		a.slots.info = info
	}
	a.mu.Unlock()
	a.logf("firmware %s confirmed: the node rejoined, so it stays on this slot", a.opt.Version)
}

// slotLoad reads the slots once at start and records this slot's version.
func (a *Agent) slotLoad(now time.Time) {
	info, err := a.sys.Slots()
	if err != nil {
		a.logEvery("slots", time.Hour, "firmware slots: %v", err)
		return
	}
	if info != nil && info.Current != 0 {
		key := "trellis_v" + strconv.Itoa(info.Current)
		if cur := slotVersion(info, info.Current); cur != a.opt.Version && a.opt.Version != "" {
			if err := a.sys.SetEnv(map[string]string{key: a.opt.Version}); err != nil {
				a.warnf("firmware slots: recording the version: %v", err)
			} else if n, err := a.sys.Slots(); err == nil && n != nil {
				info = n
			}
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.slots.loaded = true
	a.slots.info = info
	if info == nil {
		return
	}
	if ts, _ := platform.ParseSlotRef(info.Trial); ts != 0 && ts == info.Current {
		a.slots.trial = true
		a.logf("firmware %s is on trial: confirming once the node is healthy", a.opt.Version)
	}
	if fs, fv := platform.ParseSlotRef(info.Failed); fs != 0 && fs != info.Current {
		a.warnf("firmware %s on slot %d did not come up; running %s on slot %d", fv, fs, a.opt.Version, info.Current)
		a.slots.fellBack = now
	}
}

func slotVersion(info *platform.SlotInfo, n int) string {
	for _, s := range info.Slots {
		if s.N == n {
			return s.Version
		}
	}
	return ""
}

// healthyLocked decides whether a trial boot can be confirmed: the node
// is doing its job in the network it belonged to.
func (a *Agent) healthyLocked(now time.Time) bool {
	if a.st == nil || a.st.Cluster == nil {
		// Not in a network yet: running is all there is to prove.
		return now.Sub(a.started) > time.Minute
	}
	c := a.st.Cluster
	if a.appliedVer == 0 || a.appliedVer != c.Version {
		return false
	}
	switch a.st.Role {
	case RoleMember:
		return a.contact.After(a.started)
	case RolePrimary:
		others := 0
		for _, n := range c.Nodes {
			if n.ID == a.id.ID {
				continue
			}
			others++
			if r := a.reports[n.ID]; r != nil && r.At.After(a.started) {
				return true
			}
		}
		return others == 0
	}
	return false
}

// prepareTrial is called just before sysupgrade writes the other slot
// with Trellis version ver: the new firmware boots on trial if it knows
// how to end one.
func (a *Agent) prepareTrial(ver string) {
	info, err := a.sys.Slots()
	if err != nil || info == nil || info.Current == 0 {
		return
	}
	target := 3 - info.Current
	vars := map[string]string{"trellis_v" + strconv.Itoa(target): ver, "trellis_trial": ""}
	if supportsTrial(ver) {
		vars["trellis_trial"] = fmt.Sprintf("%d:%s", target, ver)
	}
	if err := a.sys.SetEnv(vars); err != nil {
		a.warnf("firmware slots: preparing the trial boot: %v", err)
	}
}

// cancelTrial undoes prepareTrial when sysupgrade did not start.
func (a *Agent) cancelTrial() {
	if info, err := a.sys.Slots(); err == nil && info != nil && info.Trial != "" {
		_ = a.sys.SetEnv(map[string]string{"trellis_trial": ""})
	}
}

// SlotsView is a node's slots for the admin UI.
type SlotsView struct {
	Node     string             `json:"node"`
	NodeName string             `json:"node_name"`
	Online   bool               `json:"online"`
	Info     *platform.SlotInfo `json:"info,omitempty"`
}

func (a *Agent) slotInfoLocked() *platform.SlotInfo {
	if a.slots.info == nil {
		return nil
	}
	cp := *a.slots.info
	cp.Slots = append([]platform.Slot(nil), a.slots.info.Slots...)
	return &cp
}

// SwitchSlot reboots a node into its other firmware slot. A slot with no
// known Trellis version is refused unless forced: it may hold the stock
// Linksys firmware, which takes the node out of the mesh.
func (a *Agent) SwitchSlot(ctx context.Context, id string, slot int, force bool) error {
	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return ErrNotPrimary
	}
	if id == a.id.ID {
		a.mu.Unlock()
		return a.switchLocalSlot(slot, force)
	}
	if !a.st.Cluster.IsMember(id) {
		a.mu.Unlock()
		return ErrNoSuchNode
	}
	addr := a.addrLocked(id)
	a.mu.Unlock()
	if addr == "" {
		return ErrUnreachable
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	code, err := a.call(cctx, id, addr, "POST", "/v1/slot", slotRequest{Slot: slot, Force: force}, nil)
	switch {
	case code == http.StatusConflict:
		return ErrSlotRunning
	case code == http.StatusPreconditionFailed:
		return ErrSlotUnknown
	case code == http.StatusNotFound:
		return ErrNoSlots
	case code == http.StatusBadRequest:
		return ErrNoSuchSlot
	case err != nil:
		return err
	}
	return nil
}

type slotRequest struct {
	Slot  int  `json:"slot"`
	Force bool `json:"force,omitempty"`
}

func (a *Agent) hSlot(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	var req slotRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	ok := a.st.Role == RoleMember && pid == a.currentPrimaryLocked()
	a.mu.Unlock()
	if !ok {
		http.Error(w, "only the primary may ask", http.StatusForbidden)
		return
	}
	err := a.switchLocalSlot(req.Slot, req.Force)
	switch {
	case errors.Is(err, ErrNoSlots):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrSlotRunning):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrSlotUnknown):
		http.Error(w, err.Error(), http.StatusPreconditionFailed)
	case errors.Is(err, ErrNoSuchSlot):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *Agent) switchLocalSlot(slot int, force bool) error {
	info, err := a.sys.Slots()
	if err != nil {
		return err
	}
	if info == nil {
		return ErrNoSlots
	}
	if slot != 1 && slot != 2 {
		return ErrNoSuchSlot
	}
	if slot == info.Current {
		return ErrSlotRunning
	}
	ver := slotVersion(info, slot)
	if ver == "" && !force {
		return ErrSlotUnknown
	}
	vars := map[string]string{
		"boot_part":       strconv.Itoa(slot),
		"boot_part_ready": "3",
		"trellis_trial":   "",
		"trellis_failed":  "",
	}
	// Going back to a firmware that knows trial boots is itself a trial:
	// if that firmware cannot rejoin either, the node returns here.
	if supportsTrial(ver) {
		vars["trellis_trial"] = fmt.Sprintf("%d:%s", slot, ver)
	}
	if err := a.sys.SetEnv(vars); err != nil {
		return err
	}
	label := ver
	if label == "" {
		label = "unknown firmware"
	}
	a.logf("firmware: switching to slot %d (%s) and rebooting", slot, label)
	go func() {
		time.Sleep(time.Second) // let the response go out
		a.sys.Reboot()
	}()
	return nil
}

// slotReportLocked runs on the primary for each node's report: a slot
// failure recorded on a node that has just booted is a fallback.
func (a *Agent) slotReportLocked(id string, info *platform.SlotInfo, uptime int64) {
	if info == nil {
		return
	}
	if a.slots.failSeen == nil {
		a.slots.failSeen = map[string]string{}
	}
	prev, known := a.slots.failSeen[id]
	a.slots.failSeen[id] = info.Failed
	if info.Failed == "" || info.Failed == prev {
		return
	}
	// After a primary restart every node's standing record is "new";
	// only a recent boot makes it news.
	if !known && uptime > int64(recoverWindow/time.Second) {
		return
	}
	fs, fv := platform.ParseSlotRef(info.Failed)
	running := slotVersion(info, info.Current)
	a.eventLocked(Event{Kind: EvFirmwareFallback, Node: id,
		Detail: fmt.Sprintf("firmware %s (slot %d) did not come up; back on %s (slot %d)", fv, fs, running, info.Current)})
}

// recoverConfigLocked: a primary that fell back to an older slot starts
// from the configuration that slot last saw, while its members kept the
// newer one (they never accept an older version). Within the window after
// such a start, a member reporting a newer version of the same network is
// asked for its copy.
func (a *Agent) recoverConfigLocked(id string, rep *Report, now time.Time) {
	if a.slots.fellBack.IsZero() || now.Sub(a.slots.fellBack) > recoverWindow || rep == nil {
		return
	}
	if rep.AppliedVersion <= a.st.Cluster.Version || a.recovering {
		return
	}
	addr := a.addrLocked(id)
	ctx := a.runCtx
	if addr == "" || ctx == nil {
		return
	}
	a.recovering = true
	go func() {
		defer func() {
			a.mu.Lock()
			a.recovering = false
			a.mu.Unlock()
		}()
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var doc config.Cluster
		if _, err := a.call(cctx, id, addr, "GET", "/v1/config/current", nil, &doc); err != nil {
			a.warnf("recovering the configuration from %s: %v", short(id), err)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if err := a.adoptRecoveredLocked(&doc, id); err != nil {
			a.warnf("not taking the configuration from %s: %v", short(id), err)
		}
	}()
}

func (a *Agent) adoptRecoveredLocked(doc *config.Cluster, from string) error {
	if a.st.Role != RolePrimary {
		return ErrNotPrimary
	}
	cur := a.st.Cluster
	switch {
	case doc.ID != cur.ID:
		return errors.New("different network")
	case doc.Epoch != cur.Epoch || doc.Primary != a.id.ID:
		return errors.New("not this primary's configuration")
	case doc.Version <= cur.Version:
		return nil
	}
	if err := doc.Validate(); err != nil {
		return err
	}
	// Published one version past the member's, so every member takes it.
	name := a.nodeNameLocked(from)
	_, err := a.commitDocLocked(doc.Clone(), doc.Version+1,
		fmt.Sprintf("recovered from %s after the firmware fell back", name))
	if err == nil {
		a.slots.fellBack = time.Time{}
		a.logf("configuration version %d recovered from %s after the firmware fell back", doc.Version, name)
	}
	return err
}

// hConfigCurrent hands the primary this member's copy of the document
// (used only to recover after the primary's firmware fell back).
func (a *Agent) hConfigCurrent(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	a.mu.Lock()
	if a.st.Role != RoleMember || pid != a.currentPrimaryLocked() {
		a.mu.Unlock()
		http.Error(w, "only the primary may ask", http.StatusForbidden)
		return
	}
	doc := a.st.Cluster.Clone()
	a.mu.Unlock()
	writeJSON(w, http.StatusOK, doc)
}
