package diag

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"syscall"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// ICMP protocol numbers, as icmp.ParseMessage wants them.
const (
	protoICMP   = 1
	protoICMPv6 = 58
)

// Kinds of replies a probe can get.
const (
	kindEcho     = iota // echo reply: the destination answered
	kindExceeded        // time exceeded: a router on the way
	kindUnreach         // destination unreachable (or packet too big)
)

type reply struct {
	kind int
	from net.IP
	seq  int
	ttl  int // of the reply as received; 0 if unknown
	code int
	mtu  int // fragmentation needed / packet too big
	at   time.Time
}

// icmpConn is a raw ICMP socket (the daemon runs as root) that sends echo
// requests with one identifier and reads every ICMP message the host
// receives, keeping those about its own probes.
type icmpConn struct {
	v6  bool
	c   net.PacketConn
	p4  *ipv4.PacketConn
	p6  *ipv6.PacketConn
	id  int
	buf []byte
}

// openICMP opens a raw socket for the address family of dst. With df set,
// IPv4 packets carry Don't Fragment and IPv6 ones are not fragmented
// locally either, so oversized probes find the path MTU.
func openICMP(dst net.IP, df bool) (*icmpConn, error) {
	v6 := dst.To4() == nil
	network, laddr := "ip4:icmp", "0.0.0.0"
	if v6 {
		network, laddr = "ip6:ipv6-icmp", "::"
	}
	c, err := net.ListenPacket(network, laddr)
	if err != nil {
		if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EPERM) {
			return nil, fmt.Errorf("opening an ICMP socket needs root: %w", err)
		}
		return nil, err
	}
	ic := &icmpConn{v6: v6, c: c, id: rand.IntN(0xffff) + 1, buf: make([]byte, 2048)}
	if v6 {
		ic.p6 = ipv6.NewPacketConn(c)
		_ = ic.p6.SetControlMessage(ipv6.FlagHopLimit, true)
		// Only echo replies, time exceeded, unreachable and too big.
		var f ipv6.ICMPFilter
		f.SetAll(true)
		for _, t := range []ipv6.ICMPType{ipv6.ICMPTypeEchoReply, ipv6.ICMPTypeTimeExceeded, ipv6.ICMPTypeDestinationUnreachable, ipv6.ICMPTypePacketTooBig} {
			f.Accept(t)
		}
		_ = ic.p6.SetICMPFilter(&f)
	} else {
		ic.p4 = ipv4.NewPacketConn(c)
		_ = ic.p4.SetControlMessage(ipv4.FlagTTL, true)
	}
	if df {
		if err := setDontFragment(c, v6); err != nil {
			c.Close()
			return nil, fmt.Errorf("setting don't fragment: %w", err)
		}
	}
	return ic, nil
}

func (ic *icmpConn) Close() error { return ic.c.Close() }

// send sends one echo request with size payload bytes. ttl 0 keeps the
// system default.
func (ic *icmpConn) send(dst net.IP, seq, ttl, size int) error {
	var typ icmp.Type = ipv4.ICMPTypeEcho
	if ic.v6 {
		typ = ipv6.ICMPTypeEchoRequest
	}
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte(i)
	}
	b, err := (&icmp.Message{Type: typ, Body: &icmp.Echo{ID: ic.id, Seq: seq, Data: payload}}).Marshal(nil)
	if err != nil {
		return err
	}
	if ttl > 0 {
		if ic.v6 {
			err = ic.p6.SetHopLimit(ttl)
		} else {
			err = ic.p4.SetTTL(ttl)
		}
		if err != nil {
			return err
		}
	}
	_, err = ic.c.WriteTo(b, &net.IPAddr{IP: dst})
	return err
}

