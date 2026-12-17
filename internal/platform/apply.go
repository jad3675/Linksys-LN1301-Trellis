package platform

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ManagedConfigs are the UCI packages the renderer writes.
var ManagedConfigs = []string{"network", "wireless", "system", "dropbear", "snmpd"}

const authorizedKeys = "etc/dropbear/authorized_keys"

// Snapshot holds the committed content of managed files before an apply.
type Snapshot map[string][]byte // root-relative path -> content (nil = absent)

func (p *Platform) snapshot() (Snapshot, error) {
	s := Snapshot{}
	paths := []string{authorizedKeys}
	for _, c := range ManagedConfigs {
		paths = append(paths, "etc/config/"+c)
	}
	for _, rel := range paths {
		b, err := p.readFile(rel)
		switch {
		case err == nil:
			s[rel] = b
		case os.IsNotExist(err):
			s[rel] = nil
		default:
			return nil, err
		}
	}
	return s, nil
}

func (p *Platform) restore(s Snapshot) error {
	for rel, content := range s {
		full := p.path(rel)
		if content == nil {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		mode := os.FileMode(0o644)
		if rel == authorizedKeys {
			mode = 0o600
		}
		if err := writeAtomic(full, content, mode); err != nil {
			return err
		}
	}
	return nil
}

// ApplyResult reports what an apply did.
type ApplyResult struct {
	Changed  bool
	Previous Snapshot // pass to Rollback to undo
}

// Apply runs the batch script, commits, writes SSH keys and reloads the
// affected services. If the committed result is byte-identical to what was
// there, nothing is reloaded. A failing batch leaves the system untouched.
//
// keys == nil means "do not manage authorized_keys" (a seeking node keeps
// whatever access the stock image allows).
func (p *Platform) Apply(script string, keys []string) (*ApplyResult, error) {
	return p.apply(script, keys, false)
}

// ApplyQuiet commits like Apply but does not reload: the caller moved the
// radios live with channel switch announcements and only the stored
// channel is catching up. reload_config's checksum for the wireless package
// is refreshed so a later, unrelated reload does not restart the radios
// for this either; the radios read the stored channel on their next
// restart and land where they already are.
func (p *Platform) ApplyQuiet(script string, keys []string) (*ApplyResult, error) {
	res, err := p.apply(script, keys, true)
	if err != nil || res == nil || !res.Changed {
		return res, err
	}
	p.refreshReloadSum("wireless")
	return res, nil
}

const reloadSums = "var/run/config.md5"

// refreshReloadSum updates reload_config's record of a package, which is
// the md5 of `uci show <pkg>` stored against /var/run/config.check/<pkg>.
func (p *Platform) refreshReloadSum(pkg string) {
	b, err := p.readFile(reloadSums)
	if err != nil {
		return
	}
	show, err := p.run("", "uci", "show", pkg)
	if err != nil {
		return
	}
	sum := md5.Sum([]byte(show))
	want := "/var/run/config.check/" + pkg
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	found := false
	for i, l := range lines {
		if f := strings.Fields(l); len(f) == 2 && f[1] == want {
			lines[i] = hex.EncodeToString(sum[:]) + "  " + want
			found = true
		}
	}
	if !found {
		return
	}
	_ = writeAtomic(p.path(reloadSums), []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func (p *Platform) apply(script string, keys []string, quiet bool) (*ApplyResult, error) {
	// Only packages that exist are touched: `uci commit` fails on a missing
	// one, and the renderer never writes to a package it could not read.
	var present []string
	for _, c := range ManagedConfigs {
		if _, err := os.Stat(p.path("etc/config/" + c)); err == nil {
			present = append(present, c)
		}
	}
	for _, c := range present {
		// Discard any uncommitted edits someone left in /tmp/.uci.
		_, _ = p.run("", "uci", "revert", c)
	}
	before, err := p.snapshot()
	if err != nil {
		return nil, fmt.Errorf("snapshot: %w", err)
	}
	// uci batch exits 0 even when individual commands fail, so any stderr
	// output is treated as failure.
	if _, stderr, err := p.runErr(script, "uci", "batch"); err != nil || strings.TrimSpace(stderr) != "" {
		for _, c := range present {
			_, _ = p.run("", "uci", "revert", c)
		}
		if err == nil {
			err = fmt.Errorf("uci batch reported: %s", strings.TrimSpace(stderr))
		}
		return nil, err
	}
	for _, c := range present {
		if _, err := p.run("", "uci", "commit", c); err != nil {
			_ = p.restore(before)
			return nil, fmt.Errorf("commit %s: %w", c, err)
		}
	}
	if keys != nil {
		content := strings.Join(keys, "\n")
		if content != "" {
			content += "\n"
		}
		if err := os.MkdirAll(filepath.Dir(p.path(authorizedKeys)), 0o700); err != nil {
			_ = p.restore(before)
			return nil, err
		}
		if err := writeAtomic(p.path(authorizedKeys), []byte(content), 0o600); err != nil {
			_ = p.restore(before)
			return nil, err
		}
	}
	after, err := p.snapshot()
	if err != nil {
		return nil, err
	}
	res := &ApplyResult{Previous: before}
	for k, v := range after {
		if !bytes.Equal(v, before[k]) {
			res.Changed = true
			break
		}
	}
	if res.Changed && !quiet {
		if _, err := p.run("", "reload_config"); err != nil {
			return res, fmt.Errorf("reload_config: %w", err)
		}
	}
	return res, nil
}

// Rollback restores a snapshot and reloads.
func (p *Platform) Rollback(s Snapshot) error {
	if err := p.restore(s); err != nil {
		return err
	}
	_, err := p.run("", "reload_config")
	return err
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".trellis-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// WriteFileAtomic is exported for the state store.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	return writeAtomic(path, data, mode)
}

// Reboot restarts the device.
func (p *Platform) Reboot() {
	_, _ = p.run("", "reboot")
}
