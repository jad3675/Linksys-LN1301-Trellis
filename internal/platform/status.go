package platform

import (
	"encoding/json"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Neighbor is a directly reachable batman-adv peer.
type Neighbor struct {
	MAC        string `json:"mac"`
	Iface      string `json:"iface"`
	LastSeenMs int    `json:"last_seen_ms"`
	TQ         int    `json:"tq,omitempty"` // 0..255 link quality, from originators
}

// Client is an associated Wi-Fi station.
type Client struct {
	MAC    string `json:"mac"`
	Ifname string `json:"ifname"`
	Signal int    `json:"signal,omitempty"`
}

// IfaceRadio is the live channel state of one interface.
type IfaceRadio struct {
	Ifname  string `json:"ifname"`
	Channel int    `json:"channel,omitempty"`
	Width   int    `json:"width,omitempty"`
	Up      bool   `json:"up"`
}

// Status is a point-in-time health report.
type Status struct {
	Hostname  string       `json:"hostname"`
	Release   string       `json:"release"`
	Uptime    int64        `json:"uptime"`
	Load      [3]float64   `json:"load"`
	MemTotal  uint64       `json:"mem_total"`
	MemAvail  uint64       `json:"mem_avail"`
	IPv4      []string     `json:"ipv4,omitempty"`
	Wired     []string     `json:"wired,omitempty"` // ports with carrier
	MeshMACs  []string     `json:"mesh_macs,omitempty"`
	Neighbors []Neighbor   `json:"neighbors,omitempty"`
	Clients   []Client     `json:"clients,omitempty"`
	Ifaces    []IfaceRadio `json:"ifaces,omitempty"`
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
	if ifc, err := net.InterfaceByName("br-lan"); err == nil {
		if addrs, err := ifc.Addrs(); err == nil {
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
					st.IPv4 = append(st.IPv4, ipn.IP.String())
				}
			}
		}
	}
	for _, port := range ports {
		if b, err := p.readFile("sys/class/net/" + port + "/carrier"); err == nil && strings.TrimSpace(string(b)) == "1" {
			st.Wired = append(st.Wired, port)
		}
	}
	if meshIf != "" {
		for _, dev := range []string{meshIf, "bat0"} {
			if b, err := p.readFile("sys/class/net/" + dev + "/address"); err == nil {
				st.MeshMACs = append(st.MeshMACs, strings.TrimSpace(string(b)))
			}
		}
		st.Neighbors = p.neighbors()
	}
	for _, ifn := range ifnames {
		st.Clients = append(st.Clients, p.clients(ifn)...)
		st.Ifaces = append(st.Ifaces, p.ifaceRadio(ifn))
	}
	if meshIf != "" {
		st.Ifaces = append(st.Ifaces, p.ifaceRadio(meshIf))
	}
	return st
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
}

type batOrig struct {
	HardIfname   string `json:"hard_ifname"`
	OrigAddress  string `json:"orig_address"`
	NeighAddress string `json:"neigh_address"`
	TQ           int    `json:"tq"`
	Best         bool   `json:"best"`
}

func (p *Platform) neighbors() []Neighbor {
	out, err := p.run("", "batctl", "meshif", "bat0", "neighbors_json")
	if err != nil {
		return nil
	}
	var ns []batNeigh
	if json.Unmarshal([]byte(out), &ns) != nil {
		return nil
	}
	tq := map[string]int{}
	if out, err := p.run("", "batctl", "meshif", "bat0", "originators_json"); err == nil {
		var origs []batOrig
		if json.Unmarshal([]byte(out), &origs) == nil {
			for _, o := range origs {
				// A direct neighbour's own originator entry routed via itself
				// carries the link quality to it.
				if o.Best && o.OrigAddress == o.NeighAddress {
					tq[o.NeighAddress] = o.TQ
				}
			}
		}
	}
	res := make([]Neighbor, 0, len(ns))
	for _, n := range ns {
		res = append(res, Neighbor{MAC: n.NeighAddress, Iface: n.HardIfname, LastSeenMs: n.LastSeenMsecs, TQ: tq[n.NeighAddress]})
	}
	sort.Slice(res, func(i, j int) bool { return res[i].MAC < res[j].MAC })
	return res
}

func (p *Platform) clients(ifname string) []Client {
	out, err := p.run("", "ubus", "call", "hostapd."+ifname, "get_clients")
	if err != nil {
		return nil
	}
	var resp struct {
		Clients map[string]struct {
			Signal int `json:"signal"`
		} `json:"clients"`
	}
	if json.Unmarshal([]byte(out), &resp) != nil {
		return nil
	}
	res := make([]Client, 0, len(resp.Clients))
	for mac, c := range resp.Clients {
		res = append(res, Client{MAC: mac, Ifname: ifname, Signal: c.Signal})
	}
	sort.Slice(res, func(i, j int) bool { return res[i].MAC < res[j].MAC })
	return res
}

var (
	reIWChan  = regexp.MustCompile(`channel (\d+) \(\d+ MHz\)`)
	reIWWidth = regexp.MustCompile(`width: (\d+) MHz`)
)

func (p *Platform) ifaceRadio(ifname string) IfaceRadio {
	ir := IfaceRadio{Ifname: ifname}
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
	return ir
}
