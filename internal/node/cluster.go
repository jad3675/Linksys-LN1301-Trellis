package node

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/identity"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Wire types for the node-to-node API. Every request is mutually
// authenticated: the client pins the server's node ID, the server reads the
// client's node ID from its certificate.

// JoinRequest is sent by a seeking node.
type JoinRequest struct {
	Name string `json:"name"`
}

// JoinResponse carries the document once the node is admitted.
type JoinResponse struct {
	Pending bool            `json:"pending,omitempty"`
	Cluster *config.Cluster `json:"cluster,omitempty"`
}

// Report is a member's periodic status.
type Report struct {
	Role           string           `json:"role"`
	AppliedVersion uint64           `json:"applied_version"`
	FailedVersion  uint64           `json:"failed_version,omitempty"`
	Verifying      bool             `json:"verifying,omitempty"`
	ApplyError     string           `json:"apply_error,omitempty"`
	Warnings       []string         `json:"warnings,omitempty"`
	BackhaulRadio  string           `json:"backhaul_radio,omitempty"`
	SharedRadio    bool             `json:"shared_radio,omitempty"`
	Status         *platform.Status `json:"status,omitempty"`
	// Firmware is the Trellis version the node runs.
	Firmware string `json:"firmware,omitempty"`
	// Upgrade is set while the node is installing firmware.
	Upgrade *UpgradeProgress `json:"upgrade,omitempty"`
	// Scan is this node's part of a channel survey, sent until acknowledged.
	Scan *NodeScan `json:"scan,omitempty"`
	// Slots are the node's firmware slots (dual-boot units only).
	Slots *platform.SlotInfo `json:"slots,omitempty"`
}

// ReportResponse can carry instructions back.
type ReportResponse struct {
	Reboot bool            `json:"reboot,omitempty"`
	Wifi   *WifiDirectives `json:"wifi,omitempty"`
}

// goneBody accompanies 410: "you are not in my roster".
type goneBody struct {
	Epoch uint64 `json:"epoch"`
}

const maxBody = 1 << 20

func (a *Agent) clusterServer() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/hello", a.hHello)
	mux.HandleFunc("POST /v1/join", a.hJoin)
	mux.HandleFunc("GET /v1/config", a.hConfig)
	mux.HandleFunc("POST /v1/report", a.hReport)
	mux.HandleFunc("GET /v1/metrics", a.hMetrics)
	mux.HandleFunc("POST /v1/upgrade", a.hUpgrade)
	mux.HandleFunc("GET /v1/firmware", a.hFirmware)
	mux.HandleFunc("GET /v1/diag", a.hDiag)
	mux.HandleFunc("POST /v1/slot", a.hSlot)
	mux.HandleFunc("GET /v1/config/current", a.hConfigCurrent)
	mux.HandleFunc("GET /v1/netview", a.hNetView)
	mux.HandleFunc("GET /v1/speed/ping", a.hSpeedPing)
	mux.HandleFunc("GET /v1/speed/source", a.hSpeedSource)
	mux.HandleFunc("POST /v1/speed/sink", a.hSpeedSink)
	mux.HandleFunc("POST /v1/speed/run", a.hSpeedRun)
	mux.HandleFunc("POST /v1/tools/start", a.hToolStart)
	mux.HandleFunc("GET /v1/tools/job", a.hToolJob)
	mux.HandleFunc("POST /v1/tools/stop", a.hToolStop)
	return &http.Server{
		Handler: mux,
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{a.id.Cert},
			MinVersion:   tls.VersionTLS13,
			// Any self-signed certificate is accepted at the TLS layer;
			// authorisation is by node ID in each handler.
			ClientAuth: tls.RequireAnyClientCert,
		},
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          nil,
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func peer(r *http.Request) string { return identity.PeerID(r.TLS) }

func (a *Agent) hHello(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	resp := map[string]any{"node": a.id.ID, "role": a.st.Role}
	if a.st.Cluster != nil {
		resp["cluster"] = a.st.Cluster.ID
		resp["epoch"] = a.st.Cluster.Epoch
	}
	writeJSON(w, http.StatusOK, resp)
}

// hJoin admits a seeking node if the adoption window is open, or if an
// admin approved it; otherwise it is queued for approval.
func (a *Agent) hJoin(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	if pid == "" {
		http.Error(w, "client certificate required", http.StatusUnauthorized)
		return
	}
	var req JoinRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Role != RolePrimary {
		http.Error(w, "not primary", http.StatusConflict)
		return
	}
	c := a.st.Cluster
	if c.IsMember(pid) {
		writeJSON(w, http.StatusOK, JoinResponse{Cluster: c})
		return
	}
	if time.Now().Before(a.adoptEnd) {
		if err := a.admitLocked(pid, req.Name); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		a.logf("adopted node %s via adoption window", short(pid))
		writeJSON(w, http.StatusOK, JoinResponse{Cluster: a.st.Cluster})
		return
	}
	a.prunePendingLocked()
	if len(a.pending) >= 16 && a.pending[pid] == nil {
		http.Error(w, "too many pending requests", http.StatusTooManyRequests)
		return
	}
	name := req.Name
	if !config.ValidNodeName(name) {
		name = "trellis-" + short(pid)
	}
	a.pending[pid] = &Pending{ID: pid, Name: name, Addr: r.RemoteAddr, At: time.Now()}
	writeJSON(w, http.StatusAccepted, JoinResponse{Pending: true})
}

func (a *Agent) prunePendingLocked() {
	for id, p := range a.pending {
		if time.Since(p.At) > a.t.PendingTTL {
			delete(a.pending, id)
		}
	}
}

