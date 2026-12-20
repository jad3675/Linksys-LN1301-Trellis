package diag

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

type lines struct {
	mu sync.Mutex
	l  []string
}

func (l *lines) emit(s string) { l.mu.Lock(); l.l = append(l.l, s); l.mu.Unlock() }
func (l *lines) all() string   { l.mu.Lock(); defer l.mu.Unlock(); return strings.Join(l.l, "\n") }

func TestValidation(t *testing.T) {
	for _, ok := range []string{"1.1.1.1", "2606:4700::1111", "example.com", "example.com.", "a-b.c0", "localhost"} {
		if err := ValidHost(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-c", "-rf.example", "a b", "a;b", "$(reboot)", "a..b", "x_y.com", strings.Repeat("a", 64) + ".com", "foo-.com"} {
		if ValidHost(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if ValidMAC("02:00:00:00:00:0a") != nil || ValidMAC("02-00-00-00-00-0a") == nil || ValidMAC("-c") == nil {
		t.Error("MAC validation")
	}
	o := PingOpts{Count: 101}
	if o.Check() == nil {
		t.Error("count over the cap accepted")
	}
	o = PingOpts{Interval: 50 * time.Millisecond}
	if o.Check() == nil {
		t.Error("flood interval accepted")
	}
	o = PingOpts{Size: 9000}
	if o.Check() == nil {
		t.Error("jumbo size accepted")
	}
	tr := TraceOpts{Rounds: 50}
	if tr.Check() == nil {
		t.Error("too many rounds accepted")
	}
}

func needRaw(t *testing.T) {
	c, err := net.ListenPacket("ip4:icmp", "127.0.0.1")
	if err != nil {
		t.Skipf("no raw ICMP socket here: %v", err)
	}
	c.Close()
}

func TestPingLoopback(t *testing.T) {
	needRaw(t)
	var l lines
	var last PingStats
	st, err := Ping(context.Background(), "127.0.0.1", PingOpts{Count: 3, Interval: 200 * time.Millisecond, Size: 1472, DF: true}, l.emit, func(s PingStats) { last = s })
	if err != nil {
		t.Fatal(err)
	}
	if st.Sent != 3 || st.Recv != 3 || st.Loss != 0 || st.Max <= 0 || last.Recv != 3 {
		t.Fatalf("stats %+v\n%s", st, l.all())
	}
	out := l.all()
	for _, want := range []string{"PING 127.0.0.1", "don't fragment", "1480 bytes from 127.0.0.1: icmp_seq=3", "3 packets transmitted, 3 received, 0% packet loss"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestPingStop(t *testing.T) {
	needRaw(t)
	var l lines
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	st, err := Ping(ctx, "127.0.0.1", PingOpts{Count: 100, Interval: 200 * time.Millisecond}, l.emit, nil)
	if err == nil || st.Sent > 4 || !strings.Contains(l.all(), "stopped") {
		t.Fatalf("not stopped: %+v %v\n%s", st, err, l.all())
	}
}

func TestTraceLoopback(t *testing.T) {
	needRaw(t)
	var l lines
	var rounds int
	hops, err := Trace(context.Background(), "127.0.0.1", TraceOpts{Rounds: 2}, l.emit, func([]Hop) { rounds++ })
	if err != nil {
		t.Fatal(err)
	}
	if rounds != 2 || len(hops) != 1 || hops[0].Addr != "127.0.0.1" || hops[0].Sent != 2 || hops[0].Recv != 2 || hops[0].Loss != 0 {
		t.Fatalf("hops %+v\n%s", hops, l.all())
	}
	if strings.Contains(l.all(), "did not answer") {
		t.Fatal(l.all())
	}
}

func TestQuotedEcho(t *testing.T) {
	// An IPv4 header (20 bytes) and the first 8 bytes of an echo request.
	d := make([]byte, 28)
	d[0] = 0x45
	d[20] = 8 // echo request
	binary.BigEndian.PutUint16(d[24:], 0x1234)
	binary.BigEndian.PutUint16(d[26:], 77)
	id, seq, ok := quotedEcho(d, false)
	if !ok || id != 0x1234 || seq != 77 {
		t.Fatalf("%d %d %v", id, seq, ok)
	}
	d[20] = 0 // an echo reply is not one of our probes
	if _, _, ok := quotedEcho(d, false); ok {
		t.Fatal("matched a reply")
	}
	if _, _, ok := quotedEcho(d[:20], false); ok {
		t.Fatal("matched a short quote")
	}
}

// fakeDNS answers on UDP and TCP. With truncate set, the UDP answer is
// truncated so the client must retry over TCP.
func fakeDNS(t *testing.T, truncate bool) string {
	t.Helper()
	answer := func(q []byte, tcp bool) []byte {
		var p dnsmessage.Parser
		h, err := p.Start(q)
		if err != nil {
			return nil
		}
		qq, _ := p.Question()
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true, Truncated: truncate && !tcp})
		_ = b.StartQuestions()
		_ = b.Question(qq)
		_ = b.StartAnswers()
		rh := dnsmessage.ResourceHeader{Name: qq.Name, Class: dnsmessage.ClassINET, TTL: 300}
		switch {
		case truncate && !tcp:
		case qq.Name.String() == "missing.test.":
			b2 := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, RCode: dnsmessage.RCodeNameError})
			_ = b2.StartQuestions()
			_ = b2.Question(qq)
			out, _ := b2.Finish()
			return out
		case qq.Type == dnsmessage.TypeA:
			_ = b.AResource(rh, dnsmessage.AResource{A: [4]byte{192, 0, 2, 7}})
		case qq.Type == dnsmessage.TypeTXT:
			_ = b.TXTResource(rh, dnsmessage.TXTResource{TXT: []string{"v=spf1 -all"}})
		case qq.Type == dnsmessage.TypePTR:
			_ = b.PTRResource(rh, dnsmessage.PTRResource{PTR: dnsmessage.MustNewName("gw.test.")})
		}
		out, _ := b.Finish()
		return out
	}
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := pc.LocalAddr().String()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close(); ln.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteTo(answer(buf[:n], false), from)
		}
	}()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			var l [2]byte
			if _, err := io.ReadFull(c, l[:]); err == nil {
				q := make([]byte, binary.BigEndian.Uint16(l[:]))
				if _, err := io.ReadFull(c, q); err == nil {
					a := answer(q, true)
					out := make([]byte, 2+len(a))
					binary.BigEndian.PutUint16(out, uint16(len(a)))
					copy(out[2:], a)
					_, _ = c.Write(out)
				}
			}
			c.Close()
		}
	}()
	return addr
}

