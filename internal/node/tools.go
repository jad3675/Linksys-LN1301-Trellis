package node

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/diag"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Troubleshooting tools (ping, trace, DNS, port check, mesh ping and trace,
// device locate) run on any node. The primary starts them: on itself, or
// on a member over the cluster API, whose job it then follows by polling
// so the admin UI sees the output as it comes. One tool runs per node at a
// time, each for at most toolMax.

// Tool names.
const (
	ToolPing      = "ping"
	ToolTrace     = "trace"
	ToolDNS       = "dns"
	ToolPort      = "port"
	ToolMeshPing  = "mesh_ping"
	ToolMeshTrace = "mesh_trace"
	ToolLocate    = "locate"
)

var (
	ErrToolBusy    = errors.New("a tool is already running on that node")
	ErrToolUnknown = errors.New("no such tool")
	ErrNoJob       = errors.New("no such run")
)

const (
	toolMax      = 90 * time.Second // hard stop for a run, beyond the time a ping asks for
	toolKeep     = 20               // recent runs kept on the primary
	toolMaxLines = 400
	toolPoll     = 500 * time.Millisecond
)

// ToolRequest is what to run, where, and how.
type ToolRequest struct {
	Node   string `json:"node"` // node id; empty: the primary
	Tool   string `json:"tool"`
	Target string `json:"target"` // host, name or node id (mesh tools), IP/MAC/name (locate)
	// Options; zero values take each tool's defaults.
	Count    int     `json:"count,omitempty"`
	Interval float64 `json:"interval,omitempty"` // seconds
	Size     int     `json:"size,omitempty"`
	DF       bool    `json:"df,omitempty"`
	Rounds   int     `json:"rounds,omitempty"`
	Type     string  `json:"type,omitempty"`   // DNS record type
	Server   string  `json:"server,omitempty"` // DNS server
	Port     int     `json:"port,omitempty"`

	// Filled in by the primary for mesh tools: the target node's mesh
	// address, and node names for the output.
	MeshMAC string            `json:"mesh_mac,omitempty"`
	Names   map[string]string `json:"names,omitempty"`
}

// LocateHit is where a device is, or was last seen.
type LocateHit struct {
	MAC       string    `json:"mac"`
	IP        string    `json:"ip,omitempty"`
	Hostname  string    `json:"hostname,omitempty"`
	Node      string    `json:"node,omitempty"`
	NodeName  string    `json:"node_name,omitempty"`
	Connected bool      `json:"connected"`
	Via       string    `json:"via,omitempty"` // "2.4 GHz", "5 GHz", "port lan2"
	Signal    int       `json:"signal,omitempty"`
	LastSeen  time.Time `json:"last_seen,omitempty"`
}

// ToolJob is one run, with its output so far.
type ToolJob struct {
	ID       string           `json:"id"`
	Node     string           `json:"node"`
	NodeName string           `json:"node_name,omitempty"`
	Request  ToolRequest      `json:"request"`
	Started  time.Time        `json:"started"`
	Ended    time.Time        `json:"ended,omitempty"`
	Done     bool             `json:"done"`
	Error    string           `json:"error,omitempty"`
	Lines    []string         `json:"lines"`
	Ping     *diag.PingStats  `json:"ping,omitempty"`
	Hops     []diag.Hop       `json:"hops,omitempty"`
	DNS      *diag.DNSResult  `json:"dns,omitempty"`
	Port     *diag.PortResult `json:"port,omitempty"`
	Locate   []LocateHit      `json:"locate,omitempty"`

	mu     sync.Mutex
	cancel context.CancelFunc
	remote string // the member's job id, on the primary's copy
}

func (j *ToolJob) emit(line string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.Lines) < toolMaxLines {
		j.Lines = append(j.Lines, line)
	} else if len(j.Lines) == toolMaxLines {
		j.Lines = append(j.Lines, "(output cut here)")
	}
}

// snapshot copies the job for JSON.
func (j *ToolJob) snapshot() *ToolJob {
	j.mu.Lock()
	defer j.mu.Unlock()
	c := &ToolJob{ID: j.ID, Node: j.Node, NodeName: j.NodeName, Request: j.Request, Started: j.Started, Ended: j.Ended,
		Done: j.Done, Error: j.Error, Lines: append([]string{}, j.Lines...), Locate: j.Locate}
	c.Request.Names = nil
	if j.Ping != nil {
		p := *j.Ping
		c.Ping = &p
	}
	c.Hops = append([]diag.Hop(nil), j.Hops...)
	c.DNS, c.Port = j.DNS, j.Port
	return c
}

