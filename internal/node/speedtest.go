package node

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

// Speed tests.
//
// Between two nodes the test runs over the cluster's mutual-TLS port: one
// node pulls from and pushes to the other for a few seconds on several
// streams while timing small requests alongside, which measures the mesh
// path itself and how much latency it adds under load.
//
// For a device, each node serves a small test page over plain HTTP (see
// the api package), so the browser measures the Wi-Fi link to the node it
// is on, with no encryption CPU in the way. The primary hands out a
// short-lived token for it; every node can check one, since the key is
// derived from the backhaul key all nodes share.

const (
	speedStreams  = 4
	speedDefault  = 8 * time.Second
	speedMax      = 15 * time.Second
	speedPingGap  = 200 * time.Millisecond
	speedIdlePing = 10
	speedKeep     = 30 // results kept on the primary
	speedChunk    = 1 << 20
)

var (
	ErrSpeedBusy = errors.New("a speed test is already running")
	ErrSameNode  = errors.New("pick two different nodes")
)

// speedPayload is sent over and over: random, so nothing on the path can
// compress it.
var speedPayload = func() []byte {
	b := make([]byte, speedChunk)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}()

// LinkResult is one node-to-node test, seen from the node that ran it.
type LinkResult struct {
	At       time.Time `json:"at"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	FromName string    `json:"from_name,omitempty"`
	ToName   string    `json:"to_name,omitempty"`
	Seconds  float64   `json:"seconds"`
	// Down is from To to From, Up the other way; Mbit/s.
	DownMbps float64 `json:"down_mbps"`
	UpMbps   float64 `json:"up_mbps"`
	// Round trips, ms: idle, and while each direction is loaded (median).
	IdleMs float64 `json:"idle_ms"`
	DownMs float64 `json:"down_ms"`
	UpMs   float64 `json:"up_ms"`
	// Path is how the two nodes were connected when the test ran.
	Path  string `json:"path,omitempty"`
	Error string `json:"error,omitempty"`
}

type speedState struct {
	running atomic.Bool // this node is running or serving a test
	mu      sync.Mutex
	results []LinkResult // primary
}

// ---------------------------------------------------------------- serving

// speedPeerOK: any node of this network may test against this one.
func (a *Agent) speedPeerOK(pid string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st.Cluster != nil && (a.st.Cluster.IsMember(pid) || pid == a.st.Cluster.Primary)
}

func (a *Agent) hSpeedPing(w http.ResponseWriter, r *http.Request) {
	if !a.speedPeerOK(peer(r)) {
		http.Error(w, "not in this network", http.StatusForbidden)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func speedDuration(q string) time.Duration {
	ms, err := strconv.Atoi(q)
	if err != nil || ms <= 0 {
		return speedDefault
	}
	return min(time.Duration(ms)*time.Millisecond, speedMax)
}

// hSpeedSource streams random bytes for the requested time.
func (a *Agent) hSpeedSource(w http.ResponseWriter, r *http.Request) {
	if !a.speedPeerOK(peer(r)) {
		http.Error(w, "not in this network", http.StatusForbidden)
		return
	}
	ServeSpeedSource(w, r, speedDuration(r.URL.Query().Get("ms")))
}

// hSpeedSink reads and discards what it is sent.
func (a *Agent) hSpeedSink(w http.ResponseWriter, r *http.Request) {
	if !a.speedPeerOK(peer(r)) {
		http.Error(w, "not in this network", http.StatusForbidden)
		return
	}
	ServeSpeedSink(w, r)
}

// ServeSpeedSource writes random data until d has passed or the client
// goes away. Shared with the device test page.
func ServeSpeedSource(w http.ResponseWriter, r *http.Request, d time.Duration) {
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Now().Add(d + 10*time.Second))
	end := time.Now().Add(d)
	for time.Now().Before(end) && r.Context().Err() == nil {
		if _, err := w.Write(speedPayload); err != nil {
			return
		}
	}
}

// ServeSpeedSink discards the request body (up to a few GB) and reports
// how much arrived.
func ServeSpeedSink(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(speedMax + 10*time.Second))
	n, _ := io.Copy(io.Discard, io.LimitReader(r.Body, 4<<30))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `{"bytes":%d}`, n)
}

// ---------------------------------------------------------------- running

type speedRunRequest struct {
	Peer    string `json:"peer"`
	Addr    string `json:"addr"`
	Seconds int    `json:"seconds,omitempty"`
}

// hSpeedRun: the primary asks this node to test against another.
func (a *Agent) hSpeedRun(w http.ResponseWriter, r *http.Request) {
	pid := peer(r)
	var req speedRunRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.Peer == "" || req.Addr == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	a.mu.Lock()
	ok := a.st.Role == RoleMember && pid == a.currentPrimaryLocked() && a.st.Cluster.IsMember(req.Peer)
	a.mu.Unlock()
	if !ok {
		http.Error(w, "only the primary may ask", http.StatusForbidden)
		return
	}
	res, err := a.runLinkTest(r.Context(), req.Peer, req.Addr, time.Duration(req.Seconds)*time.Second)
	if errors.Is(err, ErrSpeedBusy) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// runLinkTest measures the path from this node to peer at addr.
func (a *Agent) runLinkTest(ctx context.Context, peerID, addr string, d time.Duration) (*LinkResult, error) {
	if !a.speed.running.CompareAndSwap(false, true) {
		return nil, ErrSpeedBusy
	}
	defer a.speed.running.Store(false)
	if d <= 0 || d > speedMax {
		d = speedDefault
	}
	res := &LinkResult{At: time.Now(), From: a.id.ID, To: peerID, Seconds: d.Seconds()}
	// Separate connections for the bulk streams and the timing requests,
	// so a timing request never waits behind bulk data on the same one.
	newClient := func(conns int) *http.Client {
		return &http.Client{Transport: &http.Transport{
			TLSClientConfig:     a.id.PinnedClientConfig(peerID),
			DialContext:         (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			MaxIdleConnsPerHost: conns,
			MaxConnsPerHost:     conns,
		}}
	}
	bulk, pinger := newClient(speedStreams), newClient(1)
	defer bulk.CloseIdleConnections()
	defer pinger.CloseIdleConnections()

	ping := func(ctx context.Context) (float64, error) {
		req, _ := http.NewRequestWithContext(ctx, "GET", requestURL(addr, "/v1/speed/ping"), nil)
		t := time.Now()
		resp, err := pinger.Do(req)
		if err != nil {
			return 0, err
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			return 0, fmt.Errorf("%s", resp.Status)
		}
		return float64(time.Since(t).Microseconds()) / 1000, nil
	}
	// Idle round trips (the first one opens the connection; not counted).
	if _, err := ping(ctx); err != nil {
		res.Error = "cannot reach " + short(peerID) + ": " + err.Error()
		return res, nil
	}
	var idle []float64
	for i := 0; i < speedIdlePing; i++ {
		if ms, err := ping(ctx); err == nil {
			idle = append(idle, ms)
		}
		time.Sleep(20 * time.Millisecond)
	}
	res.IdleMs = median(idle)

	loaded := func(run func(ctx context.Context) int64) (float64, float64) {
		lctx, cancel := context.WithTimeout(ctx, d+5*time.Second)
		defer cancel()
		stop := make(chan struct{})
		var pings []float64
		var pmu sync.Mutex
		var pwg sync.WaitGroup
		pwg.Add(1)
		go func() {
			defer pwg.Done()
			t := time.NewTicker(speedPingGap)
			defer t.Stop()
			for {
				select {
				case <-stop:
					return
				case <-t.C:
					if ms, err := ping(lctx); err == nil {
						pmu.Lock()
						pings = append(pings, ms)
						pmu.Unlock()
					}
				}
			}
		}()
		start := time.Now()
		var total atomic.Int64
		var wg sync.WaitGroup
		for i := 0; i < speedStreams; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				total.Add(run(lctx))
			}()
		}
		wg.Wait()
		el := time.Since(start).Seconds()
		close(stop)
		pwg.Wait()
		// Skip the first half second of timing: the streams ramp up.
		pmu.Lock()
		defer pmu.Unlock()
		skip := min(len(pings), int(500*time.Millisecond/speedPingGap))
		return float64(total.Load()) * 8 / el / 1e6, median(pings[skip:])
	}

	res.DownMbps, res.DownMs = loaded(func(ctx context.Context) int64 {
		req, _ := http.NewRequestWithContext(ctx, "GET", requestURL(addr, fmt.Sprintf("/v1/speed/source?ms=%d", d.Milliseconds())), nil)
		resp, err := bulk.Do(req)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		n, _ := io.Copy(io.Discard, resp.Body)
		return n
	})
	res.UpMbps, res.UpMs = loaded(func(ctx context.Context) int64 {
		end := time.Now().Add(d)
		pr, pw := io.Pipe()
		go func() {
			for time.Now().Before(end) {
				if _, err := pw.Write(speedPayload); err != nil {
					return
				}
			}
			pw.Close()
		}()
		req, _ := http.NewRequestWithContext(ctx, "POST", requestURL(addr, "/v1/speed/sink"), pr)
		req.Header.Set("Content-Type", "application/octet-stream")
		resp, err := bulk.Do(req)
		if err != nil {
			pr.CloseWithError(err)
			return 0
		}
		defer resp.Body.Close()
		var out struct {
			Bytes int64 `json:"bytes"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&out)
		return out.Bytes
	})
	if res.DownMbps == 0 && res.UpMbps == 0 {
		res.Error = "no data got through"
	}
	return res, nil
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return float64(int(s[len(s)/2]*100)) / 100
}

