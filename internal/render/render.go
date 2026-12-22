// Package render turns the cluster document plus local hardware facts into a
// uci batch script. It is a pure function of its input so the exact output
// can be tested and diffed; nothing here touches the system.
//
// Trellis owns /etc/config/network and the wifi-iface sections of
// /etc/config/wireless. Sections it does not recognise are removed on every
// apply so stray configuration can never fight the cluster document. The
// wifi-device sections are kept (they carry hardware paths written by
// wifi-detect) and only their tunables are set.
package render

import (
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/uci"
)

// Fixed names. Interface names must stay under IFNAMSIZ (15 characters).
const (
	MeshIfname  = "tr-mesh"
	SetupIfname = "tr-setup"
	BatIface    = "bat0"
	Bridge      = "br-lan"
	mgmtVID     = 1 // internal VID for the untagged LAN when VLANs are in use

	// SetupSSID is the provisioning network. Its passphrase is public by
	// design: it only gates who can attempt a join, which is then
	// authenticated by the adoption window and TLS identities.
	SetupSSID = "trellis-setup"
	SetupKey  = "trellis-setup-v1"

	// MeshMTU leaves room for the batman-adv header so full-size LAN frames
	// cross the mesh without fragmentation.
	MeshMTU = 1536
)

// Input is everything the renderer needs.
type Input struct {
	// Seeking is true for a node with no cluster yet. Cluster is nil then.
	Seeking  bool
	Cluster  *config.Cluster
	SelfID   string
	Hostname string
	// SetupAP adds the provisioning access point (primary, adoption open).
	SetupAP bool
	// RoutingOverride, when set, replaces the document's routing algorithm.
	// A member cut off from the mesh by a routing change it missed uses it
	// to find the others (see the node's routing self-heal).
	RoutingOverride string

	Radios   []platform.Radio
	Ports    []string
	Network  *uci.Config
	Wireless *uci.Config
	System   *uci.Config
	Dropbear *uci.Config
	// Snmpd is nil (or empty) when the snmpd package is not installed.
	Snmpd *uci.Config
}

// AP describes one client access point interface.
type AP struct {
	Ifname string `json:"ifname"`
	SSIDID string `json:"ssid_id"`
	SSID   string `json:"ssid"`
	Radio  string `json:"radio"`
	Band   string `json:"band"`
}

// RadioOut is how a radio was configured.
type RadioOut struct {
	Name    string `json:"name"`
	Band    string `json:"band"`
	Role    string `json:"role"`    // "backhaul", "client" or "shared"
	Channel string `json:"channel"` // a number or "auto"
	Width   int    `json:"width"`
	TxPower int    `json:"tx_power,omitempty"` // dBm cap; 0 = maximum
}

// Output is the batch plus facts the daemon uses for status reporting.
type Output struct {
	Script        string     `json:"-"`
	BackhaulRadio string     `json:"backhaul_radio,omitempty"`
	SharedRadio   bool       `json:"shared_radio,omitempty"`
	APs           []AP       `json:"aps,omitempty"`
	Radios        []RadioOut `json:"radios,omitempty"`
	Warnings      []string   `json:"warnings,omitempty"`
}

type renderer struct {
	in  *Input
	b   uci.Batch
	out Output
}

func (r *renderer) warn(format string, a ...any) {
	r.out.Warnings = append(r.out.Warnings, fmt.Sprintf(format, a...))
}

// Render produces the batch script.
func Render(in *Input) (*Output, error) {
	if in.Seeking == (in.Cluster != nil) {
		return nil, errors.New("exactly one of Seeking or Cluster must be set")
	}
	if len(in.Ports) == 0 {
		return nil, errors.New("no ethernet ports")
	}
	if !config.ValidNodeName(in.Hostname) {
		return nil, fmt.Errorf("invalid hostname %q", in.Hostname)
	}
	r := &renderer{in: in}

	var plan *radioPlan
	if !in.Seeking {
		var err error
		if plan, err = r.planRadios(); err != nil {
			return nil, err
		}
	}
	r.network()
	if err := r.wireless(plan); err != nil {
		return nil, err
	}
	r.system()
	r.snmp()
	script, err := r.b.Script()
	if err != nil {
		return nil, err
	}
	r.out.Script = script
	return &r.out, nil
}

