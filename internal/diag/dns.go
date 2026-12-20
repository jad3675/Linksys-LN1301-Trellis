package diag

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// DNSTypes are the record types a lookup can ask for.
var DNSTypes = map[string]dnsmessage.Type{
	"A": dnsmessage.TypeA, "AAAA": dnsmessage.TypeAAAA, "CNAME": dnsmessage.TypeCNAME,
	"MX": dnsmessage.TypeMX, "NS": dnsmessage.TypeNS, "PTR": dnsmessage.TypePTR,
	"SOA": dnsmessage.TypeSOA, "SRV": dnsmessage.TypeSRV, "TXT": dnsmessage.TypeTXT,
}

// DNSRecord is one resource record of an answer.
type DNSRecord struct {
	Name string `json:"name"`
	Type string `json:"type"`
	TTL  uint32 `json:"ttl"`
	Data string `json:"data"`
}

// DNSResult is a lookup's outcome, like dig's.
type DNSResult struct {
	Server    string      `json:"server"`
	Query     string      `json:"query"`
	Type      string      `json:"type"`
	Rcode     string      `json:"rcode"`
	Ms        float64     `json:"ms"`
	TCP       bool        `json:"tcp,omitempty"` // the UDP answer was truncated
	Auth      bool        `json:"authoritative,omitempty"`
	Answers   []DNSRecord `json:"answers"`
	Authority []DNSRecord `json:"authority,omitempty"`
}

const dnsTimeout = 3 * time.Second

// resolvConfs: where OpenWrt keeps the upstream servers it was given,
// then the system's own file (often only the local dnsmasq).
var resolvConfs = []string{"/tmp/resolv.conf.d/resolv.conf.auto", "/tmp/resolv.conf.auto", "/etc/resolv.conf"}

// DefaultServer is the first upstream name server the node knows.
func DefaultServer() string {
	for _, f := range resolvConfs {
		if s := firstNameserver(f); s != "" {
			return s
		}
	}
	return "127.0.0.1"
}

func firstNameserver(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fs := strings.Fields(sc.Text())
		if len(fs) >= 2 && fs[0] == "nameserver" && net.ParseIP(fs[1]) != nil {
			return fs[1]
		}
	}
	return ""
}

// serverAddr validates a name server: an IP address, optionally with a
// port, never a name (which would need a server to find).
func serverAddr(s string) (string, error) {
	if ip := net.ParseIP(s); ip != nil {
		return net.JoinHostPort(ip.String(), "53"), nil
	}
	host, port, err := net.SplitHostPort(s)
	if err == nil && net.ParseIP(host) != nil {
		var p int
		if _, err := fmt.Sscanf(port, "%d", &p); err == nil && p > 0 && p < 65536 {
			return net.JoinHostPort(host, port), nil
		}
	}
	return "", errors.New("the DNS server must be an IP address (optionally with :port)")
}

// queryName turns what was asked into the name to query: PTR lookups of
// an IP address become its in-addr.arpa / ip6.arpa name.
func queryName(name, qtype string) (string, error) {
	if qtype == "PTR" {
		if ip := net.ParseIP(name); ip != nil {
			if v4 := ip.To4(); v4 != nil {
				return fmt.Sprintf("%d.%d.%d.%d.in-addr.arpa.", v4[3], v4[2], v4[1], v4[0]), nil
			}
			h := hex.EncodeToString(ip.To16())
			var b strings.Builder
			for i := len(h) - 1; i >= 0; i-- {
				b.WriteByte(h[i])
				b.WriteByte('.')
			}
			return b.String() + "ip6.arpa.", nil
		}
	}
	name = strings.TrimSuffix(name, ".")
	if err := validName(name, true); err != nil {
		return "", err
	}
	return name + ".", nil
}

// Lookup asks server for name's records of qtype, over UDP and then TCP if
// the answer was truncated. An empty server means DefaultServer.
func Lookup(ctx context.Context, name, qtype, server string, emit Emit) (*DNSResult, error) {
	qtype = strings.ToUpper(qtype)
	if qtype == "" {
		qtype = "A"
	}
	t, ok := DNSTypes[qtype]
	if !ok {
		return nil, fmt.Errorf("unsupported record type %q", qtype)
	}
	q, err := queryName(name, qtype)
	if err != nil {
		return nil, err
	}
	if server == "" {
		server = DefaultServer()
	}
	addr, err := serverAddr(server)
	if err != nil {
		return nil, err
	}
	qn, err := dnsmessage.NewName(q)
	if err != nil {
		return nil, err
	}
	id := uint16(rand.IntN(0x10000))
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true})
	b.EnableCompression()
	_ = b.StartQuestions()
	_ = b.Question(dnsmessage.Question{Name: qn, Type: t, Class: dnsmessage.ClassINET})
	_ = b.StartAdditionals()
	var opt dnsmessage.ResourceHeader
	_ = opt.SetEDNS0(1232, dnsmessage.RCodeSuccess, false)
	_ = b.OPTResource(opt, dnsmessage.OPTResource{})
	msg, err := b.Finish()
	if err != nil {
		return nil, err
	}
	emit(fmt.Sprintf("; asking %s for %s %s", addr, q, qtype))

	res := &DNSResult{Server: addr, Query: q, Type: qtype, Answers: []DNSRecord{}}
	start := time.Now()
	raw, err := exchange(ctx, "udp", addr, msg, id)
	if err != nil {
		return nil, err
	}
	var p dnsmessage.Parser
	h, err := p.Start(raw)
	if err != nil {
		return nil, fmt.Errorf("bad answer: %w", err)
	}
	if h.Truncated {
		res.TCP = true
		emit("; answer truncated, retrying over TCP")
		if raw, err = exchange(ctx, "tcp", addr, msg, id); err != nil {
			return nil, err
		}
		if h, err = p.Start(raw); err != nil {
			return nil, fmt.Errorf("bad answer: %w", err)
		}
	}
	res.Ms = ms(time.Since(start))
	res.Rcode = rcodeName(h.RCode)
	res.Auth = h.Authoritative
	_ = p.SkipAllQuestions()
	if res.Answers, err = records(&p, true); err != nil {
		return nil, err
	}
	if res.Authority, err = records(&p, false); err != nil {
		return nil, err
	}

	flags := ""
	if res.Auth {
		flags = ", authoritative"
	}
	emit(fmt.Sprintf("; status %s, %d answer(s), %.1f ms%s", res.Rcode, len(res.Answers), res.Ms, flags))
	for _, r := range res.Answers {
		emit(fmt.Sprintf("%-40s %6d  %-5s %s", r.Name, r.TTL, r.Type, r.Data))
	}
	if len(res.Answers) == 0 {
		for _, r := range res.Authority {
			emit(fmt.Sprintf("; authority: %-30s %6d  %-5s %s", r.Name, r.TTL, r.Type, r.Data))
		}
	}
	return res, nil
}