// toolState is a node's tool runner. On the primary it also keeps the
// recent runs of every node.
type toolState struct {
	mu   sync.Mutex
	busy map[string]bool // node ids with a run in progress
	jobs []*ToolJob      // newest first
}

func newJobID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// check validates a request before anything runs. Mesh tools and locate
// are resolved by the primary.
func (r *ToolRequest) check() error {
	switch r.Tool {
	case ToolPing:
		o := r.pingOpts()
		if err := o.Check(); err != nil {
			return err
		}
		return diag.ValidHost(r.Target)
	case ToolTrace:
		o := diag.TraceOpts{Rounds: r.Rounds}
		if err := o.Check(); err != nil {
			return err
		}
		return diag.ValidHost(r.Target)
	case ToolDNS:
		if _, ok := diag.DNSTypes[strings.ToUpper(r.typeOrA())]; !ok {
			return fmt.Errorf("unsupported record type %q", r.Type)
		}
		if strings.TrimSpace(r.Target) == "" {
			return diag.ErrBadHost
		}
		return nil // the name and server are checked by the lookup
	case ToolPort:
		if r.Port < 1 || r.Port > 65535 {
			return errors.New("port must be 1 to 65535")
		}
		return diag.ValidHost(r.Target)
	case ToolMeshPing, ToolMeshTrace:
		if r.Count < 0 || r.Count > diag.MaxMeshCount {
			return fmt.Errorf("count must be 1 to %d", diag.MaxMeshCount)
		}
		return nil
	case ToolLocate:
		if strings.TrimSpace(r.Target) == "" {
			return errors.New("enter an IP address, MAC address or name")
		}
		return nil
	}
	return ErrToolUnknown
}

func (r *ToolRequest) typeOrA() string {
	if r.Type == "" {
		return "A"
	}
	return r.Type
}

// limit is how long a run may take: its pings' own length plus a margin,
// otherwise toolMax.
func (r *ToolRequest) limit() time.Duration {
	switch r.Tool {
	case ToolPing:
		o := r.pingOpts()
		n, iv := o.Count, o.Interval
		if n == 0 {
			n = diag.DefaultCount
		}
		if iv == 0 {
			iv = time.Second
		}
		return max(toolMax, time.Duration(n)*iv+15*time.Second)
	case ToolMeshPing:
		return max(toolMax, time.Duration(r.Count)*time.Second+15*time.Second)
	}
	return toolMax
}

func (r *ToolRequest) pingOpts() diag.PingOpts {
	return diag.PingOpts{Count: r.Count, Interval: time.Duration(r.Interval * float64(time.Second)), Size: r.Size, DF: r.DF}
}

