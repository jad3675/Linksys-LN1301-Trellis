package platform

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// FirmwareInfo describes an image file as the device itself judges it.
type FirmwareInfo struct {
	Dist     string   `json:"dist,omitempty"`
	Version  string   `json:"version,omitempty"`
	Revision string   `json:"revision,omitempty"`
	Target   string   `json:"target,omitempty"`
	Devices  []string `json:"devices,omitempty"`
	// Trellis is the Trellis version stamped into the image's metadata by
	// the Trellis build. Empty for any other image, plain OpenWrt included.
	Trellis string `json:"trellis,omitempty"`
	// Valid means `sysupgrade -T` accepted the image for this board.
	Valid   bool   `json:"valid"`
	Problem string `json:"problem,omitempty"`
}

type fwMeta struct {
	Devices []string `json:"supported_devices"`
	Version struct {
		Dist     string `json:"dist"`
		Version  string `json:"version"`
		Revision string `json:"revision"`
		Target   string `json:"target"`
	} `json:"version"`
	Trellis struct {
		Version string `json:"version"`
	} `json:"trellis"`
}

// FirmwareCheck reads the image's metadata and asks sysupgrade whether
// this device would accept it. Board, metadata and checksum checks are
// sysupgrade's own; nothing is written to flash.
func (p *Platform) FirmwareCheck(path string) (*FirmwareInfo, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	fi := &FirmwareInfo{}
	meta := path + ".meta.json"
	defer os.Remove(meta)
	if _, _, err := p.runErr("", "fwtool", "-q", "-i", meta, path); err == nil {
		var m fwMeta
		if b, err := os.ReadFile(meta); err == nil && json.Unmarshal(b, &m) == nil {
			fi.Dist, fi.Version, fi.Revision, fi.Target = m.Version.Dist, m.Version.Version, m.Version.Revision, m.Version.Target
			fi.Devices = m.Devices
			fi.Trellis = m.Trellis.Version
		}
	}
	out, errOut, err := p.runErr("", "sysupgrade", "-T", path)
	if err == nil {
		fi.Valid = true
		return fi, nil
	}
	// sysupgrade explains itself in a few lines; keep the useful ones.
	var why []string
	for _, l := range strings.Split(out+"\n"+errOut, "\n") {
		l = strings.TrimSpace(l)
		if i := strings.Index(l, "upgrade: "); i >= 0 {
			l = l[i+len("upgrade: "):]
		}
		if l == "" || strings.HasPrefix(l, "Use sysupgrade -F") {
			continue
		}
		why = append(why, l)
	}
	fi.Problem = strings.Join(why, "; ")
	if fi.Problem == "" {
		fi.Problem = fmt.Sprintf("image check failed: %v", err)
	}
	return fi, nil
}

// Flash starts sysupgrade (keeping configuration) in its own session and
// returns. sysupgrade stops every process, this one included, and reboots.
func (p *Platform) Flash(path string) error {
	logf, _ := os.Create("/tmp/trellis-sysupgrade.log")
	cmd := exec.Command("/sbin/sysupgrade", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if logf != nil {
		cmd.Stdout, cmd.Stderr = logf, logf
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
