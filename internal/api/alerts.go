package api

import (
	"net/http"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
)

func (s *Server) alertsView(w http.ResponseWriter, r *http.Request) {
	v, err := s.a.Alerts()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) alertsSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Targets []config.AlertTarget `json:"targets"`
	}
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	if in.Targets == nil {
		in.Targets = []config.AlertTarget{}
	}
	if err := s.a.SetAlerts(in.Targets); err != nil {
		fail(w, err)
		return
	}
	s.alertsView(w, r)
}

// alertsTest sends a test message: to a saved target by id, or to the
// target in the body when it has a URL (checking before saving).
func (s *Server) alertsTest(w http.ResponseWriter, r *http.Request) {
	var t config.AlertTarget
	if err := decode(r, &t); err != nil {
		httpError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	if err := s.a.TestAlert(r.Context(), t); err != nil {
		httpError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