// ---------------------------------------------------------------- network

func (r *renderer) network() {
	in := r.in
	b := &r.b
	// Remove everything except loopback, globals and per-port device
	// sections (boards use those for factory MAC addresses). A MAC set on
	// the old LAN bridge is carried over to ours.
	isPort := map[string]bool{}
	for _, p := range in.Ports {
		isPort[p] = true
	}
	bridgeMAC := ""
	for _, s := range in.Network.Sections {
		if s.Type == "device" && s.Get("name") == Bridge {
			bridgeMAC = s.Get("macaddr")
		}
		if s.Name == "loopback" || s.Type == "globals" ||
			(s.Type == "device" && isPort[s.Get("name")] && s.Get("type") == "" && s.Name != "tr_meshdev") {
			continue
		}
		b.Delete("network", s.Name)
	}

	var vlans []int
	if !in.Seeking {
		vlans = in.Cluster.UsedVLANs()
	}
	ports := append([]string(nil), in.Ports...)
	if !in.Seeking {
		ports = append(ports, BatIface)
	}

	b.Section("network", "tr_bridge", "device")
	b.Set("network", "tr_bridge", "name", Bridge)
	b.Set("network", "tr_bridge", "type", "bridge")
	b.List("network", "tr_bridge", "ports", ports)
	if bridgeMAC != "" {
		b.Set("network", "tr_bridge", "macaddr", bridgeMAC)
	}
	// Multicast snooping across batman-adv interacts badly with its own
	// multicast optimisations; leave flooding to batman.
	b.SetBool("network", "tr_bridge", "igmp_snooping", false)

	lanDev := Bridge
	if len(vlans) > 0 {
		b.SetBool("network", "tr_bridge", "vlan_filtering", true)
		sec := "tr_vlan_mgmt"
		b.Section("network", sec, "bridge-vlan")
		b.Set("network", sec, "device", Bridge)
		b.Set("network", sec, "vlan", strconv.Itoa(mgmtVID))
		b.List("network", sec, "ports", tagPorts(ports, ":u*"))
		for _, v := range vlans {
			sec := fmt.Sprintf("tr_vlan_%d", v)
			b.Section("network", sec, "bridge-vlan")
			b.Set("network", sec, "device", Bridge)
			b.Set("network", sec, "vlan", strconv.Itoa(v))
			b.List("network", sec, "ports", tagPorts(ports, ":t"))

			ifc := fmt.Sprintf("trvlan%d", v)
			b.Section("network", ifc, "interface")
			b.Set("network", ifc, "proto", "none")
			b.Set("network", ifc, "device", fmt.Sprintf("%s.%d", Bridge, v))
			// No link-local address either: nothing on a client VLAN (a
			// guest network, say) should be able to reach the node itself.
			b.SetBool("network", ifc, "ipv6", false)
		}
		lanDev = fmt.Sprintf("%s.%d", Bridge, mgmtVID)
	}

	// The node itself is a DHCP client on the LAN; the upstream router owns
	// addressing. IPv6 link-local is always present and is what Trellis
	// prefers for node-to-node traffic.
	b.Section("network", "lan", "interface")
	b.Set("network", "lan", "device", lanDev)
	b.Set("network", "lan", "proto", "dhcp")
	b.Set("network", "lan", "hostname", in.Hostname)

	if !in.Seeking {
		b.Section("network", BatIface, "interface")
		b.Set("network", BatIface, "proto", "batadv")
		routing := in.Cluster.Backhaul.RoutingName()
		if in.RoutingOverride != "" {
			routing = in.RoutingOverride
		}
		// batman-adv fixes the algorithm when bat0 is created; netifd
		// destroys and recreates bat0 when this option changes.
		b.Set("network", BatIface, "routing_algo", config.KernelAlgo(routing))
		// Several nodes can be wired into the same LAN at once; bridge loop
		// avoidance is what makes that safe.
		b.SetBool("network", BatIface, "bridge_loop_avoidance", true)
		b.SetBool("network", BatIface, "distributed_arp_table", true)
		b.SetBool("network", BatIface, "multicast_mode", true)
		b.SetBool("network", BatIface, "aggregated_ogms", true)
		b.SetBool("network", BatIface, "fragmentation", true)
		b.Set("network", BatIface, "gw_mode", "off")

		b.Section("network", "trmesh", "interface")
		b.Set("network", "trmesh", "proto", "batadv_hardif")
		b.Set("network", "trmesh", "master", BatIface)

		b.Section("network", "tr_meshdev", "device")
		b.Set("network", "tr_meshdev", "name", MeshIfname)
		b.Set("network", "tr_meshdev", "mtu", strconv.Itoa(MeshMTU))
	}

	if in.Seeking || in.SetupAP {
		// Isolated: never bridged to the LAN. Link-local IPv6 only.
		b.Section("network", "trsetup", "interface")
		b.Set("network", "trsetup", "proto", "none")
	}
}

