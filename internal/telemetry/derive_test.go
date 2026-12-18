package telemetry

import (
	"testing"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func TestUtilisationSplitsTransmit(t *testing.T) {
	prev := &platform.Air{Freq: 5745, Active: 1000, Busy: 100, Rx: 50, Tx: 20}
	cur := &platform.Air{Freq: 5745, Active: 11000, Busy: 6100, Rx: 2050, Tx: 1020}
	u, ok := Utilisation(prev, cur)
	if !ok || u.Busy != 60 || u.Self != 30 || u.Tx != 10 || u.Other != 30 {
		t.Fatalf("%+v %v", u, ok)
	}
}
