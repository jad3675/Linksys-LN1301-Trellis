package platform

import (
	"encoding/json"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Neighbor is a directly reachable batman-adv peer. The radio figures come
// from the 802.11s peer entry with the same MAC.
type Neighbor struct {
	MAC        string `json:"mac"`
	Iface      string `json:"iface"`
	LastSeenMs int    `json:"last_seen_ms"`
	TQ         int    `json:"tq,omitempty"`     // 0..255 link quality, from originators
	Signal     int    `json:"signal,omitempty"` // dBm, averaged
	// TxRate and RxRate are the PHY rates the link last ran at while
	// carrying data, not the rate of the last frame (see linkrate.go).
	// Zero until data has crossed the link since the daemon started.
	TxRate float64 `json:"tx_rate,omitempty"` // Mbit/s towards the peer
	RxRate float64 `json:"rx_rate,omitempty"` // Mbit/s from the peer
	// Idle is set when the link is not carrying traffic now; the rates
	// are then from the last time it did, RateAge seconds ago.
	Idle    bool  `json:"idle,omitempty"`
	RateAge int64 `json:"rate_age,omitempty"`
	// Throughput is BATMAN_V's estimate of the link in Mbit/s (its routing
	// metric). Zero under BATMAN_IV, which measures delivery (TQ) instead.
	Throughput float64 `json:"throughput,omitempty"`
	// Routed is set when this neighbour is the next hop of one of this
	// node's best routes. Meaningful only when the status has Routes.
	Routed bool `json:"routed,omitempty"`
}

// Route is batman-adv's chosen next hop towards another node.
type Route struct {
	Orig string `json:"orig"` // the destination's mesh MAC
	Via  string `json:"via"`  // the neighbour it is sent through
	// The path metric: TQ (0..255) under BATMAN_IV, estimated end-to-end
	// throughput in Mbit/s under BATMAN_V.
	TQ         int     `json:"tq,omitempty"`
	Throughput float64 `json:"throughput,omitempty"`
}

// Client is an associated Wi-Fi station.
type Client struct {
	MAC       string  `json:"mac"`
	Ifname    string  `json:"ifname"`
	SSID      string  `json:"ssid,omitempty"` // filled in by the agent
	Band      string  `json:"band,omitempty"` // filled in by the agent
	Signal    int     `json:"signal,omitempty"`
	TxRate    float64 `json:"tx_rate,omitempty"` // Mbit/s PHY rate towards the client
	RxRate    float64 `json:"rx_rate,omitempty"` // Mbit/s PHY rate from the client
	TxBytes   uint64  `json:"tx_bytes"`          // to the client
	RxBytes   uint64  `json:"rx_bytes"`          // from the client
	TxBps     float64 `json:"tx_bps"`            // derived by the sampler
	RxBps     float64 `json:"rx_bps"`
	Connected int64   `json:"connected"` // seconds associated
	Inactive  int     `json:"inactive"`  // ms since last frame
	IP        string  `json:"ip,omitempty"`
	Hostname  string  `json:"hostname,omitempty"`

	// Wired clients (Ifname is then the Ethernet port).
	Wired bool `json:"wired,omitempty"`
	VLAN  int  `json:"vlan,omitempty"`
	Speed int  `json:"speed,omitempty"` // port link speed, Mbit/s
	Idle  bool `json:"idle,omitempty"`  // not seen by the bridge for 5 min

	// From hostapd, Wi-Fi only.
	Caps  *ClientCaps `json:"caps,omitempty"`
	AirUs uint64      `json:"air_us,omitempty"` // airtime both ways since association
	// AirCost is milliseconds of airtime per megabyte moved since the client
	// associated: how expensive the client is for everyone else on the radio.
	// Unset until it has moved at least a megabyte.
	AirCost float64 `json:"air_cost,omitempty"`
}

// IfaceRadio is the live channel state of one interface.
type IfaceRadio struct {
	Ifname  string `json:"ifname"`
	IfIndex int    `json:"ifindex,omitempty"`
	Role    string `json:"role,omitempty"` // "ap" or "mesh", filled in by the agent
	SSID    string `json:"ssid,omitempty"`
	Band    string `json:"band,omitempty"`
	Channel int    `json:"channel,omitempty"`
	Width   int    `json:"width,omitempty"`
	Up      bool   `json:"up"`
	Clients int    `json:"clients"`
	// Air is the channel counters of the current channel; Util is derived
	// from two samples of it.
	Air  *Air     `json:"air,omitempty"`
	Util *Util    `json:"util,omitempty"`
	NR   *NREntry `json:"nr,omitempty"` // own 802.11k neighbour entry (APs)
	// TxPower is the transmit power the driver reports, dBm.
	TxPower float64 `json:"tx_power,omitempty"`
}

// Rate is a derived throughput.
type Rate struct {
	RxBps float64 `json:"rx_bps"`
	TxBps float64 `json:"tx_bps"`
}

// Counter is a raw byte counter pair.
type Counter struct {
	Rx uint64 `json:"rx"`
	Tx uint64 `json:"tx"`
}

// Status is a point-in-time health report.
type Status struct {
	Hostname  string     `json:"hostname"`
	BootID    string     `json:"boot_id,omitempty"` // kernel boot id: changes on every reboot
	BridgeMAC string     `json:"bridge_mac,omitempty"`
	Release   string     `json:"release"`
	Uptime    int64      `json:"uptime"`
	Load      [3]float64 `json:"load"`
	MemTotal  uint64     `json:"mem_total"`
	MemAvail  uint64     `json:"mem_avail"`
	IPv4      []string   `json:"ipv4,omitempty"`
	Wired     []string   `json:"wired,omitempty"` // ports with carrier
	MeshMACs  []string   `json:"mesh_macs,omitempty"`
	Neighbors []Neighbor `json:"neighbors,omitempty"`
	// Routing is the batman-adv algorithm bat0 runs ("BATMAN_IV" or
	// "BATMAN_V"), empty when there is no bat0.
	Routing string  `json:"routing,omitempty"`
	Routes  []Route `json:"routes,omitempty"`
	// MeshPeers counts authenticated 802.11s peers. Peers without batman
	// neighbours mean the nodes disagree on the routing algorithm.
	MeshPeers int          `json:"mesh_peers,omitempty"`
	Clients   []Client     `json:"clients,omitempty"`
	Ifaces    []IfaceRadio `json:"ifaces,omitempty"`
	Heard     []Heard      `json:"heard,omitempty"`
	Beacons   []BeaconSeen `json:"beacons,omitempty"`

	// Uplink is set when the upstream gateway is reached through one of
	// this node's Ethernet ports rather than through the mesh.
	Uplink bool `json:"uplink,omitempty"`

	// Wired-client inputs, used locally by the agent.
	FDB        []FDBEntry     `json:"-"`
	GatewayMAC string         `json:"-"`
	PortSpeed  map[string]int `json:"port_speed,omitempty"` // Mbit/s, ports with carrier

	// Raw counters, used locally to derive rates.
	CPUBusy  uint64             `json:"-"`
	CPUTotal uint64             `json:"-"`
	Counters map[string]Counter `json:"counters,omitempty"`

	// Derived by the sampler from two consecutive collections.
	CPUPct float64         `json:"cpu_pct"`
	Rates  map[string]Rate `json:"rates,omitempty"`
}

// CollectStatus gathers a status report. Failures in individual probes are
// tolerated: a partial report is more useful than none.
func (p *Platform) CollectStatus(ports, ifnames []string, meshIf string) *Status {
	st := &Status{}
	if h, err := os.Hostname(); err == nil {
		st.Hostname = h
	}
	st.Release = p.release()
	if b, err := p.readFile("proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			v, _ := strconv.ParseFloat(f[0], 64)
			st.Uptime = int64(v)
		}
	}
	if b, err := p.readFile("proc/loadavg"); err == nil {
		f := strings.Fields(string(b))
		for i := 0; i < 3 && i < len(f); i++ {
			st.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	if b, err := p.readFile("proc/meminfo"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			v, _ := strconv.ParseUint(f[1], 10, 64)
			switch f[0] {
			case "MemTotal:":
				st.MemTotal = v * 1024
			case "MemAvailable:":
				st.MemAvail = v * 1024
			}
		}
	}
	if b, err := p.readFile("proc/sys/kernel/random/boot_id"); err == nil {
		st.BootID = strings.TrimSpace(string(b))
	}
	if b, err := p.readFile("sys/class/net/br-lan/address"); err == nil {
		st.BridgeMAC = strings.ToLower(strings.TrimSpace(string(b)))
	}
	if b, err := p.readFile("proc/stat"); err == nil {
		st.CPUBusy, st.CPUTotal = parseCPU(string(b))
	}
	if ifc, err := net.InterfaceByName("br-lan"); err == nil {
		if addrs, err := ifc.Addrs(); err == nil {
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
					st.IPv4 = append(st.IPv4, ipn.IP.String())
				}
			}
		}
	}
	st.PortSpeed = map[string]int{}
	for _, port := range ports {
		if b, err := p.readFile("sys/class/net/" + port + "/carrier"); err == nil && strings.TrimSpace(string(b)) == "1" {
			st.Wired = append(st.Wired, port)
			if b, err := p.readFile("sys/class/net/" + port + "/speed"); err == nil {
				if v, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && v > 0 {
					st.PortSpeed[port] = v
				}
			}
		}
	}
	if len(st.Wired) > 0 && p.Root == "/" {
		st.FDB, _ = BridgeFDB("br-lan")
		st.GatewayMAC = p.gatewayMAC("br-lan")
	}
	if meshIf != "" {
		for _, dev := range []string{meshIf, "bat0"} {
			if b, err := p.readFile("sys/class/net/" + dev + "/address"); err == nil {
				st.MeshMACs = append(st.MeshMACs, strings.TrimSpace(string(b)))
			}
		}
		st.Routing = p.routingAlgo()
		st.Neighbors, st.Routes = p.neighbors()
		peers := map[string]Station{}
		for _, s := range p.stations(meshIf) {
			peers[s.MAC] = s
			if s.Authorized {
				st.MeshPeers++
			}
		}
		now := time.Now()
		for i, n := range st.Neighbors {
			if s, ok := peers[strings.ToLower(n.MAC)]; ok {
				lr := p.links.observe(s, now)
				st.Neighbors[i].Signal = s.Signal
				st.Neighbors[i].TxRate = lr.Tx
				st.Neighbors[i].RxRate = lr.Rx
				st.Neighbors[i].Idle = lr.Idle
				st.Neighbors[i].RateAge = lr.Age
			}
		}
		p.links.forget(now.Add(-24 * time.Hour))
	}
	for _, ifn := range ifnames {
		cs := p.clients(ifn)
		ir := p.ifaceRadio(ifn)
		ir.Clients = len(cs)
		ir.Air = p.air(ifn)
		ir.NR = p.ownNeighbor(ifn)
		if hc := p.hostapdClients(ifn); hc != nil {
			for i := range cs {
				h, ok := hc[cs[i].MAC]
				if !ok {
					continue
				}
				caps := h.Caps
				cs[i].Caps, cs[i].AirUs = &caps, h.AirUs
				if mb := float64(cs[i].TxBytes+cs[i].RxBytes) / 1e6; mb >= 1 && h.AirUs > 0 {
					cs[i].AirCost = float64(h.AirUs) / 1000 / mb
				}
			}
		}
		st.Clients = append(st.Clients, cs...)
		st.Ifaces = append(st.Ifaces, ir)
	}
	if meshIf != "" {
		ir := p.ifaceRadio(meshIf)
		ir.Air = p.air(meshIf)
		st.Ifaces = append(st.Ifaces, ir)
	}
	if p.Root == "/" {
		if p.hw == nil {
			p.hw = newHapdWatch()
		}
		p.hw.ensure(ifnames)
		st.Heard, st.Beacons = p.hw.snapshot(time.Now())
	}
	st.Counters = map[string]Counter{}
	devs := append(append([]string{}, ifnames...), ports...)
	if meshIf != "" {
		devs = append(devs, meshIf)
	}
	for _, d := range devs {
		if c, ok := p.counter(d); ok {
			st.Counters[d] = c
		}
	}
	if p.hosts != nil {
		for i := range st.Clients {
			if h, ok := p.hosts.Lookup(st.Clients[i].MAC); ok {
				st.Clients[i].IP, st.Clients[i].Hostname = h.IP, h.Hostname
			}
		}
	}
	return st
}