func tagPorts(ports []string, suffix string) []string {
	out := make([]string, len(ports))
	for i, p := range ports {
		out[i] = p + suffix
	}
	return out
}

// txPower is a client radio's transmit power cap, or 0 for maximum. The
// backhaul radio always runs at full power: the mesh needs the reach.
func (r *renderer) txPower(rd *platform.Radio, p *radioPlan) int {
	if rd.Name == p.backhaul.Name {
		return 0
	}
	self, ok := r.in.Cluster.Node(r.in.SelfID)
	if !ok {
		return 0
	}
	v := self.TxPower(rd.Band)
	if v > 0 && rd.MaxPower > 0 && v >= rd.MaxPower {
		return 0 // at or above the maximum is the maximum
	}
	return v
}

// ---------------------------------------------------------------- radios

type radioPlan struct {
	backhaul *platform.Radio
	shared   bool                       // backhaul radio also serves clients
	client   map[string]*platform.Radio // band -> client radio
	channel  map[string]string          // radio name -> channel setting
	width    map[string]int             // radio name -> width
}

func radiosByBand(rs []platform.Radio, band string) []*platform.Radio {
	var out []*platform.Radio
	for i := range rs {
		if rs[i].Band == band {
			out = append(out, &rs[i])
		}
	}
	return out
}

