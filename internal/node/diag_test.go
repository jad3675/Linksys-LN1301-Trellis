package node

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func TestDiagBundle(t *testing.T) {
	_, p, m := twoNodes(t)
	doc, err := p.Mutate(func(c *config.Cluster) error {
		c.SNMP.Enabled = true
		c.SNMP.User = "zabbix"
		c.SNMP.EngineID = config.NewEngineID()
		c.SNMP.AuthPass = "AUTHPASS-secret"
		c.SNMP.PrivPass = "PRIVPASS-secret"
		c.SNMP.V2c = true
		c.SNMP.Community = "COMMUNITY-secret"
		c.SNMP.Sources = []string{"192.168.1.10"}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	secrets := []string{"hunter2hunter2", doc.AdminHash, doc.Backhaul.Key, "AUTHPASS-secret", "PRIVPASS-secret", "COMMUNITY-secret"}
	for _, s := range secrets {
		if len(s) < 8 {
			t.Fatalf("secret %q too short to search for", s)
		}
	}
	eventually(t, "member applies", 3*time.Second, func() bool { return m.applied() == doc.Version })

	ctx := context.Background()
	b, err := p.Diag(ctx, DiagAll)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range b.Files {
		files[f.Name] = string(f.Data)
	}
	pd, md := p.diagDir(p.ID()), p.diagDir(m.ID())
	for _, want := range []string{
		"README.txt", "cluster/view.json", "cluster/events.json", "cluster/upgrade.json",
		pd + "/logs/logread.txt", pd + "/trellis/state.json", pd + "/trellis/report.json",
		md + "/logs/logread.txt", md + "/trellis/state.json", md + "/trellis/report.json",
	} {
		if _, ok := files[want]; !ok {
			t.Errorf("bundle has no %s", want)
		}
	}
	if !strings.Contains(files[md+"/trellis/state.json"], `"role":"member"`) && !strings.Contains(files[md+"/trellis/state.json"], `"role": "member"`) {
		t.Errorf("member state: %s", files[md+"/trellis/state.json"])
	}
	if !strings.Contains(files[pd+"/trellis/state.json"], `"user": "zabbix"`) {
		t.Errorf("non-secret SNMP user missing: %s", files[pd+"/trellis/state.json"])
	}
	for name, body := range files {
		for _, s := range secrets {
			if strings.Contains(body, s) {
				t.Errorf("%s leaks %q", name, s)
			}
		}
	}

	// The archive round-trips.
	var buf bytes.Buffer
	if err := platform.WriteDiagArchive(&buf, b.Name, b.Files, time.Now()); err != nil {
		t.Fatal(err)
	}
	back, err := platform.ReadDiagArchive(&buf, 1<<30)
	if err != nil || len(back) != len(b.Files) || back[0].Name != b.Name+"/README.txt" {
		t.Fatalf("round trip: %d files, err %v", len(back), err)
	}

	// One member alone, and this node alone.
	one, err := p.Diag(ctx, m.ID())
	if err != nil || !strings.Contains(one.Name, md) {
		t.Fatalf("member bundle %v: %v", one, err)
	}
	self, err := p.Diag(ctx, "")
	if err != nil || !strings.Contains(self.Name, pd) {
		t.Fatalf("self bundle: %v", err)
	}
	// A member cannot gather other nodes, but can give its own.
	if _, err := m.Diag(ctx, DiagAll); err != ErrNotPrimary {
		t.Errorf("member all: %v", err)
	}
	if _, err := m.Diag(ctx, ""); err != nil {
		t.Errorf("member self: %v", err)
	}
	if _, err := p.Diag(ctx, "nosuchnode"); err != ErrNoSuchNode {
		t.Errorf("unknown node: %v", err)
	}

	// A node that is down gets ERROR.txt; the rest still arrives.
	m.cancel()
	eventually(t, "member server down", 3*time.Second, func() bool {
		_, err := p.memberDiag(ctx, m.ID())
		return err != nil
	})
	start := time.Now()
	b, err = p.Diag(ctx, DiagAll)
	if err != nil {
		t.Fatal(err)
	}
	files = map[string]string{}
	for _, f := range b.Files {
		files[f.Name] = string(f.Data)
	}
	if _, ok := files[md+"/ERROR.txt"]; !ok {
		t.Error("no ERROR.txt for the dead member")
	}
	if _, ok := files[pd+"/trellis/state.json"]; !ok {
		t.Error("primary's own files missing when a member is down")
	}
	if !strings.Contains(files["README.txt"], "NOT COLLECTED") {
		t.Errorf("README: %s", files["README.txt"])
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("dead member held the bundle for %s", d)
	}
}
