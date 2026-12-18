package config

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Alert target kinds.
const (
	AlertNtfy    = "ntfy"    // ntfy.sh or a self-hosted ntfy: phone push
	AlertDiscord = "discord" // a Discord webhook
	AlertSlack   = "slack"   // a Slack (or Mattermost, Teams workflow) incoming webhook
	AlertWebhook = "webhook" // plain JSON POST
)

// AlertEvents are the event kinds that can be sent, in display order.
var AlertEvents = []string{
	"node_down", "node_up", "backhaul_degraded", "backhaul_recovered",
	"node_joined", "node_removed", "primary_changed",
	"upgrade_started", "node_upgraded", "upgrade_failed", "firmware_fallback",
	"radar_detected", "channel_plan_applied", "backhaul_channel_changed", "survey_done", "config_restored",
	"routing_changed", "routing_rolled_back",
}

// DefaultAlertEvents are sent when a target lists none.
var DefaultAlertEvents = []string{"node_down", "node_up", "backhaul_degraded", "primary_changed", "upgrade_failed", "firmware_fallback", "radar_detected", "channel_plan_applied", "config_restored", "routing_changed", "routing_rolled_back"}

// AlertTarget is somewhere to send events.
type AlertTarget struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	URL      string   `json:"url"`             // secret: webhook URLs carry their credentials
	Token    string   `json:"token,omitempty"` // ntfy access token
	Events   []string `json:"events,omitempty"`
	Disabled bool     `json:"disabled,omitempty"`
}

// Alerts holds the alert targets.
type Alerts struct {
	Targets []AlertTarget `json:"targets,omitempty"`
}

// Wants reports whether a target sends an event kind.
func (t AlertTarget) Wants(kind string) bool {
	list := t.Events
	if len(list) == 0 {
		list = DefaultAlertEvents
	}
	for _, k := range list {
		if k == kind {
			return true
		}
	}
	return false
}

var reAlertID = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// Validate checks the alert targets on their own.
func (a Alerts) Validate() []error { return a.validate() }

func (a Alerts) validate() []error {
	var errs []error
	if len(a.Targets) > 8 {
		errs = append(errs, fmt.Errorf("at most 8 alert targets"))
	}
	known := map[string]bool{}
	for _, k := range AlertEvents {
		known[k] = true
	}
	ids := map[string]bool{}
	for _, t := range a.Targets {
		name := t.Name
		if name == "" {
			name = t.Kind
		}
		if !reAlertID.MatchString(t.ID) || ids[t.ID] {
			errs = append(errs, fmt.Errorf("alert %s: bad or duplicate id", name))
		}
		ids[t.ID] = true
		if len(t.Name) > 40 {
			errs = append(errs, fmt.Errorf("alert %s: name too long", name))
		}
		switch t.Kind {
		case AlertNtfy, AlertDiscord, AlertSlack, AlertWebhook:
		default:
			errs = append(errs, fmt.Errorf("alert %s: unknown kind %q", name, t.Kind))
		}
		u, err := url.Parse(t.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(t.URL) > 512 {
			errs = append(errs, fmt.Errorf("alert %s: URL must be http:// or https://", name))
		}
		if len(t.Token) > 256 || strings.ContainsAny(t.Token, "\r\n") {
			errs = append(errs, fmt.Errorf("alert %s: bad token", name))
		}
		for _, e := range t.Events {
			if !known[e] {
				errs = append(errs, fmt.Errorf("alert %s: unknown event %q", name, e))
			}
		}
	}
	return errs
}
