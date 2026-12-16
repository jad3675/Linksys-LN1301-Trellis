package platform

import (
	"context"
	"net"
	"os"
	"syscall"
	"time"
)

// hostFilter is a classic BPF program accepting ARP frames and IPv4 UDP to
// port 67 (DHCP from a client); everything else stays in the kernel.
//
//	ldh [12]; jeq #0x806, accept
//	jeq #0x800, 0, drop
//	ldb [23]; jeq #17, 0, drop
//	ldh [20]; jset #0x1fff, drop
//	ldxb 4*([14]&0xf); ldh [x+16]; jeq #67, accept, drop
//	accept: ret #1600; drop: ret #0
var hostFilter = []syscall.SockFilter{
	{Code: 0x28, K: 12},                   // 0 ldh [12]
	{Code: 0x15, Jt: 9, Jf: 0, K: 0x0806}, // 1 jeq arp -> 11
	{Code: 0x15, Jt: 0, Jf: 9, K: 0x0800}, // 2 jeq ip else -> 12
	{Code: 0x30, K: 23},                   // 3 ldb [23]
	{Code: 0x15, Jt: 0, Jf: 7, K: 17},     // 4 jeq udp else -> 12
	{Code: 0x28, K: 20},                   // 5 ldh [20]
	{Code: 0x45, Jt: 5, Jf: 0, K: 0x1fff}, // 6 jset fragment -> 12
	{Code: 0xb1, K: 14},                   // 7 ldxb 4*([14]&0xf)
	{Code: 0x48, K: 16},                   // 8 ldh [x+16]
	{Code: 0x15, Jt: 1, Jf: 2, K: 67},     // 9 jeq 67 -> 11 else -> 12
	{Code: 0x06, K: 0},                    // 10 (unused) ret #0
	{Code: 0x06, K: 1600},                 // 11 accept
	{Code: 0x06, K: 0},                    // 12 drop
}

func htons(v uint16) uint16 { return v<<8 | v>>8 }

type tap struct {
	ifindex int
	f       *os.File
}

func openTap(ifname string) (*tap, error) {
	ifc, err := net.InterfaceByName(ifname)
	if err != nil {
		return nil, err
	}
	fd, err := syscall.Socket(syscall.AF_PACKET, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, int(htons(syscall.ETH_P_ALL)))
	if err != nil {
		return nil, err
	}
	// The filter goes on before bind so no unfiltered frame is queued.
	if err := syscall.AttachLsf(fd, hostFilter); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	sa := &syscall.SockaddrLinklayer{Protocol: htons(syscall.ETH_P_ALL), Ifindex: ifc.Index}
	if err := syscall.Bind(fd, sa); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	if err := syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return &tap{ifindex: ifc.Index, f: os.NewFile(uintptr(fd), "tap-"+ifname)}, nil
}

// StartHostLearning listens on the client interfaces returned by ifnames
// (re-evaluated periodically, as interfaces come and go with Wi-Fi reloads)
// and learns client addresses from their ARP and DHCP traffic.
func (p *Platform) StartHostLearning(ctx context.Context, ifnames func() []string, logf func(string, ...any)) {
	if p.hosts == nil {
		p.hosts = NewHostTable()
	}
	taps := map[string]*tap{}
	closeTap := func(name string) {
		if t := taps[name]; t != nil {
			t.f.Close()
			delete(taps, name)
		}
	}
	reconcile := func() {
		want := map[string]bool{}
		for _, n := range ifnames() {
			want[n] = true
		}
		for name, t := range taps {
			ifc, err := net.InterfaceByName(name)
			if !want[name] || err != nil || ifc.Index != t.ifindex {
				closeTap(name)
			}
		}
		for name := range want {
			if taps[name] != nil {
				continue
			}
			t, err := openTap(name)
			if err != nil {
				continue // interface not up yet; next pass
			}
			taps[name] = t
			go p.readTap(t)
		}
	}
	go func() {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		reconcile()
		for {
			select {
			case <-ctx.Done():
				for name := range taps {
					closeTap(name)
				}
				return
			case <-tick.C:
				reconcile()
			}
		}
	}()
}

func (p *Platform) readTap(t *tap) {
	buf := make([]byte, 2048)
	// Frames bridged out towards stations are seen too. That is harmless:
	// Observe only records what a sender says about itself, so a broadcast
	// DHCP request from a client elsewhere still teaches the truth about it.
	for {
		n, err := t.f.Read(buf)
		if err != nil {
			return // closed, or the interface went away
		}
		p.hosts.Observe(buf[:n])
	}
}