// TestLink runs a test between two nodes (from runs it, against to) and
// keeps the result. It takes about twice the test time plus a second.
func (a *Agent) TestLink(ctx context.Context, from, to string, seconds int) (*LinkResult, error) {
	if from == to {
		return nil, ErrSameNode
	}
	self := a.status() // takes the lock itself
	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return nil, ErrNotPrimary
	}
	c := a.st.Cluster
	if !c.IsMember(from) || !c.IsMember(to) {
		a.mu.Unlock()
		return nil, ErrNoSuchNode
	}
	toAddr, fromAddr := a.addrLocked(to), a.addrLocked(from)
	if to == a.id.ID {
		toAddr = a.selfAddr(self)
	}
	path := a.pathTextLocked(self, from, to)
	fromName, toName := a.nodeNameLocked(from), a.nodeNameLocked(to)
	a.mu.Unlock()
	if toAddr == "" || (from != a.id.ID && fromAddr == "") {
		return nil, ErrUnreachable
	}
	d := time.Duration(seconds) * time.Second
	var res *LinkResult
	var err error
	if from == a.id.ID {
		res, err = a.runLinkTest(ctx, to, toAddr, d)
	} else {
		if !a.speed.running.CompareAndSwap(false, true) {
			return nil, ErrSpeedBusy
		}
		res = &LinkResult{}
		cctx, cancel := context.WithTimeout(ctx, 2*speedMax+30*time.Second)
		var code int
		code, err = a.call(cctx, from, fromAddr, "POST", "/v1/speed/run", speedRunRequest{Peer: to, Addr: toAddr, Seconds: seconds}, res)
		cancel()
		a.speed.running.Store(false)
		if code == http.StatusConflict {
			err = ErrSpeedBusy
		}
	}
	if err != nil {
		return nil, err
	}
	res.FromName, res.ToName, res.Path = fromName, toName, path
	a.speed.mu.Lock()
	a.speed.results = append([]LinkResult{*res}, a.speed.results...)
	if len(a.speed.results) > speedKeep {
		a.speed.results = a.speed.results[:speedKeep]
	}
	a.speed.mu.Unlock()
	return res, nil
}