// exchange sends one query and reads the matching answer.
func exchange(ctx context.Context, network, addr string, msg []byte, id uint16) ([]byte, error) {
	d := net.Dialer{Timeout: dnsTimeout}
	ctx, cancel := context.WithTimeout(ctx, dnsTimeout)
	defer cancel()
	c, err := d.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	if network == "tcp" {
		framed := make([]byte, 2+len(msg))
		binary.BigEndian.PutUint16(framed, uint16(len(msg)))
		copy(framed[2:], msg)
		if _, err := c.Write(framed); err != nil {
			return nil, err
		}
		var l [2]byte
		if _, err := io.ReadFull(c, l[:]); err != nil {
			return nil, err
		}
		buf := make([]byte, binary.BigEndian.Uint16(l[:]))
		if _, err := io.ReadFull(c, buf); err != nil {
			return nil, err
		}
		return buf, nil
	}
	if _, err := c.Write(msg); err != nil {
		return nil, err
	}
	buf := make([]byte, 4096)
	for {
		n, err := c.Read(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return nil, fmt.Errorf("no answer from %s within %s", addr, dnsTimeout)
			}
			return nil, err
		}
		if n >= 2 && binary.BigEndian.Uint16(buf) == id {
			return buf[:n], nil
		}
	}
}

func records(p *dnsmessage.Parser, answers bool) ([]DNSRecord, error) {
	var rs []dnsmessage.Resource
	var err error
	if answers {
		rs, err = p.AllAnswers()
	} else {
		rs, err = p.AllAuthorities()
	}
	if err != nil {
		return nil, fmt.Errorf("bad answer: %w", err)
	}
	out := []DNSRecord{}
	for _, r := range rs {
		out = append(out, DNSRecord{
			Name: r.Header.Name.String(),
			Type: strings.TrimPrefix(r.Header.Type.String(), "Type"),
			TTL:  r.Header.TTL,
			Data: recordData(r.Body),
		})
	}
	return out, nil
}

func recordData(b dnsmessage.ResourceBody) string {
	switch r := b.(type) {
	case *dnsmessage.AResource:
		return net.IP(r.A[:]).String()
	case *dnsmessage.AAAAResource:
		return net.IP(r.AAAA[:]).String()
	case *dnsmessage.CNAMEResource:
		return r.CNAME.String()
	case *dnsmessage.NSResource:
		return r.NS.String()
	case *dnsmessage.PTRResource:
		return r.PTR.String()
	case *dnsmessage.MXResource:
		return fmt.Sprintf("%d %s", r.Pref, r.MX)
	case *dnsmessage.SRVResource:
		return fmt.Sprintf("%d %d %d %s", r.Priority, r.Weight, r.Port, r.Target)
	case *dnsmessage.SOAResource:
		return fmt.Sprintf("%s %s %d %d %d %d %d", r.NS, r.MBox, r.Serial, r.Refresh, r.Retry, r.Expire, r.MinTTL)
	case *dnsmessage.TXTResource:
		q := make([]string, len(r.TXT))
		for i, t := range r.TXT {
			q[i] = fmt.Sprintf("%q", t)
		}
		return strings.Join(q, " ")
	case *dnsmessage.UnknownResource:
		return hex.EncodeToString(r.Data)
	}
	return ""
}

func rcodeName(c dnsmessage.RCode) string {
	switch c {
	case dnsmessage.RCodeSuccess:
		return "NOERROR"
	case dnsmessage.RCodeFormatError:
		return "FORMERR"
	case dnsmessage.RCodeServerFailure:
		return "SERVFAIL"
	case dnsmessage.RCodeNameError:
		return "NXDOMAIN"
	case dnsmessage.RCodeNotImplemented:
		return "NOTIMP"
	case dnsmessage.RCodeRefused:
		return "REFUSED"
	}
	return fmt.Sprintf("RCODE%d", c)
}
