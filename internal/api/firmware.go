package api

import (
	"net/http"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
)

const maxUpload = 128 << 20

func (s *Server) firmwareStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.a.UpgradeStatus())
}

// firmwareUpload takes the image as the raw request body.
func (s *Server) firmwareUpload(w http.ResponseWriter, r *http.Request) {
	// A 20 MB upload over a slow link outlasts the server's read timeout.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Minute))
	body := http.MaxBytesReader(w, r.Body, maxUpload)
	name := r.URL.Query().Get("name")
	if name == "" {
		name = "firmware.bin"
	}
	img, err := s.a.UploadFirmware(name, body)
	if err != nil {
		code := errCode(err)
		if err == node.ErrUpgradeRunning || err == node.ErrUpgradeScheduled {
			code = http.StatusConflict
		}
		httpError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, img)
}

func (s *Server) firmwareDiscard(w http.ResponseWriter, r *http.Request) {
	if err := s.a.DiscardFirmware(); err != nil { // running or scheduled
		httpError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) firmwareStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IncludeSelf bool `json:"include_self"`
		// At schedules the rollout (RFC 3339); absent or within a minute
		// means now.
		At *time.Time `json:"at,omitempty"`
	}
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	var at time.Time
	if in.At != nil {
		at = *in.At
	}
	if err := s.a.StartUpgrade(in.IncludeSelf, at); err != nil {
		code := errCode(err)
		if err == node.ErrUpgradeRunning || err == node.ErrUpgradeScheduled {
			code = http.StatusConflict
		}
		httpError(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.a.UpgradeStatus())
}

func (s *Server) firmwareCancel(w http.ResponseWriter, r *http.Request) {
	s.a.CancelUpgrade()
	writeJSON(w, http.StatusOK, s.a.UpgradeStatus())
}
