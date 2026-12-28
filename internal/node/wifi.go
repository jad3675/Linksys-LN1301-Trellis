package node

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/render"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/wifi"
)

// Radio management events.
const (
	EvSurveyDone   = "survey_done"
	EvPlanApplied  = "channel_plan_applied"
	EvRadar        = "radar_detected"
	EvBackhaulMove = "backhaul_channel_changed"
)

// Errors from radio management.
var (
	ErrSurveyRunning = errors.New("a survey is already running")
	ErrNoPlan        = errors.New("there is no channel plan to apply")
	ErrNoAdvice      = errors.New("there is no backhaul recommendation to apply")
)

const (
	surveyNodeTimeout = 3 * time.Minute
	nrRefresh         = 10 * time.Minute // re-apply neighbour lists (hostapd restarts lose them)
	radarMemory       = 7 * 24 * time.Hour
	radarRepeat       = 6 * time.Hour
	// radarConfirm is how long a DFS radio must stay off its configured
	// channel, on a node running the current config, before it counts as
	// radar: longer than a restart plus the 60 s channel availability check.
	radarConfirm = 3 * time.Minute
	// radarFormat marks radar history recorded with the confirmation rule;
	// 0.7.0 recorded false hits during channel moves and its history is
	// discarded.
	radarFormat = 2
	// powerMaxConfirm is how long a radio running uncapped must report the
	// same power before that becomes its measured maximum on the channel,
	// so a reading taken mid channel change or restart does not stick.
	powerMaxConfirm = time.Minute
	nightlyWindow   = 30 * time.Minute
	wifiFile        = "wifi.json"
)

// RadioScan is one radio's survey on one node.
type RadioScan struct {
	Radio    string             `json:"radio"`
	Ifname   string             `json:"ifname"`
	Band     string             `json:"band"`
	Role     string             `json:"role"` // client, backhaul or shared
	Channel  int                `json:"channel"`
	Width    int                `json:"width"`
	Allowed  []int              `json:"allowed,omitempty"`
	MaxPower int                `json:"max_power,omitempty"`
	Nets     []platform.ScanBSS `json:"nets,omitempty"`
	Survey   []platform.Survey  `json:"survey,omitempty"`
	// Window: the channel in use was measured over the scan, like the
	// others (0.9.2 on). Older scans carry its counters since boot, which
	// are not comparable and are ignored.
	Window bool   `json:"window,omitempty"`
	Error  string `json:"error,omitempty"`
}

// NodeScan is one node's part of a survey.
type NodeScan struct {
	ID     string      `json:"id"`
	At     time.Time   `json:"at"`
	Radios []RadioScan `json:"radios"`
}

// WifiDirectives travel back to a member with each report response.
type WifiDirectives struct {
	// Neighbors maps each of the member's AP interfaces to the 802.11k
	// neighbour list it should advertise.
	Neighbors map[string][]platform.NREntry `json:"neighbors,omitempty"`
	Commands  []wifi.Command                `json:"commands,omitempty"`
	// Scan asks the member to survey its radios; ScanAck says its result
	// for that survey arrived and need not be sent again.
	Scan         string `json:"scan,omitempty"`
	ScanBackhaul bool   `json:"scan_backhaul,omitempty"`
	ScanAck      string `json:"scan_ack,omitempty"`
}

type surveyRun struct {
	ID       string
	Started  time.Time
	Auto     bool // nightly
	Backhaul bool
	Queue    []string
	Current  string
	Deadline time.Time
	Total    int
	Failed   []string // node names
}

// wifiSaved is what survives a restart of the primary.
type wifiSaved struct {
	Results  map[string]*NodeScan         `json:"results,omitempty"`
	Plan     *wifi.Plan                   `json:"plan,omitempty"`
	Backhaul *wifi.BackhaulAdvice         `json:"backhaul,omitempty"`
	Radar    map[string]map[int]time.Time `json:"radar,omitempty"`   // node -> channel -> when
	Nightly  string                       `json:"nightly,omitempty"` // date of the last nightly survey
	RadarV   int                          `json:"radar_v,omitempty"`
	LastRun  time.Time                    `json:"last_run,omitempty"`
	// PowerMax is what each client radio actually transmits at when left
	// uncapped, per channel ("node|band" -> channel -> dBm). The
	// regulatory figure iw lists is only an upper bound: the board's
	// calibration data usually holds the radio a few dB below it.
	PowerMax map[string]map[int]int `json:"power_max,omitempty"`
}

type powerMaxPend struct {
	ch, dBm int
	since   time.Time
}

type nrDone struct {
	hash string
	at   time.Time
}

// wifiState is the radio management state. The primary half is meaningful
// only on the primary; the member half on every node.
type wifiState struct {
	// primary
	loaded     bool
	engine     *wifi.Engine
	cmds       map[string][]wifi.Command
	nbrs       map[string]map[string][]platform.NREntry // node -> ifname -> list
	survey     *surveyRun
	saved      wifiSaved
	acked      map[string]string // node -> survey id received
	radarLog   map[string]time.Time
	offSince   map[string]time.Time // node|band -> first seen off its DFS channel
	powSince   map[string]time.Time // node|band -> first seen above its power cap
	powIgnored map[string]bool      // node|band: the driver does not honour the cap
	powMaxPend map[string]powerMaxPend

	// every node
	nr       map[string]nrDone
	scanning string    // survey id being scanned here
	myScan   *NodeScan // result waiting to reach the primary
	radios   []platform.Radio
}

func (a *Agent) wifiInitLocked() {
	w := &a.wf
	if w.engine == nil {
		w.engine = wifi.NewEngine()
		w.cmds = map[string][]wifi.Command{}
		w.acked = map[string]string{}
		w.radarLog = map[string]time.Time{}
		w.offSince = map[string]time.Time{}
		w.powSince = map[string]time.Time{}
		w.powIgnored = map[string]bool{}
		w.powMaxPend = map[string]powerMaxPend{}
	}
	if !w.loaded {
		w.loaded = true
		if b, err := os.ReadFile(filepath.Join(a.opt.StateDir, wifiFile)); err == nil {
			_ = json.Unmarshal(b, &w.saved)
		}
		if w.saved.Results == nil {
			w.saved.Results = map[string]*NodeScan{}
		}
		if w.saved.Radar == nil || w.saved.RadarV < radarFormat {
			w.saved.Radar = map[string]map[int]time.Time{}
			w.saved.RadarV = radarFormat
		}
	}
}

