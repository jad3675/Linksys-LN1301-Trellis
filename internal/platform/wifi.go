package platform

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/wifi"
)

// ---------------------------------------------------------------- survey

// Survey is one entry of `iw dev X survey dump`. Times are milliseconds.
// For the channel in use they accumulate from boot; for other channels they
// are whatever the last scan measured during its dwell.
type Survey struct {
	Freq   int    `json:"freq"`
	InUse  bool   `json:"in_use,omitempty"`
	Noise  int    `json:"noise,omitempty"`
	Active uint64 `json:"active"`
	Busy   uint64 `json:"busy"`
	Rx     uint64 `json:"rx,omitempty"`
	Tx     uint64 `json:"tx,omitempty"`
}

// ParseSurveyDump parses iw's survey dump.
func ParseSurveyDump(out string) []Survey {
	var res []Survey
	var cur *Survey
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "Survey data from") {
			res = append(res, Survey{})
			cur = &res[len(res)-1]
			continue
		}
		if cur == nil {
			continue
		}
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		f := strings.Fields(val)
		if len(f) == 0 {
			continue
		}
		n, _ := strconv.ParseInt(f[0], 10, 64)
		switch strings.TrimSpace(key) {
		case "frequency":
			cur.Freq = int(n)
			cur.InUse = strings.Contains(val, "[in use]")
		case "noise":
			cur.Noise = int(n)
		case "channel active time":
			cur.Active = uint64(n)
		case "channel busy time":
			cur.Busy = uint64(n)
		case "channel receive time":
			cur.Rx = uint64(n)
		case "channel transmit time":
			cur.Tx = uint64(n)
		}
	}
	// Drop entries without a frequency (truncated output).
	out2 := res[:0]
	for _, s := range res {
		if s.Freq > 0 {
			out2 = append(out2, s)
		}
	}
	return out2
}

// Air holds the cumulative channel counters of a radio's current channel.
type Air struct {
	Freq   int    `json:"freq"`
	Active uint64 `json:"active"` // ms
	Busy   uint64 `json:"busy"`
	Rx     uint64 `json:"rx"`
	Tx     uint64 `json:"tx"`
}

// Util is airtime use over the last sample, in percent of the time the
// radio was listening. Self is this radio's own transmit plus receive; Other
// is what is left of Busy: other networks, other mesh nodes talking among
// themselves, and interference.
type Util struct {
	Busy  float64 `json:"busy"`
	Self  float64 `json:"self"`
	Other float64 `json:"other"`
	// Tx is the part of Self spent transmitting. Other nodes on a shared
	// channel hear it as their "other" traffic.
	Tx float64 `json:"tx,omitempty"`
}

func (p *Platform) air(ifname string) *Air {
	out, err := p.run("", "iw", "dev", ifname, "survey", "dump")
	if err != nil {
		return nil
	}
	for _, s := range ParseSurveyDump(out) {
		if s.InUse {
			return &Air{Freq: s.Freq, Active: s.Active, Busy: s.Busy, Rx: s.Rx, Tx: s.Tx}
		}
	}
	return nil
}

// ---------------------------------------------------------------- scan

// ScanBSS is a network heard during a scan.
type ScanBSS struct {
	BSSID   string `json:"bssid"`
	SSID    string `json:"ssid,omitempty"`
	Mesh    bool   `json:"mesh,omitempty"` // an 802.11s mesh point
	Freq    int    `json:"freq"`
	Channel int    `json:"channel"`
	Width   int    `json:"width"`
	Signal  int    `json:"signal"`
}

var (
	reScanBSS   = regexp.MustCompile(`^BSS ([0-9a-fA-F:]{17})`)
	reVHTWidth  = regexp.MustCompile(`channel width: (\d)`)
	reSecOffset = regexp.MustCompile(`secondary channel offset: (above|below)`)
)

