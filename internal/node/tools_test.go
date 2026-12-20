package node

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/diag"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
)

func waitTool(t *testing.T, a *tnode, id string) *ToolJob {
	t.Helper()
	var j *ToolJob
	eventually(t, "tool finishes", 10*time.Second, func() bool {
		var err error
		j, err = a.Tool(id)
		return err == nil && j.Done
	})
	return j
}

func TestTools(t *testing.T) {
	_, p, m := twoNodes(t)
	const pMesh, mMesh = "02:00:00:00:00:01", "02:00:00:00:00:02"
	p.sys.setStatus(&platform.Status{MeshMACs: []string{pMesh}, Clients: []platform.Client{
		{MAC: "02:aa:00:00:00:01", Band: "5g", Signal: -61, IP: "10.9.0.20", Hostname: "laptop"},
	}})
	m.sys.setStatus(&platform.Status{MeshMACs: []string{mMesh}, Clients: []platform.Client{
		{MAC: "02:aa:00:00:00:02", Wired: true, Ifname: "lan2", IP: "10.9.0.30", Hostname: "printer"},
	}})
	eventually(t, "member status reaches the primary", 5*time.Second, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		r := p.reports[m.ID()]
		return r != nil && r.Status != nil && len(r.Status.MeshMACs) == 1
	})

	// Validation happens before anything runs.
	for _, req := range []ToolRequest{
		{Tool: "rm", Target: "x"},
		{Tool: ToolPing, Target: "a;b"},
		{Tool: ToolPing, Target: "example.com", Count: 1000},
		{Tool: ToolPing, Target: "example.com", Interval: 0.01},
		{Tool: ToolPing, Target: "example.com", Size: 9000},
		{Tool: ToolPort, Target: "example.com", Port: 70000},
		{Tool: ToolDNS, Target: "example.com", Type: "AXFR"},
		{Tool: ToolLocate},
	} {
		if _, err := p.RunTool(req); err == nil {
			t.Errorf("%+v accepted", req)
		}
	}
	if _, err := p.RunTool(ToolRequest{Node: "nope", Tool: ToolPort, Target: "127.0.0.1", Port: 1}); !errors.Is(err, ErrNoSuchNode) {
		t.Fatalf("unknown node: %v", err)
	}
	if _, err := m.RunTool(ToolRequest{Tool: ToolPort, Target: "127.0.0.1", Port: 1}); !errors.Is(err, ErrNotPrimary) {
		t.Fatalf("member: %v", err)
	}

	// A port check on the member, relayed and followed by the primary.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	j, err := p.RunTool(ToolRequest{Node: m.ID(), Tool: ToolPort, Target: "127.0.0.1", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	j = waitTool(t, p, j.ID)
	if j.Error != "" || j.Port == nil || !j.Port.Open || j.NodeName == "" || len(j.Lines) == 0 {
		t.Fatalf("member port check: %+v", j)
	}

	// Mesh ping from the member to the primary: the primary supplies the
	// target's mesh address, and node names replace addresses in the output.
	var ran []string
	release := make(chan struct{})
	m.toolRunner = func(ctx context.Context, emit diag.Emit, name string, args ...string) error {
		ran = append([]string{name}, args...)
		emit("PING " + args[len(args)-1] + " (" + args[len(args)-1] + ")")
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}
	j, err = p.RunTool(ToolRequest{Node: m.ID(), Tool: ToolMeshPing, Target: p.ID(), Count: 3})
	if err != nil {
		t.Fatal(err)
	}
	// One run per node at a time.
	if _, err := p.RunTool(ToolRequest{Node: m.ID(), Tool: ToolPort, Target: "127.0.0.1", Port: port}); !errors.Is(err, ErrToolBusy) {
		t.Fatalf("second run on a busy node: %v", err)
	}
	close(release)
	j = waitTool(t, p, j.ID)
	if strings.Join(ran, " ") != "batctl meshif bat0 ping -c 3 -i 1 "+pMesh {
		t.Fatalf("ran %q", ran)
	}
	if j.Error != "" || len(j.Lines) != 1 || !strings.Contains(j.Lines[0], "office ("+pMesh+")") {
		t.Fatalf("mesh ping: %+v", j)
	}
	if _, err := p.RunTool(ToolRequest{Node: m.ID(), Tool: ToolMeshTrace, Target: m.ID()}); !errors.Is(err, ErrSameNode) {
		t.Fatalf("mesh trace to itself: %v", err)
	}

	// Stopping a run on the member.
	m.toolRunner = func(ctx context.Context, emit diag.Emit, name string, args ...string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	j, err = p.RunTool(ToolRequest{Node: m.ID(), Tool: ToolMeshTrace, Target: p.ID()})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "member run started", 3*time.Second, func() bool {
		p.tools.mu.Lock()
		defer p.tools.mu.Unlock()
		return p.findJobLocked(j.ID).remote != ""
	})
	if err := p.StopTool(j.ID); err != nil {
		t.Fatal(err)
	}
	if j = waitTool(t, p, j.ID); j.Error != "" {
		t.Fatalf("a stopped run is not an error: %+v", j)
	}

	// Locate: by IP on the member's wired port, by name on the primary's radio.
	j, err = p.RunTool(ToolRequest{Tool: ToolLocate, Target: "10.9.0.30"})
	if err != nil || len(j.Locate) != 1 || j.Locate[0].Node != m.ID() || j.Locate[0].Via != "port lan2" {
		t.Fatalf("locate by IP: %+v %v", j, err)
	}
	j, err = p.RunTool(ToolRequest{Tool: ToolLocate, Target: "LAPTOP"})
	if err != nil || len(j.Locate) != 1 || j.Locate[0].Via != "5 GHz" || j.Locate[0].Signal != -61 || !strings.Contains(j.Lines[0], "-61 dBm") {
		t.Fatalf("locate by name: %+v %v", j, err)
	}
	j, _ = p.RunTool(ToolRequest{Tool: ToolLocate, Target: "02-AA-00-00-00-01"})
	if len(j.Locate) != 1 {
		t.Fatalf("locate by MAC with dashes: %+v", j)
	}
	j, _ = p.RunTool(ToolRequest{Tool: ToolLocate, Target: "nothing"})
	if len(j.Locate) != 0 || !strings.Contains(j.Lines[0], "No device") {
		t.Fatalf("locate miss: %+v", j)
	}

	// The list is newest first and leaves out the output, except a
	// locate's one-line answers.
	list := p.Tools()
	if len(list) != 7 || list[0].Request.Target != "nothing" || len(list[0].Lines) != 1 {
		t.Fatalf("list: %d %+v", len(list), list[0])
	}
	if last := list[6]; last.Request.Tool != ToolPort || last.Lines != nil || last.Port == nil {
		t.Fatalf("oldest run: %+v", last)
	}
}