// LinkResults are the recent node-to-node tests, newest first.
func (a *Agent) LinkResults() []LinkResult {
	a.speed.mu.Lock()
	defer a.speed.mu.Unlock()
	return append([]LinkResult{}, a.speed.results...)
}

// selfAddr is this node's cluster address on the LAN, for a member to
// test against.
func (a *Agent) selfAddr(self *platform.Status) string {
	if self == nil {
		return ""
	}
	for _, ip := range self.IPv4 {
		ip, _, _ = strings.Cut(ip, "/")
		if ip != "" {
			return net.JoinHostPort(ip, strconv.Itoa(a.opt.ClusterPort))
		}
	}
	return ""
}

// pathTextLocked describes how traffic from x to y travels right now: the
// route batman-adv chose, hop by hop, not merely whether the two nodes can
// hear each other. Under BATMAN_V a weak direct link is often left unused.
func (a *Agent) pathTextLocked(self *platform.Status, x, y string) string {
	statuses := map[string]*platform.Status{a.id.ID: self}
	for id, r := range a.reports {
		if id != a.id.ID && r.Status != nil {
			statuses[id] = r.Status
		}
	}
	sx, sy := statuses[x], statuses[y]
	if sx == nil || sy == nil {
		return ""
	}
	if hops := routeHops(statuses, x, y); len(hops) > 0 {
		return a.describeHopsLocked(statuses, x, hops)
	}
	// No route reported (older firmware): fall back to the neighbour table.
	for _, n := range sx.Neighbors {
		for _, m := range sy.MeshMACs {
			if strings.EqualFold(n.MAC, m) {
				return "mesh neighbours, " + linkText(n)
			}
		}
	}
	if len(sx.Wired) > 0 && len(sy.Wired) > 0 {
		return "both wired"
	}
	return "through other nodes"
}

