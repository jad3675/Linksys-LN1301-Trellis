package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

// Configuration history: the primary keeps the last versions of the cluster
// document, each with where the change came from and what it changed, so a
// change (including the nightly channel planner's) can be seen and undone.

const (
	historyFile = "history.json"
	historyKeep = 60
	// Change sources.
	SrcAdmin    = "admin"
	SrcAdoption = "adoption"
	SrcPlan     = "channel plan"
	SrcNightly  = "nightly channel plan"
	SrcBackhaul = "backhaul suggestion"
	SrcImport   = "import"
	SrcSystem   = "system"
)

// Errors from history.
var (
	ErrNoVersion   = errors.New("that version is not in the history")
	ErrNoChange    = errors.New("that would change nothing")
	ErrBadDocument = errors.New("not a Trellis configuration export")
)

// HistEntry is one stored version.
type HistEntry struct {
	Version uint64          `json:"version"`
	At      time.Time       `json:"at"`
	Source  string          `json:"source"`
	Changes []string        `json:"changes"` // compared with the version before
	Doc     *config.Cluster `json:"doc,omitempty"`
}

type historyState struct {
	loaded  bool
	entries []HistEntry // oldest first
}

func (a *Agent) historyLoadLocked() {
	h := &a.hist
	if h.loaded {
		return
	}
	h.loaded = true
	if a.opt.StateDir == "" {
		return
	}
	if b, err := os.ReadFile(filepath.Join(a.opt.StateDir, historyFile)); err == nil {
		_ = json.Unmarshal(b, &h.entries)
	}
}

func (a *Agent) historySaveLocked() {
	if a.opt.StateDir == "" {
		return
	}
	b, err := json.Marshal(a.hist.entries)
	if err != nil {
		return
	}
	p := filepath.Join(a.opt.StateDir, historyFile)
	// Mode 0600: the documents hold keys and password hashes, like
	// state.json.
	if err := os.WriteFile(p+".tmp", b, 0o600); err == nil {
		_ = os.Rename(p+".tmp", p)
	}
}

// historyRecordLocked stores a new version. The first record also stores
// the version it replaced, so the oldest change can be undone too.
func (a *Agent) historyRecordLocked(prev, next *config.Cluster, source string, now time.Time) {
	a.historyLoadLocked()
	h := &a.hist
	if n := len(h.entries); n == 0 || h.entries[n-1].Version != prev.Version {
		h.entries = append(h.entries, HistEntry{Version: prev.Version, Source: SrcSystem, Changes: []string{}, Doc: prev.Clone()})
	}
	ch := config.Diff(prev, next)
	if ch == nil {
		ch = []string{}
	}
	h.entries = append(h.entries, HistEntry{Version: next.Version, At: now, Source: source, Changes: ch, Doc: next.Clone()})
	if len(h.entries) > historyKeep {
		h.entries = h.entries[len(h.entries)-historyKeep:]
	}
	a.historySaveLocked()
}

// History lists stored versions, newest first, without the documents.
func (a *Agent) History() ([]HistEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	a.historyLoadLocked()
	out := make([]HistEntry, 0, len(a.hist.entries))
	for i := len(a.hist.entries) - 1; i >= 0; i-- {
		e := a.hist.entries[i]
		e.Doc = nil
		out = append(out, e)
	}
	return out, nil
}

// restoreInto copies the settings of old into c. It keeps what restoring
// must not touch: the cluster's identity and bookkeeping, the admin
// password (restoring an old one would lock people out), and the current
// roster: nodes that joined since keep their settings, nodes that have
// left are not brought back.
func restoreInto(c, old *config.Cluster) {
	keep := *c
	*c = *old.Clone()
	c.ID, c.Version, c.Epoch, c.Primary, c.BackhaulGen = keep.ID, keep.Version, keep.Epoch, keep.Primary, keep.BackhaulGen
	c.AdminHash = keep.AdminHash
	oldNodes := map[string]config.Node{}
	for _, n := range old.Nodes {
		oldNodes[n.ID] = n
	}
	c.Nodes = nil
	for _, n := range keep.Nodes {
		if o, ok := oldNodes[n.ID]; ok {
			o.Added = n.Added
			c.Nodes = append(c.Nodes, o)
		} else {
			c.Nodes = append(c.Nodes, n)
		}
	}
}

// RestorePreview says what restoring a version would change.
type RestorePreview struct {
	Version uint64   `json:"version"`
	Changes []string `json:"changes"`
	Applied uint64   `json:"applied,omitempty"` // the new version, once applied
}

func (a *Agent) docFor(v uint64) (*config.Cluster, error) {
	a.historyLoadLocked()
	for _, e := range a.hist.entries {
		if e.Version == v && e.Doc != nil {
			return e.Doc, nil
		}
	}
	return nil, ErrNoVersion
}

// RestoreVersion previews (dry) or applies a stored version.
func (a *Agent) RestoreVersion(v uint64, dry bool) (*RestorePreview, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	old, err := a.docFor(v)
	if err != nil {
		return nil, err
	}
	return a.restoreLocked(old, fmt.Sprintf("restore of v%d", v), v, dry)
}

// Import previews (dry) or applies an exported document.
func (a *Agent) Import(raw []byte, dry bool) (*RestorePreview, error) {
	var doc config.Cluster
	if err := json.Unmarshal(raw, &doc); err != nil || doc.ID == "" || len(doc.SSIDs) == 0 && doc.Backhaul.MeshID == "" {
		return nil, ErrBadDocument
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	src := SrcImport
	if doc.ID != a.st.Cluster.ID {
		src += " (from another network)"
	}
	return a.restoreLocked(&doc, src, doc.Version, dry)
}

func (a *Agent) restoreLocked(old *config.Cluster, source string, v uint64, dry bool) (*RestorePreview, error) {
	cur := a.st.Cluster
	next := cur.Clone()
	restoreInto(next, old)
	p := &RestorePreview{Version: v, Changes: config.Diff(cur, next)}
	if len(p.Changes) == 0 {
		if dry {
			p.Changes = []string{}
			return p, nil
		}
		return nil, ErrNoChange
	}
	if err := next.Validate(); err != nil {
		return nil, err
	}
	if dry {
		return p, nil
	}
	doc, err := a.mutateAsLocked(source, func(c *config.Cluster) error {
		restoreInto(c, old)
		return nil
	})
	if err != nil {
		return nil, err
	}
	p.Applied = doc.Version
	a.eventLocked(Event{Kind: EvConfigRestored, Detail: fmt.Sprintf("%s: %d change%s, now v%d", source, len(p.Changes), plural(len(p.Changes)), doc.Version)})
	return p, nil
}

// Export returns the current document, secrets included: it is a backup.
func (a *Agent) Export() (*config.Cluster, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		return nil, ErrNotPrimary
	}
	return a.st.Cluster.Clone(), nil
}

// EvConfigRestored is logged when an old version or an export is restored.
const EvConfigRestored = "config_restored"