func (r *renderer) planRadios() (*radioPlan, error) {
	c := r.in.Cluster
	self, ok := c.Node(r.in.SelfID)
	if !ok {
		return nil, errors.New("this node is not in the roster")
	}
	p := &radioPlan{client: map[string]*platform.Radio{}, channel: map[string]string{}, width: map[string]int{}}
	five := radiosByBand(r.in.Radios, config.Band5G)
	two := radiosByBand(r.in.Radios, config.Band2G)
	if len(five) == 0 {
		return nil, errors.New("no 5 GHz radio available for the mesh backhaul")
	}

	// Backhaul radio: explicit override, else the 5 GHz radio that can use
	// the backhaul channel and reaches highest (the "5 GHz high" radio on
	// tri-band hardware such as the MX4300).
	if self.BackhaulRadio != "" {
		for _, rd := range five {
			if rd.Name == self.BackhaulRadio {
				p.backhaul = rd
			}
		}
		if p.backhaul == nil {
			r.warn("backhaul radio override %q is not a 5 GHz radio here; choosing automatically", self.BackhaulRadio)
		}
	}
	if p.backhaul == nil {
		cands := five
		var withCh []*platform.Radio
		for _, rd := range five {
			if rd.HasChannel(c.Backhaul.Channel) {
				withCh = append(withCh, rd)
			}
		}
		if len(withCh) > 0 {
			cands = withCh
		} else {
			r.warn("no radio here allows backhaul channel %d", c.Backhaul.Channel)
		}
		sort.SliceStable(cands, func(i, j int) bool {
			if a, b := cands[i].MaxChannel(), cands[j].MaxChannel(); a != b {
				return a > b
			}
			return cands[i].Index > cands[j].Index
		})
		p.backhaul = cands[0]
	}
	if !p.backhaul.HasChannel(c.Backhaul.Channel) {
		r.warn("backhaul channel %d is not usable on %s; the mesh will not come up", c.Backhaul.Channel, p.backhaul.Name)
	}
	p.channel[p.backhaul.Name] = strconv.Itoa(c.Backhaul.Channel)
	p.width[p.backhaul.Name] = c.Backhaul.Width

	// Client 5 GHz radio: the lowest-reaching other 5 GHz radio, or share.
	var others []*platform.Radio
	for _, rd := range five {
		if rd != p.backhaul {
			others = append(others, rd)
		}
	}
	if len(others) == 0 {
		p.shared = true
		p.client[config.Band5G] = p.backhaul
		if ch := pick(self.Channel5G, c.Radios.Channel5G); ch != "auto" && ch != p.channel[p.backhaul.Name] {
			r.warn("5 GHz clients share the backhaul radio here, so they use channel %d, not %s", c.Backhaul.Channel, ch)
		}
	} else {
		sort.SliceStable(others, func(i, j int) bool { return others[i].Index < others[j].Index })
		cr := others[0]
		p.client[config.Band5G] = cr
		p.channel[cr.Name] = r.clientChannel(cr, pick(self.Channel5G, c.Radios.Channel5G))
		p.width[cr.Name] = c.Radios.Width5G
	}
	if len(two) > 0 {
		cr := two[0]
		p.client[config.Band2G] = cr
		p.channel[cr.Name] = r.clientChannel(cr, pick(self.Channel2G, c.Radios.Channel2G))
		p.width[cr.Name] = c.Radios.Width2G
	}
	r.out.BackhaulRadio = p.backhaul.Name
	r.out.SharedRadio = p.shared
	for _, rd := range r.in.Radios {
		ch, ok := p.channel[rd.Name]
		if !ok {
			continue
		}
		role := "client"
		if rd.Name == p.backhaul.Name {
			role = "backhaul"
			if p.shared {
				role = "shared"
			}
		}
		r.out.Radios = append(r.out.Radios, RadioOut{Name: rd.Name, Band: rd.Band, Role: role, Channel: ch, Width: p.width[rd.Name], TxPower: r.txPower(&rd, p)})
	}
	return p, nil
}

func pick(override, def string) string {
	if override != "" {
		return override
	}
	return def
}

func (r *renderer) clientChannel(rd *platform.Radio, ch string) string {
	if ch == "auto" {
		return ch
	}
	n, err := strconv.Atoi(ch)
	if err != nil || !rd.HasChannel(n) {
		r.warn("channel %s is not usable on %s; using auto", ch, rd.Name)
		return "auto"
	}
	return ch
}

func htmode(rd *platform.Radio, width int) string {
	if rd.HTFamily == "NOHT" || rd.HTFamily == "" {
		return "NOHT"
	}
	if rd.MaxWidth > 0 && width > rd.MaxWidth {
		width = rd.MaxWidth
	}
	if rd.HTFamily == "HT" && width > 40 {
		width = 40
	}
	return rd.HTFamily + strconv.Itoa(width)
}

// ---------------------------------------------------------------- wireless

func encryption(sec string) string {
	switch sec {
	case config.SecWPA3:
		return "sae"
	case config.SecWPA2WPA3:
		return "sae-mixed"
	case config.SecWPA2:
		return "psk2+ccmp"
	default:
		return "none"
	}
}