// A member refuses tool requests from anyone but its primary, and checks
// what it is asked to run itself.
func TestToolsMemberRefuses(t *testing.T) {
	_, p, m := twoNodes(t)
	p.mu.Lock()
	addr := p.addrLocked(m.ID())
	p.mu.Unlock()
	code, err := p.call(context.Background(), m.ID(), addr, "POST", "/v1/tools/start", ToolRequest{Tool: ToolPing, Target: "a b"}, nil)
	if err == nil || code != 400 {
		t.Fatalf("bad target: %d %v", code, err)
	}
	code, err = p.call(context.Background(), m.ID(), addr, "POST", "/v1/tools/start", ToolRequest{Tool: ToolMeshPing, MeshMAC: "-c 1"}, nil)
	if err == nil || code != 400 {
		t.Fatalf("bad mesh address: %d %v", code, err)
	}
}

func TestToolLimit(t *testing.T) {
	for _, c := range []struct {
		r    ToolRequest
		want time.Duration
	}{
		{ToolRequest{Tool: ToolTrace}, toolMax},
		{ToolRequest{Tool: ToolPing}, toolMax},                                    // 10 x 1 s
		{ToolRequest{Tool: ToolPing, Count: 100, Interval: 5}, 515 * time.Second}, // the longest ping allowed
		{ToolRequest{Tool: ToolMeshPing, Count: 100}, 115 * time.Second},
	} {
		if got := c.r.limit(); got != c.want {
			t.Errorf("%+v: %s, want %s", c.r, got, c.want)
		}
	}
}
