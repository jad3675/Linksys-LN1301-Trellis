package node

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/devhist"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func TestDeviceHistoryAcrossCluster(t *testing.T) {
	b := newBus()
	dir := t.TempDir()
	p := start(t, b, dir)
	m := start(t, b, "")
	setupPrimary(t, p)
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	eventually(t, "both applied", 5*time.Second, func() bool { return m.applied() == p.version() && p.applied() == p.version() })
	const pMesh, mMesh, phone = "02:00:00:00:10:01", "02:00:00:00:10:02", "b6:00:00:00:00:01"
	ap5 := func(n *tnode) string {
		for _, ap := range apsOf(n) {
			if ap.Band == config.Band5G {
				return ap.Ifname
			}
		}
		t.Fatal("no 5 GHz AP")
		return ""
	}
	cl := platform.Client{MAC: phone, Ifname: ap5(p), Signal: -72, Connected: 100, TxBytes: 1 << 20, RxBytes: 1 << 18, Hostname: "pixel",
		Caps: &platform.ClientCaps{FT: true}}
	p.sys.setStatus(radioStatus(p, 1, pMesh, mMesh, 1, 36, cl))
	m.sys.setStatus(radioStatus(m, 2, mMesh, pMesh, 11, 52))
	eventually(t, "phone in the history", 3*time.Second, func() bool {
		d, err := p.Device(phone)
		return err == nil && d.Connected && d.Name == "pixel"
	})

	// The phone moves to the member, using fast roaming.
	cl.Ifname, cl.Connected, cl.Signal = ap5(m), 1, -55
	p.sys.setStatus(radioStatus(p, 1, pMesh, mMesh, 1, 36))
	m.sys.setStatus(radioStatus(m, 2, mMesh, pMesh, 11, 52, cl))
	eventually(t, "roam recorded", 3*time.Second, func() bool {
		d, err := p.Device(phone)
		return err == nil && len(d.Events) >= 2 && d.Events[0].Kind == devhist.Roam
	})
	d, _ := p.Device(phone)
	e := d.Events[0]
	if e.From != p.ID() || e.Node != m.ID() || !e.FT || d.Nodes[m.ID()] == "" || d.NodeName == "" {
		t.Fatalf("roam: %+v nodes %v", e, d.Nodes)
	}
	if len(d.Hours) == 0 || d.Hours[len(d.Hours)-1].N == 0 || d.Hours[len(d.Hours)-1].Avg == 0 {
		t.Fatalf("hours: %+v", d.Hours)
	}
	list, err := p.Devices()
	if err != nil || len(list.Devices) != 1 || list.Devices[0].Roams24 != 1 || !list.Devices[0].FT {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err := p.Device("02:99:99:99:99:99"); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("unknown device: %v", err)
	}

	// Keeps dropping on a network that offers fast roaming, without using
	// it: the insight suggests turning it off there.
	p.mu.Lock()
	dev := p.devs.store.Devices[phone]
	dev.FT, dev.SSID = false, "HomeNet"
	now := time.Now()
	for i := 0; i < 4; i++ {
		dev.Events = append(dev.Events, devhist.Event{At: now.Add(-time.Duration(i) * time.Minute), Kind: devhist.Reconnect})
	}
	p.mu.Unlock()
	v, err := p.Wifi()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, in := range v.Insights {
		if strings.Contains(in.Title, "pixel keeps reconnecting") {
			found = strings.Contains(in.Detail, "turning it off for that network") && in.Action == "client:"+phone
		}
	}
	if !found {
		t.Fatalf("no drop insight: %+v", v.Insights)
	}

	// Saved on shutdown, read back on start.
	p.mu.Lock()
	p.devicesSaveLocked(time.Now())
	p.mu.Unlock()
	if _, err := devhistRead(filepath.Join(dir, devicesFile)); err != nil {
		t.Fatal(err)
	}
}

func devhistRead(path string) (*devhist.Store, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return devhist.Decode(b)
}