func (r *renderer) wireless(plan *radioPlan) error {
	in := r.in
	b := &r.b
	for _, s := range in.Wireless.ByType("wifi-iface") {
		b.Delete("wireless", s.Name)
	}
	// Also drop any non-radio, non-iface section (e.g. wifi-vlan, wifi-station).
	for _, s := range in.Wireless.Sections {
		if s.Type != "wifi-device" && s.Type != "wifi-iface" {
			b.Delete("wireless", s.Name)
		}
	}

	twoG := radiosByBand(in.Radios, config.Band2G)
	var setupRadio *platform.Radio
	if len(twoG) > 0 {
		setupRadio = twoG[0]
	} else if len(in.Radios) > 0 {
		setupRadio = &in.Radios[0]
	}

	// Radio tunables.
	for i := range in.Radios {
		rd := &in.Radios[i]
		sec := rd.Name
		if in.Wireless.Find(sec) == nil {
			continue
		}
		b.SetBool("wireless", sec, "disabled", false)
		// Rates: on 2.4 GHz, the 802.11b compatibility setting picks them
		// through OpenWrt's legacy_rates and cell_density (see
		// legacyRates); 5 GHz has no 802.11b and keeps the defaults.
		legacy, density := "0", "0"
		if rd.Band == config.Band2G {
			mode := config.Legacy11bCCK // seeking: no cluster yet, the default
			if in.Cluster != nil {
				mode = in.Cluster.Radios.Legacy2G
			}
			legacy, density = legacyRates(mode)
		}
		b.Set("wireless", sec, "legacy_rates", legacy)
		b.Set("wireless", sec, "cell_density", density)
		if in.Seeking {
			b.Set("wireless", sec, "channel", "auto")
			b.Set("wireless", sec, "htmode", htmode(rd, 20))
			continue
		}
		b.Set("wireless", sec, "country", in.Cluster.Country)
		ch, ok := plan.channel[sec]
		if !ok {
			// A radio Trellis has no use for (a 6 GHz radio, a third 5 GHz
			// radio): turn it off rather than leave it misconfigured.
			b.SetBool("wireless", sec, "disabled", true)
			continue
		}
		b.Set("wireless", sec, "channel", ch)
		b.Set("wireless", sec, "htmode", htmode(rd, plan.width[sec]))
		if p := r.txPower(rd, plan); p > 0 {
			b.Set("wireless", sec, "txpower", strconv.Itoa(p))
		}
	}

	if in.Seeking {
		if setupRadio == nil {
			return errors.New("no radio for the setup network")
		}
		r.iface("tr_setup", setupRadio.Name, "sta", SetupIfname, "trsetup")
		b.Set("wireless", "tr_setup", "ssid", SetupSSID)
		b.Set("wireless", "tr_setup", "encryption", "sae")
		b.Set("wireless", "tr_setup", "key", SetupKey)
		return nil
	}

	c := in.Cluster
	// Mesh point.
	r.iface("tr_mesh", plan.backhaul.Name, "mesh", MeshIfname, "trmesh")
	b.Set("wireless", "tr_mesh", "mesh_id", c.Backhaul.MeshID)
	b.Set("wireless", "tr_mesh", "encryption", "sae")
	b.Set("wireless", "tr_mesh", "key", c.Backhaul.Key)
	// batman-adv does the routing; 802.11s only provides links.
	b.SetBool("wireless", "tr_mesh", "mesh_fwding", false)
	b.Set("wireless", "tr_mesh", "mesh_rssi_threshold", "0")

	// Client APs in SSID order, then band order, so ifnames are stable.
	for _, s := range c.SSIDs {
		if s.Disabled {
			continue
		}
		bands := append([]string(nil), s.Bands...)
		sort.Strings(bands)
		for _, band := range bands {
			rd := plan.client[band]
			if rd == nil {
				r.warn("SSID %q wants %s but this node has no such radio", s.Name, band)
				continue
			}
			ifname := fmt.Sprintf("tr-%s-%d", s.ID, rd.Index)
			sec := fmt.Sprintf("tr_ap_%s_%d", s.ID, rd.Index)
			network := "lan"
			if s.VLAN != 0 {
				network = fmt.Sprintf("trvlan%d", s.VLAN)
			}
			r.iface(sec, rd.Name, "ap", ifname, network)
			b.Set("wireless", sec, "ssid", s.Name)
			b.Set("wireless", sec, "encryption", encryption(s.Security))
			if s.Security != config.SecOpen {
				b.Set("wireless", sec, "key", s.Key)
			}
			b.SetBool("wireless", sec, "hidden", s.Hidden)
			b.SetBool("wireless", sec, "isolate", s.Isolate)
			if c.Roaming {
				b.SetBool("wireless", sec, "ieee80211k", true)
				b.SetBool("wireless", sec, "bss_transition", true)
				if s.Security != config.SecOpen && !s.NoFastRoaming {
					b.SetBool("wireless", sec, "ieee80211r", true)
					b.Set("wireless", sec, "mobility_domain", c.MobilityDomain(s.ID))
					b.SetBool("wireless", sec, "ft_over_ds", false)
				}
			}
			r.out.APs = append(r.out.APs, AP{Ifname: ifname, SSIDID: s.ID, SSID: s.Name, Radio: rd.Name, Band: band})
		}
	}

	if in.SetupAP {
		if setupRadio == nil {
			return errors.New("no radio for the setup network")
		}
		r.iface("tr_setup", setupRadio.Name, "ap", SetupIfname, "trsetup")
		b.Set("wireless", "tr_setup", "ssid", SetupSSID)
		b.Set("wireless", "tr_setup", "encryption", "sae")
		b.Set("wireless", "tr_setup", "key", SetupKey)
	}
	return nil
}

