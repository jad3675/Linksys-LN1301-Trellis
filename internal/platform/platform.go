// Package platform is everything that touches the OpenWrt system: reading
// hardware facts, applying UCI changes with rollback, collecting status and
// driving LEDs. All external effects go through Runner and Root so the rest
// of the daemon can be tested off-device.
package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/uci"
)

// Runner executes external commands. Stderr is returned separately because
// some tools (uci batch) report failures there while exiting 0.
type Runner interface {
	Run(ctx context.Context, stdin string, name string, args ...string) (stdout, stderr string, err error)
}

// ExecRunner runs real commands.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, stdin string, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), errb.String(), err
}

// Platform bundles the runner and filesystem root.
type Platform struct {
	R    Runner
	Root string // "/" on device; a temp dir in tests

	hosts *HostTable  // learned client addresses; nil until sniffing starts
	links linkTracker // mesh link rates under traffic
	hw    *hapdWatch  // hostapd event subscribers; started on the device only
}

// New returns a Platform for the real device.
func New() *Platform { return &Platform{R: ExecRunner{}, Root: "/"} }

func (p *Platform) path(rel string) string { return filepath.Join(p.Root, rel) }

func (p *Platform) readFile(rel string) ([]byte, error) { return os.ReadFile(p.path(rel)) }

func (p *Platform) run(stdin, name string, args ...string) (string, error) {
	out, _, err := p.runErr(stdin, name, args...)
	return out, err
}

func (p *Platform) runErr(stdin, name string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return p.R.Run(ctx, stdin, name, args...)
}

// ShowConfig parses `uci -X show cfg`. A missing package yields an empty
// config rather than an error.
func (p *Platform) ShowConfig(cfg string) (*uci.Config, error) {
	out, err := p.run("", "uci", "-X", "show", cfg)
	if err != nil {
		if strings.Contains(err.Error(), "Entry not found") {
			return &uci.Config{Name: cfg}, nil
		}
		return nil, err
	}
	return uci.ParseShow(cfg, out)
}

// Radio describes one wifi-device and what the hardware can do with it.
type Radio struct {
	Name     string `json:"name"`  // uci section, e.g. radio0
	Index    int    `json:"index"` // stable small integer for interface names
	Band     string `json:"band"`  // 2g, 5g, 6g
	Path     string `json:"path"`
	Phy      string `json:"phy,omitempty"`
	HTFamily string `json:"ht_family"` // HE, VHT, HT or NOHT
	MaxWidth int    `json:"max_width"`
	Channels []int  `json:"channels,omitempty"` // usable channels; empty if unknown
	// MaxPower is the highest transmit power (dBm) the regulatory domain
	// allows on any usable channel; 0 if unknown.
	MaxPower int `json:"max_power,omitempty"`
}

// HasChannel reports whether ch is usable. Unknown lists accept anything.
func (r *Radio) HasChannel(ch int) bool {
	if len(r.Channels) == 0 {
		return true
	}
	for _, c := range r.Channels {
		if c == ch {
			return true
		}
	}
	return false
}

// MaxChannel returns the highest usable channel, or 0 if unknown.
func (r *Radio) MaxChannel() int {
	m := 0
	for _, c := range r.Channels {
		if c > m {
			m = c
		}
	}
	return m
}

type boardJSON struct {
	Network map[string]struct {
		Device string   `json:"device"`
		Ports  []string `json:"ports"`
	} `json:"network"`
	WLAN map[string]struct {
		Path string `json:"path"`
		Info struct {
			Bands map[string]struct {
				HT       bool `json:"ht"`
				VHT      bool `json:"vht"`
				HE       bool `json:"he"`
				EHT      bool `json:"eht"`
				MaxWidth int  `json:"max_width"`
			} `json:"bands"`
		} `json:"info"`
	} `json:"wlan"`
}

func (p *Platform) board() (*boardJSON, error) {
	b, err := p.readFile("etc/board.json")
	if err != nil {
		return nil, err
	}
	var bj boardJSON
	if err := json.Unmarshal(b, &bj); err != nil {
		return nil, fmt.Errorf("board.json: %w", err)
	}
	return &bj, nil
}

// EthernetPorts returns every switch/ethernet port named in board.json, LAN
// ports first, then WAN. A Trellis node is an access point, so all of them
// join the bridge.
func (p *Platform) EthernetPorts() ([]string, error) {
	bj, err := p.board()
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	addAll := func(role string) {
		n, ok := bj.Network[role]
		if !ok {
			return
		}
		list := n.Ports
		if len(list) == 0 && n.Device != "" {
			list = []string{n.Device}
		}
		for _, port := range list {
			if !seen[port] {
				seen[port] = true
				out = append(out, port)
			}
		}
	}
	addAll("lan")
	addAll("wan")
	if len(out) == 0 {
		return nil, fmt.Errorf("board.json lists no ethernet ports")
	}
	return out, nil
}

