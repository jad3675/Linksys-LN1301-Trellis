package snmp

import (
	"testing"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func TestNewColumnsServed(t *testing.T) {
	st := &platform.Status{Ifaces: []platform.IfaceRadio{{Ifname: "a", Band: "2g", Role: "ap", Util: &platform.Util{Busy: 23.44, Self: 3, Other: 20.4}, TxPower: 17}},
		Clients: []platform.Client{{MAC: "aa:bb:cc:dd:ee:ff", AirCost: 862.6}}}
	d := &Data{Local: node.LocalStatus{Report: node.Report{Status: st}}, Sticky: 2}
	got := map[string]string{}
	for _, v := range Build(d) {
		got[v.OID.String()] = v.Value
	}
	base := ".1.3.6.1.4.1.8072.9999.9999.4747.1"
	for oid, want := range map[string]string{
		base + ".1.15.0":   "2",
		base + ".2.1.11.1": "234",
		base + ".2.1.12.1": "204",
		base + ".2.1.13.1": "17",
	} {
		if got[oid] != want {
			t.Errorf("%s = %q, want %q", oid, got[oid], want)
		}
	}
	found := false
	for o, v := range got {
		if len(o) > len(base+".4.1.18.") && o[:len(base+".4.1.18.")] == base+".4.1.18." && v == "863" {
			found = true
		}
	}
	if !found {
		t.Error("client air cost not served")
	}
}
