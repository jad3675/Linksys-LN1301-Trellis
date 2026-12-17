package platform

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Dual-boot firmware slots, as on the Linksys MX series: slot 1 is
// kernel+rootfs, slot 2 alt_kernel+alt_rootfs. U-Boot boots the slot named
// by boot_part, counts boots that never reset its counter (mtd resetbc
// s_env) and, with auto_recovery=yes, switches to the other slot after
// maxpartialboots of them. sysupgrade always writes the slot not running
// and points boot_part at it.
//
// Trellis adds a few variables of its own to the U-Boot environment, which
// both slots share:
//
//	trellis_v1, trellis_v2   Trellis version last seen running in each slot
//	trellis_trial            "slot:version" booted on trial: the counter is
//	                         only reset once the node proves it is healthy
//	trellis_failed           "slot:version" that did not come up, and the
//	                         node went back to the other slot

// Slot is one firmware slot.
type Slot struct {
	N       int    `json:"n"`
	Version string `json:"version,omitempty"` // Trellis version, "" if unknown
	Active  bool   `json:"active"`            // running now
	Next    bool   `json:"next"`              // U-Boot boots it next
	Trial   bool   `json:"trial,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
}

// SlotInfo is a dual-boot node's firmware slots.
type SlotInfo struct {
	Current  int    `json:"current"`
	Next     int    `json:"next"`
	Recovery bool   `json:"recovery"` // U-Boot falls back after failed boots
	Slots    []Slot `json:"slots"`
	// Trial is "slot:version" while a new firmware is on probation.
	Trial string `json:"trial,omitempty"`
	// Failed is "slot:version" of the last firmware that did not come up.
	Failed string `json:"failed,omitempty"`
}

// ParseSlotRef splits "2:0.9.0".
func ParseSlotRef(s string) (int, string) {
	n, v, _ := strings.Cut(s, ":")
	i, err := strconv.Atoi(n)
	if err != nil || (i != 1 && i != 2) {
		return 0, ""
	}
	return i, v
}

// parseProcMTD maps partition names to mtd numbers.
func parseProcMTD(s string) map[string]int {
	out := map[string]int{}
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		l := sc.Text()
		dev, rest, ok := strings.Cut(l, ":")
		if !ok || !strings.HasPrefix(dev, "mtd") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(dev, "mtd"))
		if err != nil {
			continue
		}
		if i := strings.IndexByte(rest, '"'); i >= 0 {
			name := strings.TrimSuffix(rest[i+1:], `"`)
			out[name] = n
		}
	}
	return out
}

// parseEnv reads fw_printenv output.
func parseEnv(s string) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok && k != "" {
			out[k] = v
		}
	}
	return out
}

// slotInfo builds the slot view from /proc/mtd, the mtd the root UBI is
// attached to, and the U-Boot environment. nil when the board is not a
// dual-boot one.
func slotInfo(procMTD string, ubiMTD int, env map[string]string) *SlotInfo {
	parts := parseProcMTD(procMTD)
	p1, ok1 := parts["rootfs"]
	p2, ok2 := parts["alt_rootfs"]
	if !ok1 || !ok2 {
		return nil
	}
	cur := 0
	switch ubiMTD {
	case p1:
		cur = 1
	case p2:
		cur = 2
	}
	return SlotInfoFromEnv(cur, env)
}

// SlotInfoFromEnv builds the slot view for a node running slot current,
// from the U-Boot environment. nil without a boot_part variable.
func SlotInfoFromEnv(current int, env map[string]string) *SlotInfo {
	if _, ok := env["boot_part"]; !ok {
		return nil
	}
	si := &SlotInfo{Current: current, Recovery: env["auto_recovery"] == "yes", Trial: env["trellis_trial"], Failed: env["trellis_failed"]}
	si.Next, _ = strconv.Atoi(env["boot_part"])
	ts, _ := ParseSlotRef(si.Trial)
	fs, fv := ParseSlotRef(si.Failed)
	for n := 1; n <= 2; n++ {
		s := Slot{N: n, Version: env["trellis_v"+strconv.Itoa(n)], Active: si.Current == n, Next: si.Next == n, Trial: ts == n}
		// A failure only describes the slot while it still holds that
		// version; a later install there replaces it.
		s.Failed = fs == n && (s.Version == "" || s.Version == fv)
		si.Slots = append(si.Slots, s)
	}
	return si
}

// Slots reports the firmware slots, or nil on a board without two.
func (p *Platform) Slots() (*SlotInfo, error) {
	mtd, err := os.ReadFile("/proc/mtd")
	if err != nil {
		return nil, nil
	}
	if !strings.Contains(string(mtd), `"alt_rootfs"`) {
		return nil, nil
	}
	b, err := os.ReadFile("/sys/class/ubi/ubi0/mtd_num")
	if err != nil {
		return nil, fmt.Errorf("root UBI: %w", err)
	}
	ubi, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return nil, fmt.Errorf("root UBI: %w", err)
	}
	out, err := p.run("", "fw_printenv")
	if err != nil {
		return nil, fmt.Errorf("fw_printenv: %w", err)
	}
	return slotInfo(string(mtd), ubi, parseEnv(out)), nil
}

// envScript renders variables for fw_setenv -s; an empty value deletes.
func envScript(vars map[string]string) string {
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		if vars[k] == "" {
			b.WriteString(k + "\n")
		} else {
			b.WriteString(k + " " + vars[k] + "\n")
		}
	}
	return b.String()
}

// SetEnv writes U-Boot environment variables in one go (one flash write).
func (p *Platform) SetEnv(vars map[string]string) error {
	for k, v := range vars {
		if k == "" || strings.ContainsAny(k, " \t\n=") || strings.ContainsAny(v, "\n") {
			return fmt.Errorf("bad environment variable %q", k)
		}
	}
	f, err := os.CreateTemp("/tmp", "trellis-env-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(envScript(vars)); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if _, errOut, err := p.runErr("", "fw_setenv", "-s", filepath.Clean(f.Name())); err != nil {
		return fmt.Errorf("fw_setenv: %v %s", err, strings.TrimSpace(errOut))
	}
	return nil
}

// SlotConfirm ends a trial boot: resets U-Boot's boot counter, clears the
// trial and stops the trial watchdog (see /usr/libexec/trellis-slot).
func (p *Platform) SlotConfirm() error {
	if _, errOut, err := p.runErr("", "/usr/libexec/trellis-slot", "confirm"); err != nil {
		return fmt.Errorf("trellis-slot confirm: %v %s", err, strings.TrimSpace(errOut))
	}
	return nil
}