// RunTool starts a tool on a node and returns its job at once; poll Tool
// for its progress.
func (a *Agent) RunTool(req ToolRequest) (*ToolJob, error) {
	if a.role() != RolePrimary {
		return nil, ErrNotPrimary
	}
	self := a.status()
	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return nil, ErrNotPrimary
	}
	if req.Node == "" {
		req.Node = a.id.ID
	}
	c := a.st.Cluster
	if !c.IsMember(req.Node) {
		a.mu.Unlock()
		return nil, ErrNoSuchNode
	}
	if err := req.check(); err != nil {
		a.mu.Unlock()
		return nil, err
	}
	statuses := map[string]*platform.Status{a.id.ID: self}
	now := time.Now()
	for id, r := range a.reports {
		if r.Status != nil && id != a.id.ID && now.Sub(r.At) < a.t.Online {
			statuses[id] = r.Status
		}
	}
	job := &ToolJob{ID: newJobID(), Node: req.Node, NodeName: a.nodeNameLocked(req.Node), Started: time.Now(), Lines: []string{}}
	switch req.Tool {
	case ToolMeshPing, ToolMeshTrace:
		if req.Target == req.Node {
			a.mu.Unlock()
			return nil, ErrSameNode
		}
		if !c.IsMember(req.Target) {
			a.mu.Unlock()
			return nil, ErrNoSuchNode
		}
		st := statuses[req.Target]
		if st == nil || len(st.MeshMACs) == 0 {
			a.mu.Unlock()
			return nil, fmt.Errorf("%s has not reported its mesh address", a.nodeNameLocked(req.Target))
		}
		req.MeshMAC = strings.ToLower(st.MeshMACs[0])
		req.Names = map[string]string{}
		for id, s := range statuses {
			for _, m := range s.MeshMACs {
				req.Names[strings.ToLower(m)] = a.nodeNameLocked(id)
			}
		}
	case ToolLocate:
		job.Request = req
		job.Locate = a.locateLocked(req.Target, statuses)
		a.mu.Unlock()
		a.finishLocate(job)
		a.keepJob(job)
		return job.snapshot(), nil
	}
	job.Request = req
	local := req.Node == a.id.ID
	addr := a.addrLocked(req.Node)
	a.mu.Unlock()

	if !a.claimTool(req.Node) {
		return nil, ErrToolBusy
	}
	if local {
		a.startJob(job)
	} else {
		if addr == "" {
			a.releaseTool(req.Node)
			return nil, ErrUnreachable
		}
		var started ToolJob
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		code, err := a.call(ctx, req.Node, addr, "POST", "/v1/tools/start", req, &started)
		cancel()
		if err != nil {
			a.releaseTool(req.Node)
			if code == http.StatusConflict {
				return nil, ErrToolBusy
			}
			if code == http.StatusNotFound || code == http.StatusMethodNotAllowed {
				return nil, fmt.Errorf("%s runs firmware without the tools; upgrade it first", job.NodeName)
			}
			return nil, err
		}
		job.remote = started.ID
		go a.followJob(job, addr)
	}
	a.keepJob(job)
	return job.snapshot(), nil
}

func (a *Agent) claimTool(node string) bool {
	a.tools.mu.Lock()
	defer a.tools.mu.Unlock()
	if a.tools.busy == nil {
		a.tools.busy = map[string]bool{}
	}
	if a.tools.busy[node] {
		return false
	}
	a.tools.busy[node] = true
	return true
}

func (a *Agent) releaseTool(node string) {
	a.tools.mu.Lock()
	delete(a.tools.busy, node)
	a.tools.mu.Unlock()
}

func (a *Agent) keepJob(j *ToolJob) {
	a.tools.mu.Lock()
	defer a.tools.mu.Unlock()
	a.tools.jobs = append([]*ToolJob{j}, a.tools.jobs...)
	if len(a.tools.jobs) > toolKeep {
		a.tools.jobs = a.tools.jobs[:toolKeep]
	}
}

func (a *Agent) findJob(id string) *ToolJob {
	a.tools.mu.Lock()
	defer a.tools.mu.Unlock()
	return a.findJobLocked(id)
}