func (p *Platform) counter(dev string) (Counter, bool) {
	rx, err1 := p.readFile("sys/class/net/" + dev + "/statistics/rx_bytes")
	tx, err2 := p.readFile("sys/class/net/" + dev + "/statistics/tx_bytes")
	if err1 != nil || err2 != nil {
		return Counter{}, false
	}
	r, _ := strconv.ParseUint(strings.TrimSpace(string(rx)), 10, 64)
	t, _ := strconv.ParseUint(strings.TrimSpace(string(tx)), 10, 64)
	return Counter{Rx: r, Tx: t}, true
}

// parseCPU returns busy and total jiffies from the aggregate cpu line of
// /proc/stat. iowait counts as idle.
func parseCPU(stat string) (busy, total uint64) {
	for _, line := range strings.Split(stat, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		for i, v := range f[1:] {
			if i >= 8 { // guest time is already included in user
				break
			}
			n, _ := strconv.ParseUint(v, 10, 64)
			total += n
			if i != 3 && i != 4 { // idle, iowait
				busy += n
			}
		}
		return busy, total
	}
	return 0, 0
}

func (p *Platform) release() string {
	b, err := p.readFile("etc/openwrt_release")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "DISTRIB_DESCRIPTION="); ok {
			return strings.Trim(v, `'"`)
		}
	}
	return ""
}

