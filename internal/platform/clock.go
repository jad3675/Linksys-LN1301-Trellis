package platform

import (
	"strconv"
	"strings"
	"time"
)

// NTP sync is taken from ntpd itself rather than the kernel. OpenWrt's
// ntpd (BusyBox) disciplines the clock through adjtimex but never sets the
// kernel's error estimate, so the kernel marks the clock unsynchronised
// again every second whatever ntpd does: its STA_UNSYNC flag is always set.
//
// Instead ntpd's event script (-S, which OpenWrt points at ntpd-hotplug)
// reaches /etc/hotplug.d/ntp/, where Trellis's hook writes ntpStateFile:
// the event, ntpd's stratum and the uptime it happened at. ntpd runs the
// script on every step and stratum change, when it loses all servers
// ("unsync"), and every 11 minutes or so ("periodic").
const (
	ntpStateFile = "var/run/trellis-ntp"
	// ntpFresh is how long an event vouches for the clock: a few of
	// ntpd's periodic runs, so one missed run does not flap the state.
	ntpFresh        = 30 * time.Minute
	stratumUnsynced = 16
)

// ClockState is what ntpd last said about the clock.
type ClockState struct {
	Synced  bool
	Stratum int       // 0: unknown
	Event   string    // ntpd's last event: step, stratum, periodic or unsync
	At      time.Time // when that was; zero: no event since boot
}

// Clock reports whether ntpd has the clock synchronised to a server.
func (p *Platform) Clock() ClockState {
	b, err := p.readFile(ntpStateFile)
	if err != nil {
		return ClockState{}
	}
	up, ok := p.uptime()
	if !ok {
		return ClockState{}
	}
	return parseNTPState(string(b), up, time.Now())
}

func (p *Platform) uptime() (float64, bool) {
	b, err := p.readFile("proc/uptime")
	if err != nil {
		return 0, false
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(f[0], 64)
	return v, err == nil
}

// parseNTPState reads "<event> <stratum> <uptime seconds>". Times are kept
// in uptime because a step moves the wall clock.
func parseNTPState(s string, uptime float64, now time.Time) ClockState {
	f := strings.Fields(s)
	if len(f) != 3 {
		return ClockState{}
	}
	stratum, err1 := strconv.Atoi(f[1])
	at, err2 := strconv.ParseFloat(f[2], 64)
	if err1 != nil || err2 != nil || at > uptime+1 {
		return ClockState{} // garbage, or written before this boot
	}
	age := time.Duration((uptime - at) * float64(time.Second))
	st := ClockState{Stratum: stratum, Event: f[0], At: now.Add(-age).Round(time.Second)}
	// A step means ntpd just set the clock from servers it trusts. Any
	// other event vouches for it only with a usable stratum.
	good := f[0] == "step" || (f[0] != "unsync" && stratum > 0 && stratum < stratumUnsynced)
	st.Synced = good && age <= ntpFresh
	return st
}
