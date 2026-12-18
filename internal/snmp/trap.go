package snmp

import (
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
)

// EvTest is the kind of the notification sent by the "send test" button.
const EvTest = "test"

// notification numbers under trellisNotifications.
var notifyNum = map[string]uint32{
	node.EvNodeDown:          1,
	node.EvNodeUp:            2,
	node.EvBackhaulDegraded:  3,
	node.EvBackhaulRecovered: 4,
	node.EvNodeJoined:        5,
	node.EvNodeRemoved:       6,
	node.EvPrimaryChanged:    7,
	EvTest:                   8,
	node.EvRadar:             9,
	node.EvPlanApplied:       10,
	node.EvConfigRestored:    11,
	node.EvFirmwareFallback:  12,
	node.EvRoutingChanged:    13,
	node.EvRoutingRolledBack: 14,
}

// engineTimeBase makes snmpEngineTime a function of wall-clock time. All
// nodes share the cluster's engine ID for notifications, so after a
// failover the new primary must not appear to go back in time (a receiver
// drops messages more than 150 s older than it has seen). With NTP-synced
// clocks, seconds since a fixed base is monotonic across nodes.
const engineTimeBase = 1_700_000_000

// Pdus builds the varbinds of a notification.
func Pdus(ev node.Event, uptime time.Duration) ([]gosnmp.SnmpPDU, error) {
	n, ok := notifyNum[ev.Kind]
	if !ok {
		return nil, fmt.Errorf("no notification for %q", ev.Kind)
	}
	str := func(o OID, v string) gosnmp.SnmpPDU {
		return gosnmp.SnmpPDU{Name: o.String(), Type: gosnmp.OctetString, Value: clean(v)}
	}
	return []gosnmp.SnmpPDU{
		{Name: ".1.3.6.1.2.1.1.3.0", Type: gosnmp.TimeTicks, Value: uint32(uptime / (10 * time.Millisecond))},
		{Name: ".1.3.6.1.6.3.1.1.4.1.0", Type: gosnmp.ObjectIdentifier, Value: Notifications.Append(n).String()},
		str(NotifyObjects.Append(1, 0), ev.NodeName),
		str(NotifyObjects.Append(2, 0), ev.Node),
		str(NotifyObjects.Append(3, 0), ev.PeerName),
		str(NotifyObjects.Append(4, 0), ev.Detail),
	}, nil
}

func uptime() time.Duration {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	s, _ := strconv.ParseFloat(f[0], 64)
	return time.Duration(s * float64(time.Second))
}

// Client builds a sender for one target.
func Client(t config.TrapTarget, cfg config.SNMP, now time.Time) (*gosnmp.GoSNMP, error) {
	port := t.Port
	if port == 0 {
		port = 162
	}
	g := &gosnmp.GoSNMP{
		Target:    t.Host,
		Port:      uint16(port),
		Transport: "udp",
		Timeout:   3 * time.Second,
		Retries:   0,
		MaxOids:   gosnmp.MaxOids,
	}
	switch t.Version {
	case config.SNMPv2c:
		g.Version, g.Community = gosnmp.Version2c, cfg.Community
	case config.SNMPv3:
		eid, err := hex.DecodeString(cfg.EngineID)
		if err != nil {
			return nil, fmt.Errorf("engine id: %w", err)
		}
		g.Version = gosnmp.Version3
		g.SecurityModel = gosnmp.UserSecurityModel
		g.MsgFlags = gosnmp.AuthPriv
		g.SecurityParameters = &gosnmp.UsmSecurityParameters{
			UserName:                 cfg.User,
			AuthenticationProtocol:   gosnmp.SHA256,
			AuthenticationPassphrase: cfg.AuthPass,
			PrivacyProtocol:          gosnmp.AES,
			PrivacyPassphrase:        cfg.PrivPass,
			AuthoritativeEngineID:    string(eid),
			AuthoritativeEngineBoots: 1,
			AuthoritativeEngineTime:  uint32(now.Unix() - engineTimeBase),
		}
	default:
		return nil, fmt.Errorf("unsupported version %q", t.Version)
	}
	return g, nil
}

// Send delivers ev to every configured receiver. Errors are returned per
// receiver; one bad receiver does not stop the others.
func Send(ev node.Event, cfg config.SNMP) []error {
	if !cfg.Enabled || len(cfg.Traps) == 0 {
		return nil
	}
	if _, ok := notifyNum[ev.Kind]; !ok {
		return nil // events without a notification (upgrades) stay in the log
	}
	pdus, err := Pdus(ev, uptime())
	if err != nil {
		return []error{err}
	}
	var errs []error
	for _, t := range cfg.Traps {
		g, err := Client(t, cfg, time.Now())
		if err == nil {
			err = g.Connect()
		}
		if err == nil {
			_, err = g.SendTrap(gosnmp.SnmpTrap{Variables: pdus})
			g.Conn.Close()
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("trap to %s: %w", net.JoinHostPort(t.Host, strconv.Itoa(t.Port)), err))
		}
	}
	return errs
}
