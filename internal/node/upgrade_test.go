package node

import (
	"bytes"
	"crypto/sha256"
	"os"
	"strings"
	"testing"
	"time"
)

func upgradeTimings() Timings {
	tm := fastTimings()
	tm.UpgradeNode = 5 * time.Second
	tm.SchedulePoll = 20 * time.Millisecond
	return tm
}

// twoNodes returns a primary and an adopted member.
func twoNodes(t *testing.T) (*bus, *tnode, *tnode) {
	t.Helper()
	b := newBus()
	p := startWith(t, b, "", upgradeTimings())
	setupPrimary(t, p)
	if _, err := p.OpenAdoption(time.Minute); err != nil {
		t.Fatal(err)
	}
	m := startWith(t, b, "", upgradeTimings())
	eventually(t, "member joins", 5*time.Second, func() bool { return m.role() == RoleMember && m.applied() > 0 })
	_, _ = p.OpenAdoption(0)
	eventually(t, "member reports", 3*time.Second, func() bool {
		v, _ := p.View()
		for _, n := range v.Nodes {
			if n.ID == m.ID() && n.Online && n.Report != nil && n.Report.Firmware != "" {
				return true
			}
		}
		return false
	})
	return b, p, m
}

func nodeState(p *tnode, id string) NodeUpgrade {
	for _, n := range p.UpgradeStatus().Nodes {
		if n.Node == id {
			return n
		}
	}
	return NodeUpgrade{}
}

func TestFirmwareRollout(t *testing.T) {
	b, p, m := twoNodes(t)
	image := bytes.Repeat([]byte("trellis-firmware "), 100000) // 1.7 MB

	if err := p.StartUpgrade(true, time.Time{}); err != ErrNoImage {
		t.Fatalf("start without image: %v", err)
	}
	img, err := p.UploadFirmware("trellis-0.3.0-sysupgrade.bin", bytes.NewReader(image))
	if err != nil {
		t.Fatal(err)
	}
	if want := sha256.Sum256(image); img.SHA256 != string(hexs(want[:])) || img.Size != int64(len(image)) || !img.Info.Valid || img.Warning != "" {
		t.Fatalf("image %+v", img)
	}

	// The member installs: verify it got the exact bytes, then "reboot" it.
	flashed := make(chan []byte, 1)
	m.sys.mu.Lock()
	m.sys.onFlash = func(path string) {
		data, _ := os.ReadFile(path)
		flashed <- data
	}
	m.sys.mu.Unlock()
	primaryFlashed := make(chan string, 1)
	p.sys.mu.Lock()
	p.sys.onFlash = func(path string) { primaryFlashed <- path }
	p.sys.mu.Unlock()

	if err := p.StartUpgrade(true, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := p.StartUpgrade(true, time.Time{}); err != ErrUpgradeRunning {
		t.Fatalf("second start: %v", err)
	}
	if err := p.DiscardFirmware(); err != ErrUpgradeRunning {
		t.Fatalf("discard while running: %v", err)
	}
	select {
	case data := <-flashed:
		if !bytes.Equal(data, image) {
			t.Fatal("member flashed different bytes")
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("member never flashed; state %+v", nodeState(p, m.ID()))
	}
	eventually(t, "primary sees the member installing", 3*time.Second, func() bool {
		st := nodeState(p, m.ID()).State
		return st == UpInstalling || st == UpRebooting
	})
	// The primary must wait for the member before touching itself.
	select {
	case <-primaryFlashed:
		t.Fatal("primary flashed before the member came back")
	case <-time.After(300 * time.Millisecond):
	}
	m.cancel()
	time.Sleep(100 * time.Millisecond)
	m2 := startWith(t, b, m.dir, upgradeTimings()) // new boot id
	eventually(t, "member upgraded", 5*time.Second, func() bool { return nodeState(p, m.ID()).State == UpDone })
	select {
	case <-primaryFlashed:
	case <-time.After(3 * time.Second):
		t.Fatalf("primary not flashed; %+v", p.UpgradeStatus())
	}
	eventually(t, "rollout finished", 2*time.Second, func() bool { return !p.UpgradeStatus().Running })
	kinds := map[string]bool{}
	for _, e := range p.Events() {
		kinds[e.Kind] = true
	}
	if !kinds[EvUpgradeStarted] || !kinds[EvNodeUpgraded] {
		t.Fatalf("events %+v", p.Events())
	}
	m2.cancel()
	p.cancel()
	time.Sleep(100 * time.Millisecond)
}

func TestFirmwareRolloutStopsOnFailure(t *testing.T) {
	_, p, m := twoNodes(t)
	// The file name no longer matters: the fake image carries the Trellis
	// marker (see TestFirmwareRequiresTrellis for one that does not).
	if _, err := p.UploadFirmware("openwrt-generic.bin", strings.NewReader("not really firmware")); err != nil {
		t.Fatal(err)
	}
	if !p.UpgradeStatus().Image.Info.Valid {
		t.Fatal("marked image refused")
	}
	m.sys.mu.Lock()
	m.sys.checkProblem = "Device linksys,mx4300 not supported by this image"
	m.sys.mu.Unlock()
	primaryFlashed := make(chan string, 1)
	p.sys.mu.Lock()
	p.sys.onFlash = func(path string) { primaryFlashed <- path }
	p.sys.mu.Unlock()
	if err := p.StartUpgrade(true, time.Time{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "member failed", 5*time.Second, func() bool {
		st := nodeState(p, m.ID())
		return st.State == UpFailed && strings.Contains(st.Detail, "not supported")
	})
	eventually(t, "rollout stopped", 2*time.Second, func() bool { return !p.UpgradeStatus().Running })
	if st := nodeState(p, p.ID()); st.State != UpCancelled {
		t.Fatalf("primary entry %+v", st)
	}
	select {
	case <-primaryFlashed:
		t.Fatal("primary flashed after a member failed")
	default:
	}

	// A refused image cannot be rolled out at all.
	p.sys.mu.Lock()
	p.sys.checkProblem = "Image metadata not present"
	p.sys.mu.Unlock()
	img, err := p.UploadFirmware("trellis.bin", strings.NewReader("junk"))
	if err != nil || img.Info.Valid || img.Info.Problem == "" {
		t.Fatalf("refused image: %+v %v", img, err)
	}
	if err := p.StartUpgrade(true, time.Time{}); err != ErrImageInvalid {
		t.Fatalf("start with refused image: %v", err)
	}
	// Members accept upgrade orders only from their primary.
	if _, err := m.UploadFirmware("x", strings.NewReader("x")); err != ErrNotPrimary {
		t.Fatalf("member upload: %v", err)
	}
	m.cancel()
	p.cancel()
	time.Sleep(100 * time.Millisecond)
}

func hexs(b []byte) []byte {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, x := range b {
		out = append(out, digits[x>>4], digits[x&15])
	}
	return out
}