func (r *renderer) iface(sec, device, mode, ifname, network string) {
	b := &r.b
	b.Section("wireless", sec, "wifi-iface")
	b.Set("wireless", sec, "device", device)
	b.Set("wireless", sec, "mode", mode)
	b.Set("wireless", sec, "ifname", ifname)
	b.Set("wireless", sec, "network", network)
}

// ---------------------------------------------------------------- system

// LogSizeKiB is the syslog ring buffer size Trellis sets on every node.
const LogSizeKiB = "1024"

func (r *renderer) system() {
	in := r.in
	b := &r.b
	if in.System != nil {
		if sys := in.System.ByType("system"); len(sys) > 0 {
			b.Set("system", sys[0].Name, "hostname", in.Hostname)
			// The syslog ring buffer is the only log a node keeps. The stock
			// 64 KiB holds little on a busy node; 1 MiB of 512 MiB RAM gives
			// a diagnostic bundle enough history to be useful.
			b.Set("system", sys[0].Name, "log_size", LogSizeKiB)
		}
	}
	// Once a node belongs to a cluster, SSH is key-only. Keys come from the
	// cluster document and are written to /etc/dropbear/authorized_keys.
	if !in.Seeking && in.Dropbear != nil {
		for _, s := range in.Dropbear.ByType("dropbear") {
			b.Set("dropbear", s.Name, "PasswordAuth", "off")
			b.Set("dropbear", s.Name, "RootPasswordAuth", "off")
		}
	}
}

// legacyRates maps the 802.11b compatibility setting to OpenWrt's radio
// options. With legacy_rates off, OpenWrt offers only OFDM rates on 2.4
// GHz and beacons at 6 Mbps. With it on, cell_density 0 leaves hostapd's
// default rate list (1 to 54 Mbps, beacons at 1), and cell_density 1
// offers 5.5 and 11 Mbps CCK plus OFDM, with 5.5 and 11 as basic rates.
func legacyRates(mode string) (legacy, density string) {
	switch mode {
	case config.Legacy11bOff:
		return "0", "0"
	case config.Legacy11bFull:
		return "1", "0"
	}
	return "1", "1"
}
