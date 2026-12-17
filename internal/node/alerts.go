package node

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/alerts"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

// ErrNoTarget means the alert target is unknown.
var ErrNoTarget = errors.New("no such alert target")

// alertsConfigureLocked hands the current targets to the sender when they
// changed.
func (a *Agent) alertsConfigureLocked() {
	if a.alerts == nil || a.st.Cluster == nil {
		return
	}
	c := a.st.Cluster
	b, _ := json.Marshal(struct {
		N string
		T []config.AlertTarget
	}{c.Name, c.Alerts.Targets})
	if fp := string(b); fp != a.alertsFP {
		a.alertsFP = fp
		a.alerts.Configure(c.Name, c.Alerts.Targets)
	}
}

// AlertTargetView is a target with its delivery record.
type AlertTargetView struct {
	config.AlertTarget
	Status alerts.Status `json:"status"`
}

// AlertsView lists the targets and the events that can be sent.
type AlertsView struct {
	Targets  []AlertTargetView `json:"targets"`
	Events   []string          `json:"events"`
	Defaults []string          `json:"defaults"`
	Titles   map[string]string `json:"titles"`
}

// Alerts returns the alert targets (primary only).
func (a *Agent) Alerts() (*AlertsView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	a.alertsConfigureLocked()
	v := &AlertsView{Targets: []AlertTargetView{}, Events: config.AlertEvents, Defaults: config.DefaultAlertEvents, Titles: alerts.Titles}
	var st map[string]alerts.Status
	if a.alerts != nil {
		st = a.alerts.Statuses()
	}
	for _, t := range a.st.Cluster.Alerts.Targets {
		v.Targets = append(v.Targets, AlertTargetView{AlertTarget: t, Status: st[t.ID]})
	}
	return v, nil
}

// SetAlerts replaces the alert targets.
func (a *Agent) SetAlerts(list []config.AlertTarget) error {
	_, err := a.Mutate(func(c *config.Cluster) error {
		c.Alerts.Targets = list
		return nil
	})
	return err
}

// TestAlert sends a test message to a stored target, or to an unsaved
// one, so a URL can be checked before it is saved.
func (a *Agent) TestAlert(ctx context.Context, t config.AlertTarget) error {
	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return ErrNotPrimary
	}
	if t.URL == "" {
		found := false
		for _, x := range a.st.Cluster.Alerts.Targets {
			if x.ID == t.ID {
				t, found = x, true
			}
		}
		if !found {
			a.mu.Unlock()
			return ErrNoTarget
		}
	}
	a.alertsConfigureLocked()
	s := a.alerts
	a.mu.Unlock()
	if s == nil {
		return errors.New("alerts are not running")
	}
	probe := config.Cluster{Alerts: config.Alerts{Targets: []config.AlertTarget{t}}}
	if t.ID == "" {
		probe.Alerts.Targets[0].ID = "test"
	}
	if errs := probe.Alerts.Validate(); len(errs) > 0 {
		return errs[0]
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return s.Test(ctx, t)
}
