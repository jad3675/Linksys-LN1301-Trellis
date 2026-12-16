// Package discovery sends and receives node beacons.
//
// Beacons are hints, never authority: they say "a node with this ID claims
// to be X at this address". Everything that matters happens afterwards over
// TLS, pinned to the claimed ID. A forged beacon can at worst make a node try
// a connection that then fails identity verification.
//
// Each beacon is sent as an IPv4 directed broadcast for every IPv4 subnet and
// as an IPv6 all-nodes multicast with link-local scope on every interface.
// The IPv6 path needs no DHCP, which is what lets a factory-fresh node find
// the primary over the isolated setup network.
package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"strconv"
	"sync"
	"time"
)

// Port is the UDP port for beacons.
const Port = 4747

// Kinds of beacon.
const (
	KindPrimary = "primary"
	KindMember  = "member"
	KindSeeking = "seeking"
)

// Beacon is the on-wire payload.
type Beacon struct {
	V        int    `json:"v"`
	Kind     string `json:"kind"`
	Node     string `json:"node"`
	Name     string `json:"name,omitempty"`
	Cluster  string `json:"cluster,omitempty"`
	Epoch    uint64 `json:"epoch,omitempty"`
	Version  uint64 `json:"version,omitempty"`
	APIPort  int    `json:"api_port"`
	Adopting bool   `json:"adopting,omitempty"`
	// For admin clients (the Android app). Never used for trust.
	AdminPort int    `json:"admin_port,omitempty"`
	Network   string `json:"network,omitempty"`
	// MeshMAC lets members name their mesh neighbours. Informational only.
	MeshMAC string `json:"mesh_mac,omitempty"`
	// BridgeMAC lets other nodes tell Trellis nodes from wired clients.
	BridgeMAC string `json:"bridge_mac,omitempty"`
}

// Heard is a received beacon with where it came from.
type Heard struct {
	Beacon
	IP    net.IP
	Zone  string // interface name for link-local IPv6
	Iface string
	At    time.Time
}

// HostPort returns a dialable host:port for the API.
func (h *Heard) HostPort() string {
	host := h.IP.String()
	if h.Zone != "" {
		host += "%" + h.Zone
	}
	return net.JoinHostPort(host, strconv.Itoa(h.APIPort))
}

// Service owns the sockets.
type Service struct {
	c4, c6 *net.UDPConn
	mu     sync.Mutex
}

// Listen opens both sockets. Either family may be unavailable; at least one
// must work.
func Listen() (*Service, error) {
	s := &Service{}
	var err4, err6 error
	s.c4, err4 = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: Port})
	s.c6, err6 = net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6unspecified, Port: Port})
	if s.c4 == nil && s.c6 == nil {
		return nil, errors.Join(err4, err6)
	}
	return s, nil
}

// Close closes the sockets.
func (s *Service) Close() {
	if s.c4 != nil {
		s.c4.Close()
	}
	if s.c6 != nil {
		s.c6.Close()
	}
}

// Receive calls fn for every valid beacon until ctx is done.
func (s *Service) Receive(ctx context.Context, fn func(*Heard)) {
	var wg sync.WaitGroup
	for _, c := range []*net.UDPConn{s.c4, s.c6} {
		if c == nil {
			continue
		}
		wg.Add(1)
		go func(c *net.UDPConn) {
			defer wg.Done()
			buf := make([]byte, 2048)
			for {
				n, addr, err := c.ReadFromUDP(buf)
				if err != nil {
					if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
						return
					}
					continue
				}
				var b Beacon
				if json.Unmarshal(buf[:n], &b) != nil || b.V != 1 || b.Node == "" || b.APIPort <= 0 || b.APIPort > 65535 {
					continue
				}
				fn(&Heard{Beacon: b, IP: addr.IP, Zone: addr.Zone, Iface: addr.Zone, At: time.Now()})
			}
		}(c)
	}
	<-ctx.Done()
	s.Close()
	wg.Wait()
}

// Send transmits a beacon on every usable interface.
func (s *Service) Send(b Beacon) {
	b.V = 1
	payload, err := json.Marshal(b)
	if err != nil {
		return
	}
	ifs, err := net.Interfaces()
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		sentV6 := false
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if ip4 := ipn.IP.To4(); ip4 != nil && s.c4 != nil && ifc.Flags&net.FlagBroadcast != 0 {
				bc := make(net.IP, 4)
				for i := range bc {
					bc[i] = ip4[i] | ^ipn.Mask[len(ipn.Mask)-4+i]
				}
				if _, err := s.c4.WriteToUDP(payload, &net.UDPAddr{IP: bc, Port: Port}); err != nil {
					debugf("beacon v4 %s: %v", ifc.Name, err)
				}
				continue
			}
			if ipn.IP.IsLinkLocalUnicast() && ipn.IP.To4() == nil && !sentV6 && s.c6 != nil && ifc.Flags&net.FlagMulticast != 0 {
				sentV6 = true
				dst := &net.UDPAddr{IP: net.IPv6linklocalallnodes, Port: Port, Zone: ifc.Name}
				if _, err := s.c6.WriteToUDP(payload, dst); err != nil {
					debugf("beacon v6 %s: %v", ifc.Name, err)
				}
			}
		}
	}
}

// Debug enables verbose logging of send failures.
var Debug = false

func debugf(format string, a ...any) {
	if Debug {
		log.Printf("discovery: "+format, a...)
	}
}
