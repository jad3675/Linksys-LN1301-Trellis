package snmp

import (
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/render"
)

// Root is trellisMIB, see mibs/TRELLIS-MIB.txt.
var Root = mustOID(render.TrellisOID)

func mustOID(s string) OID {
	o, err := ParseOID(s)
	if err != nil {
		panic(err)
	}
	return o
}

// Subtrees of trellisMIB.
var (
	Notifications = Root.Append(0)
	objects       = Root.Append(1)
	nodeScalars   = objects.Append(1)
	radioEntry    = objects.Append(2, 1)
	linkEntry     = objects.Append(3, 1)
	clientEntry   = objects.Append(4, 1)
	clusterEntry  = objects.Append(5, 1)
	NotifyObjects = objects.Append(6)
	deviceEntry   = objects.Append(7, 1)
)

// Value types, named as pass_persist expects them.
const (
	tInteger   = "integer"
	tGauge     = "gauge"
	tUnsigned  = "unsigned"
	tCounter64 = "counter64"
	tString    = "string"
	tOctet     = "octet" // hex pairs
)

// Var is one instance in the tree.
type Var struct {
	OID   OID
	Type  string
	Value string
}

// Data is what the tree is built from.
type Data struct {
	Firmware string           `json:"firmware"`
	Local    node.LocalStatus `json:"local"`
	// Net is the network-wide part (every node, every device): built on
	// the primary, a copy from it on a member; nil when unknown.
	Net    *node.NetView `json:"net,omitempty"`
	Sticky int           `json:"sticky"` // primary only

	now func() time.Time
}

func roleNum(r string) int {
	switch r {
	case node.RoleMember:
		return 2
	case node.RolePrimary:
		return 3
	}
	return 1
}

func truth(b bool) string {
	if b {
		return "1"
	}
	return "2"
}

// clean keeps a value on one line and within a sane length.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if len(s) > 255 {
		s = s[:255]
	}
	return s
}

func macIndex(mac string) (OID, string, bool) {
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return nil, "", false
	}
	idx := make(OID, 6)
	hex := make([]string, 6)
	for i, b := range hw {
		idx[i] = uint32(b)
		hex[i] = strconv.FormatUint(uint64(b)|0x100, 16)[1:]
	}
	return idx, strings.Join(hex, " "), true
}

func kbps(mbit float64) string {
	if mbit <= 0 {
		return "0"
	}
	return strconv.FormatUint(uint64(mbit*1000+0.5), 10)
}

func u(v int64) string {
	if v < 0 {
		v = 0
	}
	return strconv.FormatInt(v, 10)
}

