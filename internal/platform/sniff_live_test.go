package platform

import (
	"encoding/binary"
	"net"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestTapFilterLive runs the BPF filter in the kernel against a veth pair.
// It needs root and its own network namespace:
//
//	TRELLIS_LIVE=1 unshare -n go test -run TapFilterLive ./internal/platform
func TestTapFilterLive(t *testing.T) {
	if os.Getenv("TRELLIS_LIVE") == "" {
		t.Skip("set TRELLIS_LIVE=1 and run under unshare -n")
	}
	for _, c := range [][]string{
		{"ip", "link", "add", "tA", "type", "veth", "peer", "name", "tB"},
		{"ip", "link", "set", "tA", "up"}, {"ip", "link", "set", "tB", "up"},
	} {
		if out, err := exec.Command(c[0], c[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", c, out)
		}
	}
	tp, err := openTap("tA")
	if err != nil {
		t.Fatal(err)
	}
	defer tp.f.Close()

	ifc, _ := net.InterfaceByName("tB")
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(syscall.ETH_P_ALL)))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	sa := &syscall.SockaddrLinklayer{Ifindex: ifc.Index, Halen: 6, Addr: [8]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}}
	send := func(f []byte) {
		if err := syscall.Sendto(fd, f, 0, sa); err != nil {
			t.Fatal(err)
		}
	}
	mac := "aa:bb:cc:00:00:01"
	dhcp := dhcpRequest(mac, "192.168.1.77", "pixel")
	dns := append([]byte(nil), dhcp...)
	binary.BigEndian.PutUint16(dns[22:], 53) // dport 53
	frag := append([]byte(nil), dhcp...)
	binary.BigEndian.PutUint16(frag[6:], 0x2001) // more fragments, offset 8
	tcp := append([]byte(nil), dhcp...)
	tcp[9] = 6
	withOpts := append([]byte{0x46}, dhcp[1:20]...) // IHL 6
	withOpts = append(withOpts, 1, 1, 1, 1)
	withOpts = append(withOpts, dhcp[20:]...)

	send(eth(mac, 0x0800, dns))  // dropped: not port 67
	send(eth(mac, 0x0800, frag)) // dropped: fragment
	send(eth(mac, 0x0800, tcp))  // dropped: TCP
	send(eth(mac, 0x86dd, dhcp)) // dropped: not IPv4
	send(eth(mac, 0x0806, arp(mac, "192.168.1.45")))
	send(eth(mac, 0x0800, withOpts)) // accepted: IP options shift the UDP header
	send(eth(mac, 0x0800, dhcp))

	var got []uint16
	buf := make([]byte, 2048)
	tp.f.SetReadDeadline(time.Now().Add(time.Second))
	for {
		_, err := tp.f.Read(buf)
		if err != nil {
			break
		}
		typ := binary.BigEndian.Uint16(buf[12:14])
		if typ == 0x0800 {
			typ = uint16(buf[14] & 0x0f) // record the IHL to tell them apart
		}
		got = append(got, typ)
	}
	want := []uint16{0x0806, 6, 5}
	if len(got) != len(want) {
		t.Fatalf("got %x want %x", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %x want %x", got, want)
		}
	}
}
