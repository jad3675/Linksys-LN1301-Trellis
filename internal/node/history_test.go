package node

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

func TestHistoryRestoreAndImport(t *testing.T) {
	b := newBus()
	p := start(t, b, "")
	m := start(t, b, "")
	setupPrimary(t, p)
	v0 := p.version()
	// Change 1: channels and steering, as the admin.
	if _, err := p.Mutate(func(c *config.Cluster) error {
		c.Nodes[0].Channel5G = "52"
		c.Wifi.Steer = config.SteerOn
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	v1 := p.version()
	// A node joins after that.
	if _, err := p.ButtonPressed(); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, p, EvNodeJoined, 5*time.Second)
	if err := p.ChangePassword("correct horse battery", "another-password-2"); err != nil {
		t.Fatal(err)
	}

	h, err := p.History()
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(h); i++ {
		if h[i].Version >= h[i-1].Version {
			t.Fatalf("history not newest first: %d then %d", h[i-1].Version, h[i].Version)
		}
	}
	if h[len(h)-1].Version != v0 {
		t.Fatalf("oldest %d, want %d", h[len(h)-1].Version, v0)
	}
	srcs := map[uint64]string{}
	for _, e := range h {
		srcs[e.Version] = e.Source
		if e.Doc != nil {
			t.Error("history list includes documents")
		}
	}
	if srcs[v1] != SrcAdmin || srcs[v1+1] != SrcAdoption {
		t.Errorf("sources: %v", srcs)
	}

	// Restoring v0 undoes the channel and steering changes but keeps the
	// member that joined later and the current password.
	pv, err := p.RestoreVersion(v0, true)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(pv.Changes, "\n")
	if !strings.Contains(joined, "channel 5 GHz: 52 → (none)") || !strings.Contains(joined, "steer: on → (none)") || strings.Contains(joined, "removed") || strings.Contains(joined, "admin") {
		t.Fatalf("preview:\n%s", joined)
	}
	before := p.version()
	if p.version() != before {
		t.Fatal("dry run changed the version")
	}
	if _, err := p.RestoreVersion(v0, false); err != nil {
		t.Fatal(err)
	}
	cluster := func() *config.Cluster {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.st.Cluster.Clone()
	}
	c := cluster()
	if c.Nodes[0].Channel5G != "" || c.Wifi.Steer != "" || len(c.Nodes) != 2 || !p.CheckAdmin("another-password-2") {
		t.Fatalf("restore wrong: %+v", c)
	}
	if _, ok := c.Node(m.ID()); !ok {
		t.Fatal("member lost by restore")
	}
	waitEvent(t, p, EvConfigRestored, 5*time.Second)
	if _, err := p.RestoreVersion(v0, false); err != ErrNoChange {
		t.Errorf("restoring the same again: %v", err)
	}
	if _, err := p.RestoreVersion(9999, true); err != ErrNoVersion {
		t.Errorf("unknown version: %v", err)
	}

	// Export, change something, import the export back.
	doc, _ := p.Export()
	raw, _ := json.Marshal(doc)
	if _, err := p.Mutate(func(c *config.Cluster) error { c.Roaming = !c.Roaming; return nil }); err != nil {
		t.Fatal(err)
	}
	pv, err = p.Import(raw, true)
	if err != nil || len(pv.Changes) != 1 || !strings.HasPrefix(pv.Changes[0], "roaming:") {
		t.Fatalf("import preview: %+v %v", pv, err)
	}
	if _, err := p.Import(raw, false); err != nil {
		t.Fatal(err)
	}
	if cluster().Roaming != doc.Roaming {
		t.Error("import did not restore")
	}
	if _, err := p.Import([]byte(`{"hello":1}`), true); err != ErrBadDocument {
		t.Errorf("junk import: %v", err)
	}
	// The history survives a restart of the agent's memory.
	p.mu.Lock()
	n := len(p.hist.entries)
	p.hist = historyState{}
	p.historyLoadLocked()
	n2 := len(p.hist.entries)
	p.mu.Unlock()
	if n2 != n {
		t.Errorf("history reload: %d vs %d", n2, n)
	}
}
