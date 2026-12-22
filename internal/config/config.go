// Package config defines the cluster configuration that the primary owns and
// replicates to every member, plus its validation rules.
//
// Everything a node needs to render its OpenWrt configuration lives here, so
// any member holding the latest copy can be promoted to primary without loss.
package config

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Security modes offered for client SSIDs.
const (
	SecWPA3     = "wpa3"      // SAE only
	SecWPA2WPA3 = "wpa2-wpa3" // SAE + PSK transition mode
	SecWPA2     = "wpa2"      // PSK only, for legacy clients
	SecOpen     = "open"
)

// Bands a client SSID can be offered on.
const (
	Band2G = "2g"
	Band5G = "5g"
)

// Limits.
const (
	MaxSSIDs   = 4
	MaxNodes   = 32
	MaxSSHKeys = 16
)

// SSID is one client-facing wireless network, broadcast by every node.
type SSID struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Security string   `json:"security"`
	Key      string   `json:"key,omitempty"`
	Bands    []string `json:"bands"`
	VLAN     int      `json:"vlan"` // 0 = untagged management LAN
	Hidden   bool     `json:"hidden,omitempty"`
	Isolate  bool     `json:"isolate,omitempty"`
	Disabled bool     `json:"disabled,omitempty"`
	// NoFastRoaming turns 802.11r off for this network while roaming
	// (802.11k/v) stays on. Some older devices mishandle networks that
	// offer FT key management alongside the plain one.
	NoFastRoaming bool `json:"no_fast_roaming,omitempty"`
}

// Backhaul is the 802.11s mesh carried over batman-adv. Every node must agree
// on all of these fields or they cannot peer.
type Backhaul struct {
	MeshID  string `json:"mesh_id"`
	Key     string `json:"key"`
	Channel int    `json:"channel"`
	Width   int    `json:"width"`
	// Routing is the batman-adv routing algorithm: RoutingIV (empty, the
	// default) or RoutingV. Nodes on different algorithms peer over
	// 802.11s but do not route for each other, so this is part of the
	// backhaul and a change is staged like a channel change.
	Routing string `json:"routing,omitempty"`
}

// Routing algorithms. RoutingIV is stored as the empty string, so documents
// from before the setting existed are unchanged (and so is their backhaul
// fingerprint).
const (
	RoutingIV = "batman_iv" // packet delivery ratio (TQ)
	RoutingV  = "batman_v"  // estimated link throughput
)

// RoutingName returns the routing algorithm, RoutingIV or RoutingV.
func (b Backhaul) RoutingName() string {
	if b.Routing == RoutingV {
		return RoutingV
	}
	return RoutingIV
}

// KernelAlgo returns the routing algorithm as batman-adv names it.
func KernelAlgo(routing string) string {
	if routing == RoutingV {
		return "BATMAN_V"
	}
	return "BATMAN_IV"
}

// RadioDefaults are the client radio settings used when a node has no
// override. Channels are "auto" or a channel number.
type RadioDefaults struct {
	Channel2G string `json:"channel_2g"`
	Channel5G string `json:"channel_5g"`
	Width2G   int    `json:"width_2g"`
	Width5G   int    `json:"width_5g"`
	// Legacy2G is which 802.11b rates the 2.4 GHz radios offer. Some
	// devices only listen for 802.11b (DSSS/CCK) beacons: Tractive's pet
	// trackers, for one, look for the home network that way. Empty is
	// Legacy11bCCK.
	Legacy2G string `json:"legacy_2g,omitempty"`
}

// 802.11b compatibility on 2.4 GHz.
const (
	// Legacy11bCCK offers 5.5 and 11 Mbps and sends beacons at 5.5:
	// visible to 802.11b-only receivers at about a sixth of the airtime
	// of 1 Mbps beacons. The default.
	Legacy11bCCK = ""
	// Legacy11bFull offers every 802.11b rate; beacons go at 1 Mbps, the
	// longest reach and the most airtime.
	Legacy11bFull = "full"
	// Legacy11bOff offers OFDM rates only (OpenWrt's default); beacons go
	// at 6 Mbps and 802.11b-only devices cannot see the network.
	Legacy11bOff = "off"
)

