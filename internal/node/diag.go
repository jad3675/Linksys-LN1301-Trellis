package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Diagnostic bundles: a node's logs, system and network state and its
// Trellis state, with secrets redacted on the node that collects them. The
// primary can gather every node's bundle into one archive.

// ErrDiagBusy means a bundle is already being collected.
var ErrDiagBusy = errors.New("a diagnostic bundle is already being collected")

// DiagAll asks for every node in the roster.
const DiagAll = "all"

const (
	maxDiagBundle = 32 << 20 // one member's compressed bundle
	diagTimeout   = 2 * time.Minute
)

// DiagBundle is an archive ready to send.
type DiagBundle struct {
	Name  string // directory inside the archive and base file name
	Files []platform.DiagFile
}

// Diag collects the bundle for node (this node when empty) or, with
// DiagAll on the primary, for every node in the roster.
func (a *Agent) Diag(ctx context.Context, node string) (*DiagBundle, error) {
	if !a.diagMu.TryLock() {
		return nil, ErrDiagBusy
	}
	defer a.diagMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, diagTimeout)
	defer cancel()
	stamp := time.Now().UTC().Format("20060102-150405")

	if node == "" || node == a.id.ID {
		return &DiagBundle{Name: "trellis-" + a.diagDir(a.id.ID) + "-" + stamp, Files: a.localDiag(ctx)}, nil
	}

	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return nil, ErrNotPrimary
	}
	var ids []string
	if node == DiagAll {
		for _, n := range a.st.Cluster.Nodes {
			ids = append(ids, n.ID)
		}
	} else if a.st.Cluster.IsMember(node) {
		ids = []string{node}
	} else {
		a.mu.Unlock()
		return nil, ErrNoSuchNode
	}
	a.mu.Unlock()

	if node != DiagAll {
		files, err := a.memberDiag(ctx, node)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
		}
		return &DiagBundle{Name: "trellis-" + a.diagDir(node) + "-" + stamp, Files: files}, nil
	}

	// Every node at once; members in parallel. A node that cannot be
	// reached gets an ERROR.txt instead, so one dead node does not cost the
	// rest of the bundle.
	type result struct {
		files []platform.DiagFile
		err   error
	}
	res := make([]result, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id == a.id.ID {
				res[i].files = a.localDiag(ctx)
			} else {
				res[i].files, res[i].err = a.memberDiag(ctx, id)
			}
		}()
	}
	wg.Wait()

	var out []platform.DiagFile
	var summary strings.Builder
	fmt.Fprintf(&summary, "Trellis diagnostic bundle\nCollected %s by the primary, %s, running Trellis %s\n\n",
		time.Now().UTC().Format(time.RFC3339), a.diagDir(a.id.ID), a.opt.Version)
	fmt.Fprintf(&summary, "Secrets (Wi-Fi and mesh keys, passwords, SNMP passphrases and\ncommunities, password hashes, private keys) are replaced with %s.\n\n", platform.Redacted)
	for i, id := range ids {
		dir := a.diagDir(id)
		if res[i].err != nil {
			fmt.Fprintf(&summary, "%-28s NOT COLLECTED: %v\n", dir+"/", res[i].err)
			out = append(out, platform.DiagFile{Name: dir + "/ERROR.txt", Data: []byte(res[i].err.Error() + "\n")})
			continue
		}
		fmt.Fprintf(&summary, "%-28s %d files\n", dir+"/", len(res[i].files))
		for _, f := range res[i].files {
			out = append(out, platform.DiagFile{Name: dir + "/" + f.Name, Data: f.Data})
		}
	}
	out = append(a.clusterDiag(ctx), out...)
	out = append([]platform.DiagFile{{Name: "README.txt", Data: []byte(summary.String())}}, out...)
	return &DiagBundle{Name: "trellis-all-" + stamp, Files: out}, nil
}

// diagDir names a node's directory: its name plus the start of its ID, so
// two nodes with the same name stay apart.
func (a *Agent) diagDir(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	name := ""
	if a.st.Cluster != nil {
		if n, ok := a.st.Cluster.Node(id); ok {
			name = n.Name
		}
	}
	if name == "" && id == a.id.ID {
		name = a.hostnameLocked()
	}
	short := id
	if len(short) > 8 {
		short = short[:8]
	}
	if name == "" {
		return short
	}
	return safeDiagName(name) + "-" + short
}

