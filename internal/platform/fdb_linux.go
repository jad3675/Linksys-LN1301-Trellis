package platform

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"syscall"
	"unsafe"
)

// FDBEntry is a MAC address the bridge learned on one of its ports.
type FDBEntry struct {
	MAC  string `json:"mac"`
	Port string `json:"port"`
	VLAN int    `json:"vlan,omitempty"`
	Age  int    `json:"age"` // seconds since the bridge last saw the address
}

const (
	ndaLLAddr    = 2
	ndaCacheInfo = 3
	ndaVLAN      = 5
	ndaMaster    = 9
	ntfSelf      = 0x02
	nudPermanent = 0x80
	userHZ       = 100 // clock_t ticks per second in nda_cacheinfo
)

// ndmsg is struct ndmsg from <linux/neighbour.h>.
type ndmsg struct {
	Family  uint8
	_       uint8
	_       uint16
	Ifindex int32
	State   uint16
	Flags   uint8
	Type    uint8
}

// parseFDB decodes RTM_NEWNEIGH messages of an AF_BRIDGE dump. Only
// addresses the software bridge learned are kept: they carry NDA_MASTER
// pointing at the bridge. Permanent entries (the bridge's and its ports'
// own addresses) and device-level (NTF_SELF) entries are skipped.
func parseFDB(msgs []syscall.NetlinkMessage, bridge int, names map[int]string) []FDBEntry {
	var out []FDBEntry
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWNEIGH || len(m.Data) < int(unsafe.Sizeof(ndmsg{})) {
			continue
		}
		var nd ndmsg
		nd.Family = m.Data[0]
		nd.Ifindex = int32(binary.LittleEndian.Uint32(m.Data[4:8]))
		nd.State = binary.LittleEndian.Uint16(m.Data[8:10])
		nd.Flags = m.Data[10]
		if nd.Family != syscall.AF_BRIDGE || nd.Flags&ntfSelf != 0 || nd.State&nudPermanent != 0 {
			continue
		}
		e := FDBEntry{Port: names[int(nd.Ifindex)]}
		master := 0
		for b := m.Data[12:]; len(b) >= 4; {
			l := int(binary.LittleEndian.Uint16(b[0:2]))
			t := binary.LittleEndian.Uint16(b[2:4]) & 0x3fff
			if l < 4 || l > len(b) {
				break
			}
			v := b[4:l]
			switch t {
			case ndaLLAddr:
				if len(v) == 6 {
					e.MAC = net.HardwareAddr(v).String()
				}
			case ndaVLAN:
				if len(v) >= 2 {
					e.VLAN = int(binary.LittleEndian.Uint16(v))
				}
			case ndaMaster:
				if len(v) >= 4 {
					master = int(binary.LittleEndian.Uint32(v))
				}
			case ndaCacheInfo:
				if len(v) >= 12 { // confirmed, used, updated
					e.Age = int(binary.LittleEndian.Uint32(v[8:12]) / userHZ)
				}
			}
			adv := (l + 3) &^ 3
			if adv > len(b) {
				break
			}
			b = b[adv:]
		}
		if e.MAC == "" || e.Port == "" || master == 0 || (bridge != 0 && master != bridge) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// BridgeFDB dumps the forwarding database of the named bridge.
func BridgeFDB(bridge string) ([]FDBEntry, error) {
	br, err := net.InterfaceByName(bridge)
	if err != nil {
		return nil, err
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	names := map[int]string{}
	for _, i := range ifs {
		names[i.Index] = i.Name
	}
	msgs, err := dumpNeigh(syscall.AF_BRIDGE)
	if err != nil {
		return nil, fmt.Errorf("fdb dump: %w", err)
	}
	return parseFDB(msgs, br.Index, names), nil
}

// gatewayMAC returns the MAC of br-lan's default gateway from the kernel's
// route and ARP tables, or "" if not known yet.
func (p *Platform) gatewayMAC(dev string) string {
	b, err := p.readFile("proc/net/route")
	if err != nil {
		return ""
	}
	gw := ""
	for _, line := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 3 || f[0] != dev || f[1] != "00000000" {
			continue
		}
		var x uint32
		if _, err := fmt.Sscanf(f[2], "%x", &x); err == nil && x != 0 {
			ip := make(net.IP, 4)
			binary.LittleEndian.PutUint32(ip, x)
			gw = ip.String()
		}
	}
	if gw == "" {
		return ""
	}
	if b, err = p.readFile("proc/net/arp"); err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(line)
		// IP address, HW type, Flags, HW address, Mask, Device
		if len(f) >= 6 && f[0] == gw && f[5] == dev && f[2] != "0x0" && f[3] != "00:00:00:00:00:00" {
			return strings.ToLower(f[3])
		}
	}
	return ""
}

// dumpNeigh sends RTM_GETNEIGH with a full ndmsg header. (syscall.NetlinkRIB
// sends the legacy one-byte rtgenmsg, which current kernels refuse for
// AF_BRIDGE.)
func dumpNeigh(family uint8) ([]syscall.NetlinkMessage, error) {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_ROUTE)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return nil, err
	}
	tv := syscall.Timeval{Sec: 2}
	_ = syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)
	req := make([]byte, syscall.NLMSG_HDRLEN+12)
	binary.LittleEndian.PutUint32(req[0:4], uint32(len(req)))
	binary.LittleEndian.PutUint16(req[4:6], syscall.RTM_GETNEIGH)
	binary.LittleEndian.PutUint16(req[6:8], syscall.NLM_F_REQUEST|syscall.NLM_F_DUMP)
	binary.LittleEndian.PutUint32(req[8:12], 1) // seq
	req[syscall.NLMSG_HDRLEN] = family
	if err := syscall.Sendto(fd, req, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return nil, err
	}
	var out []syscall.NetlinkMessage
	buf := make([]byte, 1<<16)
	for {
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil {
			return nil, err
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			switch m.Header.Type {
			case syscall.NLMSG_DONE:
				return out, nil
			case syscall.NLMSG_ERROR:
				if len(m.Data) >= 4 {
					if e := int32(binary.LittleEndian.Uint32(m.Data[0:4])); e != 0 {
						return nil, syscall.Errno(-e)
					}
				}
				return out, nil
			}
			// Copy: buf is reused for the next read.
			out = append(out, syscall.NetlinkMessage{Header: m.Header, Data: append([]byte(nil), m.Data...)})
		}
	}
}