type batNeigh struct {
	HardIfname    string `json:"hard_ifname"`
	NeighAddress  string `json:"neigh_address"`
	LastSeenMsecs int    `json:"last_seen_msecs"`
	Throughput    uint64 `json:"throughput"` // kbit/s, BATMAN_V only
}

type batOrig struct {
	HardIfname   string `json:"hard_ifname"`
	OrigAddress  string `json:"orig_address"`
	NeighAddress string `json:"neigh_address"`
	TQ           int    `json:"tq"`         // BATMAN_IV
	Throughput   uint64 `json:"throughput"` // kbit/s, BATMAN_V
	Best         bool   `json:"best"`
}

// neighbors returns batman-adv's direct neighbours and its best route to
// every originator. Under BATMAN_IV the metric is TQ; under BATMAN_V it is
// throughput, which batctl reports in kbit/s.
func (p *Platform) neighbors() ([]Neighbor, []Route) {
	out, err := p.run("", "batctl", "meshif", "bat0", "neighbors_json")
	if err != nil {
		return nil, nil
	}
	ns, routes := parseBatman(out, "")
	if out, err := p.run("", "batctl", "meshif", "bat0", "originators_json"); err == nil {
		ns, routes = parseBatman("", out, ns...)
	}
	return ns, routes
}

