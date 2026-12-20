package api

import (
	"net/http"
	"sort"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/diag"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
)

// ToolsView is the Tools page: recent runs and the limits the form keeps to.
type ToolsView struct {
	Runs     []*node.ToolJob `json:"runs"`
	DNSTypes []string        `json:"dns_types"`
	Limits   ToolLimits      `json:"limits"`
	Server   string          `json:"dns_server"` // the primary's default resolver
}

type ToolLimits struct {
	MaxCount    int     `json:"max_count"`
	MinInterval float64 `json:"min_interval"`
	MaxInterval float64 `json:"max_interval"`
	MaxSize     int     `json:"max_size"`
	MaxRounds   int     `json:"max_rounds"`
}

func (s *Server) toolsView(w http.ResponseWriter, r *http.Request) {
	v := ToolsView{Runs: s.a.Tools(), Server: diag.DefaultServer(), Limits: ToolLimits{
		MaxCount: diag.MaxCount, MinInterval: diag.MinInterval.Seconds(), MaxInterval: diag.MaxInterval.Seconds(),
		MaxSize: diag.MaxSize, MaxRounds: diag.MaxRounds,
	}}
	for t := range diag.DNSTypes {
		v.DNSTypes = append(v.DNSTypes, t)
	}
	sort.Strings(v.DNSTypes)
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) toolRun(w http.ResponseWriter, r *http.Request) {
	var req node.ToolRequest
	if err := decode(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	req.MeshMAC, req.Names = "", nil // the primary fills these in
	j, err := s.a.RunTool(req)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) toolJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.a.Tool(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) toolStop(w http.ResponseWriter, r *http.Request) {
	if err := s.a.StopTool(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
