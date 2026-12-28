package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/devhist"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/wifi"
)

// Per-device history, kept on the primary (see package devhist). It lives
// in memory and is saved hourly, compressed, to devices.json.gz.

const (
	devicesFile = "devices.json.gz"
	devicesSave = time.Hour
	// dropAlarm: this many reconnects within an hour is worth a word.
	dropAlarm = 3
)

// ErrNoDevice: no history for that device.
var ErrNoDevice = errors.New("no history for that device")

type devState struct {
	store   *devhist.Store
	loaded  bool
	bytes   int       // last saved size
	saved   time.Time //
	steerAt time.Time // newest steering result taken in
}

func (a *Agent) devicesLocked() *devhist.Store {
	d := &a.devs
	if d.loaded {
		return d.store
	}
	d.loaded = true
	d.store = devhist.New()
	d.saved = time.Now()
	b, err := os.ReadFile(filepath.Join(a.opt.StateDir, devicesFile))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		a.warnf("device history: %v", err)
	default:
		if s, err := devhist.Decode(b); err != nil {
			a.warnf("device history unreadable, starting over: %v", err)
		} else {
			d.store, d.bytes = s, len(b)
		}
	}
	return d.store
}

// devicesObserveLocked feeds one node's Wi-Fi clients into the history.
func (a *Agent) devicesObserveLocked(node string, at time.Time, cs []platform.Client) {
	if a.st.Role != RolePrimary {
		return
	}
	s := a.devicesLocked()
	for _, c := range cs {
		if c.Wired || c.Band == "" {
			continue
		}
		mac := strings.ToLower(c.MAC)
		name := c.Hostname
		if name == "" {
			name = a.tel.hosts[mac].hostname
		}
		o := devhist.Obs{MAC: mac, Node: node, Band: c.Band, Signal: c.Signal, RxBytes: c.RxBytes, TxBytes: c.TxBytes,
			Assoc: assocTime(at, c), Name: name, SSID: c.SSID}
		if c.Caps != nil {
			o.FT = c.Caps.FT
		}
		s.Observe(o, at)
	}
}

// devicesStepLocked runs with the primary's health evaluation: closes
// presences, takes in steering results, saves hourly.
func (a *Agent) devicesStepLocked(now time.Time, online func(string) bool) {
	s := a.devicesLocked()
	s.Sweep(now, online)
	if a.wf.engine != nil {
		var fresh []wifi.Attempt
		for _, at := range a.wf.engine.Attempts(100) {
			if at.Done.IsZero() || !at.Done.After(a.devs.steerAt) {
				continue
			}
			fresh = append(fresh, at)
		}
		for i := len(fresh) - 1; i >= 0; i-- { // oldest first
			at := fresh[i]
			s.AddSteer(at.MAC, at.At, at.FromNode, at.FromBand, a.steerText(at))
			if at.Done.After(a.devs.steerAt) {
				a.devs.steerAt = at.Done
			}
		}
	}
	if now.Sub(a.devs.saved) >= devicesSave {
		a.devicesSaveLocked(now)
	}
}

func (a *Agent) steerText(at wifi.Attempt) string {
	to := a.nodeNameLocked(at.ToNode)
	where := "to " + to
	if at.Kind == wifi.KindBand {
		where = "to " + bandName(at.ToBand)
	}
	switch at.Outcome {
	case wifi.OutObserved:
		return "would have asked it to move " + where + " (steering is observing)"
	case wifi.OutMoved:
		return "asked to move " + where + ": it did"
	case wifi.OutElsewhere:
		return "asked to move " + where + ": it went elsewhere"
	case wifi.OutStayed:
		return "asked to move " + where + ": it stayed"
	case wifi.OutLeft:
		return "asked to move " + where + ": it disconnected"
	}
	return "asked to move " + where
}

func (a *Agent) devicesSaveLocked(now time.Time) {
	if !a.devs.loaded {
		return
	}
	a.devs.saved = now
	b, err := a.devs.store.Encode(now)
	if err != nil {
		a.warnf("device history: %v", err)
		return
	}
	if err := platform.WriteFileAtomic(filepath.Join(a.opt.StateDir, devicesFile), b, 0o600); err != nil {
		a.warnf("device history: %v", err)
		return
	}
	a.devs.bytes = len(b)
}

// DeviceSummary is one device in the history list.
type DeviceSummary struct {
	MAC       string    `json:"mac"`
	Name      string    `json:"name,omitempty"`
	Connected bool      `json:"connected"`
	Last      time.Time `json:"last"`
	Node      string    `json:"node,omitempty"` // latest
	NodeName  string    `json:"node_name,omitempty"`
	FT        bool      `json:"ft,omitempty"`
	Signal    int       `json:"signal,omitempty"` // while connected
	Roams24   int       `json:"roams_24h"`
	Drops1h   int       `json:"drops_1h"`
	Drops24   int       `json:"drops_24h"`
}

// DevicesView lists every device with history.
type DevicesView struct {
	Devices []DeviceSummary `json:"devices"`
	Usage   devhist.Usage   `json:"usage"`
}

// Devices lists the devices the history knows, most recently seen first.
func (a *Agent) Devices() (*DevicesView, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	s := a.devicesLocked()
	now := time.Now()
	out := &DevicesView{Devices: []DeviceSummary{}, Usage: s.Usage(a.devs.bytes)}
	for _, d := range s.Devices {
		out.Devices = append(out.Devices, a.deviceSummaryLocked(d, now))
	}
	sort.Slice(out.Devices, func(i, j int) bool { return out.Devices[i].Last.After(out.Devices[j].Last) })
	return out, nil
}

func (a *Agent) deviceSummaryLocked(d *devhist.Device, now time.Time) DeviceSummary {
	ds := DeviceSummary{MAC: d.MAC, Name: d.Name, Connected: d.Connected(), Last: d.Last, FT: d.FT, Signal: d.Signal(),
		Drops1h: d.Drops(now.Add(-time.Hour)), Drops24: d.Drops(now.Add(-24 * time.Hour))}
	if ds.Name == "" {
		ds.Name = a.tel.hosts[d.MAC].hostname
	}
	for i := len(d.Events) - 1; i >= 0; i-- {
		e := d.Events[i]
		if ds.Node == "" && e.Node != "" {
			ds.Node = e.Node
		}
		if e.At.Before(now.Add(-24 * time.Hour)) {
			break
		}
		if e.Kind == devhist.Roam {
			ds.Roams24++
		}
	}
	ds.NodeName = a.nodeNameLocked(ds.Node)
	return ds
}

// DeviceDetail is one device's full history.
type DeviceDetail struct {
	DeviceSummary
	First  time.Time         `json:"first"`
	Events []devhist.Event   `json:"events"` // newest first
	Hours  []HourView        `json:"hours"`  // oldest first
	Nodes  map[string]string `json:"nodes"`  // id -> name, for everything mentioned
}

// HourView is an hour with its mean computed.
type HourView struct {
	devhist.Hour
	Avg int `json:"avg"`
}

// Device returns one device's history.
func (a *Agent) Device(mac string) (*DeviceDetail, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	d := a.devicesLocked().Devices[strings.ToLower(mac)]
	if d == nil {
		return nil, ErrNoDevice
	}
	now := time.Now()
	out := &DeviceDetail{DeviceSummary: a.deviceSummaryLocked(d, now), First: d.First, Nodes: map[string]string{}}
	name := func(id string) {
		if id != "" {
			if _, ok := out.Nodes[id]; !ok {
				out.Nodes[id] = a.nodeNameLocked(id)
			}
		}
	}
	for i := len(d.Events) - 1; i >= 0; i-- {
		e := d.Events[i]
		out.Events = append(out.Events, e)
		name(e.Node)
		name(e.From)
	}
	for _, h := range d.Hours {
		out.Hours = append(out.Hours, HourView{Hour: h, Avg: h.Avg()})
		name(h.Node)
	}
	if out.Events == nil {
		out.Events = []devhist.Event{}
	}
	if out.Hours == nil {
		out.Hours = []HourView{}
	}
	return out, nil
}

// dropInsightsLocked flags devices that keep dropping off and coming
// back. With fast roaming on for their network, that is worth a mention:
// some older devices mishandle networks that offer it.
func (a *Agent) dropInsightsLocked(now time.Time, add func(level, title, detail, action string)) {
	if !a.devs.loaded {
		return
	}
	c := a.st.Cluster
	ft := map[string]bool{} // SSID name -> fast roaming offered
	for _, s := range c.SSIDs {
		ft[s.Name] = c.Roaming && !s.NoFastRoaming && s.Security != config.SecOpen
	}
	type hit struct {
		d *devhist.Device
		n int
	}
	var hits []hit
	for _, d := range a.devs.store.Devices {
		if n := d.Drops(now.Add(-time.Hour)); n >= dropAlarm {
			hits = append(hits, hit{d, n})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].n > hits[j].n })
	for _, h := range hits {
		name := h.d.Name
		if name == "" {
			name = h.d.MAC
		}
		detail := fmt.Sprintf("It dropped off and came back %d times in the last hour.", h.n)
		if ssid := h.d.SSID; ssid != "" && ft[ssid] && !h.d.FT {
			detail += fmt.Sprintf(" It does not use fast roaming, which %s offers; if this began when fast roaming was turned on, try turning it off for that network.", ssid)
		}
		add("warn", name+" keeps reconnecting", detail, "client:"+h.d.MAC)
	}
}
