package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
)

// SNMP versions for trap targets.
const (
	SNMPv2c = "v2c"
	SNMPv3  = "v3"
)

// Defaults for the backhaul health thresholds.
const (
	DefaultMinTQ     = 150 // of 255, about 59%
	DefaultMinSignal = -80 // dBm
	MaxTrapTargets   = 4
)

// SNMP configures the agent on every node. Polling always offers SNMPv3
// (authPriv, SHA-256 and AES-128); v2c read-only is optional and limited to
// listed sources. Traps are sent by the primary.
type SNMP struct {
	Enabled  bool   `json:"enabled"`
	Location string `json:"location,omitempty"`
	Contact  string `json:"contact,omitempty"`

	User     string `json:"user,omitempty"`
	AuthPass string `json:"auth_pass,omitempty"`
	PrivPass string `json:"priv_pass,omitempty"`

	V2c       bool     `json:"v2c,omitempty"`
	Community string   `json:"community,omitempty"`
	Sources   []string `json:"sources,omitempty"` // IPs or CIDR prefixes allowed to poll with v2c

	Traps []TrapTarget `json:"traps,omitempty"`
	// EngineID is the authoritative engine for SNMPv3 traps. It is shared by
	// the cluster so a trap receiver needs one entry whichever node is
	// primary. Hex, generated when SNMP is first enabled.
	EngineID string `json:"engine_id,omitempty"`

	MinTQ     int `json:"min_tq,omitempty"`     // backhaul degraded below this TQ (0 = default)
	MinSignal int `json:"min_signal,omitempty"` // or below this signal in dBm (0 = default)
}

// TrapTarget is one trap receiver.
type TrapTarget struct {
	Host    string `json:"host"`
	Port    int    `json:"port,omitempty"` // default 162
	Version string `json:"version"`        // v2c or v3
}

// TQThreshold returns the effective minimum TQ.
func (s SNMP) TQThreshold() int {
	if s.MinTQ > 0 {
		return s.MinTQ
	}
	return DefaultMinTQ
}

// SignalThreshold returns the effective minimum signal.
func (s SNMP) SignalThreshold() int {
	if s.MinSignal < 0 {
		return s.MinSignal
	}
	return DefaultMinSignal
}

// NewEngineID returns an RFC 3411 engine ID in the enterprise-specific
// "octets" format (5) under the net-snmp enterprise number, with 12 random
// octets so separate clusters never collide.
func NewEngineID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "80001f8805" + hex.EncodeToString(b)
}

var (
	reSNMPUser      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
	reSNMPCommunity = regexp.MustCompile(`^[A-Za-z0-9._~@%+=:-]{1,32}$`)
	reHostname      = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	reEngineID      = regexp.MustCompile(`^[0-9a-f]{10,64}$`)
)

// snmpPass checks a USM passphrase. It is written into snmpd's config inside
// double quotes, so quotes, backslashes and control characters are refused.
func snmpPass(p string) bool {
	if len(p) < 8 || len(p) > 64 {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r > 0x7e {
			return false
		}
	}
	return true
}

// ParseSource normalises a v2c source: an address or a CIDR prefix.
func ParseSource(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Prefix{}, fmt.Errorf("%q is not an address or prefix", s)
	}
	return netip.PrefixFrom(a, a.BitLen()), nil
}

func (s SNMP) validate() []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf("snmp: "+format, a...)) }
	if hasControl(s.Location) || len(s.Location) > 64 {
		add("location must be at most 64 printable characters")
	}
	if hasControl(s.Contact) || len(s.Contact) > 64 {
		add("contact must be at most 64 printable characters")
	}
	if s.MinTQ < 0 || s.MinTQ > 255 {
		add("minimum TQ must be 0 to 255")
	}
	if s.MinSignal != 0 && (s.MinSignal < -100 || s.MinSignal > -30) {
		add("minimum signal must be between -100 and -30 dBm")
	}
	if !s.Enabled {
		return errs
	}
	if !reSNMPUser.MatchString(s.User) {
		add("v3 user must be 1 to 32 letters, digits, '.', '_' or '-'")
	}
	if !snmpPass(s.AuthPass) {
		add("v3 authentication passphrase must be 8 to 64 printable characters without quotes or backslashes")
	}
	if !snmpPass(s.PrivPass) {
		add("v3 privacy passphrase must be 8 to 64 printable characters without quotes or backslashes")
	}
	if s.AuthPass != "" && s.AuthPass == s.PrivPass {
		add("use different authentication and privacy passphrases")
	}
	needCommunity := s.V2c
	if s.V2c {
		if len(s.Sources) == 0 {
			add("v2c needs at least one allowed source address or prefix")
		}
		if len(s.Sources) > 8 {
			add("at most 8 v2c sources")
		}
		for _, src := range s.Sources {
			if _, err := ParseSource(src); err != nil {
				add("%v", err)
			}
		}
	}
	if len(s.Traps) > MaxTrapTargets {
		add("at most %d trap receivers", MaxTrapTargets)
	}
	for _, t := range s.Traps {
		if net.ParseIP(t.Host) == nil && !reHostname.MatchString(t.Host) {
			add("trap receiver %q is not an address or host name", t.Host)
		}
		if t.Port < 0 || t.Port > 65535 {
			add("trap port must be 1 to 65535")
		}
		switch t.Version {
		case SNMPv2c:
			needCommunity = true
		case SNMPv3:
		default:
			add("trap version must be v2c or v3")
		}
	}
	if needCommunity && !reSNMPCommunity.MatchString(s.Community) {
		add("community must be 1 to 32 letters, digits or ._~@%%+=:-")
	}
	if needCommunity && strings.EqualFold(s.Community, "public") {
		add(`pick a community other than "public"`)
	}
	if !reEngineID.MatchString(s.EngineID) {
		add("engine id malformed")
	}
	return errs
}
