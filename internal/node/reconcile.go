package node

import (
	"context"
	"fmt"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/render"
)

// reconcileLoop serialises every apply. Triggers coalesce; the loop also
// re-applies periodically so manual edits under /etc/config are reverted.
func (a *Agent) reconcileLoop(ctx context.Context) {
	repair := time.NewTicker(a.t.Repair)
	defer repair.Stop()
	var retry <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.kick:
		case <-repair.C:
		case <-retry:
		}
		retry = nil
		next, err := a.reconcileOnce()
		if err != nil {
			a.warnf("apply: %v", err)
			retry = time.After(a.t.Retry)
		} else if next > 0 {
			retry = time.After(next)
		}
	}
}

// plan decides which document to render now. It returns a nil doc for a
// seeking node, and a positive wait if the apply must be deferred.
func (a *Agent) planLocked() (doc *config.Cluster, setupAP bool, wait time.Duration) {
	now := time.Now()
	switch a.st.Role {
	case RoleSeeking:
		return nil, false, 0
	case RolePrimary:
		doc = a.st.Cluster
		// Staged backhaul rollout: members first, primary last, so nobody is
		// left listening on the old channel.
		if a.appliedGen != 0 && doc.BackhaulGen != a.appliedGen && now.Before(a.holdEnd) && !a.membersCaughtUpLocked(doc.Version) {
			return nil, false, time.Until(a.holdEnd)
		}
		return doc, now.Before(a.adoptEnd), 0
	default:
		doc = a.st.Cluster
		if a.verify == nil && a.failedVer == doc.Version && a.st.Prev != nil {
			// This version could not reach the primary; hold the old one
			// until the primary publishes something newer.
			return a.st.Prev, false, 0
		}
		if v := a.verify; v != nil {
			if now.After(v.deadline) {
				v.flips++
				if v.flips >= 4 {
					a.warnf("backhaul change unverified after %d attempts; staying on version %d", v.flips, v.newDoc.Version)
					a.verify = nil
				} else {
					v.usingPrev = !v.usingPrev
					v.deadline = now.Add(a.t.Verify)
					which := v.newDoc.Version
					if v.usingPrev {
						which = v.prevDoc.Version
					}
					a.warnf("primary unreachable after backhaul change; trying version %d", which)
				}
			}
			if a.verify != nil && a.verify.usingPrev {
				doc = a.verify.prevDoc
			}
		}
		return doc, false, 0
	}
}

func (a *Agent) membersCaughtUpLocked(version uint64) bool {
	cutoff := time.Now().Add(-a.t.Online)
	for _, n := range a.st.Cluster.Nodes {
		if n.ID == a.id.ID {
			continue
		}
		r := a.reports[n.ID]
		if r == nil || r.At.Before(cutoff) {
			continue // offline members cannot be waited for
		}
		if a.fetched[n.ID] < version {
			return false
		}
	}
	return true
}

func (a *Agent) reconcileOnce() (time.Duration, error) {
	a.mu.Lock()
	doc, setupAP, wait := a.planLocked()
	if wait > 0 {
		a.mu.Unlock()
		return wait, nil
	}
	in := &render.Input{
		Seeking:         doc == nil,
		Cluster:         doc.Clone(),
		SelfID:          a.id.ID,
		Hostname:        a.hostnameLocked(),
		SetupAP:         setupAP,
		RoutingOverride: a.routingOverrideLocked(),
	}
	var keys []string
	if doc != nil {
		keys = append([]string{}, doc.SSHKeys...)
	}
	var nextCheck time.Duration
	if a.verify != nil {
		nextCheck = time.Until(a.verify.deadline) + time.Second
	}
	if setupAP {
		nextCheck = minPositive(nextCheck, time.Until(a.adoptEnd)+time.Second)
	}
	a.mu.Unlock()

	err := a.apply(in, keys)

	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		a.applyErr = err.Error()
		return nextCheck, err
	}
	a.applyErr = ""
	if a.verify != nil {
		a.verify.since = time.Now()
	}
	if doc != nil {
		prevGen := a.appliedGen
		a.appliedVer, a.appliedGen, a.appliedDoc = doc.Version, doc.BackhaulGen, doc
		// A member that just moved to a new backhaul must prove it can still
		// reach the primary, or fall back.
		if a.st.Role == RoleMember && a.verify == nil && prevGen != 0 && prevGen != doc.BackhaulGen && a.st.Prev != nil && doc == a.st.Cluster {
			a.verify = &verifyState{
				newDoc:   doc,
				prevDoc:  a.st.Prev,
				deadline: time.Now().Add(a.t.Verify),
				since:    time.Now(),
			}
			nextCheck = a.t.Verify + time.Second
			a.logf("backhaul changed; verifying contact with primary within %s", a.t.Verify)
		}
	} else {
		a.appliedVer, a.appliedGen, a.appliedDoc = 0, 0, nil
	}
	return nextCheck, nil
}

func minPositive(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 || a < b {
		return a
	}
	return b
}

func (a *Agent) apply(in *render.Input, keys []string) error {
	var err error
	if in.Network, err = a.sys.ShowConfig("network"); err != nil {
		return err
	}
	if in.Wireless, err = a.sys.ShowConfig("wireless"); err != nil {
		return err
	}
	if in.System, err = a.sys.ShowConfig("system"); err != nil {
		return err
	}
	if in.Dropbear, err = a.sys.ShowConfig("dropbear"); err != nil {
		return err
	}
	if in.Snmpd, err = a.sys.ShowConfig("snmpd"); err != nil {
		return err
	}
	if in.Radios, err = a.sys.Radios(in.Wireless); err != nil {
		return err
	}
	if len(in.Radios) == 0 {
		return fmt.Errorf("no radios detected yet")
	}
	if in.Ports, err = a.sys.EthernetPorts(); err != nil {
		return err
	}
	out, err := render.Render(in)
	if err != nil {
		return err
	}
	for _, w := range out.Warnings {
		a.warnf("render: %s", w)
	}
	a.mu.Lock()
	a.wf.radios = append([]platform.Radio(nil), in.Radios...)
	prev := a.lastGood
	a.mu.Unlock()
	var res *platform.ApplyResult
	if ops, ok := liveChanges(prev, out, in.Radios); ok && a.applyLive(ops) {
		res, err = a.sys.ApplyQuiet(out.Script, keys)
		if err == nil {
			a.logf("made %d radio change(s) without a restart", len(ops))
		}
	} else {
		res, err = a.sys.Apply(out.Script, keys)
	}
	a.mu.Lock()
	a.lastOut = out
	if err == nil {
		a.lastGood = out
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if res.Changed {
		a.logf("applied configuration (%s)", roleName(in))
	}
	return nil
}

func roleName(in *render.Input) string {
	if in.Seeking {
		return "seeking"
	}
	return fmt.Sprintf("version %d", in.Cluster.Version)
}

// RenderPreview returns the uci batch the node would apply now, without
// applying it.
func (a *Agent) RenderPreview() (string, error) {
	a.mu.Lock()
	doc, setupAP, _ := a.planLocked()
	in := &render.Input{
		Seeking:         doc == nil,
		Cluster:         doc.Clone(),
		SelfID:          a.id.ID,
		Hostname:        a.hostnameLocked(),
		SetupAP:         setupAP,
		RoutingOverride: a.routingOverrideLocked(),
	}
	a.mu.Unlock()
	var err error
	if in.Network, err = a.sys.ShowConfig("network"); err != nil {
		return "", err
	}
	if in.Wireless, err = a.sys.ShowConfig("wireless"); err != nil {
		return "", err
	}
	if in.System, err = a.sys.ShowConfig("system"); err != nil {
		return "", err
	}
	if in.Dropbear, err = a.sys.ShowConfig("dropbear"); err != nil {
		return "", err
	}
	if in.Snmpd, err = a.sys.ShowConfig("snmpd"); err != nil {
		return "", err
	}
	if in.Radios, err = a.sys.Radios(in.Wireless); err != nil {
		return "", err
	}
	if in.Ports, err = a.sys.EthernetPorts(); err != nil {
		return "", err
	}
	out, err := render.Render(in)
	if err != nil {
		return "", err
	}
	s := out.Script
	for _, w := range out.Warnings {
		s = "# warning: " + w + "\n" + s
	}
	return s, nil
}
