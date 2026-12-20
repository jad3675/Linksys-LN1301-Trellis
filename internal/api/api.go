// Package api serves the admin web UI and its JSON API over HTTPS, and the
// same API without authentication on a root-only Unix socket for the CLI.
package api

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/web"
)

const (
	sessionCookie = "trellis_session"
	sessionTTL    = 12 * time.Hour
	csrfHeader    = "X-Trellis"
	maxBody       = 256 << 10
)

// Server is the admin API.
type Server struct {
	a *node.Agent
	// Firmware is reported over SNMP.
	Firmware string
	// HTTPPort is the plain-HTTP port every node serves the device speed
	// test on (0: none).
	HTTPPort int

	mu        sync.Mutex
	sessions  map[string]time.Time
	failures  int
	nextLogin time.Time
	loginMu   sync.Mutex // one password check at a time, so backoff holds
}

// New returns a Server for agent a.
func New(a *node.Agent) *Server {
	return &Server{a: a, sessions: map[string]time.Time{}}
}

type ctxKey int

const localKey ctxKey = 1

func (s *Server) routes(local bool) http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(web.Static, "static")
	files := http.FileServer(http.FS(static))
	mux.Handle("GET /", files)

	mux.HandleFunc("GET /api/info", s.info)
	mux.HandleFunc("POST /api/setup", s.setup)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)

	mux.HandleFunc("GET /api/view", s.auth(s.view))
	mux.HandleFunc("GET /api/local", s.auth(s.local))
	mux.HandleFunc("PUT /api/settings", s.auth(s.settings))
	mux.HandleFunc("PUT /api/ssids", s.auth(s.ssids))
	mux.HandleFunc("POST /api/adopt", s.auth(s.adopt))
	mux.HandleFunc("POST /api/pending/{id}/approve", s.auth(s.approve))
	mux.HandleFunc("DELETE /api/pending/{id}", s.auth(s.dismiss))
	mux.HandleFunc("PUT /api/nodes/{id}", s.auth(s.updateNode))
	mux.HandleFunc("DELETE /api/nodes/{id}", s.auth(s.forget))
	mux.HandleFunc("POST /api/nodes/{id}/reboot", s.auth(s.reboot))
	mux.HandleFunc("POST /api/nodes/{id}/slot", s.auth(s.switchSlot))
	mux.HandleFunc("GET /api/devices", s.auth(s.devices))
	mux.HandleFunc("GET /api/speedtest", s.auth(s.linkResults))
	mux.HandleFunc("POST /api/speedtest", s.auth(s.linkTest))
	mux.HandleFunc("POST /api/speedtest/device", s.auth(s.deviceSpeed))
	mux.HandleFunc("GET /api/tools", s.auth(s.toolsView))
	mux.HandleFunc("POST /api/tools", s.auth(s.toolRun))
	mux.HandleFunc("GET /api/tools/{id}", s.auth(s.toolJob))
	mux.HandleFunc("POST /api/tools/{id}/stop", s.auth(s.toolStop))
	mux.HandleFunc("GET /api/devices/{mac}", s.auth(s.device))
	mux.HandleFunc("POST /api/password", s.auth(s.password))
	mux.HandleFunc("POST /api/promote", s.auth(s.promote))
	mux.HandleFunc("POST /api/leave", s.auth(s.leave))
	mux.HandleFunc("GET /api/clients", s.auth(s.clients))
	mux.HandleFunc("GET /api/events", s.auth(s.events))
	mux.HandleFunc("GET /api/metrics", s.auth(s.metrics))
	mux.HandleFunc("PUT /api/snmp", s.auth(s.snmpSettings))
	mux.HandleFunc("POST /api/snmp/test", s.auth(s.snmpTest))
	mux.HandleFunc("GET /TRELLIS-MIB.txt", s.mib)
	mux.HandleFunc("GET /api/firmware", s.auth(s.firmwareStatus))
	mux.HandleFunc("PUT /api/firmware", s.auth(s.firmwareUpload))
	mux.HandleFunc("DELETE /api/firmware", s.auth(s.firmwareDiscard))
	mux.HandleFunc("POST /api/firmware/upgrade", s.auth(s.firmwareStart))
	mux.HandleFunc("POST /api/firmware/cancel", s.auth(s.firmwareCancel))
	mux.HandleFunc("GET /api/diag", s.auth(s.diag))
	mux.HandleFunc("GET /api/wifi", s.auth(s.wifiView))
	mux.HandleFunc("PUT /api/wifi", s.auth(s.wifiSettings))
	mux.HandleFunc("POST /api/wifi/survey", s.auth(s.wifiSurvey))
	mux.HandleFunc("POST /api/wifi/plan/apply", s.auth(s.wifiPlanApply))
	mux.HandleFunc("DELETE /api/wifi/plan", s.auth(s.wifiPlanDismiss))
	mux.HandleFunc("POST /api/wifi/backhaul/apply", s.auth(s.wifiBackhaulApply))
	mux.HandleFunc("POST /api/wifi/power/reset", s.auth(s.wifiPowerReset))
	mux.HandleFunc("POST /api/wifi/handsoff", s.auth(s.wifiHandsOff))
	mux.HandleFunc("GET /api/mesh/routing", s.auth(s.routingView))
	mux.HandleFunc("PUT /api/mesh/routing", s.auth(s.routingSet))
	mux.HandleFunc("GET /api/clients/{mac}", s.auth(s.clientDetail))
	mux.HandleFunc("GET /api/history", s.auth(s.history))
	mux.HandleFunc("GET /api/alerts", s.auth(s.alertsView))
	mux.HandleFunc("PUT /api/alerts", s.auth(s.alertsSave))
	mux.HandleFunc("POST /api/alerts/test", s.auth(s.alertsTest))
	mux.HandleFunc("POST /api/history/{v}/restore", s.auth(s.restore))
	mux.HandleFunc("GET /api/config/export", s.auth(s.export))
	mux.HandleFunc("POST /api/config/import", s.auth(s.importConfig))
	if local {
		mux.HandleFunc("GET /api/snmp-data", s.snmpData)
		mux.HandleFunc("POST /api/button", s.button)
		mux.HandleFunc("POST /api/password-reset", s.passwordReset)
		mux.HandleFunc("GET /api/render", s.renderPreview)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		if local {
			r = r.WithContext(contextWithLocal(r.Context()))
		} else if r.Method != http.MethodGet && r.Method != http.MethodHead {
			// Custom header forces a CORS preflight that we never grant, so
			// another site cannot forge state-changing requests.
			if r.Header.Get(csrfHeader) != "1" {
				httpError(w, http.StatusForbidden, "missing "+csrfHeader+" header")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

// ListenAndServeTLS runs the admin UI on addr with the node certificate,
// and a plain-HTTP redirector on redirectAddr if set.
func (s *Server) ListenAndServeTLS(addr, redirectAddr string) error {
	srv := &http.Server{
		Addr:    addr,
		Handler: s.routes(false),
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{s.a.Identity().Cert},
			MinVersion:   tls.VersionTLS12,
		},
		// Browsers reject the self-signed certificate until the user accepts
		// it, which the server would otherwise log on every page load.
		ErrorLog:          log.New(handshakeFilter{}, "", 0),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if redirectAddr != "" {
		if _, p, err := net.SplitHostPort(redirectAddr); err == nil {
			s.HTTPPort, _ = strconv.Atoi(p)
		}
		go func() {
			// The device speed test streams for seconds at a time, so no
			// read or write timeout; headers must still arrive promptly.
			plain := &http.Server{Addr: redirectAddr, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
			plain.Handler = s.speedHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				host := r.Host
				if h, _, err := net.SplitHostPort(host); err == nil {
					host = h
				}
				_, port, _ := net.SplitHostPort(addr)
				target := "https://" + host
				if port != "" && port != "443" {
					target = "https://" + net.JoinHostPort(host, port)
				}
				http.Redirect(w, r, target+"/", http.StatusMovedPermanently)
			}))
			_ = plain.ListenAndServe()
		}()
	}
	return srv.ListenAndServeTLS("", "")
}

// ServeUnix serves the unauthenticated API on a root-only socket.
func (s *Server) ServeUnix(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		ln.Close()
		return err
	}
	srv := &http.Server{Handler: s.routes(true), ReadHeaderTimeout: 10 * time.Second}
	return srv.Serve(ln)
}

// ---------------------------------------------------------------- helpers

func httpError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		// An unencodable value is a bug; say so rather than send an empty 200.
		httpError(w, http.StatusInternalServerError, "encoding response: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func errCode(err error) int {
	switch {
	case errors.Is(err, node.ErrNotPrimary), errors.Is(err, node.ErrNotSeeking), errors.Is(err, node.ErrNotMember),
		errors.Is(err, node.ErrSurveyRunning), errors.Is(err, node.ErrNoPlan), errors.Is(err, node.ErrNoAdvice), errors.Is(err, node.ErrNoChange), errors.Is(err, node.ErrSwitching),
		errors.Is(err, node.ErrSlotRunning), errors.Is(err, node.ErrSlotUnknown), errors.Is(err, node.ErrSpeedBusy), errors.Is(err, node.ErrToolBusy):
		return http.StatusConflict
	case errors.Is(err, node.ErrNoSuchNode), errors.Is(err, node.ErrNoHistory), errors.Is(err, node.ErrNoClient), errors.Is(err, node.ErrNoVersion),
		errors.Is(err, node.ErrNoSlots), errors.Is(err, node.ErrNoSuchSlot), errors.Is(err, node.ErrNoDevice), errors.Is(err, node.ErrNoJob):
		return http.StatusNotFound
	case errors.Is(err, node.ErrUnreachable):
		return http.StatusBadGateway
	case errors.Is(err, node.ErrBadAuth):
		return http.StatusForbidden
	default:
		return http.StatusBadRequest
	}
}

func fail(w http.ResponseWriter, err error) {
	httpError(w, errCode(err), err.Error())
}

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// auth requires a valid session (or the local socket).
func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if isLocal(r.Context()) {
			h(w, r)
			return
		}
		c, err := r.Cookie(sessionCookie)
		if err != nil || !s.validSession(c.Value) {
			httpError(w, http.StatusUnauthorized, "login required")
			return
		}
		h(w, r)
	}
}

func (s *Server) validSession(tok string) bool {
	if len(tok) != 64 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for t, exp := range s.sessions {
		if now.After(exp) {
			delete(s.sessions, t)
		}
	}
	if _, ok := s.sessions[tok]; ok {
		s.sessions[tok] = now.Add(sessionTTL) // sliding expiry
		return true
	}
	return false
}

func (s *Server) startSession(w http.ResponseWriter) {
	tok := newToken()
	s.mu.Lock()
	s.sessions[tok] = time.Now().Add(sessionTTL)
	s.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: tok, Path: "/",
		HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
		MaxAge: int(sessionTTL.Seconds()),
	})
}

// dropSessions logs everyone out (after a password change).
func (s *Server) dropSessions() {
	s.mu.Lock()
	s.sessions = map[string]time.Time{}
	s.mu.Unlock()
}

// ---------------------------------------------------------------- handlers

func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.a.Info())
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var p node.SetupParams
	if err := decode(r, &p); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.a.CreateCluster(p); err != nil {
		fail(w, err)
		return
	}
	if !isLocal(r.Context()) {
		s.startSession(w)
	}
	writeJSON(w, http.StatusOK, s.a.Info())
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decode(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	s.mu.Lock()
	if wait := time.Until(s.nextLogin); wait > 0 {
		s.mu.Unlock()
		w.Header().Set("Retry-After", itoa(int(wait.Seconds())+1))
		httpError(w, http.StatusTooManyRequests, "too many attempts; wait a moment")
		return
	}
	s.mu.Unlock()

	ok := s.a.CheckAdmin(req.Password)

	s.mu.Lock()
	if !ok {
		s.failures++
		backoff := time.Second << min(s.failures, 5) // up to 32s
		s.nextLogin = time.Now().Add(backoff)
		s.mu.Unlock()
		httpError(w, http.StatusForbidden, "wrong password")
		return
	}
	s.failures = 0
	s.mu.Unlock()
	s.startSession(w)
	writeJSON(w, http.StatusOK, s.a.Info())
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.mu.Lock()
		delete(s.sessions, c.Value)
		s.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) view(w http.ResponseWriter, r *http.Request) {
	v, err := s.a.View()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) local(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.a.Local())
}

// Settings is the network-wide settings form.
type Settings struct {
	Name     string               `json:"name"`
	Country  string               `json:"country"`
	Roaming  bool                 `json:"roaming"`
	Radios   config.RadioDefaults `json:"radios"`
	Backhaul struct {
		Channel   int  `json:"channel"`
		Width     int  `json:"width"`
		RotateKey bool `json:"rotate_key"`
	} `json:"backhaul"`
	SSHKeys []string `json:"ssh_keys"`
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	var in Settings
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	doc, err := s.a.Mutate(func(c *config.Cluster) error {
		c.Name = strings.TrimSpace(in.Name)
		c.Country = strings.ToUpper(strings.TrimSpace(in.Country))
		c.Roaming = in.Roaming
		c.Radios = in.Radios
		c.Backhaul.Channel = in.Backhaul.Channel
		c.Backhaul.Width = in.Backhaul.Width
		if in.Backhaul.RotateKey {
			c.Backhaul.Key = config.RandomKey(32)
		}
		var keys []string
		for _, k := range in.SSHKeys {
			if k = strings.TrimSpace(k); k != "" {
				keys = append(keys, k)
			}
		}
		c.SSHKeys = keys
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]uint64{"version": doc.Version})
}

func (s *Server) ssids(w http.ResponseWriter, r *http.Request) {
	var in []config.SSID
	if err := decode(r, &in); err != nil {
		httpError(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}
	doc, err := s.a.Mutate(func(c *config.Cluster) error {
		out := make([]config.SSID, 0, len(in))
		known := map[string]bool{}
		for _, x := range c.SSIDs {
			known[x.ID] = true
		}
		for _, x := range in {
			if x.ID == "" || !known[x.ID] {
				x.ID = c.NewSSIDID()
				known[x.ID] = true
			}
			x.Name = strings.TrimSpace(x.Name)
			if x.Security == config.SecOpen {
				x.Key = ""
			}
			out = append(out, x)
		}
		c.SSIDs = out
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]uint64{"version": doc.Version})
}

func (s *Server) adopt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Seconds int `json:"seconds"`
	}
	if err := decode(r, &req); err != nil || req.Seconds < 0 || req.Seconds > 3600 {
		httpError(w, http.StatusBadRequest, "seconds must be 0 to 3600")
		return
	}
	end, err := s.a.OpenAdoption(time.Duration(req.Seconds) * time.Second)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"until": end})
}

func (s *Server) approve(w http.ResponseWriter, r *http.Request) {
	if err := s.a.Approve(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) dismiss(w http.ResponseWriter, r *http.Request) {
	s.a.Dismiss(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) updateNode(w http.ResponseWriter, r *http.Request) {
	var u node.NodeUpdate
	if err := decode(r, &u); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.a.UpdateNode(r.PathValue("id"), u); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) forget(w http.ResponseWriter, r *http.Request) {
	if err := s.a.Forget(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) reboot(w http.ResponseWriter, r *http.Request) {
	if err := s.a.Reboot(r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) devices(w http.ResponseWriter, r *http.Request) {
	v, err := s.a.Devices()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) device(w http.ResponseWriter, r *http.Request) {
	v, err := s.a.Device(r.PathValue("mac"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// switchSlot reboots a node into its other firmware slot.
func (s *Server) switchSlot(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Slot  int  `json:"slot"`
		Force bool `json:"force,omitempty"`
	}
	if err := decode(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.a.SwitchSlot(r.Context(), r.PathValue("id"), req.Slot, req.Force); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) password(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.a.ChangePassword(req.Current, req.New); err != nil {
		fail(w, err)
		return
	}
	s.dropSessions()
	if !isLocal(r.Context()) {
		s.startSession(w)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) promote(w http.ResponseWriter, r *http.Request) {
	if err := s.a.Promote(); err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.a.Info())
}

func (s *Server) leave(w http.ResponseWriter, r *http.Request) {
	if err := s.a.Leave(); err != nil {
		fail(w, err)
		return
	}
	s.dropSessions()
	writeJSON(w, http.StatusOK, s.a.Info())
}

func (s *Server) button(w http.ResponseWriter, r *http.Request) {
	msg, err := s.a.ButtonPressed()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": msg})
}

// passwordReset sets a new admin password without the old one. Only on the
// root-only socket: physical or SSH access is the recovery path.
func (s *Server) passwordReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		New string `json:"new"`
	}
	if err := decode(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	hash, err := config.HashPassword(req.New)
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.a.Mutate(func(c *config.Cluster) error {
		c.AdminHash = hash
		return nil
	}); err != nil {
		fail(w, err)
		return
	}
	s.dropSessions()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) renderPreview(w http.ResponseWriter, r *http.Request) {
	script, err := s.a.RenderPreview()
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, script)
}

// handshakeFilter forwards server errors to the standard logger except TLS
// handshake failures, which on the admin port are browsers declining the
// self-signed certificate.
type handshakeFilter struct{}

func (handshakeFilter) Write(p []byte) (int, error) {
	if !strings.Contains(string(p), "TLS handshake error") {
		log.Print(strings.TrimRight(string(p), "\n"))
	}
	return len(p), nil
}
