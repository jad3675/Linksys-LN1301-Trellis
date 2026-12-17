package api

import (
	"net/http"
	"strings"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/snmp"
)

func (s *Server) clients(w http.ResponseWriter, r *http.Request) {
	cl, err := s.a.Clients()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cl)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"events": s.a.Events()})
}

func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rng := q.Get("range")
	if rng == "" {
		rng = "1h"
	}
	m, err := s.a.Metrics(r.Context(), q.Get("node"), rng)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// snmpSettings replaces the SNMP section. Empty passphrases keep the
// current ones, so the UI can leave them blank.
func (s *Server) snmpSettings(w http.ResponseWriter, r *http.Request) {
	var in config.SNMP
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	doc, err := s.a.Mutate(func(c *config.Cluster) error {
		cur := c.SNMP
		in.Location = strings.TrimSpace(in.Location)
		in.Contact = strings.TrimSpace(in.Contact)
		in.User = strings.TrimSpace(in.User)
		if in.AuthPass == "" {
			in.AuthPass = cur.AuthPass
		}
		if in.PrivPass == "" {
			in.PrivPass = cur.PrivPass
		}
		if in.Community == "" {
			in.Community = cur.Community
		}
		var srcs []string
		for _, x := range in.Sources {
			if x = strings.TrimSpace(x); x != "" {
				srcs = append(srcs, x)
			}
		}
		in.Sources = srcs
		for i := range in.Traps {
			in.Traps[i].Host = strings.TrimSpace(in.Traps[i].Host)
		}
		// The engine ID is the cluster's; it is generated once and kept.
		in.EngineID = cur.EngineID
		if in.EngineID == "" {
			in.EngineID = config.NewEngineID()
		}
		c.SNMP = in
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]uint64{"version": doc.Version})
}

// snmpTest sends a test notification to every receiver and reports how
// each send went. A UDP trap has no acknowledgement, so success means it
// left this node.
func (s *Server) snmpTest(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.a.SNMPConfig()
	if err != nil {
		fail(w, err)
		return
	}
	if !cfg.Enabled || len(cfg.Traps) == 0 {
		httpError(w, http.StatusBadRequest, "SNMP is off or no trap receivers are configured")
		return
	}
	info := s.a.Info()
	errs := snmp.Send(node.Event{Kind: snmp.EvTest, Node: info.Node, NodeName: info.Name, Detail: "test notification from the Trellis admin UI"}, cfg)
	res := map[string]any{"sent": len(cfg.Traps) - len(errs), "errors": []string{}}
	for _, e := range errs {
		res["errors"] = append(res["errors"].([]string), e.Error())
	}
	writeJSON(w, http.StatusOK, res)
}

// snmpData feeds the pass_persist helper (local socket only).
func (s *Server) snmpData(w http.ResponseWriter, r *http.Request) {
	d := snmp.Data{Firmware: s.Firmware, Local: s.a.Local(), Nodes: []node.NodeView{}, Sticky: s.a.StickyCount()}
	if v, err := s.a.View(); err == nil {
		d.Nodes = v.Nodes
	}
	writeJSON(w, http.StatusOK, d)
}

// MIBPath is where the package installs TRELLIS-MIB.
var MIBPath = "/usr/share/snmp/mibs/TRELLIS-MIB.txt"

func (s *Server) mib(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="TRELLIS-MIB.txt"`)
	http.ServeFile(w, r, MIBPath)
}