func (a *Agent) wifiSaveLocked() {
	b, err := json.Marshal(a.wf.saved)
	if err != nil || a.opt.StateDir == "" {
		return
	}
	p := filepath.Join(a.opt.StateDir, wifiFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err == nil {
		_ = os.Rename(tmp, p)
	}
}

func newSurveyID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------------------------------------------------------------- primary

// apsFrom lists the access points in a set of statuses.
func apsFrom(statuses map[string]*platform.Status) []wifi.AP {
	var aps []wifi.AP
	ids := make([]string, 0, len(statuses))
	for id := range statuses {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for _, ir := range statuses[id].Ifaces {
			if ir.Role != "ap" || ir.NR == nil || !ir.Up {
				continue
			}
			aps = append(aps, wifi.AP{Node: id, Ifname: ir.Ifname, BSSID: ir.NR.BSSID, SSID: ir.SSID, Band: ir.Band, Channel: ir.Channel, NR: ir.NR.NR})
		}
	}
	return aps
}

// neighborLists gives each AP every other AP of the same SSID: the other
// nodes on both bands and this node's other band.
func neighborLists(aps []wifi.AP) map[string]map[string][]platform.NREntry {
	out := map[string]map[string][]platform.NREntry{}
	for _, me := range aps {
		var list []platform.NREntry
		for _, o := range aps {
			if o.SSID == me.SSID && o.BSSID != me.BSSID && o.NR != "" {
				list = append(list, platform.NREntry{BSSID: o.BSSID, SSID: o.SSID, NR: o.NR})
			}
		}
		if out[me.Node] == nil {
			out[me.Node] = map[string][]platform.NREntry{}
		}
		out[me.Node][me.Ifname] = list
	}
	return out
}

func snapshotFrom(now time.Time, statuses map[string]*platform.Status, aps []wifi.AP) wifi.Snapshot {
	s := wifi.Snapshot{At: now, APs: aps}
	best := map[string]wifi.Client{}
	for id, st := range statuses {
		band := map[string]string{}
		for _, ir := range st.Ifaces {
			band[ir.Ifname] = ir.Band
		}
		for _, c := range st.Clients {
			if c.Wired || c.Band == "" {
				continue
			}
			mac := strings.ToLower(c.MAC)
			wc := wifi.Client{MAC: mac, Node: id, Ifname: c.Ifname, Band: c.Band, SSID: c.SSID, Signal: c.Signal,
				Connected: c.Connected, Bps: c.TxBps + c.RxBps}
			if c.Caps != nil {
				wc.BTM, wc.Beacon, wc.Measure, wc.VHT = c.Caps.BTM, c.Caps.Beacon, c.Caps.BeaconMode, c.Caps.VHT
			}
			// A client listed twice (one report is stale) belongs to the
			// newer association.
			if old, ok := best[mac]; ok && old.Connected <= wc.Connected {
				continue
			}
			best[mac] = wc
		}
		for _, h := range st.Heard {
			s.Heard = append(s.Heard, wifi.Hearing{MAC: h.MAC, Node: id, Ifname: h.Ifname, Band: band[h.Ifname], Signal: h.Signal, Age: h.Age})
		}
		for _, b := range st.Beacons {
			s.Reports = append(s.Reports, wifi.Report{MAC: b.MAC, BSSID: b.BSSID, Signal: b.Signal, Age: b.Age})
		}
	}
	macs := make([]string, 0, len(best))
	for m := range best {
		macs = append(macs, m)
	}
	sort.Strings(macs)
	for _, m := range macs {
		s.Clients = append(s.Clients, best[m])
	}
	return s
}

func steerSettings(c *config.Cluster) wifi.Settings {
	mode := c.Wifi.SteerMode()
	if !c.Roaming {
		mode = wifi.ModeOff // transition requests need 802.11v advertised
	}
	hands := c.Wifi.HandsOff
	if hands && mode == wifi.ModeOn {
		mode = wifi.ModeObserve // still shows what it would have asked
	}
	return wifi.Settings{Mode: mode, Band: c.Wifi.BandSteer, Sticky: c.Wifi.Sticky(), Gain: config.DefaultSteerGain, NoMeasure: hands}
}

// configuredChannel is the channel a node's client radio on a band should
// be on, or 0 for auto.
func configuredChannel(c *config.Cluster, id, band string) int {
	n, ok := c.Node(id)
	if !ok {
		return 0
	}
	v := c.Radios.Channel5G
	if band == config.Band2G {
		v = c.Radios.Channel2G
	}
	if band == config.Band2G && n.Channel2G != "" {
		v = n.Channel2G
	}
	if band == config.Band5G && n.Channel5G != "" {
		v = n.Channel5G
	}
	ch, _ := strconv.Atoi(v)
	return ch
}

// wifiStepLocked runs on the primary with every health check.
func (a *Agent) wifiStepLocked(now time.Time, statuses map[string]*platform.Status) {
	a.wifiInitLocked()
	w := &a.wf
	c := a.st.Cluster

	aps := apsFrom(statuses)
	if c.Roaming {
		w.nbrs = neighborLists(aps)
	} else {
		w.nbrs = nil
	}

	// Radar: a DFS radio that stays off its configured channel, on a node
	// that has applied the current config, was moved by a radar detection.
	// Right after a channel change the radio is still on its old channel or
	// listening for radar, which is not a hit.
	applied := map[string]uint64{a.id.ID: a.appliedVer}
	for id, r := range a.reports {
		applied[id] = r.AppliedVersion
	}
	offNow := map[string]bool{}
	for id, st := range statuses {
		for _, ir := range st.Ifaces {
			if ir.Role != "ap" || ir.Band != config.Band5G || ir.Channel == 0 {
				continue
			}
			want := configuredChannel(c, id, ir.Band)
			if want == 0 || ir.Channel == want || !wifi.DFS(wifi.Band5G, want) || applied[id] < c.Version {
				continue
			}
			k := id + "|" + ir.Band
			offNow[k] = true
			if w.offSince[k].IsZero() {
				w.offSince[k] = now
			}
			if now.Sub(w.offSince[k]) < radarConfirm {
				continue
			}
			if w.saved.Radar[id] == nil {
				w.saved.Radar[id] = map[int]time.Time{}
			}
			w.saved.Radar[id][want] = now
			key := id + "|" + strconv.Itoa(want)
			if now.Sub(w.radarLog[key]) > radarRepeat {
				w.radarLog[key] = now
				a.eventLocked(Event{Kind: EvRadar, Node: id, Detail: fmt.Sprintf("radar on channel %d; the radio moved to %d", want, ir.Channel)})
				a.wifiSaveLocked()
			}
		}
	}
	for k := range w.offSince {
		if !offNow[k] {
			delete(w.offSince, k)
		}
	}

	// Transmit power: a radio reporting more than its cap, on a node that
	// applied the cap, has a driver that ignores it. The planner then
	// leaves that radio alone.
	powNow := map[string]bool{}
	for id, st := range statuses {
		n, ok := c.Node(id)
		if !ok || applied[id] < c.Version {
			continue
		}
		for _, ir := range st.Ifaces {
			want := n.TxPower(ir.Band)
			if ir.Role == "ap" && want == 0 && ir.TxPower > 0 && ir.Channel > 0 {
				a.observePowerMaxLocked(id+"|"+ir.Band, ir.Channel, ir.TxPower, now)
			}
			if ir.Role != "ap" || want == 0 || ir.TxPower == 0 {
				continue
			}
			k := id + "|" + ir.Band
			if ir.TxPower <= float64(want)+1.5 {
				delete(w.powIgnored, k)
				continue
			}
			powNow[k] = true
			if w.powSince[k].IsZero() {
				w.powSince[k] = now
			}
			if now.Sub(w.powSince[k]) >= radarConfirm && !w.powIgnored[k] {
				w.powIgnored[k] = true
				a.warnf("%s %s: transmit power cap %d dBm not honoured (radio reports %.0f dBm)", a.nodeNameLocked(id), bandName(ir.Band), want, ir.TxPower)
			}
		}
	}
	for k := range w.powSince {
		if !powNow[k] {
			delete(w.powSince, k)
		}
	}
	for id, m := range w.saved.Radar {
		for ch, at := range m {
			if now.Sub(at) > radarMemory {
				delete(m, ch)
			}
		}
		if len(m) == 0 || !c.IsMember(id) {
			delete(w.saved.Radar, id)
		}
	}

	// Steering.
	cmds := w.engine.Step(snapshotFrom(now, statuses, aps), steerSettings(c))
	for _, cmd := range cmds {
		w.cmds[cmd.Node] = append(w.cmds[cmd.Node], cmd)
	}
	for id, list := range w.cmds {
		keep := list[:0]
		for _, cmd := range list {
			if now.Before(cmd.Expires) {
				keep = append(keep, cmd)
			}
		}
		if len(keep) == 0 || !c.IsMember(id) {
			delete(w.cmds, id)
		} else {
			w.cmds[id] = keep
		}
	}

	a.surveyStepLocked(now, statuses)

	// This node's own share, carried out without the lock.
	self := a.wifiDirectivesLocked(a.id.ID)
	if self != nil {
		go a.handleWifi(self)
	}
}

// wifiDirectivesLocked builds (and consumes) what a node should do now.
func (a *Agent) wifiDirectivesLocked(id string) *WifiDirectives {
	w := &a.wf
	if w.engine == nil {
		return nil
	}
	d := &WifiDirectives{Neighbors: w.nbrs[id], Commands: w.cmds[id]}
	delete(w.cmds, id)
	if s := w.survey; s != nil && s.Current == id && id != a.id.ID {
		d.Scan, d.ScanBackhaul = s.ID, s.Backhaul
	}
	d.ScanAck = w.acked[id]
	if d.Neighbors == nil && len(d.Commands) == 0 && d.Scan == "" && d.ScanAck == "" {
		return nil
	}
	return d
}

// healthKick runs the health check soon, so a survey moves on as soon as a
// node's result arrives instead of at the next period.
func (a *Agent) healthKick() {
	select {
	case a.hkick <- struct{}{}:
	default:
	}
}

// wifiReportLocked takes in a member's survey result.
func (a *Agent) wifiReportLocked(id string, sc *NodeScan) {
	a.wifiInitLocked()
	if sc == nil {
		return
	}
	a.wf.acked[id] = sc.ID
	if s := a.wf.survey; s != nil && s.ID == sc.ID && s.Current == id {
		a.wf.saved.Results[id] = sc
		s.Current = ""
		a.healthKick()
	}
}

// StartSurvey begins a survey of every online node, one at a time.
func (a *Agent) StartSurvey() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return ErrNotPrimary
	}
	if err := a.startSurveyLocked(time.Now(), false); err != nil {
		return err
	}
	a.healthKick()
	return nil
}