// ParseScan parses `iw dev X scan` output.
func ParseScan(out string) []ScanBSS {
	var res []ScanBSS
	var cur *ScanBSS
	section := ""
	sec40 := false
	finish := func() {
		if cur == nil {
			return
		}
		if cur.Width == 0 {
			cur.Width = 20
			if sec40 {
				cur.Width = 40
			}
		}
		_, cur.Channel = wifi.Channel(cur.Freq)
	}
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if m := reScanBSS.FindStringSubmatch(raw); m != nil {
			finish()
			res = append(res, ScanBSS{BSSID: strings.ToLower(m[1])})
			cur = &res[len(res)-1]
			section, sec40 = "", false
			continue
		}
		if cur == nil {
			continue
		}
		if !strings.HasPrefix(line, "*") && strings.HasSuffix(line, ":") {
			section = strings.TrimSuffix(line, ":")
			continue
		}
		key, val, _ := strings.Cut(line, ":")
		val = strings.TrimSpace(val)
		switch {
		case key == "freq":
			if f, err := strconv.ParseFloat(strings.Fields(val + " 0")[0], 64); err == nil {
				cur.Freq = int(f)
			}
		case key == "signal":
			if f, err := strconv.ParseFloat(strings.Fields(val + " 0")[0], 64); err == nil {
				cur.Signal = int(f - 0.5)
				if f >= 0 {
					cur.Signal = int(f)
				}
			}
		case key == "SSID":
			cur.SSID = val
		case key == "MESH ID":
			cur.Mesh = true
			if cur.SSID == "" {
				cur.SSID = val
			}
		case section == "HT operation" && reSecOffset.MatchString(line):
			sec40 = true
		case section == "VHT operation" && strings.Contains(line, "channel width:"):
			if m := reVHTWidth.FindStringSubmatch(line); m != nil {
				switch m[1] {
				case "1":
					cur.Width = 80
				case "2", "3":
					cur.Width = 160
				}
			}
		}
	}
	finish()
	sort.SliceStable(res, func(i, j int) bool { return res[i].Signal > res[j].Signal })
	return res
}

// Scan triggers a scan on an interface and returns what it heard plus the
// per-channel survey taken during it. An access point interface needs
// ap-force; a mesh interface scans without it.
func (p *Platform) Scan(ifname string, ap bool) ([]ScanBSS, []Survey, error) {
	args := []string{"dev", ifname, "scan"}
	if ap {
		args = append(args, "ap-force")
	}
	// The channel in use reports counters since boot; the channels the scan
	// visits report the dwell. Reading before and after puts the channel in
	// use on the same footing: what it saw during the scan.
	var before []Survey
	if s, err := p.run("", "iw", "dev", ifname, "survey", "dump"); err == nil {
		before = ParseSurveyDump(s)
	}
	out, err := p.run("", "iw", args...)
	if err != nil {
		return nil, nil, err
	}
	var sv []Survey
	if s, err := p.run("", "iw", "dev", ifname, "survey", "dump"); err == nil {
		sv = SurveyDuringScan(before, ParseSurveyDump(s))
	}
	return ParseScan(out), sv, nil
}

// SurveyDuringScan replaces the channel in use's counters with how much
// they moved between two dumps taken around a scan. Without a usable
// earlier reading (none, a different channel, counters reset) the channel
// in use is left out rather than compared on a different footing.
func SurveyDuringScan(before, after []Survey) []Survey {
	prev := map[int]Survey{}
	for _, s := range before {
		if s.InUse {
			prev[s.Freq] = s
		}
	}
	out := make([]Survey, 0, len(after))
	for _, s := range after {
		if s.InUse {
			b, ok := prev[s.Freq]
			if !ok || s.Active < b.Active || s.Busy < b.Busy || s.Rx < b.Rx || s.Tx < b.Tx || s.Active-b.Active < 100 {
				continue
			}
			s.Active, s.Busy, s.Rx, s.Tx = s.Active-b.Active, s.Busy-b.Busy, s.Rx-b.Rx, s.Tx-b.Tx
		}
		out = append(out, s)
	}
	return out
}

// ---------------------------------------------------------------- hostapd

// ClientCaps are what a station advertised when it associated.
type ClientCaps struct {
	BTM    bool `json:"btm,omitempty"`    // 802.11v BSS transition management
	Beacon bool `json:"beacon,omitempty"` // 802.11k beacon reports
	// BeaconMode is the beacon measurement to ask it for: the least
	// intrusive one it advertises. Absent (passive) from nodes before
	// 0.11.3, which asked everyone for that.
	BeaconMode int  `json:"beacon_mode,omitempty"`
	NR         bool `json:"nr,omitempty"` // 802.11k neighbour reports
	MBO        bool `json:"mbo,omitempty"`
	HT         bool `json:"ht,omitempty"`
	VHT        bool `json:"vht,omitempty"`
	HE         bool `json:"he,omitempty"`
	MFP        bool `json:"mfp,omitempty"`
	// FT: the client associated using fast roaming (802.11r). It sent the
	// Mobility Domain element, which a client only does when it picked an
	// FT key management suite.
	FT bool `json:"ft,omitempty"`
	// Streams is the highest number of spatial streams the client receives.
	Streams int `json:"streams,omitempty"`
}

type hapdClient struct {
	RRM    []int  `json:"rrm"`
	ExtCap []int  `json:"extended_capabilities"`
	HT     bool   `json:"ht"`
	VHT    bool   `json:"vht"`
	HE     bool   `json:"he"`
	MBO    bool   `json:"mbo"`
	MFP    bool   `json:"mfp"`
	Sig    string `json:"signature"`
	Air    struct {
		Rx uint64 `json:"rx"`
		Tx uint64 `json:"tx"`
	} `json:"airtime"`
	Caps struct {
		VHT struct {
			MCS struct {
				Rx map[string]int `json:"rx"`
			} `json:"mcs_map"`
		} `json:"vht"`
	} `json:"capabilities"`
}

