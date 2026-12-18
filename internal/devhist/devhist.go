// Package devhist keeps a per-device history for the last two weeks:
// what happened (connects, drops, roams, steering) and, per hour, where the
// device was and how well it heard the network.
//
// It stores events and hourly summaries, never raw samples, and is bounded
// in devices, days and bytes, so it fits in the primary's memory and saves
// to flash in one small compressed file. The caller serialises access.
package devhist

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Limits.
const (
	KeepDays     = 14
	MaxDevices   = 300
	MaxEvents    = 400 // per device
	MaxBytes     = 2 << 20
	absentAfter  = 45 * time.Second // missing from its node's reports this long: disconnected
	dropWindow   = 2 * time.Minute  // back within this: a drop, not a departure
	offlineGrace = 10 * time.Minute // a node gone silent: its clients are not judged
)

// Event kinds.
const (
	Connect    = "connect"
	Disconnect = "disconnect"
	Reconnect  = "reconnect" // gone and back within dropWindow, or a new association in place
	Roam       = "roam"      // to another node
	BandChange = "band"      // same node, other band
	Steer      = "steer"     // the steering engine asked (or would have)
)

// Event is one thing that happened to a device.
type Event struct {
	At       time.Time `json:"at"`
	Kind     string    `json:"kind"`
	Node     string    `json:"node,omitempty"`
	Band     string    `json:"band,omitempty"`
	From     string    `json:"from,omitempty"`      // roam: previous node
	FromBand string    `json:"from_band,omitempty"` // roam, band change
	Signal   int       `json:"signal,omitempty"`
	FT       bool      `json:"ft,omitempty"`  // associated using fast roaming
	Gap      int       `json:"gap,omitempty"` // reconnect: seconds away
	Detail   string    `json:"detail,omitempty"`
}

// Hour summarises one clock hour.
type Hour struct {
	Start  int64  `json:"t"`    // unix seconds, start of the hour
	Node   string `json:"node"` // where the device spent most of it
	Band   string `json:"band,omitempty"`
	N      int    `json:"n"` // signal samples
	SigSum int    `json:"sig_sum"`
	SigMin int    `json:"sig_min"`
	SigMax int    `json:"sig_max"`
	Rx     uint64 `json:"rx,omitempty"` // bytes from the device
	Tx     uint64 `json:"tx,omitempty"` // bytes to the device
	Roams  int    `json:"roams,omitempty"`
	Drops  int    `json:"drops,omitempty"`

	nodes map[string]int // samples per node, while the hour is open
}

// Avg is the hour's mean signal.
func (h Hour) Avg() int {
	if h.N == 0 {
		return 0
	}
	return h.SigSum / h.N
}