func (a *Agent) startSurveyLocked(now time.Time, auto bool) error {
	a.wifiInitLocked()
	if a.wf.survey != nil {
		return ErrSurveyRunning
	}
	c := a.st.Cluster
	var queue []string
	// Members first, primary last: the primary's own scan pauses the
	// health loop's view of nothing, but keeps it simple to watch.
	for _, n := range c.Nodes {
		if n.ID != a.id.ID {
			queue = append(queue, n.ID)
		}
	}
	queue = append(queue, a.id.ID)
	a.wf.survey = &surveyRun{ID: newSurveyID(), Started: now, Auto: auto, Backhaul: c.Wifi.ScanBackhaul, Queue: queue, Total: len(queue)}
	a.logf("channel survey %s started (%d nodes)", a.wf.survey.ID, len(queue))
	return nil
}

func (a *Agent) surveyStepLocked(now time.Time, statuses map[string]*platform.Status) {
	w := &a.wf
	c := a.st.Cluster
	// Nightly start.
	if at := c.Wifi.SurveyAt; at != "" && !c.Wifi.HandsOff && w.survey == nil && a.sys.Clock().Synced {
		loc := c.Wifi.Location()
		local := now.In(loc)
		hh, _ := strconv.Atoi(at[:2])
		mm, _ := strconv.Atoi(at[3:])
		start := time.Date(local.Year(), local.Month(), local.Day(), hh, mm, 0, 0, loc)
		day := local.Format("2006-01-02")
		if !local.Before(start) && local.Before(start.Add(nightlyWindow)) && w.saved.Nightly != day {
			w.saved.Nightly = day
			_ = a.startSurveyLocked(now, true)
		}
	}
	s := w.survey
	if s == nil {
		return
	}
	if s.Current != "" && now.After(s.Deadline) {
		s.Failed = append(s.Failed, a.nodeNameLocked(s.Current))
		a.warnf("survey: %s did not report in time", a.nodeNameLocked(s.Current))
		s.Current = ""
	}
	for s.Current == "" && len(s.Queue) > 0 {
		next := s.Queue[0]
		s.Queue = s.Queue[1:]
		if _, online := statuses[next]; !online || !c.IsMember(next) {
			s.Failed = append(s.Failed, a.nodeNameLocked(next))
			continue
		}
		s.Current, s.Deadline = next, now.Add(surveyNodeTimeout)
		if next == a.id.ID {
			id, bh := s.ID, s.Backhaul
			go func() {
				sc := a.scanSelf(id, bh)
				a.mu.Lock()
				if a.wf.survey != nil && a.wf.survey.ID == id && a.wf.survey.Current == a.id.ID {
					a.wf.saved.Results[a.id.ID] = sc
					a.wf.survey.Current = ""
				}
				a.mu.Unlock()
				a.healthKick()
			}()
		}
	}
	if s.Current == "" && len(s.Queue) == 0 {
		a.finishSurveyLocked(now, statuses)
	}
}

func (a *Agent) finishSurveyLocked(now time.Time, statuses map[string]*platform.Status) {
	w := &a.wf
	s := w.survey
	w.survey = nil
	for id := range w.saved.Results {
		if !a.st.Cluster.IsMember(id) {
			delete(w.saved.Results, id)
		}
	}
	plan, adv := a.buildPlanLocked(now, statuses)
	w.saved.Plan, w.saved.Backhaul, w.saved.LastRun = &plan, adv, now
	detail := plan.Summary
	if len(s.Failed) > 0 {
		detail += fmt.Sprintf(" Not surveyed: %s.", strings.Join(s.Failed, ", "))
	}
	a.eventLocked(Event{Kind: EvSurveyDone, Detail: detail})
	a.wifiSaveLocked()
	if s.Auto && a.st.Cluster.Wifi.AutoApply && !a.st.Cluster.Wifi.HandsOff && plan.Worth {
		dfs := false
		for _, m := range plan.Moves {
			dfs = dfs || (m.Kind != wifi.MovePower && m.DFS)
		}
		if dfs {
			a.logf("survey: plan moves a radio onto a DFS channel; leaving it for approval")
			return
		}
		if err := a.applyPlanLocked(SrcNightly); err != nil {
			a.warnf("survey: applying plan: %v", err)
		}
	}
}

// ownBSSIDs are the cluster's own radios, which are not interference to
// plan around but are already accounted for by node coupling.
func ownBSSIDs(statuses map[string]*platform.Status) map[string]bool {
	own := map[string]bool{}
	for _, st := range statuses {
		for _, ir := range st.Ifaces {
			if ir.NR != nil {
				own[ir.NR.BSSID] = true
			}
		}
		for _, m := range st.MeshMACs {
			own[strings.ToLower(m)] = true
		}
	}
	return own
}

func foreign(c *config.Cluster, own map[string]bool, nets []platform.ScanBSS) []wifi.Net {
	ours := map[string]bool{}
	for _, s := range c.SSIDs {
		ours[s.Name] = true
	}
	var out []wifi.Net
	for _, n := range nets {
		if own[n.BSSID] || (n.Mesh && n.SSID == c.Backhaul.MeshID) || (!n.Mesh && n.SSID != "" && ours[n.SSID]) {
			continue
		}
		out = append(out, wifi.Net{BSSID: n.BSSID, SSID: n.SSID, Channel: n.Channel, Width: n.Width, Signal: n.Signal})
	}
	return out
}