// parseBatman turns batctl's neighbours and originators JSON into
// neighbours and best routes. Pass the neighbours parsed earlier when
// parsing originators alone.
func parseBatman(neighJSON, origJSON string, ns ...Neighbor) ([]Neighbor, []Route) {
	if neighJSON != "" {
		var raw []batNeigh
		if json.Unmarshal([]byte(neighJSON), &raw) != nil {
			return nil, nil
		}
		for _, n := range raw {
			ns = append(ns, Neighbor{MAC: n.NeighAddress, Iface: n.HardIfname, LastSeenMs: n.LastSeenMsecs,
				Throughput: float64(n.Throughput) / 1000})
		}
	}
	var routes []Route
	if origJSON != "" {
		var origs []batOrig
		if json.Unmarshal([]byte(origJSON), &origs) == nil {
			idx := map[string]int{}
			for i, n := range ns {
				idx[n.MAC] = i
			}
			for _, o := range origs {
				if !o.Best {
					continue
				}
				routes = append(routes, Route{Orig: o.OrigAddress, Via: o.NeighAddress, TQ: o.TQ, Throughput: float64(o.Throughput) / 1000})
				if i, ok := idx[o.NeighAddress]; ok {
					ns[i].Routed = true
				}
				// A direct neighbour's own originator entry routed via itself
				// carries the link quality to it.
				if i, ok := idx[o.NeighAddress]; ok && o.OrigAddress == o.NeighAddress && o.TQ > 0 {
					ns[i].TQ = o.TQ
				}
			}
		}
	}
	sort.Slice(ns, func(i, j int) bool { return ns[i].MAC < ns[j].MAC })
	sort.Slice(routes, func(i, j int) bool { return routes[i].Orig < routes[j].Orig })
	return ns, routes
}