// assocHasIE reports whether a hostapd taxonomy signature
// ("wifi4|probe:0,1,...|assoc:0,1,33,...,221(0050f2,2),htcap:...") lists
// element id among those the client sent in its association request.
func assocHasIE(sig string, id int) bool {
	_, rest, ok := strings.Cut(sig, "|assoc:")
	if !ok {
		return false
	}
	if i := strings.IndexByte(rest, '|'); i >= 0 {
		rest = rest[:i]
	}
	want := strconv.Itoa(id)
	depth, start := 0, 0
	for i := 0; i <= len(rest); i++ {
		if i < len(rest) {
			switch rest[i] {
			case '(':
				depth++
				continue
			case ')':
				depth--
				continue
			case ',':
				if depth > 0 {
					continue
				}
			default:
				continue
			}
		}
		tok := rest[start:i]
		start = i + 1
		if strings.Contains(tok, ":") {
			return false // past the element list (htcap:..., extcap:...)
		}
		if tok == want {
			return true
		}
	}
	return false
}

// HostapdClient is a station as hostapd reports it.
type HostapdClient struct {
	Caps  ClientCaps
	AirUs uint64 // airtime used both ways since association, microseconds
}

// ParseHostapdClients parses `ubus call hostapd.X get_clients`.
func ParseHostapdClients(out string) map[string]HostapdClient {
	var doc struct {
		Clients map[string]hapdClient `json:"clients"`
	}
	if json.Unmarshal([]byte(out), &doc) != nil {
		return nil
	}
	res := map[string]HostapdClient{}
	for mac, c := range doc.Clients {
		caps := ClientCaps{HT: c.HT, VHT: c.VHT, HE: c.HE, MBO: c.MBO, MFP: c.MFP, FT: assocHasIE(c.Sig, 54)}
		// RRM enabled capabilities, octet 0: bit 1 neighbour report, bits
		// 4-6 beacon passive/active/table measurement.
		if len(c.RRM) > 0 {
			caps.NR = c.RRM[0]&0x02 != 0
			caps.Beacon = c.RRM[0]&0x70 != 0
			switch {
			case c.RRM[0]&0x10 != 0:
				caps.BeaconMode = BeaconPassive
			case c.RRM[0]&0x20 != 0:
				caps.BeaconMode = BeaconActive
			case c.RRM[0]&0x40 != 0:
				caps.BeaconMode = BeaconTable
			}
		}
		// Extended capabilities bit 19: BSS transition.
		if len(c.ExtCap) > 2 {
			caps.BTM = c.ExtCap[2]&0x08 != 0
		}
		for k, v := range c.Caps.VHT.MCS.Rx {
			if v >= 0 {
				if n, err := strconv.Atoi(strings.TrimSuffix(k, "ss")); err == nil && n > caps.Streams {
					caps.Streams = n
				}
			}
		}
		res[strings.ToLower(mac)] = HostapdClient{Caps: caps, AirUs: c.Air.Rx + c.Air.Tx}
	}
	return res
}

func (p *Platform) hostapdClients(ifname string) map[string]HostapdClient {
	out, err := p.run("", "ubus", "call", "hostapd."+ifname, "get_clients")
	if err != nil {
		return nil
	}
	return ParseHostapdClients(out)
}

// NREntry is an 802.11k neighbour report entry as hostapd's rrm_nr calls
// use it: BSSID, SSID and the hex-encoded report element.
type NREntry struct {
	BSSID string `json:"bssid"`
	SSID  string `json:"ssid"`
	NR    string `json:"nr"`
}

var reHex = regexp.MustCompile(`^[0-9a-fA-F]{24,128}$`)

// Valid reports whether the entry is well formed.
func (e NREntry) Valid() bool {
	return reMAC.MatchString(e.BSSID) && e.SSID != "" && len(e.SSID) <= 32 && reHex.MatchString(e.NR)
}

var reMAC = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)

func (p *Platform) ownNeighbor(ifname string) *NREntry {
	out, err := p.run("", "ubus", "call", "hostapd."+ifname, "rrm_nr_get_own")
	if err != nil {
		return nil
	}
	var doc struct {
		Value []string `json:"value"`
	}
	if json.Unmarshal([]byte(out), &doc) != nil || len(doc.Value) != 3 {
		return nil
	}
	e := NREntry{BSSID: strings.ToLower(doc.Value[0]), SSID: doc.Value[1], NR: strings.ToLower(doc.Value[2])}
	if !e.Valid() {
		return nil
	}
	return &e
}