// busyOf turns a scan's survey into per-channel busy shares. The channel in
// use is measured over the scan (see platform.SurveyDuringScan) and
// includes this radio's own traffic, which is not interference, so that
// part is taken out.
func busyOf(sv []platform.Survey, window bool) []wifi.ChanBusy {
	var out []wifi.ChanBusy
	for _, s := range sv {
		if s.Active == 0 || (s.InUse && !window) {
			continue
		}
		_, ch := wifi.Channel(s.Freq)
		if ch == 0 {
			continue
		}
		busy := s.Busy
		if s.InUse {
			own := s.Rx + s.Tx
			if own > busy {
				own = busy
			}
			busy -= own
		}
		out = append(out, wifi.ChanBusy{Channel: ch, Busy: float64(int(1000*float64(busy)/float64(s.Active))) / 10})
	}
	return out
}

func meshCoupling(statuses map[string]*platform.Status) map[string]int {
	macNode := map[string]string{}
	for id, st := range statuses {
		for _, m := range st.MeshMACs {
			macNode[strings.ToLower(m)] = id
		}
	}
	out := map[string]int{}
	for id, st := range statuses {
		for _, n := range st.Neighbors {
			peer := macNode[strings.ToLower(n.MAC)]
			if peer == "" || peer == id || n.Signal == 0 {
				continue
			}
			k := wifi.PairKey(id, peer)
			if v, ok := out[k]; !ok || n.Signal > v {
				out[k] = n.Signal
			}
		}
	}
	return out
}

func (a *Agent) buildPlanLocked(now time.Time, statuses map[string]*platform.Status) (wifi.Plan, *wifi.BackhaulAdvice) {
	c := a.st.Cluster
	w := &a.wf
	own := ownBSSIDs(statuses)
	in := wifi.PlanInput{Coupling: meshCoupling(statuses), Reserved: []wifi.Span{wifi.SpanOf(wifi.Band5G, c.Backhaul.Channel, c.Backhaul.Width)}}
	bh := wifi.BackhaulInput{Width: c.Backhaul.Width, Current: c.Backhaul.Channel}
	var bhAllowed map[int]int
	var bhNodes []string // node of each bh.Radios entry
	ids := make([]string, 0, len(w.saved.Results))
	for id := range w.saved.Results {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		sc := w.saved.Results[id]
		pn := wifi.PlanNode{ID: id, Name: a.nodeNameLocked(id)}
		for _, r := range sc.Radios {
			if r.Error != "" {
				continue
			}
			pr := wifi.PlanRadio{Radio: r.Radio, Band: r.Band, Width: r.Width, Current: r.Channel, Allowed: r.Allowed,
				Nets: foreign(c, own, r.Nets), Busy: busyOf(r.Survey, r.Window)}
			if len(pr.Allowed) == 0 && r.Band == config.Band2G {
				pr.Allowed = []int{1, 6, 11} // allowed everywhere
			}
			for ch := range w.saved.Radar[id] {
				pr.Radar = append(pr.Radar, ch)
			}
			switch r.Role {
			case "client":
				pn.Radios = append(pn.Radios, pr)
			case "backhaul", "shared":
				bh.Radios = append(bh.Radios, pr)
				bhNodes = append(bhNodes, id)
				if bhAllowed == nil {
					bhAllowed = map[int]int{}
				}
				for _, ch := range r.Allowed {
					bhAllowed[ch]++
				}
			}
		}
		if len(pn.Radios) > 0 {
			in.Nodes = append(in.Nodes, pn)
		}
	}
	// The backhaul's own channel is busy with the mesh itself, which moving
	// the backhaul takes along: take the mesh's share off that channel. A
	// node without an estimate means comparing on foreign networks alone.
	if len(bh.Radios) > 0 {
		est := meshEstimates(statuses)
		all := true
		for _, id := range bhNodes {
			if _, ok := est[id]; !ok {
				all = false
			}
		}
		for i := range bh.Radios {
			if !all {
				bh.Radios[i].Busy = nil
				continue
			}
			for k := range bh.Radios[i].Busy {
				if b := &bh.Radios[i].Busy[k]; b.Channel == c.Backhaul.Channel {
					b.Busy = math.Max(0, b.Busy-est[bhNodes[i]])
				}
			}
		}
	}
	plan := wifi.MakePlan(in, now)
	if c.Wifi.PlanPower() {
		pin := wifi.PowerInput{Coupling: in.Coupling, Edges: w.engine.Edges(now, 24*time.Hour, steerSettings(c)), Sticky: c.Wifi.Sticky(), Names: map[string]string{}}
		for _, id := range ids {
			n, ok := c.Node(id)
			if !ok {
				continue
			}
			pin.Names[id] = n.Name
			for _, r := range w.saved.Results[id].Radios {
				if r.Role != "client" || r.Error != "" {
					continue
				}
				ch := r.Channel
				if st := statuses[id]; st != nil {
					for _, ir := range st.Ifaces {
						if ir.Ifname == r.Ifname && ir.Channel > 0 {
							ch = ir.Channel
						}
					}
				}
				pin.Radios = append(pin.Radios, wifi.PowerRadio{Node: id, Name: n.Name, Radio: r.Radio, Band: r.Band,
					Current: n.TxPower(r.Band), Max: powerCeiling(w.saved.PowerMax[id+"|"+r.Band], ch, r.MaxPower),
					Ignored: w.powIgnored[id+"|"+r.Band]})
			}
		}
		if pm := wifi.PlanPower(pin); len(pm) > 0 {
			nCh := len(plan.Moves)
			plan.Moves = append(plan.Moves, pm...)
			plan.Worth = true // power changes are made live and are each justified
			chText := plan.Summary
			if nCh == 0 {
				chText = "Channels are fine."
			}
			plan.Summary = fmt.Sprintf("%s %d transmit power change%s.", chText, len(pm), plural(len(pm)))
		}
	}
	var adv *wifi.BackhaulAdvice
	if len(bh.Radios) > 0 {
		// Only channels every scanned backhaul radio can use.
		for ch, n := range bhAllowed {
			if n == len(bh.Radios) {
				bh.Allowed = append(bh.Allowed, ch)
			}
		}
		sort.Ints(bh.Allowed)
		r := wifi.AdviseBackhaul(bh)
		adv = &r
	}
	return plan, adv
}

// ApplyPlan sets the planned channels in the configuration.
func (a *Agent) ApplyPlan() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return ErrNotPrimary
	}
	a.wifiInitLocked()
	return a.applyPlanLocked(SrcPlan)
}

