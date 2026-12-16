package platform

import (
	"encoding/binary"
	"net"
	"strings"
	"sync"
	"time"
)

// Host is what has been learned about a client from its own traffic.
type Host struct {
	IP       string
	Hostname string
	Seen     time.Time
}

// HostTable maps client MACs to learned addresses. Entries expire after a
// day without traffic.
type HostTable struct {
	mu  sync.Mutex
	m   map[string]Host
	now func() time.Time
}

// NewHostTable returns an empty table.
func NewHostTable() *HostTable {
	return &HostTable{m: map[string]Host{}, now: time.Now}
}

const hostTTL = 24 * time.Hour

// Lookup returns the entry for mac.
func (t *HostTable) Lookup(mac string) (Host, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	h, ok := t.m[strings.ToLower(mac)]
	if ok && t.now().Sub(h.Seen) > hostTTL {
		delete(t.m, strings.ToLower(mac))
		return Host{}, false
	}
	return h, ok
}

func (t *HostTable) learn(mac, ip, hostname string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	h := t.m[mac]
	if ip != "" {
		h.IP = ip
	}
	if hostname != "" {
		h.Hostname = hostname
	}
	h.Seen = t.now()
	t.m[mac] = h
	if len(t.m) > 4096 { // bound memory on a busy guest network
		for k, v := range t.m {
			if t.now().Sub(v.Seen) > time.Hour {
				delete(t.m, k)
			}
		}
	}
}

// Observe inspects one Ethernet frame received from a client and learns its
// IPv4 address (ARP sender, DHCP requested address) and hostname (DHCP
// option 12). Frames that do not parse cleanly are ignored.
func (t *HostTable) Observe(frame []byte) {
	if len(frame) < 14 {
		return
	}
	src := net.HardwareAddr(frame[6:12])
	if src[0]&1 != 0 {
		return // multicast source: not a station
	}
	mac := strings.ToLower(src.String())
	switch binary.BigEndian.Uint16(frame[12:14]) {
	case 0x0806:
		t.observeARP(mac, frame[14:])
	case 0x0800:
		t.observeDHCP(mac, frame[14:])
	}
}

func (t *HostTable) observeARP(mac string, a []byte) {
	// Ethernet/IPv4 ARP: htype 1, ptype 0x0800, hlen 6, plen 4.
	if len(a) < 28 || binary.BigEndian.Uint16(a[0:2]) != 1 || binary.BigEndian.Uint16(a[2:4]) != 0x0800 || a[4] != 6 || a[5] != 4 {
		return
	}
	if !strings.EqualFold(net.HardwareAddr(a[8:14]).String(), mac) {
		return // proxied or spoofed: only trust a station speaking for itself
	}
	ip := net.IP(a[14:18])
	if !usableIP(ip) {
		return // 0.0.0.0 probes, link-local etc.
	}
	t.learn(mac, ip.String(), "")
}

func (t *HostTable) observeDHCP(mac string, ip []byte) {
	if len(ip) < 20 || ip[0]>>4 != 4 || ip[9] != 17 {
		return
	}
	ihl := int(ip[0]&0x0f) * 4
	if ihl < 20 || len(ip) < ihl+8 || binary.BigEndian.Uint16(ip[6:8])&0x1fff != 0 {
		return
	}
	udp := ip[ihl:]
	if binary.BigEndian.Uint16(udp[2:4]) != 67 {
		return
	}
	d := udp[8:]
	// BOOTP header is 236 bytes, then the magic cookie.
	if len(d) < 240 || d[0] != 1 || d[1] != 1 || d[2] != 6 || binary.BigEndian.Uint32(d[236:240]) != 0x63825363 {
		return
	}
	if !strings.EqualFold(net.HardwareAddr(d[28:34]).String(), mac) {
		return
	}
	var addr, name string
	if ci := net.IP(d[12:16]); usableIP(ci) {
		addr = ci.String()
	}
	for o := d[240:]; len(o) > 0; {
		code := o[0]
		if code == 255 {
			break
		}
		if code == 0 {
			o = o[1:]
			continue
		}
		if len(o) < 2 || len(o) < 2+int(o[1]) {
			break
		}
		v := o[2 : 2+int(o[1])]
		switch code {
		case 50: // requested address
			if len(v) == 4 && usableIP(net.IP(v)) {
				addr = net.IP(v).String()
			}
		case 12: // host name
			name = cleanHostname(string(v))
		}
		o = o[2+int(o[1]):]
	}
	if addr != "" || name != "" {
		t.learn(mac, addr, name)
	}
}

func usableIP(ip net.IP) bool {
	return ip.To4() != nil && !ip.IsUnspecified() && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() && !ip.IsMulticast() && !ip.Equal(net.IPv4bcast)
}

// cleanHostname keeps a client-supplied name printable and bounded; it ends
// up in the UI and in SNMP strings.
func cleanHostname(s string) string {
	s = strings.TrimRight(s, "\x00")
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= 63 {
			break
		}
		if r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// LookupHost returns what was learned about mac, if host learning runs.
func (p *Platform) LookupHost(mac string) (Host, bool) {
	if p.hosts == nil {
		return Host{}, false
	}
	return p.hosts.Lookup(mac)
}
