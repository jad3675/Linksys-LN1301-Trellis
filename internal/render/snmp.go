package render

import (
	"strconv"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

// SNMP fixed values.
const (
	// TrellisOID is the root of TRELLIS-MIB. It sits in the net-snmp
	// "playpen" (netSnmpPlaypen.4747), which is set aside for exactly this
	// kind of local use; see mibs/TRELLIS-MIB.txt.
	TrellisOID = ".1.3.6.1.4.1.8072.9999.9999.4747"
	// SNMPPassProg is the pass_persist helper; it execs `trellis snmp-pass`.
	SNMPPassProg = "/usr/libexec/trellis-snmp"
)

// snmp renders /etc/config/snmpd. Every existing section is removed: the
// stock file grants a "public" read community to everyone and a "private"
// write community to localhost, and neither may survive.
func (r *renderer) snmp() {
	in := r.in
	if in.Snmpd == nil || len(in.Snmpd.Sections) == 0 {
		return
	}
	b := &r.b
	const c = "snmpd"
	for _, s := range in.Snmpd.Sections {
		b.Delete(c, s.Name)
	}
	var sc config.SNMP
	if in.Cluster != nil {
		sc = in.Cluster.SNMP
	}
	on := !in.Seeking && sc.Enabled
	b.Section(c, "general", "snmpd")
	b.SetBool(c, "general", "enabled", on)
	if !on {
		return
	}
	// The init script only creates v3 users when snmp_version says so.
	if sc.V2c {
		b.Set(c, "general", "snmp_version", "v1/v2c/v3")
	} else {
		b.Set(c, "general", "snmp_version", "v3")
	}

	b.Section(c, "agent", "agent")
	b.Set(c, "agent", "agentaddress", "UDP:161,UDP6:161")

	b.Section(c, "system", "system")
	b.Set(c, "system", "sysName", in.Hostname)
	if sc.Location != "" {
		b.Set(c, "system", "sysLocation", sc.Location)
	}
	if sc.Contact != "" {
		b.Set(c, "system", "sysContact", sc.Contact)
	}
	b.Set(c, "system", "sysObjectID", TrellisOID+".3.1")

	// Engine ID from the bridge MAC: stable across reboots and reflashes.
	b.Section(c, "engineid", "engineid")
	b.Set(c, "engineid", "engineidtype", "3")
	b.Set(c, "engineid", "engineidnic", Bridge)

	b.Section(c, "v3user", "v3")
	b.Set(c, "v3user", "username", sc.User)
	b.Set(c, "v3user", "auth_type", "SHA-256")
	b.Set(c, "v3user", "auth_pass", sc.AuthPass)
	b.Set(c, "v3user", "privacy_type", "AES")
	b.Set(c, "v3user", "privacy_pass", sc.PrivPass)

	if sc.V2c {
		for i, src := range sc.Sources {
			p, err := config.ParseSource(src)
			if err != nil {
				continue // validation already refused it
			}
			sec, typ := "v2c_src"+strconv.Itoa(i), "com2sec"
			if p.Addr().Is6() {
				typ = "com2sec6"
			}
			b.Section(c, sec, typ)
			b.Set(c, sec, "secname", "trellis_ro")
			b.Set(c, sec, "source", p.String())
			b.Set(c, sec, "community", sc.Community)
		}
		b.Section(c, "v2c_group", "group")
		b.Set(c, "v2c_group", "group", "trellis_ro")
		b.Set(c, "v2c_group", "version", "v2c")
		b.Set(c, "v2c_group", "secname", "trellis_ro")
		b.Section(c, "view_all", "view")
		b.Set(c, "view_all", "viewname", "all")
		b.Set(c, "view_all", "type", "included")
		b.Set(c, "view_all", "oid", ".1")
		b.Section(c, "v2c_access", "access")
		for _, kv := range [][2]string{
			{"group", "trellis_ro"}, {"context", "none"}, {"version", "v2c"}, {"level", "noauth"},
			{"prefix", "exact"}, {"read", "all"}, {"write", "none"}, {"notify", "none"},
		} {
			b.Set(c, "v2c_access", kv[0], kv[1])
		}
	}

	b.Section(c, "trellis", "pass")
	b.Set(c, "trellis", "miboid", TrellisOID)
	b.Set(c, "trellis", "prog", SNMPPassProg)
	b.SetBool(c, "trellis", "persist", true)
}
