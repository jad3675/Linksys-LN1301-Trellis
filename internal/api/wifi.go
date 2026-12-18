package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
)

func (s *Server) wifiView(w http.ResponseWriter, r *http.Request) {
	v, err := s.a.Wifi()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// wifiSettings replaces the radio management settings. Fast roaming
// (802.11k/v/r) lives with the other network settings but is offered here
// too, since steering depends on it.
func (s *Server) wifiSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		config.Wifi
		Roaming *bool `json:"roaming,omitempty"`
	}
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	in.Wifi.TZ = strings.TrimSpace(in.Wifi.TZ)
	if _, err := s.a.Mutate(func(c *config.Cluster) error {
		// Hands off has its own switch (wifiHandsOff); a settings form,
		// including an older app's, leaves it as it is.
		in.Wifi.HandsOff = c.Wifi.HandsOff
		c.Wifi = in.Wifi
		if in.Roaming != nil {
			c.Roaming = *in.Roaming
		}
		return nil
	}); err != nil {
		fail(w, err)
		return
	}
	s.wifiView(w, r)
}

// wifiHandsOff turns every automatic radio and client action off or on.
func (s *Server) wifiHandsOff(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On bool `json:"on"`
	}
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if _, err := s.a.Mutate(func(c *config.Cluster) error {
		if c.Wifi.HandsOff == in.On {
			return node.ErrNoChange
		}
		c.Wifi.HandsOff = in.On
		return nil
	}); err != nil && !errors.Is(err, node.ErrNoChange) {
		fail(w, err)
		return
	}
	s.wifiView(w, r)
}

func (s *Server) wifiSurvey(w http.ResponseWriter, r *http.Request) {
	if err := s.a.StartSurvey(); err != nil {
		fail(w, err)
		return
	}
	s.wifiView(w, r)
}

func (s *Server) wifiPlanApply(w http.ResponseWriter, r *http.Request) {
	if err := s.a.ApplyPlan(); err != nil {
		fail(w, err)
		return
	}
	s.wifiView(w, r)
}

func (s *Server) wifiPlanDismiss(w http.ResponseWriter, r *http.Request) {
	if err := s.a.DismissPlan(); err != nil {
		fail(w, err)
		return
	}
	s.wifiView(w, r)
}

func (s *Server) wifiBackhaulApply(w http.ResponseWriter, r *http.Request) {
	if err := s.a.ApplyBackhaulAdvice(); err != nil {
		fail(w, err)
		return
	}
	s.wifiView(w, r)
}

func (s *Server) clientDetail(w http.ResponseWriter, r *http.Request) {
	d, err := s.a.Client(r.PathValue("mac"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) wifiPowerReset(w http.ResponseWriter, r *http.Request) {
	if err := s.a.ResetPower(); err != nil {
		fail(w, err)
		return
	}
	s.wifiView(w, r)
}
