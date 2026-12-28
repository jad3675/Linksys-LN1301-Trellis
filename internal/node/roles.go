package node

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/discovery"
)

func (a *Agent) role() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st.Role
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (a *Agent) roleLoop(ctx context.Context) {
	go a.reportLoop(ctx)
	for ctx.Err() == nil {
		switch a.role() {
		case RoleSeeking:
			a.tryJoin(ctx)
			sleep(ctx, a.t.Join)
		case RoleMember:
			if !a.syncOnce(ctx) {
				sleep(ctx, a.t.SyncRetry)
			}
		default:
			a.mu.Lock()
			a.prunePendingLocked()
			a.mu.Unlock()
			sleep(ctx, time.Second)
		}
	}
}

// ---------------------------------------------------------------- seeking

type candidate struct {
	id, addr string
	adopting bool
}

func (a *Agent) candidates() []candidate {
	a.mu.Lock()
	defer a.mu.Unlock()
	cutoff := time.Now().Add(-3 * a.t.Beacon)
	var out []candidate
	for id, fams := range a.heard {
		var latest *discovery.Heard
		for _, h := range fams {
			if latest == nil || h.At.After(latest.At) {
				latest = h
			}
		}
		if latest == nil || latest.Kind != discovery.KindPrimary || latest.At.Before(cutoff) {
			continue
		}
		out = append(out, candidate{id: id, addr: a.addrLocked(id), adopting: latest.Adopting})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].adopting != out[j].adopting {
			return out[i].adopting
		}
		return out[i].id < out[j].id
	})
	// Only bother non-adopting primaries (as pending requests) when nobody
	// is actively adopting.
	if len(out) > 0 && out[0].adopting {
		n := 0
		for _, c := range out {
			if c.adopting {
				out[n] = c
				n++
			}
		}
		out = out[:n]
	}
	if len(out) > 4 {
		out = out[:4]
	}
	return out
}

