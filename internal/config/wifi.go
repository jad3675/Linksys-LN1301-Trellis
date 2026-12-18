package config

import (
	"fmt"
	"regexp"
	"time"
	_ "time/tzdata" // OpenWrt ships no zoneinfo; the survey time is local time
)

// Steering modes.
const (
	SteerOff     = "off"
	SteerObserve = "observe" // decide and log, send nothing
	SteerOn      = "on"
)

// Defaults for radio management.
const (
	DefaultStickyDBm = -75
	DefaultSteerGain = 8 // dB a better node must offer
)

// Wifi holds radio management: client steering and the channel survey.
type Wifi struct {
	// Steer is off, observe or on. Empty means observe: the engine works
	// out what it would do and shows it, without touching clients.
	Steer string `json:"steer,omitempty"`
	// BandSteer also nudges strong 2.4 GHz clients that can use 5 GHz.
	BandSteer bool `json:"band_steer,omitempty"`
	// StickyDBm is the signal below which a client counts as sticking to a
	// far node (0 = default).
	StickyDBm int `json:"sticky_dbm,omitempty"`
	// SurveyAt runs a channel survey daily at this local time ("HH:MM");
	// empty disables the nightly run.
	SurveyAt string `json:"survey_at,omitempty"`
	// TZ is the IANA zone SurveyAt is in.
	TZ string `json:"tz,omitempty"`
	// AutoApply applies a nightly plan without asking when it is a clear
	// improvement and moves no radio onto a DFS channel.
	AutoApply bool `json:"auto_apply,omitempty"`
	// ScanBackhaul also scans the backhaul radio, which interrupts that
	// node's mesh links for a few seconds.
	ScanBackhaul bool `json:"scan_backhaul,omitempty"`
	// Power is "off" to keep transmit power out of channel plans; empty
	// plans it.
	Power string `json:"power,omitempty"`
	// HandsOff stops everything Trellis would otherwise do to the radios
	// or clients on its own: no steering requests or client measurements,
	// no nightly survey or plan. What the admin starts (a survey, applying
	// a plan) still works. A quick way to rule the automation in or out.
	HandsOff bool `json:"hands_off,omitempty"`
}

// PlanPower reports whether plans include transmit power.
func (w Wifi) PlanPower() bool { return w.Power != "off" }

// SteerMode returns the effective steering mode.
func (w Wifi) SteerMode() string {
	if w.Steer == "" {
		return SteerObserve
	}
	return w.Steer
}

// Sticky returns the effective sticky threshold.
func (w Wifi) Sticky() int {
	if w.StickyDBm == 0 {
		return DefaultStickyDBm
	}
	return w.StickyDBm
}

// Location returns the zone for SurveyAt (UTC when unset or unknown).
func (w Wifi) Location() *time.Location {
	if w.TZ != "" {
		if l, err := time.LoadLocation(w.TZ); err == nil {
			return l
		}
	}
	return time.UTC
}

var reHHMM = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func (w Wifi) validate() []error {
	var errs []error
	switch w.Steer {
	case "", SteerOff, SteerObserve, SteerOn:
	default:
		errs = append(errs, fmt.Errorf("steering must be off, observe or on"))
	}
	if w.Power != "" && w.Power != "off" {
		errs = append(errs, fmt.Errorf("power must be empty or off"))
	}
	if w.StickyDBm != 0 && (w.StickyDBm < -90 || w.StickyDBm > -60) {
		errs = append(errs, fmt.Errorf("sticky threshold must be between -90 and -60 dBm"))
	}
	if w.SurveyAt != "" && !reHHMM.MatchString(w.SurveyAt) {
		errs = append(errs, fmt.Errorf("survey time must be HH:MM"))
	}
	if w.TZ != "" {
		if _, err := time.LoadLocation(w.TZ); err != nil || len(w.TZ) > 64 {
			errs = append(errs, fmt.Errorf("unknown time zone %q", w.TZ))
		}
	}
	return errs
}
