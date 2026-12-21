package platform

import (
	"encoding/binary"
	"net"
	"os"
	"testing"
)

func eth(src string, typ uint16, payload []byte) []byte {
	m, _ := net.ParseMAC(src)
	f := append([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, m...)
	f = binary.BigEndian.AppendUint16(f, typ)
	return append(f, payload...)
}

func arp(sha string, spa string) []byte {
	m, _ := net.ParseMAC(sha)
	a := []byte{0, 1, 8, 0, 6, 4, 0, 1}
	a = append(a, m...)
	a = append(a, net.ParseIP(spa).To4()...)
	a = append(a, 0, 0, 0, 0, 0, 0, 192, 168, 1, 1)
	return a
}

func dhcpRequest(chaddr, reqIP, name string) []byte {
	m, _ := net.ParseMAC(chaddr)
	b := make([]byte, 240)
	b[0], b[1], b[2] = 1, 1, 6
	copy(b[28:], m)
	binary.BigEndian.PutUint32(b[236:], 0x63825363)
	b = append(b, 53, 1, 3)
	b = append(b, 50, 4)
	b = append(b, net.ParseIP(reqIP).To4()...)
	b = append(b, 12, byte(len(name)))
	b = append(b, name...)
	b = append(b, 255)
	udp := make([]byte, 8)
	binary.BigEndian.PutUint16(udp[0:], 68)
	binary.BigEndian.PutUint16(udp[2:], 67)
	binary.BigEndian.PutUint16(udp[4:], uint16(8+len(b)))
	udp = append(udp, b...)
	ip := make([]byte, 20)
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:], uint16(20+len(udp)))
	ip[8], ip[9] = 64, 17
	copy(ip[16:], []byte{255, 255, 255, 255})
	return append(ip, udp...)
}

func TestHostTableLearns(t *testing.T) {
	ht := NewHostTable()
	ht.Observe(eth("aa:bb:cc:00:00:01", 0x0806, arp("aa:bb:cc:00:00:01", "192.168.1.45")))
	if h, ok := ht.Lookup("AA:BB:CC:00:00:01"); !ok || h.IP != "192.168.1.45" {
		t.Fatalf("arp: %+v %v", h, ok)
	}
	// DHCP supplies a name and a newer address.
	ht.Observe(eth("aa:bb:cc:00:00:01", 0x0800, dhcpRequest("aa:bb:cc:00:00:01", "192.168.1.77", "johns-pixel\x00")))
	if h, _ := ht.Lookup("aa:bb:cc:00:00:01"); h.IP != "192.168.1.77" || h.Hostname != "johns-pixel" {
		t.Fatalf("dhcp: %+v", h)
	}
	// A later ARP without a name keeps the name.
	ht.Observe(eth("aa:bb:cc:00:00:01", 0x0806, arp("aa:bb:cc:00:00:01", "192.168.1.78")))
	if h, _ := ht.Lookup("aa:bb:cc:00:00:01"); h.IP != "192.168.1.78" || h.Hostname != "johns-pixel" {
		t.Fatalf("arp after dhcp: %+v", h)
	}
}

func TestHostTableRejects(t *testing.T) {
	ht := NewHostTable()
	// ARP probe (sender 0.0.0.0), sender MAC mismatch, and a DHCP request
	// whose chaddr is someone else are all ignored.
	ht.Observe(eth("aa:bb:cc:00:00:02", 0x0806, arp("aa:bb:cc:00:00:02", "0.0.0.0")))
	ht.Observe(eth("aa:bb:cc:00:00:03", 0x0806, arp("aa:bb:cc:00:00:09", "192.168.1.9")))
	ht.Observe(eth("aa:bb:cc:00:00:04", 0x0800, dhcpRequest("aa:bb:cc:00:00:05", "192.168.1.5", "x")))
	ht.Observe([]byte{1, 2, 3})
	for _, m := range []string{"aa:bb:cc:00:00:02", "aa:bb:cc:00:00:03", "aa:bb:cc:00:00:04", "aa:bb:cc:00:00:09"} {
		if h, ok := ht.Lookup(m); ok {
			t.Fatalf("%s learned %+v", m, h)
		}
	}
	if got := cleanHostname("bad\"name;rm -rf\n"); got != "badnamerm-rf" {
		t.Fatalf("clean: %q", got)
	}
}

func TestParseStationDump(t *testing.T) {
	out := `Station 02:00:00:AA:01:16 (on tr-mesh)
	inactive time:	20 ms
	rx bytes:	1000
	tx bytes:	2000
	signal:  	-73 [-75, -78, -76, -74] dBm
	signal avg:	-69 dBm
	tx bitrate:	864.6 MBit/s 80MHz HE-MCS 4 HE-NSS 4 HE-GI 0 HE-DCM 0
	rx bitrate:	720.6 MBit/s 80MHz HE-MCS 7 HE-NSS 2
	authorized:	yes
	connected time:	3600 seconds
Station 11:22:33:44:55:66 (on phy0-ap0)
	signal:  	-50 dBm
	authorized:	no
`
	s := ParseStationDump(out)
	if len(s) != 2 {
		t.Fatalf("got %d", len(s))
	}
	a, b := s[0], s[1] // sorted by address
	if a.MAC != "02:00:00:aa:01:16" || a.Signal != -69 || a.TxRate != 864.6 || a.RxRate != 720.6 || a.RxBytes != 1000 || a.TxBytes != 2000 || a.Connected != 3600 || a.Inactive != 20 || !a.Authorized {
		t.Fatalf("a: %+v", a)
	}
	if b.Signal != -50 || b.Authorized {
		t.Fatalf("b: %+v", b)
	}
}

func TestParseCPU(t *testing.T) {
	busy, total := parseCPU("cpu  100 0 50 800 50 0 0 0 0 0\ncpu0 1 2 3 4\n")
	if busy != 150 || total != 1000 {
		t.Fatalf("%d %d", busy, total)
	}
}

func TestGatewayMAC(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(dir+"/proc/net", 0o755)
	os.WriteFile(dir+"/proc/net/route", []byte("Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"+
		"br-lan\t00000000\t0101A8C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\n"+
		"br-lan\t0001A8C0\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n"), 0o644)
	os.WriteFile(dir+"/proc/net/arp", []byte("IP address       HW type     Flags       HW address            Mask     Device\n"+
		"192.168.1.45     0x1         0x2         aa:aa:aa:aa:aa:aa     *        br-lan\n"+
		"192.168.1.1      0x1         0x2         4C:5E:0C:00:00:01     *        br-lan\n"), 0o644)
	p := &Platform{Root: dir}
	if got := p.gatewayMAC("br-lan"); got != "4c:5e:0c:00:00:01" {
		t.Fatalf("gateway %q", got)
	}
	// Incomplete ARP entry: unknown, not a wrong answer.
	os.WriteFile(dir+"/proc/net/arp", []byte("IP address       HW type     Flags       HW address            Mask     Device\n"+
		"192.168.1.1      0x1         0x0         00:00:00:00:00:00     *        br-lan\n"), 0o644)
	if got := p.gatewayMAC("br-lan"); got != "" {
		t.Fatalf("incomplete entry gave %q", got)
	}
}