// Node is a roster entry. ID is the hash of the node's public key; it is the
// only identity that matters for authentication.
type Node struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Added         time.Time `json:"added"`
	Channel2G     string    `json:"channel_2g,omitempty"`
	Channel5G     string    `json:"channel_5g,omitempty"`
	BackhaulRadio string    `json:"backhaul_radio,omitempty"`
	// TxPower2G and TxPower5G cap the client radios' transmit power in dBm;
	// 0 is the regulatory maximum.
	TxPower2G int `json:"tx_power_2g,omitempty"`
	TxPower5G int `json:"tx_power_5g,omitempty"`
}

// TxPower returns a node's client radio power setting for a band.
func (n *Node) TxPower(band string) int {
	if band == Band2G {
		return n.TxPower2G
	}
	return n.TxPower5G
}

// Transmit power limits for an override.
const (
	MinTxPower = 5
	MaxTxPower = 30
)

// Cluster is the replicated configuration document.
type Cluster struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version uint64 `json:"version"`
	// Epoch increases on every promotion. A primary claim with a higher epoch
	// wins; equal epochs are broken by the lower node ID.
	Epoch   uint64 `json:"epoch"`
	Primary string `json:"primary"`
	// BackhaulGen increases whenever a change can break mesh peering
	// (backhaul or country). The primary stages those rollouts.
	BackhaulGen uint64 `json:"backhaul_gen"`

	AdminHash string        `json:"admin_hash"`
	Country   string        `json:"country"`
	Roaming   bool          `json:"roaming"`
	SSHKeys   []string      `json:"ssh_keys,omitempty"`
	Backhaul  Backhaul      `json:"backhaul"`
	Radios    RadioDefaults `json:"radios"`
	SSIDs     []SSID        `json:"ssids"`
	Nodes     []Node        `json:"nodes"`
	SNMP      SNMP          `json:"snmp"`
	Wifi      Wifi          `json:"wifi"`
	Alerts    Alerts        `json:"alerts"`
}

// Clone returns a deep copy.
func (c *Cluster) Clone() *Cluster {
	if c == nil {
		return nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		panic(err) // cannot happen for this type
	}
	var out Cluster
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return &out
}

// Node returns the roster entry for id.
func (c *Cluster) Node(id string) (*Node, bool) {
	for i := range c.Nodes {
		if c.Nodes[i].ID == id {
			return &c.Nodes[i], true
		}
	}
	return nil, false
}

// IsMember reports whether id is in the roster.
func (c *Cluster) IsMember(id string) bool {
	_, ok := c.Node(id)
	return ok
}

// RemoveNode drops id from the roster. It reports whether it was present.
func (c *Cluster) RemoveNode(id string) bool {
	for i := range c.Nodes {
		if c.Nodes[i].ID == id {
			c.Nodes = append(c.Nodes[:i], c.Nodes[i+1:]...)
			return true
		}
	}
	return false
}

// MobilityDomain derives a stable 802.11r mobility domain for an SSID. It
// depends only on the cluster and the SSID's stable ID, so renaming an SSID
// does not break fast roaming.
func (c *Cluster) MobilityDomain(ssidID string) string {
	sum := md5.Sum([]byte(c.ID + "/" + ssidID))
	return hex.EncodeToString(sum[:2])
}