// Device is one device's history.
type Device struct {
	MAC   string    `json:"mac"`
	Name  string    `json:"name,omitempty"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	FT    bool      `json:"ft,omitempty"`   // last association used fast roaming
	SSID  string    `json:"ssid,omitempty"` // network it last joined
	// Events, oldest first.
	Events []Event `json:"events"`
	Hours  []Hour  `json:"hours"`

	live *live
}

// live is where the device is now (not saved).
type live struct {
	node, band string
	assoc      time.Time
	seen       time.Time
	rx, tx     uint64
	sig        int
}

// Obs is one sighting of a device in a node's report.
type Obs struct {
	MAC     string
	Node    string
	Band    string
	Signal  int
	RxBytes uint64 // since association
	TxBytes uint64
	Assoc   time.Time // when the association started
	FT      bool
	Name    string
	SSID    string
}

// Store holds every device.
type Store struct {
	Devices map[string]*Device `json:"devices"`
	// gone records departures briefly, to tell a drop from a departure.
	gone map[string]time.Time
}

// New returns an empty store.
func New() *Store {
	return &Store{Devices: map[string]*Device{}, gone: map[string]time.Time{}}
}

func (s *Store) device(mac string, at time.Time) *Device {
	d := s.Devices[mac]
	if d == nil {
		if len(s.Devices) >= MaxDevices {
			s.evictOldest()
		}
		d = &Device{MAC: mac, First: at}
		s.Devices[mac] = d
	}
	return d
}

func (s *Store) evictOldest() {
	var oldest string
	var at time.Time
	for mac, d := range s.Devices {
		if d.live != nil {
			continue
		}
		if oldest == "" || d.Last.Before(at) {
			oldest, at = mac, d.Last
		}
	}
	if oldest != "" {
		delete(s.Devices, oldest)
	}
}

func (d *Device) add(e Event) {
	d.Events = append(d.Events, e)
	if len(d.Events) > MaxEvents {
		d.Events = d.Events[len(d.Events)-MaxEvents:]
	}
}

func hourStart(t time.Time) int64 { return t.Unix() - t.Unix()%3600 }

func (d *Device) hour(at time.Time) *Hour {
	hs := hourStart(at)
	if n := len(d.Hours); n > 0 && d.Hours[n-1].Start == hs {
		return &d.Hours[n-1]
	}
	if n := len(d.Hours); n > 0 && d.Hours[n-1].Start > hs {
		// A late observation for an hour already closed: fold it into
		// the latest rather than reorder.
		return &d.Hours[n-1]
	}
	d.Hours = append(d.Hours, Hour{Start: hs, nodes: map[string]int{}})
	if max := KeepDays * 24; len(d.Hours) > max {
		d.Hours = d.Hours[len(d.Hours)-max:]
	}
	return &d.Hours[len(d.Hours)-1]
}

// Observe records one sighting. Several nodes may list the same device (a
// stale report from the node it left): the newer association wins.
func (s *Store) Observe(o Obs, at time.Time) {
	mac := strings.ToLower(o.MAC)
	d := s.device(mac, at)
	if o.Name != "" {
		d.Name = o.Name
	}
	if o.SSID != "" {
		d.SSID = o.SSID
	}
	l := d.live
	switch {
	case l == nil:
		// New presence: a connect, or a reconnect after a short drop.
		ev := Event{At: o.Assoc, Kind: Connect, Node: o.Node, Band: o.Band, Signal: o.Signal, FT: o.FT}
		if left, ok := s.gone[mac]; ok && o.Assoc.Sub(left) < dropWindow && !o.Assoc.Before(left) {
			ev.Kind, ev.Gap = Reconnect, int(o.Assoc.Sub(left).Round(time.Second)/time.Second)
			d.hour(at).Drops++
			// The disconnect that preceded it is part of the same story.
			if n := len(d.Events); n > 0 && d.Events[n-1].Kind == Disconnect && !d.Events[n-1].At.Before(left) {
				d.Events = d.Events[:n-1]
			}
		}
		delete(s.gone, mac)
		d.add(ev)
		d.live = &live{node: o.Node, band: o.Band, assoc: o.Assoc, seen: at}
		l = d.live
		// Bytes before this sighting belong to the association, not to
		// any hour we watched: count from here.
		l.rx, l.tx = o.RxBytes, o.TxBytes
	case o.Assoc.Before(l.assoc.Add(-5 * time.Second)):
		// A stale report of an older association: ignore.
		return
	case o.Assoc.After(l.assoc.Add(5 * time.Second)):
		// A new association.
		ev := Event{At: o.Assoc, Node: o.Node, Band: o.Band, Signal: o.Signal, FT: o.FT}
		switch {
		case o.Node != l.node:
			ev.Kind, ev.From, ev.FromBand = Roam, l.node, l.band
			d.hour(at).Roams++
		case o.Band != l.band:
			ev.Kind, ev.FromBand = BandChange, l.band
		default:
			ev.Kind = Reconnect
			d.hour(at).Drops++
		}
		d.add(ev)
		l.node, l.band, l.assoc = o.Node, o.Band, o.Assoc
		l.rx, l.tx = 0, 0 // counters restart with the association
	case o.Node != l.node:
		// The same association reported by another node: not possible
		// for Wi-Fi; a stale listing. Ignore.
		return
	}
	d.FT = o.FT
	l.seen, l.sig = at, o.Signal
	d.Last = at

	h := d.hour(at)
	if o.Signal != 0 {
		if h.N == 0 || o.Signal < h.SigMin {
			h.SigMin = o.Signal
		}
		if h.N == 0 || o.Signal > h.SigMax {
			h.SigMax = o.Signal
		}
		h.N++
		h.SigSum += o.Signal
	}
	if h.nodes == nil {
		h.nodes = map[string]int{}
	}
	h.nodes[o.Node]++
	if h.Node == "" || h.nodes[o.Node] > h.nodes[h.Node] {
		h.Node, h.Band = o.Node, o.Band
	}
	if o.RxBytes >= l.rx {
		h.Rx += o.RxBytes - l.rx
	}
	if o.TxBytes >= l.tx {
		h.Tx += o.TxBytes - l.tx
	}
	l.rx, l.tx = o.RxBytes, o.TxBytes
}

// Sweep closes presences that ended. online says whether a node is still
// reporting: a device on a silent node is not judged until it is back (or
// the grace runs out, when it is dropped quietly).
func (s *Store) Sweep(now time.Time, online func(node string) bool) {
	for mac, d := range s.Devices {
		l := d.live
		if l == nil {
			continue
		}
		gone := now.Sub(l.seen)
		switch {
		case gone < absentAfter:
		case online(l.node):
			d.add(Event{At: l.seen, Kind: Disconnect, Node: l.node, Band: l.band, Signal: l.sig})
			s.gone[mac] = l.seen
			d.live = nil
		case gone > offlineGrace:
			d.live = nil
		}
	}
	for mac, at := range s.gone {
		if now.Sub(at) > dropWindow {
			delete(s.gone, mac)
		}
	}
}

// AddSteer records a steering decision about a device it already knows.
func (s *Store) AddSteer(mac string, at time.Time, node, band, detail string) {
	d := s.Devices[strings.ToLower(mac)]
	if d == nil {
		return
	}
	d.add(Event{At: at, Kind: Steer, Node: node, Band: band, Detail: detail})
	// Steering results arrive after the fact; keep events in order.
	if n := len(d.Events); n > 1 && d.Events[n-2].At.After(at) {
		sort.SliceStable(d.Events, func(i, j int) bool { return d.Events[i].At.Before(d.Events[j].At) })
	}
}

// Connected reports whether the device is present now.
func (d *Device) Connected() bool { return d.live != nil }

// Signal is the latest signal while connected, else 0.
func (d *Device) Signal() int {
	if d.live == nil {
		return 0
	}
	return d.live.sig
}

// Drops counts reconnects since t.
func (d *Device) Drops(since time.Time) int {
	n := 0
	for i := len(d.Events) - 1; i >= 0 && d.Events[i].At.After(since); i-- {
		if d.Events[i].Kind == Reconnect {
			n++
		}
	}
	return n
}

// Prune forgets what is older than KeepDays, and devices not seen since.
func (s *Store) Prune(now time.Time) {
	s.pruneBefore(now.AddDate(0, 0, -KeepDays))
}

func (s *Store) pruneBefore(cut time.Time) {
	for mac, d := range s.Devices {
		if d.live == nil && d.Last.Before(cut) {
			delete(s.Devices, mac)
			continue
		}
		i := sort.Search(len(d.Events), func(i int) bool { return !d.Events[i].At.Before(cut) })
		d.Events = d.Events[i:]
		cs := cut.Unix()
		j := sort.Search(len(d.Hours), func(j int) bool { return d.Hours[j].Start >= cs-cs%3600 })
		d.Hours = d.Hours[j:]
	}
}

// Encode returns the store gzipped, shortened from the oldest end until it
// fits MaxBytes.
func (s *Store) Encode(now time.Time) ([]byte, error) {
	s.Prune(now)
	for days := KeepDays; ; days-- {
		b, err := s.encode()
		if err != nil {
			return nil, err
		}
		if len(b) <= MaxBytes || days <= 1 {
			return b, nil
		}
		s.pruneBefore(now.AddDate(0, 0, -(days - 1)))
	}
}

func (s *Store) encode() ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(s); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Decode restores a store saved by Encode. Presence is not saved: every
// device starts disconnected.
func Decode(b []byte) (*Store, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	if err != nil {
		return nil, err
	}
	s := New()
	if err := json.Unmarshal(raw, s); err != nil {
		return nil, fmt.Errorf("device history: %w", err)
	}
	if s.Devices == nil {
		s.Devices = map[string]*Device{}
	}
	for mac, d := range s.Devices {
		if d == nil || d.MAC == "" {
			delete(s.Devices, mac)
		}
	}
	return s, nil
}

// Usage describes the store's size.
type Usage struct {
	Devices int       `json:"devices"`
	Bytes   int       `json:"bytes"` // compressed, as saved
	Oldest  time.Time `json:"oldest,omitempty"`
	Limit   int       `json:"limit"`
	Days    int       `json:"days"`
}

// Usage reports how much the store holds; bytes is the last saved size.
func (s *Store) Usage(bytes int) Usage {
	u := Usage{Devices: len(s.Devices), Bytes: bytes, Limit: MaxBytes, Days: KeepDays}
	for _, d := range s.Devices {
		if len(d.Events) > 0 && (u.Oldest.IsZero() || d.Events[0].At.Before(u.Oldest)) {
			u.Oldest = d.Events[0].At
		}
		if len(d.Hours) > 0 {
			if t := time.Unix(d.Hours[0].Start, 0); u.Oldest.IsZero() || t.Before(u.Oldest) {
				u.Oldest = t
			}
		}
	}
	return u
}