// routeHops follows each node's best next hop from x towards y and returns
// the nodes after x, ending with y; nil when the route is unknown.
func routeHops(statuses map[string]*platform.Status, x, y string) []string {
	macNode := map[string]string{}
	for id, st := range statuses {
		for _, m := range st.MeshMACs {
			macNode[strings.ToLower(m)] = id
		}
	}
	dst := statuses[y]
	var hops []string
	seen := map[string]bool{x: true}
	for cur := x; cur != y; {
		st := statuses[cur]
		if st == nil {
			return nil
		}
		next := ""
		for _, r := range st.Routes {
			for _, m := range dst.MeshMACs {
				if strings.EqualFold(r.Orig, m) {
					next = macNode[strings.ToLower(r.Via)]
				}
			}
		}
		if next == "" || seen[next] || len(hops) > 8 {
			return nil
		}
		hops = append(hops, next)
		seen[next] = true
		cur = next
	}
	return hops
}

// describeHopsLocked: "direct mesh link, -62 dBm, about 800 Mbit/s", or
// "via DiningRoom, 2 hops: -60 dBm about 800 Mbit/s, -64 dBm about 420".
func (a *Agent) describeHopsLocked(statuses map[string]*platform.Status, x string, hops []string) string {
	var links []string
	from := x
	for _, to := range hops {
		l := "?"
		for _, n := range statuses[from].Neighbors {
			for _, m := range statuses[to].MeshMACs {
				if strings.EqualFold(n.MAC, m) {
					l = linkText(n)
				}
			}
		}
		links = append(links, l)
		from = to
	}
	if len(hops) == 1 {
		return "direct mesh link, " + links[0]
	}
	var via []string
	for _, id := range hops[:len(hops)-1] {
		via = append(via, a.nodeNameLocked(id))
	}
	return fmt.Sprintf("via %s, %d hops: %s", strings.Join(via, ", "), len(hops), strings.Join(links, "; "))
}

// linkText is one mesh hop: its signal and, as the routing algorithm
// measures it, its throughput (BATMAN_V) or delivery (BATMAN_IV).
func linkText(n platform.Neighbor) string {
	if n.TQ == 0 && n.Throughput > 0 {
		return fmt.Sprintf("%d dBm, about %.0f Mbit/s", n.Signal, n.Throughput)
	}
	return fmt.Sprintf("%d dBm, %d%% delivery", n.Signal, n.TQ*100/255)
}

// ---------------------------------------------------------------- device tokens

// speedKey is derived from the backhaul key every node holds.
func (a *Agent) speedKey() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.st.Cluster == nil || a.st.Cluster.Backhaul.Key == "" {
		return nil
	}
	m := hmac.New(sha256.New, []byte(a.st.Cluster.Backhaul.Key))
	m.Write([]byte("trellis device speed test"))
	return m.Sum(nil)
}

