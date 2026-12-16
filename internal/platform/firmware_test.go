package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fwRunner struct{ fail, trellis bool }

func (r fwRunner) Run(ctx context.Context, stdin, name string, args ...string) (string, string, error) {
	switch name {
	case "fwtool":
		meta := `{ "metadata_version": "1.1", "compat_version": "1.0", "supported_devices":["linksys,mx4300"], "version": { "dist": "OpenWrt", "version": "25.12.6", "revision": "r33311-981c978eff", "target": "qualcommax/ipq807x", "board": "linksys_mx4300" } }`
		if r.trellis { // as the Trellis build stamps it
			meta = strings.TrimSuffix(meta, " }") + `, "trellis": { "version": "0.6.0-r1", "openwrt": "25.12.6" } }`
		}
		return "", "", os.WriteFile(args[2], []byte(meta), 0o644)
	case "sysupgrade":
		if r.fail {
			// What sysupgrade -T printed for a wrong board on the real image.
			return "", "Wed Dec 16 01:19:49 UTC 2026 upgrade: Device linksys,mx5300 not supported by this image\n" +
				"Wed Dec 16 01:19:49 UTC 2026 upgrade: Supported devices: linksys,mx4300\nImage check failed.\n", errors.New("exit status 1")
		}
		return "", "", nil
	}
	return "", "", errors.New("unexpected " + name)
}

func TestFirmwareCheck(t *testing.T) {
	img := filepath.Join(t.TempDir(), "image.bin")
	os.WriteFile(img, []byte("x"), 0o600)
	fi, err := (&Platform{R: fwRunner{}, Root: "/"}).FirmwareCheck(img)
	if err != nil || !fi.Valid || fi.Version != "25.12.6" || fi.Devices[0] != "linksys,mx4300" || fi.Target != "qualcommax/ipq807x" {
		t.Fatalf("%+v %v", fi, err)
	}
	if fi.Trellis != "" {
		t.Errorf("plain OpenWrt image read as Trellis %q", fi.Trellis)
	}
	if fi, _ := (&Platform{R: fwRunner{trellis: true}, Root: "/"}).FirmwareCheck(img); fi.Trellis != "0.6.0-r1" {
		t.Errorf("trellis marker: %+v", fi)
	}
	fi, err = (&Platform{R: fwRunner{fail: true}, Root: "/"}).FirmwareCheck(img)
	if err != nil || fi.Valid || !strings.HasPrefix(fi.Problem, "Device linksys,mx5300 not supported by this image; Supported devices") {
		t.Fatalf("%+v %v", fi, err)
	}
	if _, err := os.Stat(img + ".meta.json"); !os.IsNotExist(err) {
		t.Fatal("metadata file left behind")
	}
}