func safeDiagName(s string) string {
	b := []byte(s)
	for i, c := range b {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
		if !ok {
			b[i] = '_'
		}
	}
	return string(b)
}

// localDiag is this node's bundle: system files from the platform plus
// Trellis's own view of itself.
func (a *Agent) localDiag(ctx context.Context) []platform.DiagFile {
	files := a.sys.Diag(ctx)

	a.mu.Lock()
	state := map[string]any{
		"node_id":         a.id.ID,
		"hostname":        a.hostnameLocked(),
		"version":         a.opt.Version,
		"role":            a.st.Role,
		"applied_version": a.appliedVer,
		"failed_version":  a.failedVer,
		"apply_error":     a.applyErr,
		"verifying":       a.verify != nil,
		"cluster":         a.st.Cluster,
		"previous":        a.st.Prev,
	}
	if a.st.Role == RoleMember && a.st.Cluster != nil {
		state["following"] = a.currentPrimaryLocked()
		state["last_contact"] = a.contact
	}
	a.mu.Unlock()
	files = append(files, diagJSON("trellis/state.json", state))
	files = append(files, diagJSON("trellis/report.json", a.buildReport()))
	files = append(files, diagJSON("trellis/local.json", a.Local()))
	if a.sampler != nil {
		for _, rng := range []string{"1h", "24h"} {
			if m, ok := a.sampler.Query(rng); ok {
				files = append(files, diagJSON("trellis/metrics-"+rng+".json", m))
			}
		}
	}
	if script, err := a.RenderPreview(); err == nil {
		files = append(files, platform.DiagFile{Name: "trellis/render-preview.txt", Data: platform.RedactUCI([]byte(script))})
	} else {
		files = append(files, platform.DiagFile{Name: "trellis/render-preview.txt", Data: []byte(err.Error() + "\n")})
	}
	return files
}

// clusterDiag is the primary's view of the whole network.
func (a *Agent) clusterDiag(ctx context.Context) []platform.DiagFile {
	var out []platform.DiagFile
	if v, err := a.View(); err == nil {
		out = append(out, diagJSON("cluster/view.json", v))
	}
	out = append(out, diagJSON("cluster/events.json", a.Events()))
	if c, err := a.Clients(); err == nil {
		out = append(out, diagJSON("cluster/clients.json", c))
	}
	out = append(out, diagJSON("cluster/upgrade.json", a.UpgradeStatus()))
	return out
}

// diagJSON marshals v and redacts it by field name, so a secret added to a
// struct later is caught without remembering to list it here.
func diagJSON(name string, v any) platform.DiagFile {
	b, err := json.Marshal(v)
	if err != nil {
		return platform.DiagFile{Name: name, Data: []byte(err.Error() + "\n")}
	}
	return platform.DiagFile{Name: name, Data: platform.RedactJSON(b)}
}

// memberDiag fetches a member's bundle over the cluster API.
func (a *Agent) memberDiag(ctx context.Context, node string) ([]platform.DiagFile, error) {
	a.mu.Lock()
	addr := a.addrLocked(node)
	a.mu.Unlock()
	if addr == "" {
		return nil, errors.New("no address heard for this node")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", requestURL(addr, "/v1/diag"), nil)
	if err != nil {
		return nil, err
	}
	resp, err := a.client(node).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errors.New("node runs Trellis 0.3.x or older, which cannot send diagnostics")
	case resp.StatusCode != http.StatusOK:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return platform.ReadDiagArchive(io.LimitReader(resp.Body, maxDiagBundle), 4*maxDiagBundle)
}

// hDiag sends this node's bundle to the primary it follows.
func (a *Agent) hDiag(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	a.mu.Lock()
	ok := a.st.Role == RoleMember && a.st.Cluster != nil && pid == a.currentPrimaryLocked()
	a.mu.Unlock()
	if !ok {
		http.Error(w, "only the primary may ask", http.StatusForbidden)
		return
	}
	if !a.diagMu.TryLock() {
		http.Error(w, ErrDiagBusy.Error(), http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), diagTimeout)
	files := a.localDiag(ctx)
	cancel()
	a.diagMu.Unlock()
	var buf bytes.Buffer
	if err := platform.WriteDiagArchive(&buf, "", files, time.Now()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(diagTimeout))
	w.Header().Set("Content-Type", "application/gzip")
	_, _ = w.Write(buf.Bytes())
}