// admitLocked adds a node to the roster and publishes a new version.
func (a *Agent) admitLocked(id, name string) error {
	c := a.st.Cluster
	if len(c.Nodes) >= config.MaxNodes {
		return fmt.Errorf("roster is full (%d nodes)", config.MaxNodes)
	}
	if !config.ValidNodeName(name) {
		name = "trellis-" + short(id)
	}
	name = uniqueName(c, name)
	_, err := a.mutateAsLocked(SrcAdoption, func(d *config.Cluster) error {
		d.Nodes = append(d.Nodes, config.Node{ID: id, Name: name, Added: time.Now().UTC()})
		return nil
	})
	if err == nil {
		delete(a.pending, id)
		a.eventLocked(Event{Kind: EvNodeJoined, Node: id})
	}
	return err
}

func uniqueName(c *config.Cluster, name string) string {
	taken := func(n string) bool {
		for _, x := range c.Nodes {
			if equalFold(x.Name, n) {
				return true
			}
		}
		return false
	}
	if !taken(name) {
		return name
	}
	for i := 2; ; i++ {
		suffix := "-" + strconv.Itoa(i)
		base := name
		if len(base)+len(suffix) > 32 {
			base = base[:32-len(suffix)]
		}
		if cand := base + suffix; !taken(cand) && config.ValidNodeName(cand) {
			return cand
		}
	}
}

func equalFold(a, b string) bool {
	return bytes.EqualFold([]byte(a), []byte(b))
}

// memberGate authorises a member request against the roster. It returns
// false after writing the response.
func (a *Agent) memberGateLocked(w http.ResponseWriter, pid string) bool {
	if pid == "" {
		http.Error(w, "client certificate required", http.StatusUnauthorized)
		return false
	}
	if a.st.Role != RolePrimary {
		http.Error(w, "not primary", http.StatusConflict)
		return false
	}
	if !a.st.Cluster.IsMember(pid) {
		writeJSON(w, http.StatusGone, goneBody{Epoch: a.st.Cluster.Epoch})
		return false
	}
	return true
}

// hConfig long-polls for a document newer than ?have=.
func (a *Agent) hConfig(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	have, _ := strconv.ParseUint(r.URL.Query().Get("have"), 10, 64)
	haveEpoch, _ := strconv.ParseUint(r.URL.Query().Get("epoch"), 10, 64)
	deadline := time.NewTimer(a.t.LongPoll)
	defer deadline.Stop()
	for {
		a.mu.Lock()
		if !a.memberGateLocked(w, pid) {
			a.mu.Unlock()
			return
		}
		c := a.st.Cluster
		if have > a.fetched[pid] && have <= c.Version {
			a.fetched[pid] = have
		}
		if c.Version > have || c.Epoch != haveEpoch {
			a.fetched[pid] = c.Version
			if c.BackhaulGen != a.appliedGen {
				a.kickReconcile() // maybe the last member we were waiting for
			}
			doc := c.Clone()
			a.mu.Unlock()
			writeJSON(w, http.StatusOK, doc)
			return
		}
		ch := a.notify
		a.mu.Unlock()
		select {
		case <-ch:
		case <-deadline.C:
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (a *Agent) hReport(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	var rep Report
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&rep); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.memberGateLocked(w, pid) {
		return
	}
	now := time.Now()
	a.reports[pid] = &MemberReport{Report: rep, At: now, Addr: r.RemoteAddr}
	var uptime int64
	if rep.Status != nil {
		a.observeClientsLocked(pid, now, rep.Status.Clients)
		uptime = rep.Status.Uptime
	}
	a.slotReportLocked(pid, rep.Slots, uptime)
	a.recoverConfigLocked(pid, &rep, now)
	a.wifiReportLocked(pid, rep.Scan)
	resp := ReportResponse{Wifi: a.wifiDirectivesLocked(pid)}
	if a.reboots[pid] {
		resp.Reboot = true
		delete(a.reboots, pid)
	}
	writeJSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------- client

// errGone means the primary says we are no longer in its roster.
type errGone struct{ epoch uint64 }

func (e errGone) Error() string { return "removed from cluster" }

var errNotPrimary = errors.New("peer is not primary")

func (a *Agent) client(server string) *http.Client {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.clients[server]; c != nil {
		return c
	}
	tr := &http.Transport{
		TLSClientConfig:     a.id.PinnedClientConfig(server),
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		MaxIdleConnsPerHost: 2,
		ForceAttemptHTTP2:   false,
	}
	c := &http.Client{Transport: tr}
	a.clients[server] = c
	return c
}

// requestURL builds https://addr/path. addr may be an IPv6 link-local
// address with a zone, "[fe80::1%tr-setup]:4748": in URL syntax the zone
// separator must be escaped as %25, which url.URL does and plain string
// concatenation does not (the request then fails to parse).
func requestURL(addr, path string) string {
	u := url.URL{Scheme: "https", Host: addr}
	p, q, _ := strings.Cut(path, "?")
	u.Path, u.RawQuery = p, q
	return u.String()
}

// call performs one request against server at addr and decodes into out.
// It returns the HTTP status.
func (a *Agent) call(ctx context.Context, server, addr, method, path string, body, out any) (int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL(addr, path), rd)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client(server).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusAccepted:
		if out != nil {
			if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out); err != nil {
				return resp.StatusCode, fmt.Errorf("decode: %w", err)
			}
		}
		return resp.StatusCode, nil
	case http.StatusNoContent:
		return resp.StatusCode, nil
	case http.StatusGone:
		var g goneBody
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&g)
		return resp.StatusCode, errGone{epoch: g.Epoch}
	case http.StatusConflict:
		return resp.StatusCode, errNotPrimary
	default:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return resp.StatusCode, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, bytes.TrimSpace(msg))
	}
}
