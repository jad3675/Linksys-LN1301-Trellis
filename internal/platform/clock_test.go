package platform

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestParseNTPState(t *testing.T) {
	now := time.Date(2026, 12, 21, 13, 20, 0, 0, time.UTC)
	for _, c := range []struct {
		s      string
		uptime float64
		synced bool
		age    time.Duration
	}{
		{"periodic 3 1000", 1060, true, time.Minute},
		{"stratum 2 1000.0", 1000, true, 0},
		{"step 16 500", 520, true, 20 * time.Second}, // a step vouches for the clock on its own
		{"periodic 16 1000", 1060, false, time.Minute},
		{"unsync 3 1000", 1060, false, time.Minute},
		{"periodic 3 1000", 1000 + 31*60, false, 31 * time.Minute}, // stale: ntpd stopped reporting
		{"periodic 3 1000", 1000 + 29*60, true, 29 * time.Minute},
	} {
		st := parseNTPState(c.s, c.uptime, now)
		if st.Synced != c.synced || !st.At.Equal(now.Add(-c.age)) {
			t.Errorf("%q at %v: %+v, want synced=%v age %s", c.s, c.uptime, st, c.synced, c.age)
		}
	}
	for _, bad := range []string{"", "periodic", "periodic x 1000", "periodic 3 99999"} {
		if st := parseNTPState(bad, 1000, now); st.Synced || !st.At.IsZero() {
			t.Errorf("%q: %+v", bad, st)
		}
	}
}

func TestClock(t *testing.T) {
	root := t.TempDir()
	p := &Platform{Root: root}
	if p.Clock().Synced {
		t.Fatal("synced without any ntpd event")
	}
	write := func(rel, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, rel)), 0o755)
		if err := os.WriteFile(filepath.Join(root, rel), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("proc/uptime", "18000.52 70000.00\n")
	write(ntpStateFile, "periodic 2 17900\n")
	if st := p.Clock(); !st.Synced || st.Stratum != 2 || st.Event != "periodic" {
		t.Fatalf("%+v", st)
	}
}

// The hook writes what Clock reads, for every event ntpd sends.
func TestNTPHook(t *testing.T) {
	hook, err := filepath.Abs("../../openwrt/trellis/files/trellis.ntp-hotplug")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "var/run"), 0o755)
	os.MkdirAll(filepath.Join(root, "proc"), 0o755)
	os.WriteFile(filepath.Join(root, "proc/uptime"), []byte("4321.99 1.00\n"), 0o644)
	p := &Platform{Root: root}
	for _, c := range []struct {
		action, stratum string
		want            string
		synced          bool
	}{
		{"step", "16", "step 16 4321", true},
		{"stratum", "3", "stratum 3 4321", true},
		{"periodic", "3", "periodic 3 4321", true},
		{"unsync", "3", "unsync 16 4321", false},
		{"periodic", "", "periodic 16 4321", false},
	} {
		r := ExecRunner{}
		env := []string{"ACTION=" + c.action, "TRELLIS_ROOT=" + root}
		if c.stratum != "" {
			env = append(env, "stratum="+c.stratum)
		}
		if _, _, err := r.Run(t.Context(), "", "env", append(env, "sh", hook)...); err != nil {
			t.Fatalf("%s: %v", c.action, err)
		}
		b, _ := os.ReadFile(filepath.Join(root, ntpStateFile))
		if string(b) != c.want+"\n" {
			t.Fatalf("%s/%s wrote %q, want %q", c.action, c.stratum, b, c.want)
		}
		if p.Clock().Synced != c.synced {
			t.Fatalf("%s: synced=%v", c.action, !c.synced)
		}
	}
	// Other events leave the state alone.
	ExecRunner{}.Run(t.Context(), "", "env", "ACTION=other", "TRELLIS_ROOT="+root, "sh", hook)
	if b, _ := os.ReadFile(filepath.Join(root, ntpStateFile)); string(b) != "periodic 16 4321\n" {
		t.Fatalf("unknown event rewrote the state: %q", b)
	}
}
