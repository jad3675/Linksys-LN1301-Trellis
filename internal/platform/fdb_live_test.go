package platform

import (
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestFDBLive learns addresses on a real bridge and reads them back:
//
//	TRELLIS_LIVE=1 unshare -n go test -run FDBLive ./internal/platform
func TestFDBLive(t *testing.T) {
	if os.Getenv("TRELLIS_LIVE") == "" {
		t.Skip("set TRELLIS_LIVE=1 and run under unshare -n")
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", args, out)
		}
	}
	run("ip", "link", "add", "brx", "type", "bridge")
	run("ip", "link", "add", "pA", "type", "veth", "peer", "name", "hA")
	run("ip", "link", "add", "pB", "type", "veth", "peer", "name", "hB")
	run("ip", "link", "set", "pA", "master", "brx")
	run("ip", "link", "set", "pB", "master", "brx")
	for _, i := range []string{"brx", "pA", "pB", "hA", "hB"} {
		run("ip", "link", "set", i, "up")
	}
	run("ip", "link", "set", "hA", "address", "aa:bb:cc:00:00:0a")
	run("ip", "link", "set", "hB", "address", "aa:bb:cc:00:00:0b")
	time.Sleep(1500 * time.Millisecond) // ports reach forwarding
	// Send one frame from each host side so the bridge learns them.
	for _, h := range []string{"hA", "hB"} {
		ifc, _ := netIf(h)
		fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW, int(htons(syscall.ETH_P_ALL)))
		if err != nil {
			t.Fatal(err)
		}
		mac, _ := hw(h)
		frame := append([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, mac...)
		frame = append(frame, 0x88, 0xb5)
		frame = append(frame, make([]byte, 46)...)
		sa := &syscall.SockaddrLinklayer{Ifindex: ifc, Halen: 6}
		if err := syscall.Sendto(fd, frame, 0, sa); err != nil {
			t.Fatal(err)
		}
		syscall.Close(fd)
	}
	time.Sleep(200 * time.Millisecond)
	es, err := BridgeFDB("brx")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range es {
		got[e.MAC] = e.Port
		if e.Age > 5 {
			t.Errorf("age %d for a fresh entry", e.Age)
		}
	}
	if got["aa:bb:cc:00:00:0a"] != "pA" || got["aa:bb:cc:00:00:0b"] != "pB" {
		t.Fatalf("fdb %+v", es)
	}
	for m := range got {
		if strings.HasPrefix(m, "aa:bb:cc") {
			continue
		}
		t.Errorf("unexpected learned entry %s (permanent entries must be skipped)", m)
	}
}

func netIf(name string) (int, error) {
	i, err := netInterfaceByName(name)
	if err != nil {
		return 0, err
	}
	return i.Index, nil
}

func hw(name string) ([]byte, error) {
	i, err := netInterfaceByName(name)
	if err != nil {
		return nil, err
	}
	return i.HardwareAddr, nil
}

var netInterfaceByName = net.InterfaceByName