// BackhaulFingerprint covers every field whose change can break peering.
func (c *Cluster) BackhaulFingerprint() string {
	b, _ := json.Marshal(struct {
		B Backhaul
		C string
	}{c.Backhaul, c.Country})
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

// NewID returns n random bytes as lowercase hex.
func NewID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// RandomKey returns a random printable passphrase suitable for WPA/SAE.
func RandomKey(n int) string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

// Defaults fills a fresh cluster document. Caller supplies admin hash,
// country and the first SSID.
func Defaults() *Cluster {
	id := NewID(8)
	return &Cluster{
		ID:          id,
		Name:        "Trellis",
		Version:     1,
		Epoch:       1,
		BackhaulGen: 1,
		Country:     "US",
		Roaming:     true,
		Backhaul: Backhaul{
			MeshID:  "trellis-" + id[:8],
			Key:     RandomKey(32),
			Channel: 149,
			Width:   80,
		},
		Radios: RadioDefaults{
			Channel2G: "auto",
			Channel5G: "auto",
			Width2G:   20,
			Width5G:   80,
		},
	}
}

var (
	reSSIDID   = regexp.MustCompile(`^[a-z0-9]{1,6}$`)
	reNodeName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,30}[A-Za-z0-9])?$`)
	reCountry  = regexp.MustCompile(`^[A-Z]{2}$`)
	reHex64    = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	reSSHKey   = regexp.MustCompile(`^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com) [A-Za-z0-9+/=]+( [^\x00-\x1f\x7f]*)?$`)
	reNodeID   = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// ValidNodeName reports whether s is usable as a node name and hostname.
func ValidNodeName(s string) bool { return reNodeName.MatchString(s) }

// ValidNodeID reports whether s looks like a node identity hash.
func ValidNodeID(s string) bool { return reNodeID.MatchString(s) }

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// validPassphrase checks WPA2/WPA3 passphrase rules: 8..63 printable ASCII,
// or exactly 64 hex digits (raw PSK, WPA2 only).
func validPassphrase(k string, allowHex bool) error {
	if allowHex && reHex64.MatchString(k) {
		return nil
	}
	if len(k) < 8 || len(k) > 63 {
		return errors.New("passphrase must be 8 to 63 characters")
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x20 || k[i] > 0x7e {
			return errors.New("passphrase must be printable ASCII")
		}
	}
	return nil
}

// ValidChannel checks a channel setting for a band. "auto" is accepted.
func ValidChannel(band, ch string) error {
	if ch == "auto" {
		return nil
	}
	n, err := strconv.Atoi(ch)
	if err != nil {
		return fmt.Errorf("channel %q is not a number or auto", ch)
	}
	return validChannelNum(band, n)
}

func validChannelNum(band string, n int) error {
	switch band {
	case Band2G:
		if n < 1 || n > 14 {
			return fmt.Errorf("2.4 GHz channel %d out of range", n)
		}
	case Band5G:
		if n < 32 || n > 177 {
			return fmt.Errorf("5 GHz channel %d out of range", n)
		}
	default:
		return fmt.Errorf("unknown band %q", band)
	}
	return nil
}

func validWidth(band string, w int) error {
	switch w {
	case 20, 40:
		return nil
	case 80, 160:
		if band == Band5G {
			return nil
		}
	}
	return fmt.Errorf("width %d MHz not valid for %s", w, band)
}

// Validate checks the whole document. It is run on every change on the
// primary and on every document a member receives.
func (c *Cluster) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if len(c.ID) != 16 {
		add("cluster id malformed")
	}
	if c.Name == "" || len(c.Name) > 32 || hasControl(c.Name) {
		add("network name must be 1 to 32 characters")
	}
	if c.Version == 0 || c.Epoch == 0 {
		add("version and epoch must be positive")
	}
	if !reCountry.MatchString(c.Country) {
		add("country must be a two-letter ISO code")
	}
	if !strings.HasPrefix(c.AdminHash, hashPrefix) {
		add("admin password not set")
	}
	if !ValidNodeID(c.Primary) {
		add("primary id malformed")
	} else if !c.IsMember(c.Primary) {
		add("primary is not in the roster")
	}

	// Backhaul.
	b := c.Backhaul
	if b.MeshID == "" || len(b.MeshID) > 32 || hasControl(b.MeshID) {
		add("mesh id must be 1 to 32 characters")
	}
	if err := validPassphrase(b.Key, false); err != nil {
		add("mesh key: %v", err)
	}
	if err := validChannelNum(Band5G, b.Channel); err != nil {
		add("backhaul: %v", err)
	}
	if err := validWidth(Band5G, b.Width); err != nil {
		add("backhaul: %v", err)
	}
	if b.Routing != "" && b.Routing != RoutingV {
		add("routing must be %q or %q", RoutingIV, RoutingV)
	}

	// Radio defaults.
	if err := ValidChannel(Band2G, c.Radios.Channel2G); err != nil {
		add("2.4 GHz default: %v", err)
	}
	if err := ValidChannel(Band5G, c.Radios.Channel5G); err != nil {
		add("5 GHz default: %v", err)
	}
	if err := validWidth(Band2G, c.Radios.Width2G); err != nil {
		add("2.4 GHz default: %v", err)
	}
	if err := validWidth(Band5G, c.Radios.Width5G); err != nil {
		add("5 GHz default: %v", err)
	}
	switch c.Radios.Legacy2G {
	case Legacy11bCCK, Legacy11bFull, Legacy11bOff:
	default:
		add("802.11b compatibility must be %q, %q or empty", Legacy11bFull, Legacy11bOff)
	}

	// SSIDs.
	if len(c.SSIDs) > MaxSSIDs {
		add("at most %d SSIDs are supported", MaxSSIDs)
	}
	seenID := map[string]bool{}
	seenName := map[string]bool{}
	for _, s := range c.SSIDs {
		p := fmt.Sprintf("ssid %q", s.Name)
		if !reSSIDID.MatchString(s.ID) {
			add("%s: id malformed", p)
		}
		if seenID[s.ID] {
			add("%s: duplicate id", p)
		}
		seenID[s.ID] = true
		if s.Name == "" || len(s.Name) > 32 || hasControl(s.Name) {
			add("%s: name must be 1 to 32 bytes without control characters", p)
		}
		if seenName[s.Name] {
			add("%s: duplicate name", p)
		}
		seenName[s.Name] = true
		switch s.Security {
		case SecWPA3, SecWPA2WPA3:
			if err := validPassphrase(s.Key, false); err != nil {
				add("%s: %v", p, err)
			}
		case SecWPA2:
			if err := validPassphrase(s.Key, true); err != nil {
				add("%s: %v", p, err)
			}
		case SecOpen:
			if s.Key != "" {
				add("%s: open network cannot have a key", p)
			}
		default:
			add("%s: unknown security %q", p, s.Security)
		}
		if len(s.Bands) == 0 {
			add("%s: select at least one band", p)
		}
		for _, bd := range s.Bands {
			if bd != Band2G && bd != Band5G {
				add("%s: unknown band %q", p, bd)
			}
		}
		if s.VLAN != 0 && (s.VLAN < 2 || s.VLAN > 4094) {
			add("%s: VLAN must be 0 (untagged) or 2 to 4094", p)
		}
	}

	// Roster.
	if len(c.Nodes) == 0 || len(c.Nodes) > MaxNodes {
		add("roster must have 1 to %d nodes", MaxNodes)
	}
	seenNode := map[string]bool{}
	seenNodeName := map[string]bool{}
	for _, n := range c.Nodes {
		if !ValidNodeID(n.ID) {
			add("node id %q malformed", n.ID)
		}
		if seenNode[n.ID] {
			add("node %s listed twice", n.ID)
		}
		seenNode[n.ID] = true
		if !ValidNodeName(n.Name) {
			add("node name %q must be a valid hostname", n.Name)
		}
		if seenNodeName[strings.ToLower(n.Name)] {
			add("node name %q used twice", n.Name)
		}
		seenNodeName[strings.ToLower(n.Name)] = true
		if n.Channel2G != "" {
			if err := ValidChannel(Band2G, n.Channel2G); err != nil {
				add("node %s: %v", n.Name, err)
			}
		}
		if n.Channel5G != "" {
			if err := ValidChannel(Band5G, n.Channel5G); err != nil {
				add("node %s: %v", n.Name, err)
			}
		}
		for _, p := range []int{n.TxPower2G, n.TxPower5G} {
			if p != 0 && (p < MinTxPower || p > MaxTxPower) {
				add("node %s: transmit power must be %d to %d dBm, or 0 for maximum", n.Name, MinTxPower, MaxTxPower)
			}
		}
		if n.BackhaulRadio != "" && !regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`).MatchString(n.BackhaulRadio) {
			add("node %s: backhaul radio name malformed", n.Name)
		}
	}

	if len(c.SSHKeys) > MaxSSHKeys {
		add("at most %d SSH keys", MaxSSHKeys)
	}
	for _, k := range c.SSHKeys {
		if !reSSHKey.MatchString(k) {
			add("SSH key %.30q... is not a valid OpenSSH public key line", k)
		}
	}

	errs = append(errs, c.SNMP.validate()...)
	errs = append(errs, c.Wifi.validate()...)
	errs = append(errs, c.Alerts.validate()...)
	return errors.Join(errs...)
}

// UsedVLANs returns the sorted distinct non-zero VLANs of enabled SSIDs.
func (c *Cluster) UsedVLANs() []int {
	set := map[int]bool{}
	for _, s := range c.SSIDs {
		if !s.Disabled && s.VLAN != 0 {
			set[s.VLAN] = true
		}
	}
	out := make([]int, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

// NewSSIDID returns an SSID id not yet used in c.
func (c *Cluster) NewSSIDID() string {
	for {
		id := NewID(3)
		used := false
		for _, s := range c.SSIDs {
			if s.ID == id {
				used = true
			}
		}
		if !used {
			return id
		}
	}
}