func (a *Agent) findJobLocked(id string) *ToolJob {
	for _, j := range a.tools.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// Tools lists the recent runs, newest first, without their output.
func (a *Agent) Tools() []*ToolJob {
	a.tools.mu.Lock()
	jobs := append([]*ToolJob{}, a.tools.jobs...)
	a.tools.mu.Unlock()
	out := make([]*ToolJob, 0, len(jobs))
	for _, j := range jobs {
		s := j.snapshot()
		s.Hops, s.Locate = nil, nil
		if s.Request.Tool != ToolLocate { // a locate's few lines are its summary
			s.Lines = nil
		}
		out = append(out, s)
	}
	return out
}

// Tool returns a run with its output so far.
func (a *Agent) Tool(id string) (*ToolJob, error) {
	j := a.findJob(id)
	if j == nil {
		return nil, ErrNoJob
	}
	return j.snapshot(), nil
}

// StopTool stops a run.
func (a *Agent) StopTool(id string) error {
	j := a.findJob(id)
	if j == nil {
		return ErrNoJob
	}
	j.mu.Lock()
	cancel, remote, node, done := j.cancel, j.remote, j.Node, j.Done
	j.mu.Unlock()
	if done {
		return nil
	}
	if cancel != nil {
		cancel()
		return nil
	}
	if remote != "" {
		a.mu.Lock()
		addr := a.addrLocked(node)
		a.mu.Unlock()
		ctx, cc := context.WithTimeout(context.Background(), 5*time.Second)
		defer cc()
		_, err := a.call(ctx, node, addr, "POST", "/v1/tools/stop?id="+remote, nil, nil)
		return err
	}
	return nil
}

// startJob runs a job on this node in the background.
func (a *Agent) startJob(j *ToolJob) {
	ctx, cancel := context.WithTimeout(context.Background(), j.Request.limit())
	j.mu.Lock()
	j.cancel = cancel
	j.mu.Unlock()
	go func() {
		defer cancel()
		defer a.releaseTool(j.Node)
		err := a.execute(ctx, j)
		j.mu.Lock()
		defer j.mu.Unlock()
		j.Done, j.Ended, j.cancel = true, time.Now(), nil
		if err != nil && !errors.Is(err, context.Canceled) {
			if errors.Is(err, context.DeadlineExceeded) {
				err = fmt.Errorf("stopped after %s", j.Request.limit())
			}
			j.Error = err.Error()
		}
	}()
}

func (a *Agent) execute(ctx context.Context, j *ToolJob) error {
	r := j.Request
	switch r.Tool {
	case ToolPing:
		_, err := diag.Ping(ctx, r.Target, r.pingOpts(), j.emit, func(s diag.PingStats) {
			j.mu.Lock()
			j.Ping = &s
			j.mu.Unlock()
		})
		return err
	case ToolTrace:
		_, err := diag.Trace(ctx, r.Target, diag.TraceOpts{Rounds: r.Rounds}, j.emit, func(h []diag.Hop) {
			j.mu.Lock()
			j.Hops = h
			j.mu.Unlock()
		})
		return err
	case ToolDNS:
		res, err := diag.Lookup(ctx, r.Target, r.typeOrA(), r.Server, j.emit)
		j.mu.Lock()
		j.DNS = res
		j.mu.Unlock()
		return err
	case ToolPort:
		res, err := diag.Port(ctx, r.Target, r.Port, j.emit)
		j.mu.Lock()
		j.Port = res
		j.mu.Unlock()
		return err
	case ToolMeshPing, ToolMeshTrace:
		run := a.toolRunner
		if run == nil {
			run = diag.ExecLines
		}
		emit := func(line string) { j.emit(diag.NameMACs(line, r.Names)) }
		if r.Tool == ToolMeshPing {
			return diag.MeshPing(ctx, run, r.MeshMAC, r.Count, emit)
		}
		return diag.MeshTrace(ctx, run, r.MeshMAC, emit)
	}
	return ErrToolUnknown
}

// followJob copies a member's job into the primary's until it is done.
func (a *Agent) followJob(j *ToolJob, addr string) {
	defer a.releaseTool(j.Node)
	deadline := time.Now().Add(j.Request.limit() + 30*time.Second)
	fails := 0
	for time.Now().Before(deadline) {
		time.Sleep(toolPoll)
		var r ToolJob
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := a.call(ctx, j.Node, addr, "GET", "/v1/tools/job?id="+j.remote, nil, &r)
		cancel()
		if err != nil {
			if fails++; fails < 10 {
				continue
			}
			j.mu.Lock()
			j.Done, j.Ended, j.Error = true, time.Now(), "lost contact with the node: "+err.Error()
			j.mu.Unlock()
			return
		}
		fails = 0
		j.mu.Lock()
		j.Lines, j.Ping, j.Hops, j.DNS, j.Port = r.Lines, r.Ping, r.Hops, r.DNS, r.Port
		j.Done, j.Ended, j.Error = r.Done, r.Ended, r.Error
		j.mu.Unlock()
		if r.Done {
			return
		}
	}
	j.mu.Lock()
	j.Done, j.Ended, j.Error = true, time.Now(), "the node did not finish in time"
	j.mu.Unlock()
}

// ---------------------------------------------------------------- cluster API (member side)

// hToolStart: the primary asks this node to run a tool.
func (a *Agent) hToolStart(w http.ResponseWriter, r *http.Request) {
	if !a.fromPrimary(r) {
		http.Error(w, "only the primary may ask", http.StatusForbidden)
		return
	}
	var req ToolRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// Checked again here: a member does not trust that the primary did.
	if err := req.check(); err != nil || req.Tool == ToolLocate {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if (req.Tool == ToolMeshPing || req.Tool == ToolMeshTrace) && diag.ValidMAC(req.MeshMAC) != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !a.claimTool(a.id.ID) {
		http.Error(w, ErrToolBusy.Error(), http.StatusConflict)
		return
	}
	job := &ToolJob{ID: newJobID(), Node: a.id.ID, Request: req, Started: time.Now(), Lines: []string{}}
	a.keepJob(job)
	a.startJob(job)
	writeJSON(w, http.StatusOK, job.snapshot())
}

func (a *Agent) hToolJob(w http.ResponseWriter, r *http.Request) {
	if !a.fromPrimary(r) {
		http.Error(w, "only the primary may ask", http.StatusForbidden)
		return
	}
	j := a.findJob(r.URL.Query().Get("id"))
	if j == nil {
		http.Error(w, ErrNoJob.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, j.snapshot())
}

func (a *Agent) hToolStop(w http.ResponseWriter, r *http.Request) {
	if !a.fromPrimary(r) {
		http.Error(w, "only the primary may ask", http.StatusForbidden)
		return
	}
	if err := a.StopTool(r.URL.Query().Get("id")); err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *Agent) fromPrimary(r *http.Request) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st.Role == RoleMember && peer(r) == a.currentPrimaryLocked()
}

// ---------------------------------------------------------------- locate

// locateLocked finds a device by IP, MAC or name among the clients every
// node reports now, then in the device history.
func (a *Agent) locateLocked(q string, statuses map[string]*platform.Status) []LocateHit {
	q = strings.ToLower(strings.TrimSpace(q))
	if m, err := net.ParseMAC(q); err == nil && len(m) == 6 {
		q = m.String() // accept dashes and dots too
	}
	now := time.Now()
	match := func(mac, ip, host string) bool {
		mac, host = strings.ToLower(mac), strings.ToLower(host)
		return mac == q || ip == q || (host != "" && strings.Contains(host, q))
	}
	hits := []LocateHit{}
	seen := map[string]bool{}
	for id, st := range statuses {
		for _, c := range st.Clients {
			if !match(c.MAC, c.IP, c.Hostname) {
				continue
			}
			h := LocateHit{MAC: strings.ToLower(c.MAC), IP: c.IP, Hostname: c.Hostname, Node: id, NodeName: a.nodeNameLocked(id), Connected: !c.Idle, LastSeen: now}
			if c.Wired {
				h.Via = "port " + c.Ifname
			} else {
				h.Via, h.Signal = bandName(c.Band), c.Signal
			}
			hits = append(hits, h)
			seen[h.MAC] = true
		}
	}
	for _, dev := range a.devicesLocked().Devices {
		if seen[strings.ToLower(dev.MAC)] {
			continue
		}
		d := a.deviceSummaryLocked(dev, now)
		if !match(d.MAC, "", d.Name) {
			continue
		}
		h := LocateHit{MAC: strings.ToLower(d.MAC), Hostname: d.Name, Node: d.Node, LastSeen: d.Last}
		if d.Node != "" {
			h.NodeName = a.nodeNameLocked(d.Node)
		}
		hits = append(hits, h)
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Connected != hits[j].Connected {
			return hits[i].Connected
		}
		return hits[i].LastSeen.After(hits[j].LastSeen)
	})
	if len(hits) > 20 {
		hits = hits[:20]
	}
	return hits
}

func (a *Agent) finishLocate(j *ToolJob) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Done, j.Ended = true, time.Now()
	if len(j.Locate) == 0 {
		j.Lines = append(j.Lines, fmt.Sprintf("No device matching %q is connected now or in the last two weeks.", j.Request.Target))
		return
	}
	for _, h := range j.Locate {
		who := h.MAC
		if h.Hostname != "" {
			who = h.Hostname + " (" + h.MAC + ")"
		}
		if h.IP != "" {
			who += " " + h.IP
		}
		if h.Connected {
			where := h.NodeName + ", " + h.Via
			if h.Signal != 0 {
				where += fmt.Sprintf(", %d dBm", h.Signal)
			}
			j.Lines = append(j.Lines, fmt.Sprintf("%s: on %s", who, where))
		} else {
			j.Lines = append(j.Lines, fmt.Sprintf("%s: last seen on %s at %s", who, h.NodeName, h.LastSeen.Local().Format("Jan 2 15:04")))
		}
	}
}