func (a *Agent) applyPlanLocked(source string) error {
	p := a.wf.saved.Plan
	if p == nil || len(p.Moves) == 0 {
		return ErrNoPlan
	}
	_, err := a.mutateAsLocked(source, func(c *config.Cluster) error {
		for _, m := range p.Moves {
			n, ok := c.Node(m.Node)
			if !ok {
				continue
			}
			if m.Kind == wifi.MovePower {
				if m.Band == config.Band2G {
					n.TxPower2G = m.ToPower
				} else {
					n.TxPower5G = m.ToPower
				}
				continue
			}
			v := strconv.Itoa(m.To)
			if m.Band == config.Band2G {
				n.Channel2G = v
			} else {
				n.Channel5G = v
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	var parts []string
	for _, m := range p.Moves {
		if m.Kind == wifi.MovePower {
			parts = append(parts, fmt.Sprintf("%s %s power %s→%s", m.NodeName, bandName(m.Band), powerText(m.FromPower), powerText(m.ToPower)))
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s %d→%d", m.NodeName, bandName(m.Band), m.From, m.To))
	}
	a.eventLocked(Event{Kind: EvPlanApplied, Detail: strings.Join(parts, ", ")})
	a.wf.saved.Plan = &wifi.Plan{At: time.Now(), Moves: []wifi.Move{}, Summary: "Applied. Run a new survey to re-check."}
	a.wifiSaveLocked()
	return nil
}

// DismissPlan forgets the current plan.
func (a *Agent) DismissPlan() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return ErrNotPrimary
	}
	a.wifiInitLocked()
	a.wf.saved.Plan = nil
	a.wifiSaveLocked()
	return nil
}

// ApplyBackhaulAdvice moves the backhaul to the recommended channel. It is
// an ordinary backhaul change: staged, members first.
func (a *Agent) ApplyBackhaulAdvice() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return ErrNotPrimary
	}
	a.wifiInitLocked()
	adv := a.wf.saved.Backhaul
	if adv == nil || !adv.Worth {
		return ErrNoAdvice
	}
	from := a.st.Cluster.Backhaul.Channel
	if _, err := a.mutateAsLocked(SrcBackhaul, func(c *config.Cluster) error {
		c.Backhaul.Channel = adv.Best
		return nil
	}); err != nil {
		return err
	}
	a.eventLocked(Event{Kind: EvBackhaulMove, Detail: fmt.Sprintf("backhaul channel %d → %d", from, adv.Best)})
	a.wf.saved.Backhaul = nil
	a.wifiSaveLocked()
	return nil
}

func powerText(p int) string {
	if p == 0 {
		return "max"
	}
	return fmt.Sprintf("%d dBm", p)
}

// ResetPower returns every client radio to maximum power.
func (a *Agent) ResetPower() error {
	_, err := a.Mutate(func(c *config.Cluster) error {
		for i := range c.Nodes {
			c.Nodes[i].TxPower2G, c.Nodes[i].TxPower5G = 0, 0
		}
		return nil
	})
	return err
}

func bandName(b string) string {
	if b == config.Band2G {
		return "2.4 GHz"
	}
	return "5 GHz"
}

// ---------------------------------------------------------------- every node

// handleWifi carries out directives: neighbour lists, client requests and
// a survey scan. It runs without the lock.
func (a *Agent) handleWifi(d *WifiDirectives) {
	if d == nil {
		return
	}
	a.mu.Lock()
	if a.wf.nr == nil {
		a.wf.nr = map[string]nrDone{}
	}
	ours := map[string]bool{}
	if a.lastOut != nil {
		for _, ap := range a.lastOut.APs {
			ours[ap.Ifname] = true
		}
	}
	if d.ScanAck != "" && a.wf.myScan != nil && a.wf.myScan.ID == d.ScanAck {
		a.wf.myScan = nil
	}
	startScan := d.Scan != "" && a.wf.scanning == "" && (a.wf.myScan == nil || a.wf.myScan.ID != d.Scan)
	if startScan {
		a.wf.scanning = d.Scan
	}
	now := time.Now()
	type nrJob struct {
		ifname string
		list   []platform.NREntry
		hash   string
	}
	var jobs []nrJob
	for ifn, list := range d.Neighbors {
		if !ours[ifn] {
			continue
		}
		h := nrHash(list)
		if done, ok := a.wf.nr[ifn]; ok && done.hash == h && now.Sub(done.at) < nrRefresh {
			continue
		}
		jobs = append(jobs, nrJob{ifn, list, h})
	}
	a.mu.Unlock()

	for _, j := range jobs {
		if err := a.sys.SetNeighbors(j.ifname, j.list); err != nil {
			a.logEvery("nr-"+j.ifname, 10*time.Minute, "neighbour list on %s: %v", j.ifname, err)
			continue
		}
		a.mu.Lock()
		a.wf.nr[j.ifname] = nrDone{hash: j.hash, at: now}
		a.mu.Unlock()
	}
	for _, c := range d.Commands {
		if now.After(c.Expires) || !ours[c.Ifname] {
			continue
		}
		var err error
		switch c.Kind {
		case wifi.CmdTransition:
			err = a.sys.BSSTransition(c.Ifname, c.MAC, c.NRs)
			if err == nil {
				a.logf("steer: asked %s to move (%s)", c.MAC, c.Ifname)
			}
		case wifi.CmdBeacon:
			err = a.sys.BeaconRequest(c.Ifname, c.MAC, c.Measure, c.OpClass, c.Channel, c.SSID)
		}
		if err != nil {
			a.logEvery("steer-"+c.Kind, 10*time.Minute, "steer %s %s: %v", c.Kind, c.MAC, err)
		}
	}
	if startScan {
		go func() {
			sc := a.scanSelf(d.Scan, d.ScanBackhaul)
			a.mu.Lock()
			a.wf.scanning, a.wf.myScan = "", sc
			a.mu.Unlock()
		}()
	}
}

func nrHash(list []platform.NREntry) string {
	h := sha256.New()
	for _, e := range list {
		fmt.Fprintf(h, "%s|%s|%s\n", e.BSSID, e.SSID, e.NR)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// scanSelf surveys this node's radios: each client radio through one of its
// access points, and the backhaul radio when asked.
func (a *Agent) scanSelf(id string, backhaul bool) *NodeScan {
	a.mu.Lock()
	out := a.lastOut
	radios := append([]platform.Radio(nil), a.wf.radios...)
	a.mu.Unlock()
	sc := &NodeScan{ID: id, At: time.Now()}
	if out == nil {
		return sc
	}
	allowed := map[string][]int{}
	maxPow := map[string]int{}
	for _, r := range radios {
		allowed[r.Name], maxPow[r.Name] = r.Channels, r.MaxPower
	}
	running := map[string]int{}
	if st := a.status(); st != nil {
		for _, ir := range st.Ifaces {
			running[ir.Ifname] = ir.Channel
		}
	}
	for _, r := range out.Radios {
		rs := RadioScan{Radio: r.Name, Band: r.Band, Role: r.Role, Width: r.Width, Allowed: allowed[r.Name], MaxPower: maxPow[r.Name], Window: true}
		ap := false
		switch r.Role {
		case "backhaul":
			if !backhaul {
				continue
			}
			rs.Ifname = render.MeshIfname
		default:
			for _, x := range out.APs {
				if x.Radio == r.Name {
					rs.Ifname, ap = x.Ifname, true
					break
				}
			}
			if r.Role == "shared" && !ap {
				rs.Ifname = render.MeshIfname
			}
		}
		if rs.Ifname == "" {
			continue
		}
		rs.Channel = running[rs.Ifname]
		if rs.Channel == 0 {
			rs.Channel, _ = strconv.Atoi(r.Channel)
		}
		nets, sv, err := a.sys.Scan(rs.Ifname, ap)
		if err != nil {
			rs.Error = shortErr(err)
		}
		rs.Nets, rs.Survey = nets, sv
		sc.Radios = append(sc.Radios, rs)
	}
	a.logf("survey: scanned %d radios", len(sc.Radios))
	return sc
}

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

// ---------------------------------------------------------------- channel switch

var reLiveLine = regexp.MustCompile(`(?m)^set wireless\.[A-Za-z0-9_]+\.(channel|txpower)=.*\n?`)

// liveOp is a radio change made on the running radio instead of by
// restarting it: a channel switch announcement or a transmit power change.
type liveOp struct {
	ifname string
	sw     *platform.ChanSwitch
	power  *int // dBm, 0 = maximum
}

// liveChanges works out whether a new render differs from the last good one
// only in client radio channels and transmit power, and if so how to make
// those changes live. A DFS target needs a channel availability check, and
// anything else in the difference needs the normal apply.
func liveChanges(prev, next *render.Output, radios []platform.Radio) ([]liveOp, bool) {
	if prev == nil || next == nil || prev.Script == next.Script || reLiveLine.ReplaceAllString(prev.Script, "") != reLiveLine.ReplaceAllString(next.Script, "") {
		return nil, false
	}
	old := map[string]render.RadioOut{}
	for _, r := range prev.Radios {
		old[r.Name] = r
	}
	fam := map[string]string{}
	maxW := map[string]int{}
	for _, r := range radios {
		fam[r.Name], maxW[r.Name] = r.HTFamily, r.MaxWidth
	}
	var ops []liveOp
	for _, r := range next.Radios {
		o, ok := old[r.Name]
		if !ok {
			return nil, false
		}
		if o.Channel == r.Channel && o.TxPower == r.TxPower {
			continue
		}
		if r.Role != "client" || o.Width != r.Width {
			return nil, false
		}
		ifn := ""
		for _, ap := range next.APs {
			if ap.Radio == r.Name {
				ifn = ap.Ifname
				break
			}
		}
		if ifn == "" {
			return nil, false
		}
		if o.Channel != r.Channel {
			ch, err1 := strconv.Atoi(r.Channel)
			_, err2 := strconv.Atoi(o.Channel)
			if err1 != nil || err2 != nil || wifi.SpanDFS(r.Band, ch, r.Width) {
				return nil, false // a radar channel needs its check: restart
			}
			width := r.Width
			if maxW[r.Name] > 0 && width > maxW[r.Name] {
				width = maxW[r.Name]
			}
			f := fam[r.Name]
			sw := platform.ChanSwitch{Freq: wifi.Freq(r.Band, ch), Center: wifi.Center(r.Band, ch, width), Width: width, SecOff: wifi.SecOffset(r.Band, ch),
				HT: f != "NOHT" && f != "", VHT: (f == "VHT" || f == "HE") && r.Band != config.Band2G, HE: f == "HE"}
			ops = append(ops, liveOp{ifname: ifn, sw: &sw})
		}
		if o.TxPower != r.TxPower {
			p := r.TxPower
			ops = append(ops, liveOp{ifname: ifn, power: &p})
		}
	}
	return ops, len(ops) > 0
}

// applyLive carries the changes out; false means fall back to a restart.
func (a *Agent) applyLive(ops []liveOp) bool {
	switched := false
	for _, op := range ops {
		var err error
		switch {
		case op.sw != nil:
			err = a.sys.SwitchChannel(op.ifname, *op.sw)
			switched = true
		case op.power != nil:
			err = a.sys.SetTxPower(op.ifname, *op.power)
		}
		if err != nil {
			a.warnf("live radio change on %s failed (%v); restarting the radio instead", op.ifname, err)
			return false
		}
	}
	if switched {
		// Clients follow after the announced beacon count (about a second).
		time.Sleep(1500 * time.Millisecond)
	}
	return true
}

// ---------------------------------------------------------------- views

// SurveyStatus describes a running or finished survey.
type SurveyStatus struct {
	Running bool      `json:"running"`
	Started time.Time `json:"started,omitempty"`
	Done    int       `json:"done"`
	Total   int       `json:"total"`
	Current string    `json:"current,omitempty"` // node name
	Failed  []string  `json:"failed,omitempty"`
	Last    time.Time `json:"last,omitempty"`
}

// RadioView is one radio of one node, for the Wi-Fi page.
type RadioView struct {
	Ifname       string         `json:"ifname"`
	Role         string         `json:"role"`
	Band         string         `json:"band"`
	SSID         string         `json:"ssid,omitempty"`
	Channel      int            `json:"channel"`
	Width        int            `json:"width"`
	Clients      int            `json:"clients"`
	Util         *platform.Util `json:"util,omitempty"`
	DFS          bool           `json:"dfs,omitempty"`
	TxPower      float64        `json:"tx_power,omitempty"`  // as the driver reports it
	PowerCap     int            `json:"power_cap,omitempty"` // configured, 0 = maximum
	PowerIgnored bool           `json:"power_ignored,omitempty"`
	PowerMax     int            `json:"power_max,omitempty"` // measured full power on this channel
	// MeshOther estimates how much of a backhaul radio's "other" airtime
	// is this mesh's other nodes talking (see meshShareLocked); set only
	// when every node it hears reports what it transmits.
	MeshOther *float64 `json:"mesh_other,omitempty"`
	// From the last survey.
	Nets    []wifi.Net      `json:"nets,omitempty"`  // strongest foreign networks
	NetsAll int             `json:"nets_all"`        // how many in total
	Busy    []wifi.ChanBusy `json:"busy,omitempty"`  // per channel
	Error   string          `json:"error,omitempty"` // scan failure
}

// NodeRadios groups a node's radios.
type NodeRadios struct {
	Node   string      `json:"node"`
	Name   string      `json:"name"`
	Online bool        `json:"online"`
	Radar  []int       `json:"radar,omitempty"`
	Radios []RadioView `json:"radios"`
}

// Insight is a plain-language finding.
type Insight struct {
	Level  string `json:"level"` // warn or info
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	// Action hints at where to go: "survey", "plan", "backhaul",
	// "settings", "client:<mac>" or "node:<id>".
	Action string `json:"action,omitempty"`
}

// WifiView is the Wi-Fi page.
type WifiView struct {
	Settings config.Wifi          `json:"settings"`
	Roaming  bool                 `json:"roaming"`
	Mode     string               `json:"mode"` // effective steering mode
	Nodes    []NodeRadios         `json:"nodes"`
	Survey   SurveyStatus         `json:"survey"`
	Plan     *wifi.Plan           `json:"plan,omitempty"`
	Backhaul *wifi.BackhaulAdvice `json:"backhaul,omitempty"`
	Steering wifi.Stats           `json:"steering"`
	Recent   []SteerView          `json:"recent"`
	Insights []Insight            `json:"insights"`
}

// SteerView is a steering decision with names filled in.
type SteerView struct {
	wifi.Attempt
	Name     string `json:"name,omitempty"` // client hostname
	FromName string `json:"from_name"`
	ToName   string `json:"to_name"`
}

func (a *Agent) onlineStatusesLocked(self *platform.Status, now time.Time) map[string]*platform.Status {
	statuses := map[string]*platform.Status{a.id.ID: self}
	for id, r := range a.reports {
		if now.Sub(r.At) < a.t.Online && r.Status != nil && a.st.Cluster.IsMember(id) {
			statuses[id] = r.Status
		}
	}
	return statuses
}

func (a *Agent) hostLocked(mac string) string {
	return a.tel.hosts[strings.ToLower(mac)].hostname
}

// Wifi returns the Wi-Fi page (primary only).
func (a *Agent) Wifi() (*WifiView, error) {
	if a.role() != RolePrimary {
		return nil, ErrNotPrimary
	}
	self := a.status()
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	a.wifiInitLocked()
	c := a.st.Cluster
	w := &a.wf
	statuses := a.onlineStatusesLocked(self, now)
	v := &WifiView{Settings: c.Wifi, Roaming: c.Roaming, Mode: steerSettings(c).Mode, Plan: w.saved.Plan, Backhaul: w.saved.Backhaul,
		Steering: w.engine.Summary(now), Recent: []SteerView{}, Nodes: []NodeRadios{}}
	v.Survey.Last = w.saved.LastRun
	if s := w.survey; s != nil {
		v.Survey = SurveyStatus{Running: true, Started: s.Started, Total: s.Total, Done: s.Total - len(s.Queue), Failed: s.Failed, Last: w.saved.LastRun}
		if s.Current != "" {
			v.Survey.Current = a.nodeNameLocked(s.Current)
			v.Survey.Done--
		}
	}
	own := ownBSSIDs(statuses)
	for _, n := range c.Nodes {
		nr := NodeRadios{Node: n.ID, Name: n.Name, Radios: []RadioView{}}
		for ch := range w.saved.Radar[n.ID] {
			nr.Radar = append(nr.Radar, ch)
		}
		sort.Ints(nr.Radar)
		st := statuses[n.ID]
		nr.Online = st != nil
		scan := map[string]RadioScan{}
		if sc := w.saved.Results[n.ID]; sc != nil {
			for _, r := range sc.Radios {
				scan[r.Ifname] = r
			}
		}
		seen := map[string]bool{}
		if st != nil {
			for _, ir := range st.Ifaces {
				key := ir.Band + ir.Role
				if seen[key] {
					continue // further SSIDs on the same radio
				}
				seen[key] = true
				rv := RadioView{Ifname: ir.Ifname, Role: ir.Role, Band: ir.Band, SSID: ir.SSID, Channel: ir.Channel, Width: ir.Width, Util: ir.Util,
					DFS: wifi.DFS(ir.Band, ir.Channel), TxPower: ir.TxPower}
				if ir.Role == "ap" {
					rv.PowerCap = n.TxPower(ir.Band)
					rv.PowerIgnored = w.powIgnored[n.ID+"|"+ir.Band]
					rv.PowerMax = w.saved.PowerMax[n.ID+"|"+ir.Band][ir.Channel]
				}
				for _, x := range st.Ifaces {
					if x.Band == ir.Band && x.Role == ir.Role {
						rv.Clients += x.Clients
					}
				}
				if rs, ok := scan[ir.Ifname]; ok {
					nets := foreign(c, own, rs.Nets)
					rv.NetsAll = len(nets)
					if len(nets) > 12 {
						nets = nets[:12]
					}
					rv.Nets, rv.Busy, rv.Error = nets, busyOf(rs.Survey, rs.Window), rs.Error
				}
				nr.Radios = append(nr.Radios, rv)
			}
		}
		sort.Slice(nr.Radios, func(i, j int) bool {
			ri, rj := nr.Radios[i], nr.Radios[j]
			if ri.Role != rj.Role {
				return ri.Role == "ap"
			}
			return ri.Band < rj.Band
		})
		v.Nodes = append(v.Nodes, nr)
	}
	for _, at := range w.engine.Attempts(30) {
		v.Recent = append(v.Recent, SteerView{Attempt: at, Name: a.hostLocked(at.MAC), FromName: a.nodeNameLocked(at.FromNode), ToName: a.nodeNameLocked(at.ToNode)})
	}
	meshShare(v, statuses)
	v.Insights = a.insightsLocked(now, statuses, v)
	return v, nil
}

// SetWifi stores the radio management settings.
func (a *Agent) SetWifi(s config.Wifi) error {
	_, err := a.Mutate(func(c *config.Cluster) error {
		c.Wifi = s
		return nil
	})
	return err
}

// ClientDetail is one client with its history.
type ClientDetail struct {
	ClientView
	Steer wifi.ClientState `json:"steer"`
	Roams []RoamEvent      `json:"roams_log"` // newest first
}

// Client returns one client's detail (primary only).
func (a *Agent) Client(mac string) (*ClientDetail, error) {
	list, err := a.Clients()
	if err != nil {
		return nil, err
	}
	mac = strings.ToLower(mac)
	d := &ClientDetail{Roams: []RoamEvent{}}
	found := false
	for _, c := range list.Clients {
		if c.MAC == mac {
			d.ClientView, found = c, true
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.wifiInitLocked()
	st, ok := a.wf.engine.State(mac, time.Now(), true)
	if !found && !ok {
		return nil, ErrNoClient
	}
	if !found {
		d.MAC = mac
	}
	d.Steer = st
	for _, r := range list.Roams {
		if r.MAC == mac {
			d.Roams = append(d.Roams, r)
		}
	}
	return d, nil
}

// ErrNoClient means the client is unknown.
var ErrNoClient = errors.New("client not seen in the last day")

func (a *Agent) steerStateLocked(mac string, now time.Time) *wifi.ClientState {
	if a.wf.engine == nil {
		return nil
	}
	if st, ok := a.wf.engine.State(mac, now, false); ok {
		return &st
	}
	return nil
}

func (a *Agent) insightsLocked(now time.Time, statuses map[string]*platform.Status, v *WifiView) []Insight {
	c := a.st.Cluster
	out := []Insight{}
	add := func(level, title, detail, action string) {
		out = append(out, Insight{Level: level, Title: title, Detail: detail, Action: action})
	}
	if c.Wifi.HandsOff {
		add("info", "Hands off: Trellis changes nothing on its own",
			"No steering requests, no client measurements, no nightly survey or plan. Steering decisions are still shown as what it would have done. Surveys and plans you start still work.", "settings")
	}
	a.dropInsightsLocked(now, add)
	a.routingInsightsLocked(now, statuses, add)
	a.idleLinkInsightsLocked(add)
	if !c.Roaming {
		add("warn", "Fast roaming is off", "802.11k/v/r lets clients move between nodes smoothly; neighbour lists and steering need it.", "settings")
	}
	// Mesh links with strong signal but poor delivery.
	macNode := map[string]string{}
	for id, st := range statuses {
		for _, m := range st.MeshMACs {
			macNode[strings.ToLower(m)] = id
		}
	}
	seenPair := map[string]bool{}
	for id, st := range statuses {
		for _, n := range st.Neighbors {
			peer := macNode[strings.ToLower(n.MAC)]
			if peer == "" || n.TQ == 0 || n.Signal == 0 {
				continue
			}
			q := n.TQ * 100 / 255
			// -65 dBm is comfortably strong for a mesh link; weaker
			// than that, poor delivery may just be range.
			if q < 60 && n.Signal >= -65 && !seenPair[wifi.PairKey(id, peer)] {
				seenPair[wifi.PairKey(id, peer)] = true
				add("warn", fmt.Sprintf("%s ↔ %s: good signal, poor delivery", a.nodeNameLocked(id), a.nodeNameLocked(peer)),
					fmt.Sprintf("Delivery %d%% at %d dBm. A good signal with many lost frames usually means interference near one end; a survey with the backhaul included will show it.", q, n.Signal), "survey")
			}
		}
	}
	// Busy radios. On the backhaul, every node hears the others talking
	// on the shared channel; only what is left after that counts.
	for _, nr := range v.Nodes {
		for _, r := range nr.Radios {
			if r.Util == nil {
				continue
			}
			if r.Role != "mesh" {
				if r.Util.Other >= busyOther {
					add("warn", fmt.Sprintf("%s %s channel is %0.f%% busy with other traffic", nr.Name, bandName(r.Band), r.Util.Other),
						"Other networks or interference are using much of the airtime. A survey may find a clearer channel.", "survey")
				}
				continue
			}
			if r.MeshOther == nil {
				continue // cannot tell the mesh from the neighbours: say nothing
			}
			if ext := r.Util.Other - *r.MeshOther; ext >= busyOther {
				add("warn", fmt.Sprintf("%s backhaul channel is %0.f%% busy with traffic from outside the mesh", nr.Name, ext),
					fmt.Sprintf("Other networks or interference take about %0.f%% of its airtime, besides the %0.f%% that is your own nodes talking to each other. A survey with the backhaul included may find a clearer channel.", ext, *r.MeshOther), "survey")
			}
		}
		for _, r := range nr.Radios {
			if r.PowerIgnored {
				add("info", fmt.Sprintf("%s %s ignores transmit power settings", nr.Name, bandName(r.Band)),
					fmt.Sprintf("It was set to %d dBm but reports %.0f dBm. The planner leaves its power alone.", r.PowerCap, r.TxPower), "node:"+nr.Node)
			}
		}
		for _, ch := range nr.Radar {
			add("info", fmt.Sprintf("Radar moved %s off channel %d", nr.Name, ch), "The planner avoids that channel there for a week.", "node:"+nr.Node)
		}
	}
	if p := v.Plan; p != nil && p.Worth && len(p.Moves) > 0 {
		add("warn", "A better channel layout is available", p.Summary, "plan")
	}
	if b := v.Backhaul; b != nil && b.Worth {
		add("info", "A clearer backhaul channel was found", b.Summary, "backhaul")
	}
	if v.Survey.Last.IsZero() && !v.Survey.Running {
		add("info", "No channel survey yet", "Run one to see the networks around each node and get a channel plan.", "survey")
	}
	// Clients: sticky and expensive.
	type cinfo struct {
		mac, name string
		cost      float64
		bytes     uint64
	}
	var costs []float64
	var heavy []cinfo
	sticky := 0
	var stickyNames []string
	for _, st := range statuses {
		for _, cl := range st.Clients {
			if cl.Wired {
				continue
			}
			name := cl.Hostname
			if name == "" {
				name = a.hostLocked(cl.MAC)
			}
			if name == "" {
				name = cl.MAC
			}
			if s := a.steerStateLocked(cl.MAC, now); s != nil && s.Sticky {
				sticky++
				if len(stickyNames) < 4 {
					stickyNames = append(stickyNames, name)
				}
			}
			if cl.AirCost > 0 {
				costs = append(costs, cl.AirCost)
				if cl.TxBytes+cl.RxBytes >= 20e6 {
					heavy = append(heavy, cinfo{cl.MAC, name, cl.AirCost, cl.TxBytes + cl.RxBytes})
				}
			}
		}
	}
	if sticky > 0 {
		detail := "Holding on to a distant node at weak signal: " + strings.Join(stickyNames, ", ")
		if sticky > len(stickyNames) {
			detail += fmt.Sprintf(" and %d more", sticky-len(stickyNames))
		}
		switch v.Mode {
		case wifi.ModeObserve:
			detail += ". Steering is in observe mode."
		case wifi.ModeOff:
			detail += ". Steering is off."
		}
		add("warn", fmt.Sprintf("%d sticky client%s", sticky, plural(sticky)), detail, "clients")
	}
	if len(costs) >= 3 {
		sort.Float64s(costs)
		med := costs[len(costs)/2]
		sort.Slice(heavy, func(i, j int) bool { return heavy[i].cost > heavy[j].cost })
		for i, h := range heavy {
			if i >= 3 || h.cost < 4*med || h.cost < 50 {
				break
			}
			add("info", fmt.Sprintf("%s is expensive on the air", h.name),
				fmt.Sprintf("%.0f ms of airtime per MB, %.0f× the typical client. Slow, distant clients use airtime everyone else on the radio waits for.", h.cost, h.cost/med), "client:"+h.mac)
		}
	}
	return out
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// StickyCount is the number of sticky clients now (primary; 0 elsewhere).
func (a *Agent) StickyCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary || a.wf.engine == nil {
		return 0
	}
	return a.wf.engine.Summary(time.Now()).Sticky
}

// observePowerMaxLocked records what an uncapped client radio transmits at
// on its channel, once the reading has held for powerMaxConfirm.
func (a *Agent) observePowerMaxLocked(key string, ch int, txPower float64, now time.Time) {
	w := &a.wf
	dBm := int(math.Floor(txPower + 0.05))
	if w.saved.PowerMax[key][ch] == dBm {
		delete(w.powMaxPend, key)
		return
	}
	p, ok := w.powMaxPend[key]
	if !ok || p.ch != ch || p.dBm != dBm {
		w.powMaxPend[key] = powerMaxPend{ch: ch, dBm: dBm, since: now}
		return
	}
	if now.Sub(p.since) < powerMaxConfirm {
		return
	}
	delete(w.powMaxPend, key)
	if w.saved.PowerMax == nil {
		w.saved.PowerMax = map[string]map[int]int{}
	}
	if w.saved.PowerMax[key] == nil {
		w.saved.PowerMax[key] = map[int]int{}
	}
	w.saved.PowerMax[key][ch] = dBm
	a.wifiSaveLocked()
}

// powerCeiling is the highest power a client radio can really use on
// channel ch: what it was measured at there when uncapped, else the most
// it was measured at on any channel (the board limit does not change with
// the channel, the regulatory one can only lower it), never above the
// regulatory maximum regMax. 0 when nothing is known.
func powerCeiling(measured map[int]int, ch, regMax int) int {
	if v, ok := measured[ch]; ok && v > 0 {
		if regMax > 0 {
			return min(v, regMax)
		}
		return v
	}
	best := 0
	for _, v := range measured {
		best = max(best, v)
	}
	switch {
	case best == 0:
		return regMax
	case regMax == 0:
		return best
	}
	return min(best, regMax)
}

// busyOther is the share of a channel's airtime taken by others that is
// worth a warning.
const busyOther = 40

// meshShare sets each backhaul radio's estimated mesh share (see
// meshEstimates) on the Radios view.
func meshShare(v *WifiView, statuses map[string]*platform.Status) {
	est := meshEstimates(statuses)
	for i := range v.Nodes {
		for j := range v.Nodes[i].Radios {
			r := &v.Nodes[i].Radios[j]
			if r.Role != "mesh" || r.Util == nil {
				continue
			}
			if e, ok := est[v.Nodes[i].Node]; ok {
				e = math.Max(0, math.Min(e, r.Util.Other))
				r.MeshOther = &e
			}
		}
	}
}

// meshEstimates says, per node, how much of its backhaul radio's airtime
// (percent) is the mesh's other nodes talking. All nodes share the backhaul
// channel, so a node hears its neighbours transmit; what they send to it is
// already in its own receive time. So: the transmit time of every node it
// hears (batman's direct neighbours, whose frames it decodes), less its own
// receive time, capped at its "other" airtime. A node is left out when any
// node it hears does not report its transmit time (older firmware): no
// estimate rather than a guess.
func meshEstimates(statuses map[string]*platform.Status) map[string]float64 {
	mesh := map[string]*platform.Util{}
	macNode := map[string]string{}
	for id, st := range statuses {
		if st == nil {
			continue
		}
		for _, m := range st.MeshMACs {
			macNode[strings.ToLower(m)] = id
		}
		for _, ir := range st.Ifaces {
			if ir.Role == "mesh" && ir.Util != nil {
				mesh[id] = ir.Util
			}
		}
	}
	reports := func(u *platform.Util) bool { return u.Tx > 0 || u.Self == 0 }
	out := map[string]float64{}
	for id, u := range mesh {
		if !reports(u) {
			continue
		}
		heard, ok := 0.0, true
		seen := map[string]bool{}
		for _, n := range statuses[id].Neighbors {
			peer := macNode[strings.ToLower(n.MAC)]
			if peer == "" || peer == id || seen[peer] {
				continue
			}
			seen[peer] = true
			pu := mesh[peer]
			if pu == nil || !reports(pu) {
				ok = false
				break
			}
			heard += pu.Tx
		}
		if !ok {
			continue
		}
		est := math.Max(0, math.Min(heard-(u.Self-u.Tx), u.Other))
		out[id] = math.Round(est*10) / 10
	}
	return out
}