func TestLookup(t *testing.T) {
	srv := fakeDNS(t, false)
	var l lines
	r, err := Lookup(context.Background(), "host.test", "a", srv, l.emit)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rcode != "NOERROR" || !r.Auth || len(r.Answers) != 1 || r.Answers[0].Data != "192.0.2.7" || r.Answers[0].TTL != 300 || r.Answers[0].Type != "A" {
		t.Fatalf("%+v", r)
	}
	if r, err = Lookup(context.Background(), "_dmarc.host.test", "TXT", srv, l.emit); err != nil || r.Answers[0].Data != `"v=spf1 -all"` {
		t.Fatalf("TXT %+v %v", r, err)
	}
	if r, err = Lookup(context.Background(), "192.0.2.7", "PTR", srv, l.emit); err != nil || r.Query != "7.2.0.192.in-addr.arpa." || r.Answers[0].Data != "gw.test." {
		t.Fatalf("PTR %+v %v", r, err)
	}
	if r, err = Lookup(context.Background(), "missing.test", "A", srv, l.emit); err != nil || r.Rcode != "NXDOMAIN" || len(r.Answers) != 0 {
		t.Fatalf("NXDOMAIN %+v %v", r, err)
	}
	if !strings.Contains(l.all(), "192.0.2.7") {
		t.Fatal(l.all())
	}
	if _, err := Lookup(context.Background(), "host.test", "ANY", srv, l.emit); err == nil {
		t.Fatal("ANY accepted")
	}
	if _, err := Lookup(context.Background(), "host.test", "A", "dns.google", l.emit); err == nil {
		t.Fatal("a server by name accepted")
	}
}

func TestLookupTruncatedRetriesTCP(t *testing.T) {
	srv := fakeDNS(t, true)
	var l lines
	r, err := Lookup(context.Background(), "host.test", "A", srv, l.emit)
	if err != nil {
		t.Fatal(err)
	}
	if !r.TCP || len(r.Answers) != 1 {
		t.Fatalf("%+v\n%s", r, l.all())
	}
}

func TestPTRNames(t *testing.T) {
	if n, _ := queryName("2001:db8::1", "PTR"); n != "1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.8.b.d.0.1.0.0.2.ip6.arpa." {
		t.Fatal(n)
	}
}

func TestPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	var l lines
	r, err := Port(context.Background(), "127.0.0.1", port, l.emit)
	if err != nil || !r.Open {
		t.Fatalf("open: %+v %v", r, err)
	}
	ln.Close()
	r, err = Port(context.Background(), "127.0.0.1", port, l.emit)
	if err != nil || r.Open || !strings.HasPrefix(r.Error, "refused") {
		t.Fatalf("closed: %+v %v", r, err)
	}
	if _, err := Port(context.Background(), "127.0.0.1", 70000, l.emit); err == nil {
		t.Fatal("bad port accepted")
	}
}

func TestMeshTools(t *testing.T) {
	var got []string
	run := func(_ context.Context, emit Emit, name string, args ...string) error {
		got = append([]string{name}, args...)
		emit("20 bytes from 02:00:00:00:00:0b icmp_seq=1 ttl=49 time=1.62 ms")
		return nil
	}
	var l lines
	if err := MeshPing(context.Background(), run, "02:00:00:00:00:0b", 5, l.emit); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "batctl meshif bat0 ping -c 5 -i 1 02:00:00:00:00:0b" {
		t.Fatal(got)
	}
	if err := MeshTrace(context.Background(), run, "02:00:00:00:00:0b", l.emit); err != nil || got[3] != "traceroute" {
		t.Fatal(got, err)
	}
	if MeshPing(context.Background(), run, "-c", 5, l.emit) == nil {
		t.Fatal("option as target accepted")
	}
	if s := NameMACs("20 bytes from 02:00:00:00:00:0b icmp_seq=1", map[string]string{"02:00:00:00:00:0b": "dining"}); s != "20 bytes from dining (02:00:00:00:00:0b) icmp_seq=1" {
		t.Fatal(s)
	}
}

func TestExecLines(t *testing.T) {
	var l lines
	if err := ExecLines(context.Background(), l.emit, "sh", "-c", "echo one; echo two >&2"); err != nil {
		t.Fatal(err)
	}
	if out := l.all(); !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Fatal(out)
	}
}
