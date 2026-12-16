package platform

import (
	"testing"
	"time"
)

func TestStationRateKinds(t *testing.T) {
	out := `Station 02:aa:bb:cc:dd:01 (on phy2-mesh0)
	tx packets:	1200
	tx bitrate:	864.6 MBit/s 80MHz HE-MCS 9 HE-NSS 2 HE-GI 0 HE-DCM 0
	rx bitrate:	6.0 MBit/s
Station 02:aa:bb:cc:dd:02 (on phy2-mesh0)
	tx bitrate:	6.0 MBit/s
	rx bitrate:	433.3 MBit/s VHT-MCS 9 80MHz VHT-NSS 1`
	s := ParseStationDump(out)
	if !s[0].TxMCS || s[0].RxMCS || s[0].TxPackets != 1200 {
		t.Errorf("first: %+v", s[0])
	}
	if s[1].TxMCS || !s[1].RxMCS {
		t.Errorf("second: %+v", s[1])
	}
}

func TestLinkTracker(t *testing.T) {
	var lt linkTracker
	t0 := time.Unix(1_800_000_000, 0)
	st := func(pkts uint64, rate float64, mcs bool) Station {
		return Station{MAC: "02:aa", TxPackets: pkts, TxRate: rate, TxMCS: mcs, RxRate: 6}
	}
	// First sight of an idle link: no data rate known yet, not 6 Mbit/s.
	if lr := lt.observe(st(100, 6, false), t0); lr.Tx != 0 || !lr.Idle {
		t.Fatalf("first idle sample: %+v", lr)
	}
	// Traffic: 2000 packets in 10 s at an HE rate.
	if lr := lt.observe(st(2100, 864.6, true), t0.Add(10*time.Second)); lr.Tx != 864.6 || lr.Idle || lr.Age != 0 {
		t.Fatalf("busy: %+v", lr)
	}
	// Traffic stops; the last frame is a basic-rate one. The rate is held,
	// the link is idle, and the age grows.
	if lr := lt.observe(st(2110, 6, false), t0.Add(70*time.Second)); lr.Tx != 864.6 || !lr.Idle || lr.Age != 60 {
		t.Fatalf("idle after traffic: %+v", lr)
	}
	// A second collection within 2 s does not reset the activity window.
	if lr := lt.observe(st(2111, 6, false), t0.Add(71*time.Second)); !lr.Idle {
		t.Fatalf("quick re-read: %+v", lr)
	}
	// The peer reconnects: counters restart, the held rate survives.
	if lr := lt.observe(st(5, 6, false), t0.Add(80*time.Second)); lr.Tx != 864.6 {
		t.Fatalf("after reconnect: %+v", lr)
	}
	// Legacy rx never replaces an unknown rx.
	if lr := lt.observe(st(5, 6, false), t0.Add(90*time.Second)); lr.Rx != 0 {
		t.Fatalf("rx from a legacy frame: %+v", lr)
	}
	lt.forget(t0.Add(48 * time.Hour))
	if len(lt.peers) != 0 {
		t.Fatal("stale peer kept")
	}
}
