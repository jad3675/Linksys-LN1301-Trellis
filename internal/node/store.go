package node

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Roles.
const (
	RoleSeeking = "seeking"
	RoleMember  = "member"
	RolePrimary = "primary"
)

// State is what survives a reboot. It is written only when the cluster
// document or role changes, which keeps flash writes rare.
type State struct {
	Role    string          `json:"role"`
	Cluster *config.Cluster `json:"cluster,omitempty"`
	// Prev is the last document with a different backhaul than Cluster.
	// Members fall back to it if a backhaul change strands them.
	Prev *config.Cluster `json:"prev,omitempty"`
	// Trial is a routing switch the primary is watching (routing.go).
	Trial *RoutingTrial `json:"routing_trial,omitempty"`
}

type store struct {
	path string
}

func newStore(dir string) *store {
	return &store{path: filepath.Join(dir, "state.json")}
}

func (s *store) load() (*State, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return &State{Role: RoleSeeking}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", s.path, err)
	}
	switch st.Role {
	case RoleSeeking:
		st.Cluster, st.Prev = nil, nil
	case RoleMember, RolePrimary:
		if st.Cluster == nil {
			return nil, fmt.Errorf("%s: role %s without cluster", s.path, st.Role)
		}
	default:
		return nil, fmt.Errorf("%s: unknown role %q", s.path, st.Role)
	}
	return &st, nil
}

func (s *store) save(st *State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	// Contains Wi-Fi keys and the admin hash.
	return platform.WriteFileAtomic(s.path, b, 0o600)
}