// routingAlgo returns the algorithm bat0 runs, from "batctl ra":
//
//	Active routing protocol configuration:
//	 * bat0: BATMAN_IV
func (p *Platform) routingAlgo() string {
	out, err := p.run("", "batctl", "routing_algo")
	if err != nil {
		return ""
	}
	return parseRoutingAlgo(out, "bat0")
}

func parseRoutingAlgo(out, meshIf string) string {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(strings.TrimSpace(line))
		if len(f) == 3 && f[0] == "*" && f[1] == meshIf+":" {
			return f[2]
		}
		if strings.HasPrefix(strings.TrimSpace(line), "Selected") {
			break // the rest is the default for new interfaces
		}
	}
	return ""
}

func (p *Platform) clients(ifname string) []Client {
	sts := p.stations(ifname)
	res := make([]Client, 0, len(sts))
	for _, st := range sts {
		if !st.Authorized {
			continue // still in the 4-way handshake
		}
		res = append(res, Client{
			MAC: st.MAC, Ifname: ifname, Signal: st.Signal,
			TxRate: st.TxRate, RxRate: st.RxRate,
			TxBytes: st.TxBytes, RxBytes: st.RxBytes,
			Connected: st.Connected, Inactive: st.Inactive,
		})
	}
	return res
}

func (p *Platform) stations(ifname string) []Station {
	out, err := p.run("", "iw", "dev", ifname, "station", "dump")
	if err != nil {
		return nil
	}
	return ParseStationDump(out)
}

var (
	reIWChan  = regexp.MustCompile(`channel (\d+) \(\d+ MHz\)`)
	reIWWidth = regexp.MustCompile(`width: (\d+) MHz`)
	reIWTx    = regexp.MustCompile(`txpower ([\d.]+) dBm`)
)

func (p *Platform) ifaceRadio(ifname string) IfaceRadio {
	ir := IfaceRadio{Ifname: ifname}
	if b, err := p.readFile("sys/class/net/" + ifname + "/ifindex"); err == nil {
		ir.IfIndex, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if b, err := p.readFile("sys/class/net/" + ifname + "/operstate"); err == nil {
		ir.Up = strings.TrimSpace(string(b)) == "up"
	}
	out, err := p.run("", "iw", "dev", ifname, "info")
	if err != nil {
		return ir
	}
	if m := reIWChan.FindStringSubmatch(out); m != nil {
		ir.Channel, _ = strconv.Atoi(m[1])
	}
	if m := reIWWidth.FindStringSubmatch(out); m != nil {
		ir.Width, _ = strconv.Atoi(m[1])
	}
	if m := reIWTx.FindStringSubmatch(out); m != nil {
		ir.TxPower, _ = strconv.ParseFloat(m[1], 64)
	}
	return ir
}
