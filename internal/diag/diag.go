// Package diag implements the troubleshooting tools of the admin UI: ping,
// an mtr-style trace, DNS lookups, TCP port checks and batman-adv's own
// ping and traceroute between mesh nodes.
//
// Every tool takes its target as data: nothing is passed through a shell,
// hosts and addresses are validated, and counts, sizes and rates are capped
// so the tools cannot be turned into a flood aimed at someone else.
package diag

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Emit receives one line of a tool's output as it happens.
type Emit func(line string)

// Limits. A ping at the fastest rate with the largest packet sends about
// 7.5 kB/s; a trace sends at most one probe per hop per round.
const (
	MaxCount       = 100
	MinInterval    = 200 * time.Millisecond
	MaxInterval    = 5 * time.Second
	MaxSize        = 1472 // ICMP payload filling a 1500-byte IPv4 packet
	MaxRounds      = 20
	MaxHops        = 30
	MaxMeshCount   = 100
	DefaultCount   = 10
	DefaultSize    = 56
	DefaultRounds  = 5
	replyTimeout   = 2 * time.Second
	resolveTimeout = 3 * time.Second
)

var (
	ErrBadHost   = errors.New("not a valid host name or IP address")
	ErrBadMAC    = errors.New("not a valid MAC address")
	ErrNoAddress = errors.New("the name has no address")
)

// ValidHost accepts an IP address or a DNS name. Names may not start with
// a dash, so none can be mistaken for an option by a program it is handed
// to.
func ValidHost(s string) error {
	if net.ParseIP(s) != nil {
		return nil
	}
	return validName(strings.TrimSuffix(s, "."), false)
}

// validName checks a DNS name; underscores are allowed in lookups (SRV,
// DKIM and the like) but not in host names.
func validName(s string, underscore bool) error {
	if len(s) == 0 || len(s) > 253 {
		return ErrBadHost
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ErrBadHost
		}
		for _, c := range label {
			ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || (underscore && c == '_')
			if !ok {
				return ErrBadHost
			}
		}
	}
	return nil
}

// ValidMAC accepts a colon-separated MAC address.
func ValidMAC(s string) error {
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 || len(s) != 17 || strings.Count(s, ":") != 5 {
		return ErrBadMAC
	}
	return nil
}

// resolve returns the address to probe: the literal itself, or the first
// IPv4 address of the name, or its first IPv6 one.
func resolve(ctx context.Context, host string) (net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return ip, nil
	}
	ctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolving %s: %w", host, err)
	}
	for _, a := range addrs {
		if a.IP.To4() != nil {
			return a.IP, nil
		}
	}
	if len(addrs) > 0 {
		return addrs[0].IP, nil
	}
	return nil, ErrNoAddress
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }
