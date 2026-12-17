package api

import (
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/web"
)

// Speed tests: the admin endpoints on the primary, and the device test
// every node serves over plain HTTP next to its HTTPS redirect.

// speedStreams caps concurrent bulk transfers per node: one device test
// uses four; a second device at the same time is told to wait.
const speedStreams = 6

var speedSem = make(chan struct{}, speedStreams)

func (s *Server) linkResults(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"results": s.a.LinkResults()})
}

func (s *Server) linkTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From    string `json:"from"`
		To      string `json:"to"`
		Seconds int    `json:"seconds,omitempty"`
	}
	if err := decode(r, &req); err != nil {
		httpError(w, http.StatusBadRequest, "bad request")
		return
	}
	res, err := s.a.TestLink(r.Context(), req.From, req.To, req.Seconds)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// deviceSpeed tells the asking device which node it is on and how to test
// against it (or any other node).
func (s *Server) deviceSpeed(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	v, err := s.a.DeviceSpeed(ip)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		*node.DeviceSpeedView
		Port int `json:"port"`
	}{v, s.HTTPPort})
}

// speedHandler serves the device test on this node: the page, then the
// endpoints it uses, each carrying the token the primary handed out.
// Anything else goes to next (the HTTPS redirect).
func (s *Server) speedHandler(next http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /speedtest", func(w http.ResponseWriter, r *http.Request) {
		b, err := web.Static.ReadFile("static/speedtest.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(b)
	})
	token := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !s.a.SpeedTokenOK(r.URL.Query().Get("k")) {
				http.Error(w, "this test link has expired: start it again from the admin page", http.StatusForbidden)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			h(w, r)
		}
	}
	bulk := func(h http.HandlerFunc) http.HandlerFunc {
		return token(func(w http.ResponseWriter, r *http.Request) {
			select {
			case speedSem <- struct{}{}:
				defer func() { <-speedSem }()
				h(w, r)
			default:
				http.Error(w, "another device is testing this node; try again in a few seconds", http.StatusServiceUnavailable)
			}
		})
	}
	mux.HandleFunc("GET /speedtest/ping", token(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /speedtest/down", bulk(func(w http.ResponseWriter, r *http.Request) {
		ms, _ := strconv.Atoi(r.URL.Query().Get("ms"))
		node.ServeSpeedSource(w, r, min(max(time.Duration(ms)*time.Millisecond, time.Second), 15*time.Second))
	}))
	mux.HandleFunc("POST /speedtest/up", bulk(node.ServeSpeedSink))
	mux.Handle("/", next)
	return mux
}
