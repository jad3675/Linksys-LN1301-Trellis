package api

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	h, err := s.a.History()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": h})
}

// restore previews (?dry=1) or applies an old version.
func (s *Server) restore(w http.ResponseWriter, r *http.Request) {
	v, err := strconv.ParseUint(r.PathValue("v"), 10, 64)
	if err != nil {
		httpError(w, http.StatusBadRequest, "bad version")
		return
	}
	p, err := s.a.RestoreVersion(v, r.URL.Query().Get("dry") == "1")
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// export downloads the whole configuration. It holds the Wi-Fi and mesh
// keys, SNMP credentials and the admin password hash: it is a backup.
func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	doc, err := s.a.Export()
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="trellis-config-v%d-%s.json"`, doc.Version, time.Now().Format("20060102")))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, doc)
}

// importConfig previews (?dry=1) or applies an exported configuration.
func (s *Server) importConfig(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpError(w, http.StatusBadRequest, "configuration too large")
		return
	}
	p, err := s.a.Import(b, r.URL.Query().Get("dry") == "1")
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}