func (a *Agent) tryJoin(ctx context.Context) {
	a.mu.Lock()
	name := a.hostnameLocked()
	a.mu.Unlock()
	for _, c := range a.candidates() {
		if c.addr == "" {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		var resp JoinResponse
		code, err := a.call(cctx, c.id, c.addr, "POST", "/v1/join", JoinRequest{Name: name}, &resp)
		cancel()
		if err != nil {
			a.logEvery("join:"+c.id, time.Minute, "join via %s at %s failed: %v", short(c.id), c.addr, err)
			continue
		}
		if code == 202 {
			a.logEvery("pending:"+c.id, time.Minute, "waiting for approval on %s (no adoption window open)", short(c.id))
		}
		if code == 200 && resp.Cluster != nil {
			if err := a.joinWith(resp.Cluster, c.id); err != nil {
				a.warnf("join via %s rejected: %v", short(c.id), err)
				continue
			}
			return
		}
	}
}

func (a *Agent) joinWith(doc *config.Cluster, from string) error {
	if err := doc.Validate(); err != nil {
		return err
	}
	if doc.Primary != from {
		return errors.New("document names a different primary")
	}
	if !doc.IsMember(a.id.ID) {
		return errors.New("document does not include this node")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RoleSeeking {
		return errors.New("no longer seeking")
	}
	a.st = &State{Role: RoleMember, Cluster: doc}
	if err := a.saveLocked(); err != nil {
		a.st = &State{Role: RoleSeeking}
		return err
	}
	a.contact = time.Now()
	a.failedVer = 0
	a.logf("joined cluster %q (version %d) as %s", doc.Name, doc.Version, a.hostnameLocked())
	a.docChangedLocked()
	a.kickReconcile()
	return nil
}

// ---------------------------------------------------------------- member

// syncOnce long-polls the primary. It returns false if the caller should
// back off before trying again.
func (a *Agent) syncOnce(ctx context.Context) bool {
	a.mu.Lock()
	if a.st.Role != RoleMember {
		a.mu.Unlock()
		return true
	}
	// Taken before the address is resolved: contact only proves the current
	// backhaul works if everything about the request postdates the apply.
	started := time.Now()
	target := a.currentPrimaryLocked()
	addr := a.addrLocked(target)
	have, epoch := a.st.Cluster.Version, a.st.Cluster.Epoch
	a.mu.Unlock()
	if target == a.id.ID || addr == "" {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, a.t.LongPoll+15*time.Second)
	defer cancel()
	q := url.Values{"have": {strconv.FormatUint(have, 10)}, "epoch": {strconv.FormatUint(epoch, 10)}}
	var doc config.Cluster
	code, err := a.call(cctx, target, addr, "GET", "/v1/config?"+q.Encode(), nil, &doc)
	var gone errGone
	switch {
	case errors.As(err, &gone):
		a.handleGone(target, gone.epoch)
		return false
	case errors.Is(err, errNotPrimary):
		a.mu.Lock()
		delete(a.claims, target)
		a.mu.Unlock()
		return false
	case err != nil:
		a.logEvery("sync", time.Minute, "sync with primary %s at %s failed: %v", short(target), addr, err)
		return false
	}
	a.contactOK(started)
	if code == 200 {
		if err := a.acceptDoc(&doc, target); err != nil {
			a.warnf("ignoring document from %s: %v", short(target), err)
			return false
		}
	}
	return true
}

// contactOK records a successful exchange with the primary that began at
// started, and settles any pending backhaul verification it proves.
func (a *Agent) contactOK(started time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.contact = time.Now()
	v := a.verify
	if v == nil || v.since.IsZero() || !started.After(v.since) {
		return
	}
	a.verify = nil
	if v.usingPrev {
		// The primary is reachable on the old backhaul, so the new one does
		// not work here. Stay on the old one until a newer version arrives.
		a.failedVer = v.newDoc.Version
		a.warnf("version %d failed: primary only reachable on previous backhaul", v.newDoc.Version)
		a.kickReconcile()
	} else {
		a.logf("backhaul change to version %d verified", v.newDoc.Version)
	}
}

func (a *Agent) acceptDoc(doc *config.Cluster, from string) error {
	if err := doc.Validate(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RoleMember {
		return errors.New("not a member")
	}
	cur := a.st.Cluster
	switch {
	case doc.ID != cur.ID:
		return errors.New("different cluster")
	case doc.Primary != from:
		return errors.New("document names a different primary")
	case doc.Epoch < cur.Epoch:
		return errors.New("stale epoch")
	case doc.Epoch == cur.Epoch && doc.Primary == cur.Primary && doc.Version <= cur.Version:
		return nil // nothing new
	}
	if !doc.IsMember(a.id.ID) {
		a.logf("primary's roster no longer includes this node")
		a.resetLocked()
		return nil
	}
	// The fallback is whatever the radios run now, which is not always the
	// newest document (it may be an earlier fallback).
	running := a.appliedDoc
	if running == nil {
		running = cur
	}
	if doc.BackhaulGen != running.BackhaulGen {
		a.st.Prev = running
	}
	a.st.Cluster = doc
	a.verify = nil
	if err := a.saveLocked(); err != nil {
		return err
	}
	a.docChangedLocked()
	a.kickReconcile()
	return nil
}

func (a *Agent) handleGone(from string, epoch uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Cluster == nil || a.currentPrimaryLocked() != from || epoch < a.st.Cluster.Epoch {
		return
	}
	a.logf("primary %s removed this node from the cluster", short(from))
	a.resetLocked()
}

// resetLocked forgets the cluster and returns to seeking.
func (a *Agent) resetLocked() {
	a.st = &State{Role: RoleSeeking}
	if err := a.saveLocked(); err != nil {
		a.warnf("save: %v", err)
	}
	a.verify = nil
	a.failedVer = 0
	a.claims = map[string]claim{}
	a.adoptEnd = time.Time{}
	a.docChangedLocked()
	a.kickReconcile()
}

func (a *Agent) buildReport() Report {
	a.mu.Lock()
	out := a.lastOut
	rep := Report{
		Role:           a.st.Role,
		AppliedVersion: a.appliedVer,
		FailedVersion:  a.failedVer,
		Verifying:      a.verify != nil,
		ApplyError:     a.applyErr,
		Firmware:       a.opt.Version,
		Slots:          a.slotInfoLocked(),
	}
	if a.memUp != nil {
		u := *a.memUp
		rep.Upgrade = &u
	}
	rep.Scan = a.wf.myScan
	a.mu.Unlock()
	if out != nil {
		rep.Warnings = out.Warnings
		rep.BackhaulRadio = out.BackhaulRadio
		rep.SharedRadio = out.SharedRadio
	}
	rep.Status = a.status()
	return rep
}

func (a *Agent) reportLoop(ctx context.Context) {
	for ctx.Err() == nil {
		a.reportOnce(ctx)
		if a.role() == RoleMember {
			a.routingHealStep(time.Now(), a.status())
		}
		sleep(ctx, a.t.Report)
	}
}

func (a *Agent) reportOnce(ctx context.Context) {
	a.mu.Lock()
	if a.st.Role != RoleMember {
		a.mu.Unlock()
		return
	}
	started := time.Now() // before the address is resolved; see syncOnce
	target := a.currentPrimaryLocked()
	addr := a.addrLocked(target)
	a.mu.Unlock()
	if addr == "" || target == a.id.ID {
		return
	}
	rep := a.buildReport()
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var resp ReportResponse
	_, err := a.call(cctx, target, addr, "POST", "/v1/report", rep, &resp)
	var gone errGone
	switch {
	case errors.As(err, &gone):
		a.handleGone(target, gone.epoch)
		return
	case err != nil:
		a.logEvery("report", time.Minute, "report to primary %s failed: %v", short(target), err)
		return
	}
	a.contactOK(started)
	a.handleWifi(resp.Wifi)
	if resp.Reboot {
		a.logf("reboot requested by primary")
		a.sys.Reboot()
	}
}