// SpeedToken grants the device test on node id until ttl from now.
func (a *Agent) SpeedToken(id string, ttl time.Duration) string {
	key := a.speedKey()
	if key == nil {
		return ""
	}
	exp := make([]byte, 8)
	binary.BigEndian.PutUint64(exp, uint64(time.Now().Add(ttl).Unix()))
	m := hmac.New(sha256.New, key)
	m.Write([]byte(id))
	m.Write(exp)
	return base64.RawURLEncoding.EncodeToString(append(exp, m.Sum(nil)[:16]...))
}

// SpeedTokenOK checks a token for this node.
func (a *Agent) SpeedTokenOK(tok string) bool {
	key := a.speedKey()
	b, err := base64.RawURLEncoding.DecodeString(tok)
	if key == nil || err != nil || len(b) != 24 {
		return false
	}
	if time.Now().Unix() > int64(binary.BigEndian.Uint64(b[:8])) {
		return false
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(a.id.ID))
	m.Write(b[:8])
	return hmac.Equal(m.Sum(nil)[:16], b[8:])
}

// ---------------------------------------------------------------- device test targets

// SpeedNode is a node a device can test against.
type SpeedNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	IP   string `json:"ip"`
	// Token grants the test on that node for a while.
	Token string `json:"token"`
}

// DeviceSpeedView tells a device where to test.
type DeviceSpeedView struct {
	// Node is the one the asking device is on, when it could be told.
	Node   string      `json:"node,omitempty"`
	MAC    string      `json:"mac,omitempty"`
	Name   string      `json:"name,omitempty"` // the device's
	Band   string      `json:"band,omitempty"`
	Signal int         `json:"signal,omitempty"`
	Wired  bool        `json:"wired,omitempty"`
	Nodes  []SpeedNode `json:"nodes"`
	// Mesh is the latest node-to-node result towards the primary for
	// Node, to compare against.
	Mesh *LinkResult `json:"mesh,omitempty"`
}

const speedTokenTTL = 15 * time.Minute

// DeviceSpeed finds the node the device at ip is connected to and hands out
// test tokens for every node.
func (a *Agent) DeviceSpeed(ip string) (*DeviceSpeedView, error) {
	self := a.status()
	a.mu.Lock()
	if a.st.Role != RolePrimary {
		a.mu.Unlock()
		return nil, ErrNotPrimary
	}
	out := &DeviceSpeedView{Nodes: []SpeedNode{}}
	for mac, h := range a.tel.hosts {
		if h.ip == ip {
			out.MAC, out.Name = mac, h.hostname
			if tr := a.tel.clients[mac]; tr != nil {
				out.Node = tr.node
			}
			break
		}
	}
	type nodeAt struct{ id, name, ip string }
	var nodes []nodeAt
	for _, n := range a.st.Cluster.Nodes {
		var st *platform.Status
		if n.ID == a.id.ID {
			st = self
		} else if r := a.reports[n.ID]; r != nil && time.Since(r.At) < a.t.Online {
			st = r.Status
		}
		if st == nil {
			continue
		}
		for _, c := range st.Clients {
			if out.MAC != "" && strings.EqualFold(c.MAC, out.MAC) && n.ID == out.Node {
				out.Band, out.Signal, out.Wired = c.Band, c.Signal, c.Wired
			}
		}
		for _, v := range st.IPv4 {
			v, _, _ = strings.Cut(v, "/")
			if v != "" {
				nodes = append(nodes, nodeAt{n.ID, n.Name, v})
				break
			}
		}
	}
	a.mu.Unlock()
	a.speed.mu.Lock()
	for _, r := range a.speed.results {
		if out.Node != "" && r.Error == "" && (r.From == out.Node || r.To == out.Node) {
			cp := r
			out.Mesh = &cp
			break
		}
	}
	a.speed.mu.Unlock()
	for _, n := range nodes {
		out.Nodes = append(out.Nodes, SpeedNode{ID: n.id, Name: n.name, IP: n.ip, Token: a.SpeedToken(n.id, speedTokenTTL)})
	}
	sort.Slice(out.Nodes, func(i, j int) bool {
		if (out.Nodes[i].ID == out.Node) != (out.Nodes[j].ID == out.Node) {
			return out.Nodes[i].ID == out.Node
		}
		return out.Nodes[i].Name < out.Nodes[j].Name
	})
	return out, nil
}