// Build returns every instance, sorted.
func Build(d *Data) []Var {
	if d.now == nil {
		d.now = time.Now
	}
	var vs []Var
	add := func(o OID, typ, val string) { vs = append(vs, Var{o, typ, val}) }
	ls := d.Local
	st := ls.Report.Status

	// Scalars.
	sc := func(n uint32, typ, val string) { add(nodeScalars.Append(n, 0), typ, val) }
	sc(1, tString, ls.Node)
	sc(2, tString, clean(ls.Name))
	sc(3, tInteger, strconv.Itoa(roleNum(ls.Role)))
	sc(4, tString, clean(d.Firmware))
	sc(5, tString, clean(ls.Network))
	sc(6, tUnsigned, strconv.FormatUint(ls.Report.AppliedVersion, 10))
	state := 1
	switch {
	case ls.Report.ApplyError != "" || ls.Report.FailedVersion != 0:
		state = 3
	case ls.Report.Verifying:
		state = 2
	}
	sc(7, tInteger, strconv.Itoa(state))
	sc(8, tString, clean(ls.PrimaryName))
	clients, wiredClients, neighbors, cpu, wired := 0, 0, 0, 0, false
	if st != nil {
		neighbors, cpu, wired = len(st.Neighbors), int(st.CPUPct+0.5), len(st.Wired) > 0
		for _, c := range st.Clients {
			switch {
			case !c.Wired:
				clients++
			case !c.Idle:
				wiredClients++
			}
		}
	}
	sc(9, tGauge, strconv.Itoa(clients))
	sc(10, tGauge, strconv.Itoa(neighbors))
	sc(11, tGauge, strconv.Itoa(cpu))
	sc(12, tInteger, truth(wired))
	age := int64(0)
	if ls.Role == node.RoleMember && !ls.LastContact.IsZero() {
		age = int64(d.now().Sub(ls.LastContact).Seconds())
	}
	sc(13, tGauge, u(age))
	sc(14, tGauge, strconv.Itoa(wiredClients))
	sc(15, tGauge, strconv.Itoa(d.Sticky))
	routing := 0
	if st != nil {
		switch st.Routing {
		case "BATMAN_IV":
			routing = 1
		case "BATMAN_V":
			routing = 2
		}
	}
	sc(16, tInteger, strconv.Itoa(routing))

	if st != nil {
		// Radios, in the order the node reports them.
		for i, ir := range st.Ifaces {
			idx := uint32(i + 1)
			col := func(c uint32, typ, val string) { add(radioEntry.Append(c, idx), typ, val) }
			role := "1"
			if ir.Role == "mesh" {
				role = "2"
			}
			col(2, tString, ir.Ifname)
			col(3, tInteger, strconv.Itoa(ir.IfIndex))
			col(4, tInteger, role)
			col(5, tString, ir.Band)
			col(6, tString, clean(ir.SSID))
			col(7, tInteger, strconv.Itoa(ir.Channel))
			col(8, tInteger, strconv.Itoa(ir.Width))
			col(9, tInteger, truth(ir.Up))
			col(10, tGauge, strconv.Itoa(ir.Clients))
			busy, other := 0, 0
			if ir.Util != nil {
				busy, other = int(ir.Util.Busy*10+0.5), int(ir.Util.Other*10+0.5)
			}
			col(11, tGauge, strconv.Itoa(min(busy, 1000)))
			col(12, tGauge, strconv.Itoa(min(other, 1000)))
			col(13, tInteger, strconv.Itoa(int(ir.TxPower+0.5)))
		}
		// Mesh links, indexed by the peer's MAC. Peers are named from their
		// beacons; the primary also knows every node's reported MACs.
		names := map[string][2]string{}
		for _, p := range ls.MeshPeers {
			names[p.MAC] = [2]string{p.Name, p.Node}
		}
		if d.Net != nil {
			for _, n := range d.Net.Roster {
				for _, m := range n.MeshMACs {
					names[strings.ToLower(m)] = [2]string{n.Name, n.ID}
				}
			}
		}
		for _, nb := range st.Neighbors {
			idx, hex, ok := macIndex(nb.MAC)
			// A link seen for the first time has neither a quality nor a
			// signal yet; a row of zeros would graph as a dead link.
			if !ok || (nb.TQ == 0 && nb.Signal == 0) {
				continue
			}
			nm := names[strings.ToLower(nb.MAC)]
			col := func(c uint32, typ, val string) { add(linkEntry.Append(c).Append(idx...), typ, val) }
			col(2, tOctet, hex)
			col(3, tString, clean(nm[0]))
			col(4, tString, nm[1])
			if nb.TQ > 0 || nb.Throughput == 0 { // BATMAN_V has no TQ
				col(5, tGauge, strconv.Itoa(nb.TQ))
			}
			col(6, tInteger, strconv.Itoa(nb.Signal))
			col(7, tGauge, kbps(nb.TxRate))
			col(8, tGauge, kbps(nb.RxRate))
			col(9, tGauge, strconv.Itoa(nb.LastSeenMs))
			col(10, tInteger, truth(nb.Idle))
			col(11, tGauge, strconv.FormatInt(nb.RateAge, 10))
			if nb.Throughput > 0 {
				col(12, tGauge, kbps(nb.Throughput))
			}
			if len(st.Routes) > 0 { // unknown on nodes that report no routes
				col(13, tInteger, truth(nb.Routed))
			}
		}
		// Clients.
		for _, c := range st.Clients {
			idx, hex, ok := macIndex(c.MAC)
			if !ok {
				continue
			}
			col := func(n uint32, typ, val string) { add(clientEntry.Append(n).Append(idx...), typ, val) }
			col(2, tOctet, hex)
			col(3, tString, c.Ifname)
			col(4, tString, clean(c.SSID))
			col(5, tString, c.Band)
			col(6, tInteger, strconv.Itoa(c.Signal))
			col(7, tGauge, kbps(c.TxRate))
			col(8, tGauge, kbps(c.RxRate))
			col(9, tCounter64, strconv.FormatUint(c.TxBytes, 10))
			col(10, tCounter64, strconv.FormatUint(c.RxBytes, 10))
			col(11, tGauge, u(c.Connected))
			col(12, tString, c.IP)
			col(13, tString, clean(c.Hostname))
			conn := "1"
			if c.Wired {
				conn = "2"
			}
			col(14, tInteger, conn)
			col(15, tInteger, strconv.Itoa(c.VLAN))
			col(16, tInteger, truth(c.Idle))
			col(17, tGauge, strconv.Itoa(c.Speed))
			col(18, tGauge, strconv.Itoa(int(c.AirCost+0.5)))
		}
	}

	// Every node of the network, and every device the history knows.
	if d.Net != nil {
		for i, n := range d.Net.Roster {
			idx := uint32(i + 1)
			col := func(c uint32, typ, val string) { add(clusterEntry.Append(c, idx), typ, val) }
			role := 2
			if n.Primary {
				role = 3
			}
			col(2, tString, n.ID)
			col(3, tString, clean(n.Name))
			col(4, tInteger, strconv.Itoa(role))
			col(5, tInteger, truth(n.Online))
			col(6, tGauge, strconv.Itoa(n.Clients))
			col(7, tUnsigned, strconv.FormatUint(n.Applied, 10))
			col(8, tString, n.Addr)
			col(9, tGauge, u(max(n.SeenAgo, 0)))
			col(10, tString, clean(n.Firmware))
		}
		for _, dv := range d.Net.Devices {
			idx, hex, ok := macIndex(dv.MAC)
			if !ok {
				continue
			}
			col := func(c uint32, typ, val string) { add(deviceEntry.Append(c).Append(idx...), typ, val) }
			col(2, tOctet, hex)
			col(3, tString, clean(dv.Name))
			col(4, tInteger, truth(dv.Connected))
			col(5, tString, clean(dv.NodeName))
			col(6, tInteger, strconv.Itoa(dv.Signal))
			col(7, tGauge, strconv.Itoa(dv.Drops1h))
			col(8, tGauge, strconv.Itoa(dv.Drops24))
			col(9, tGauge, strconv.Itoa(dv.Roams24))
			col(10, tGauge, u(int64(d.now().Sub(dv.Last).Seconds())))
			col(11, tInteger, truth(dv.FT))
		}
	}

	sort.Slice(vs, func(i, j int) bool { return vs[i].OID.Compare(vs[j].OID) < 0 })
	return vs
}
