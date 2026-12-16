package node

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFirmwareRequiresTrellis(t *testing.T) {
	_, p, m := twoNodes(t)

	// Plain OpenWrt (no marker): refused on upload, cannot be started.
	p.sys.mu.Lock()
	p.sys.notTrellis = true
	p.sys.mu.Unlock()
	img, err := p.UploadFirmware("openwrt-25.12.7-qualcommax-ipq807x-linksys_mx4300-squashfs-sysupgrade.bin", bytes.NewReader([]byte("stock")))
	if err != nil {
		t.Fatal(err)
	}
	if img.Info.Valid || !strings.HasPrefix(img.Info.Problem, "not a Trellis image") {
		t.Fatalf("stock image accepted: %+v", img.Info)
	}
	if err := p.StartUpgrade(true, time.Time{}); err != ErrImageInvalid {
		t.Fatalf("start with stock image: %v", err)
	}
	// A Trellis-named file is judged by its contents, not its name.
	img, _ = p.UploadFirmware("trellis-totally-sysupgrade.bin", bytes.NewReader([]byte("stock")))
	if img.Info.Valid {
		t.Fatal("name alone made an image acceptable")
	}

	// A marked image passes on the primary; a member whose own check finds
	// no marker refuses it anyway.
	p.sys.mu.Lock()
	p.sys.notTrellis = false
	p.sys.mu.Unlock()
	m.sys.mu.Lock()
	m.sys.notTrellis = true
	m.sys.mu.Unlock()
	if img, err = p.UploadFirmware("trellis-sysupgrade.bin", bytes.NewReader([]byte("trellis"))); err != nil || !img.Info.Valid || img.Warning != "" {
		t.Fatalf("marked image: %+v %v", img, err)
	}
	if err := p.StartUpgrade(false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "member refuses", 5*time.Second, func() bool {
		st := p.UpgradeStatus()
		return !st.Running && len(st.Nodes) == 1 && st.Nodes[0].State == UpFailed && strings.Contains(st.Nodes[0].Detail, "not a Trellis image")
	})
}

func TestFirmwareDowngradeWarning(t *testing.T) {
	_, p, _ := twoNodes(t)
	p.opt.Version = "0.6.0-r1"
	p.sys.mu.Lock()
	p.sys.imageVersion = "0.5.0-r1"
	p.sys.mu.Unlock()
	img, err := p.UploadFirmware("trellis-sysupgrade.bin", bytes.NewReader([]byte("old")))
	if err != nil || !img.Info.Valid || !strings.Contains(img.Warning, "older than the 0.6.0-r1") {
		t.Fatalf("downgrade: %+v %v", img, err)
	}
}

func TestOlderVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.5.0-r1", "0.6.0-r1", true},
		{"0.6.0-r1", "0.6.0-r2", true},
		{"0.10.0-r1", "0.9.0-r1", false},
		{"0.6.0-r1", "0.6.0-r1", false},
		{"v0.5.0", "0.5.1", true},
		{"dev", "0.6.0-r1", false},
		{"0.6.0-r1", "", false},
	} {
		if got := olderVersion(c.a, c.b); got != c.want {
			t.Errorf("olderVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