func (p *Platform) ubusCall(ifname, method string, arg any) error {
	b, err := json.Marshal(arg)
	if err != nil {
		return err
	}
	_, err = p.run("", "ubus", "call", "hostapd."+ifname, method, string(b))
	return err
}

// SetNeighbors replaces an access point's neighbour report list.
func (p *Platform) SetNeighbors(ifname string, list []NREntry) error {
	arr := [][]string{}
	for _, e := range list {
		if !e.Valid() {
			return fmt.Errorf("malformed neighbour entry %q", e.BSSID)
		}
		arr = append(arr, []string{e.BSSID, e.SSID, e.NR})
	}
	return p.ubusCall(ifname, "rrm_nr_set", map[string]any{"list": arr})
}

// BSSTransition asks a client to move to one of the given neighbours (hex
// neighbour report elements, best first). It never disassociates: a client
// that ignores the request simply stays.
func (p *Platform) BSSTransition(ifname, mac string, nrs []string) error {
	if !reMAC.MatchString(mac) || len(nrs) == 0 {
		return fmt.Errorf("bad transition request")
	}
	for _, n := range nrs {
		if !reHex.MatchString(n) {
			return fmt.Errorf("malformed neighbour report")
		}
	}
	return p.ubusCall(ifname, "bss_transition_request", map[string]any{
		"addr":                    mac,
		"disassociation_imminent": false,
		"abridged":                true,
		"validity_period":         100, // beacon intervals, about 10 s
		"neighbors":               nrs,
	})
}

// Beacon measurement modes (802.11 table 9-103). Passive listens on the
// channel, active also sends probe requests, table returns what the client
// already has from its own scans. hostapd refuses a mode the client does
// not advertise.
const (
	BeaconPassive = 0
	BeaconActive  = 1
	BeaconTable   = 2
)

// BeaconRequest asks a client to report the beacons it hears on a channel,
// filtered to one SSID. Replies arrive as events.
func (p *Platform) BeaconRequest(ifname, mac string, mode, opClass, ch int, ssid string) error {
	if !reMAC.MatchString(mac) || opClass <= 0 || ch <= 0 || mode < BeaconPassive || mode > BeaconTable {
		return fmt.Errorf("bad beacon request")
	}
	duration := 110 // TUs: just over one beacon interval
	switch mode {
	case BeaconActive:
		duration = 50 // answers to a probe come at once
	case BeaconTable:
		duration = 0 // nothing to measure
	}
	return p.ubusCall(ifname, "rrm_beacon_req", map[string]any{
		"addr":     mac,
		"mode":     mode,
		"op_class": opClass,
		"channel":  ch,
		"duration": duration,
		"bssid":    "ff:ff:ff:ff:ff:ff",
		"ssid":     ssid,
	})
}

// ChanSwitch moves an access point's radio with a channel switch
// announcement, so associated clients follow instead of dropping.
type ChanSwitch struct {
	Freq   int  `json:"freq"`
	SecOff int  `json:"sec_offset"`
	Center int  `json:"center"`
	Width  int  `json:"width"`
	HT     bool `json:"ht"`
	VHT    bool `json:"vht"`
	HE     bool `json:"he"`
}

// SwitchChannel announces and performs a channel switch.
func (p *Platform) SwitchChannel(ifname string, sw ChanSwitch) error {
	arg := map[string]any{
		"freq":      sw.Freq,
		"bcn_count": 10,
		"bandwidth": sw.Width,
		"ht":        sw.HT,
		"vht":       sw.VHT,
		"he":        sw.HE,
	}
	if sw.Width >= 40 {
		arg["center_freq1"] = sw.Center
		arg["sec_channel_offset"] = sw.SecOff
	}
	return p.ubusCall(ifname, "switch_chan", arg)
}

// SetTxPower sets the transmit power of the radio behind ifname, live; 0
// returns it to the maximum. It is set on the radio (iw phy), which
// mac80211 applies to every interface on it: set on one interface (iw dev),
// a radio's other networks would keep their old power until a restart. It
// does not prove the driver honoured it: the status reading does.
func (p *Platform) SetTxPower(ifname string, dBm int) error {
	if dBm < 0 || dBm > 30 {
		return fmt.Errorf("transmit power %d dBm out of range", dBm)
	}
	target := []string{"dev", ifname}
	if b, err := os.ReadFile(filepath.Join("/sys/class/net", filepath.Base(ifname), "phy80211", "name")); err == nil {
		if phy := strings.TrimSpace(string(b)); phy != "" {
			target = []string{"phy", phy}
		}
	}
	args := append(target, "set", "txpower")
	if dBm == 0 {
		args = append(args, "auto")
	} else {
		args = append(args, "fixed", strconv.Itoa(dBm*100))
	}
	_, err := p.run("", "iw", args...)
	return err
}