// recv returns the next message about one of this socket's probes, or a
// timeout error at the deadline.
func (ic *icmpConn) recv(deadline time.Time) (*reply, error) {
	if err := ic.c.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	for {
		var (
			n    int
			from net.Addr
			ttl  int
			err  error
		)
		if ic.v6 {
			var cm *ipv6.ControlMessage
			n, cm, from, err = ic.p6.ReadFrom(ic.buf)
			if cm != nil {
				ttl = cm.HopLimit
			}
		} else {
			var cm *ipv4.ControlMessage
			n, cm, from, err = ic.p4.ReadFrom(ic.buf)
			if cm != nil {
				ttl = cm.TTL
			}
		}
		if err != nil {
			return nil, err
		}
		if r := ic.parse(ic.buf[:n], from); r != nil {
			r.ttl, r.at = ttl, time.Now()
			return r, nil
		}
	}
}

// parse keeps echo replies with this socket's identifier, and errors
// whose quoted original packet is one of this socket's probes.
func (ic *icmpConn) parse(b []byte, from net.Addr) *reply {
	proto := protoICMP
	if ic.v6 {
		proto = protoICMPv6
	}
	m, err := icmp.ParseMessage(proto, b)
	if err != nil {
		return nil
	}
	ip := addrIP(from)
	switch body := m.Body.(type) {
	case *icmp.Echo:
		if (m.Type == ipv4.ICMPTypeEchoReply || m.Type == ipv6.ICMPTypeEchoReply) && body.ID == ic.id {
			return &reply{kind: kindEcho, from: ip, seq: body.Seq}
		}
	case *icmp.TimeExceeded:
		if id, seq, ok := quotedEcho(body.Data, ic.v6); ok && id == ic.id {
			return &reply{kind: kindExceeded, from: ip, seq: seq}
		}
	case *icmp.DstUnreach:
		if id, seq, ok := quotedEcho(body.Data, ic.v6); ok && id == ic.id {
			r := &reply{kind: kindUnreach, from: ip, seq: seq, code: m.Code}
			if !ic.v6 && m.Code == 4 && len(b) >= 8 { // fragmentation needed: next-hop MTU
				r.mtu = int(binary.BigEndian.Uint16(b[6:8]))
			}
			return r
		}
	case *icmp.PacketTooBig:
		if id, seq, ok := quotedEcho(body.Data, ic.v6); ok && id == ic.id {
			return &reply{kind: kindUnreach, from: ip, seq: seq, mtu: body.MTU, code: -1}
		}
	}
	return nil
}

// quotedEcho finds the identifier and sequence number of the echo request
// an ICMP error quotes: the original IP header, then its first 8 bytes.
func quotedEcho(data []byte, v6 bool) (id, seq int, ok bool) {
	hl := 40
	if !v6 {
		if len(data) < 20 || data[0]>>4 != 4 {
			return 0, 0, false
		}
		hl = int(data[0]&0x0f) * 4
	}
	if len(data) < hl+8 {
		return 0, 0, false
	}
	e := data[hl:]
	want := byte(ipv4.ICMPTypeEcho)
	if v6 {
		want = byte(ipv6.ICMPTypeEchoRequest)
	}
	if e[0] != want {
		return 0, 0, false
	}
	return int(binary.BigEndian.Uint16(e[4:6])), int(binary.BigEndian.Uint16(e[6:8])), true
}

func addrIP(a net.Addr) net.IP {
	switch v := a.(type) {
	case *net.IPAddr:
		return v.IP
	case *net.UDPAddr:
		return v.IP
	}
	return nil
}

// unreachText describes an ICMP destination unreachable.
func unreachText(r *reply, v6 bool) string {
	if r.mtu > 0 || r.code == -1 {
		return fmt.Sprintf("packet too big: the path MTU is %d", r.mtu)
	}
	if v6 {
		switch r.code {
		case 0:
			return "no route to destination"
		case 1:
			return "communication administratively prohibited"
		case 3:
			return "address unreachable"
		case 4:
			return "port unreachable"
		}
	} else {
		switch r.code {
		case 0:
			return "network unreachable"
		case 1:
			return "host unreachable"
		case 3:
			return "port unreachable"
		case 9, 10, 13:
			return "communication administratively prohibited"
		}
	}
	return fmt.Sprintf("destination unreachable (code %d)", r.code)
}