var reRadioIdx = regexp.MustCompile(`^radio(\d+)$`)

// Radios combines /etc/config/wireless, /etc/board.json and `iw phy` into a
// list of radios sorted by section name.
func (p *Platform) Radios(wireless *uci.Config) ([]Radio, error) {
	bj, err := p.board()
	if err != nil {
		return nil, err
	}
	var out []Radio
	used := map[int]bool{}
	for _, s := range wireless.ByType("wifi-device") {
		r := Radio{Name: s.Name, Band: s.Get("band"), Path: s.Get("path"), Index: -1}
		if m := reRadioIdx.FindStringSubmatch(s.Name); m != nil {
			r.Index, _ = strconv.Atoi(m[1])
		}
		if r.Band == "" {
			continue // pre-band-option configs are not supported
		}
		for phy, w := range bj.WLAN {
			if w.Path != r.Path {
				continue
			}
			r.Phy = phy
			if bd, ok := w.Info.Bands[strings.ToUpper(r.Band)]; ok {
				switch {
				case bd.HE || bd.EHT:
					r.HTFamily = "HE"
				case bd.VHT:
					r.HTFamily = "VHT"
				case bd.HT:
					r.HTFamily = "HT"
				default:
					r.HTFamily = "NOHT"
				}
				r.MaxWidth = bd.MaxWidth
			}
			break
		}
		if r.HTFamily == "" {
			// Fall back to whatever wifi-detect wrote originally.
			r.HTFamily, r.MaxWidth = splitHTMode(s.Get("htmode"))
		}
		if r.Phy != "" {
			if out, err := p.run("", "iw", "phy", r.Phy, "info"); err == nil {
				r.Channels = parseIWChannels(out, r.Band)
				r.MaxPower = parseIWMaxPower(out, r.Band)
			}
		}
		out = append(out, r)
	}
	// Assign indices to oddly named sections without colliding.
	for _, r := range out {
		if r.Index >= 0 {
			used[r.Index] = true
		}
	}
	next := 0
	for i := range out {
		if out[i].Index >= 0 {
			continue
		}
		for used[next] {
			next++
		}
		out[i].Index = next
		used[next] = true
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

var reHTMode = regexp.MustCompile(`^([A-Z]+?)(\d+)$`)

func splitHTMode(m string) (string, int) {
	if sm := reHTMode.FindStringSubmatch(m); sm != nil {
		w, _ := strconv.Atoi(sm[2])
		return sm[1], w
	}
	return "HT", 20
}

var reIWFreq = regexp.MustCompile(`\*\s+(\d+)(?:\.\d+)?\s+MHz\s+\[(\d+)\](.*)`)

// parseIWChannels extracts enabled channels of one band from `iw phy info`.
var reIWPower = regexp.MustCompile(`\(([\d.]+) dBm\)`)

// parseIWMaxPower returns the highest power listed for a band's usable
// channels in `iw phy X info`.
func parseIWMaxPower(out, band string) int {
	best := 0.0
	for _, line := range strings.Split(out, "\n") {
		m := reIWFreq.FindStringSubmatch(line)
		if m == nil || strings.Contains(m[3], "disabled") {
			continue
		}
		freq, _ := strconv.Atoi(m[1])
		if (band == "2g") != (freq < 2500) || (band == "5g" && (freq < 4900 || freq >= 5900)) {
			continue
		}
		if pm := reIWPower.FindStringSubmatch(m[3]); pm != nil {
			if v, err := strconv.ParseFloat(pm[1], 64); err == nil && v > best {
				best = v
			}
		}
	}
	return int(best)
}

func parseIWChannels(out, band string) []int {
	var chans []int
	for _, line := range strings.Split(out, "\n") {
		m := reIWFreq.FindStringSubmatch(line)
		if m == nil || strings.Contains(m[3], "disabled") {
			continue
		}
		freq, _ := strconv.Atoi(m[1])
		ch, _ := strconv.Atoi(m[2])
		var b string
		switch {
		case freq >= 2400 && freq < 2500:
			b = "2g"
		case freq >= 4900 && freq < 5900:
			b = "5g"
		case freq >= 5925 && freq < 7200:
			b = "6g"
		}
		if b == band {
			chans = append(chans, ch)
		}
	}
	sort.Ints(chans)
	return chans
}
