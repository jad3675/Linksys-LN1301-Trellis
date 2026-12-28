// Command trellis is the Trellis mesh daemon and its local control tool.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/api"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/config"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/discovery"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/snmp"
)

// Set by the build.
var version = "dev"

const defaultSocket = "/var/run/trellis.sock"

func usage() {
	fmt.Fprintf(os.Stderr, `trellis %s - mesh Wi-Fi controller for OpenWrt

Usage:
  trellis daemon [flags]        run the node agent (started by procd)
  trellis status [--json]       show this node's state
  trellis nodes                 list nodes (primary only)
  trellis adopt [SECONDS|stop]  open or close the adoption window (primary)
  trellis button                what the WPS button does
  trellis setup                 create a new network on this node (interactive)
  trellis promote               make this member the primary
  trellis leave                 forget the network and wait to be adopted
  trellis passwd                set a new admin password (primary, no old password needed)
  trellis render                print the uci batch this node would apply
  trellis clients               list clients, Wi-Fi and wired, across the network (primary only)
  trellis events                show recent network events (primary only)
  trellis upgrade FILE [--no-self] [--at TIME | --in DURATION]
                                upgrade every node to FILE, this node last (primary only);
                                --at 2026-12-17T03:00:00-05:00 or --in 7h schedules it
  trellis upgrade status        show the rollout, or the schedule and this node's clock
  trellis upgrade cancel        stop after the node being upgraded now, or drop the schedule
  trellis diag [all|NODE] [-o FILE]  save a diagnostic bundle (.tar.gz) for this node,
                                one node (name or ID) or every node; secrets are redacted
  trellis snmp-pass             net-snmp pass_persist helper (run by snmpd)
  trellis version
`, version)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "daemon":
		err = daemon(args)
	case "status":
		err = status(args)
	case "nodes":
		err = nodes()
	case "adopt":
		err = adopt(args)
	case "button":
		err = button()
	case "setup":
		err = setup()
	case "promote":
		err = simplePost("/api/promote", nil)
	case "leave":
		err = simplePost("/api/leave", nil)
	case "passwd":
		err = passwd()
	case "render":
		err = render()
	case "clients":
		err = clients()
	case "events":
		err = events()
	case "diag":
		err = diag(os.Args[2:])
	case "snmp-pass":
		err = snmpPass()
	case "upgrade":
		err = upgrade(args)
	case "version", "--version", "-v":
		fmt.Println(version)
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "trellis:", err)
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- daemon

func daemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	stateDir := fs.String("state", "/etc/trellis", "state directory")
	adminAddr := fs.String("admin", ":443", "admin UI listen address")
	httpAddr := fs.String("http", ":80", "HTTP redirect listen address (empty to disable)")
	clusterPort := fs.Int("cluster-port", 4748, "node-to-node API port")
	socket := fs.String("socket", defaultSocket, "local control socket")
	debug := fs.Bool("debug", false, "verbose logging")
	_ = fs.Parse(args)

	log.SetFlags(0) // procd/logd timestamps for us
	log.SetPrefix("trellis: ")
	// procd files a service's stdout as info and its stderr as errors:
	// routine messages go to the one, failures to the other.
	log.SetOutput(os.Stdout)
	warnf := log.New(os.Stderr, "trellis: ", 0).Printf
	discovery.Debug = *debug

	disc, err := discovery.Listen()
	if err != nil {
		return fmt.Errorf("discovery: %w", err)
	}
	_, adminPortStr, _ := net.SplitHostPort(*adminAddr)
	adminPort, _ := strconv.Atoi(adminPortStr)
	if adminPort == 0 {
		adminPort = 443
	}
	plat := platform.New()
	agent, err := node.New(node.Options{
		StateDir:    *stateDir,
		ClusterAddr: fmt.Sprintf(":%d", *clusterPort),
		ClusterPort: *clusterPort,
		AdminPort:   adminPort,
		Sys:         plat,
		Disc:        disc,
		Version:     version,
		Warnf:       warnf,
		Notify: func(ev node.Event, cfg config.SNMP) {
			for _, err := range snmp.Send(ev, cfg) {
				warnf("snmp: %v", err)
			}
		},
	})
	if err != nil {
		return err
	}
	log.Printf("node %s starting (version %s)", agent.ID(), version)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	plat.StartHostLearning(ctx, agent.SniffIfnames, log.Printf)
	srv := api.New(agent)
	srv.Firmware = version
	go func() {
		if err := srv.ListenAndServeTLS(*adminAddr, *httpAddr); err != nil {
			warnf("admin server: %v", err)
		}
	}()
	go func() {
		if err := srv.ServeUnix(*socket); err != nil {
			warnf("control socket: %v", err)
		}
	}()
	err = agent.Run(ctx)
	_ = os.Remove(*socket)
	return err
}

// ---------------------------------------------------------------- client

var socketPath = func() string {
	if p := os.Getenv("TRELLIS_SOCKET"); p != "" {
		return p
	}
	return defaultSocket
}()

var local = &http.Client{
	Timeout: 30 * time.Second,
	Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
	},
}

func call(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, "http://trellis"+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := local.Do(req)
	if err != nil {
		return fmt.Errorf("is the daemon running? %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	if out == nil {
		return nil
	}
	if s, ok := out.(*string); ok {
		*s = string(data)
		return nil
	}
	return json.Unmarshal(data, out)
}

func simplePost(path string, body any) error {
	var info node.Info
	if err := call("POST", path, body, &info); err != nil {
		return err
	}
	fmt.Printf("%s is now %s\n", info.Name, info.Role)
	return nil
}

func status(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	_ = fs.Parse(args)
	var ls node.LocalStatus
	if err := call("GET", "/api/local", nil, &ls); err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(ls)
	}
	fmt.Printf("node      %s (%s)\n", ls.Name, ls.Node)
	fmt.Printf("role      %s\n", ls.Role)
	if ls.Network != "" {
		fmt.Printf("network   %s, config version %d\n", ls.Network, ls.Version)
		fmt.Printf("primary   %s %s\n", ls.PrimaryName, ls.PrimaryURL)
	}
	r := ls.Report
	fmt.Printf("applied   v%d", r.AppliedVersion)
	if r.FailedVersion != 0 {
		fmt.Printf(" (v%d failed)", r.FailedVersion)
	}
	if r.Verifying {
		fmt.Print(" (verifying backhaul)")
	}
	fmt.Println()
	if r.BackhaulRadio != "" {
		fmt.Printf("backhaul  %s shared=%v\n", r.BackhaulRadio, r.SharedRadio)
	}
	if r.ApplyError != "" {
		fmt.Printf("error     %s\n", r.ApplyError)
	}
	for _, w := range r.Warnings {
		fmt.Printf("warning   %s\n", w)
	}
	if st := r.Status; st != nil {
		fmt.Printf("wired     %s\n", strings.Join(st.Wired, " "))
		for _, n := range st.Neighbors {
			fmt.Printf("neighbor  %s via %s tq=%d\n", n.MAC, n.Iface, n.TQ)
		}
		fmt.Printf("clients   %d\n", len(st.Clients))
	}
	if !ls.LastContact.IsZero() {
		fmt.Printf("contact   %s ago\n", time.Since(ls.LastContact).Round(time.Second))
	}
	for _, h := range ls.Heard {
		fmt.Printf("heard     %s\n", h)
	}
	return nil
}

func nodes() error {
	var v node.View
	if err := call("GET", "/api/view", nil, &v); err != nil {
		return err
	}
	fmt.Printf("%-20s %-10s %-8s %-8s %s\n", "NAME", "ID", "ROLE", "STATE", "VERSION")
	for _, n := range v.Nodes {
		role, state := "member", "offline"
		if n.Primary {
			role = "primary"
		}
		if n.Online {
			state = "online"
		}
		ver := "-"
		if n.Report != nil {
			ver = "v" + strconv.FormatUint(n.Report.AppliedVersion, 10)
		}
		fmt.Printf("%-20s %-10s %-8s %-8s %s\n", n.Name, n.ID[:8], role, state, ver)
	}
	for _, p := range v.Pending {
		fmt.Printf("pending: %s (%s) from %s, approve in the UI\n", p.Name, p.ID[:8], p.Addr)
	}
	return nil
}

func adopt(args []string) error {
	secs := 300
	if len(args) > 0 {
		if args[0] == "stop" || args[0] == "close" {
			secs = 0
		} else {
			n, err := strconv.Atoi(args[0])
			if err != nil || n < 0 {
				return fmt.Errorf("bad duration %q", args[0])
			}
			secs = n
		}
	}
	if err := call("POST", "/api/adopt", map[string]int{"seconds": secs}, nil); err != nil {
		return err
	}
	if secs == 0 {
		fmt.Println("adoption window closed")
	} else {
		fmt.Printf("adoption window open for %ds\n", secs)
	}
	return nil
}

func button() error {
	var r map[string]string
	if err := call("POST", "/api/button", nil, &r); err != nil {
		return err
	}
	fmt.Println(r["result"])
	return nil
}

func prompt(r *bufio.Reader, label, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", label, def)
	} else {
		fmt.Printf("%s: ", label)
	}
	s, _ := r.ReadString('\n')
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	return s
}

func setup() error {
	r := bufio.NewReader(os.Stdin)
	p := node.SetupParams{
		NetworkName: prompt(r, "Network name", "Home"),
		NodeName:    prompt(r, "This node's name", ""),
		Country:     prompt(r, "Country code", "US"),
		SSID:        prompt(r, "Wi-Fi name", ""),
		Security:    prompt(r, "Security (wpa2-wpa3, wpa3, wpa2)", "wpa2-wpa3"),
	}
	p.Key = readSecret(r, "Wi-Fi password")
	p.Password = readSecret(r, "Admin password (10+ characters)")
	if readSecret(r, "Repeat admin password") != p.Password {
		return errors.New("passwords do not match")
	}
	return simplePost("/api/setup", p)
}

func passwd() error {
	r := bufio.NewReader(os.Stdin)
	pw := readSecret(r, "New admin password (10+ characters)")
	if readSecret(r, "Repeat") != pw {
		return errors.New("passwords do not match")
	}
	if err := call("POST", "/api/password-reset", map[string]string{"new": pw}, nil); err != nil {
		return err
	}
	fmt.Println("admin password changed on the whole network")
	return nil
}

func render() error {
	var s string
	if err := call("GET", "/api/render", nil, &s); err != nil {
		return err
	}
	fmt.Print(s)
	return nil
}

func clients() error {
	var cl node.ClientList
	if err := call("GET", "/api/clients", nil, &cl); err != nil {
		return err
	}
	fmt.Printf("%-17s  %-15s  %-20s  %-12s  %-4s  %5s  %8s  %s\n", "MAC", "IP", "HOSTNAME", "NODE", "BAND", "dBm", "Mbit/s", "SSID")
	for _, c := range cl.Clients {
		fmt.Printf("%-17s  %-15s  %-20s  %-12s  %-4s  %5d  %8.0f  %s\n", c.MAC, dash(c.IP), dash(c.Hostname), c.NodeName, c.Band, c.Signal, c.TxRate, c.SSID)
	}
	if len(cl.Roams) > 0 {
		fmt.Println("\nrecent roams:")
		for i, r := range cl.Roams {
			if i == 10 {
				break
			}
			fmt.Printf("  %s  %s  %s -> %s\n", r.At.Local().Format("Jan 02 15:04:05"), r.MAC, r.FromName, r.ToName)
		}
	}
	return nil
}

func events() error {
	var out struct {
		Events []node.Event `json:"events"`
	}
	if err := call("GET", "/api/events", nil, &out); err != nil {
		return err
	}
	for _, e := range out.Events {
		who := e.NodeName
		if e.PeerName != "" {
			who += " <-> " + e.PeerName
		}
		fmt.Printf("%s  %-19s %s  %s\n", e.At.Local().Format("Jan 02 15:04:05"), e.Kind, who, e.Detail)
	}
	return nil
}

// diag saves a diagnostic bundle. Without -o it goes to /tmp, which is RAM
// on OpenWrt, so collecting does not wear the flash.
func diag(args []string) error {
	target, out := "", ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-o" && i+1 < len(args):
			out = args[i+1]
			i++
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown flag %s", a)
		case target == "":
			target = a
		default:
			return errors.New("usage: trellis diag [all|NODE] [-o FILE]")
		}
	}
	// A node may be given by name; the API wants an ID.
	if target != "" && target != node.DiagAll {
		var v node.View
		if err := call("GET", "/api/view", nil, &v); err != nil {
			return err
		}
		id := ""
		for _, n := range v.Nodes {
			if n.ID == target || strings.EqualFold(n.Name, target) || (len(target) >= 8 && strings.HasPrefix(n.ID, target)) {
				if id != "" && id != n.ID {
					return fmt.Errorf("%q matches more than one node; use its ID", target)
				}
				id = n.ID
			}
		}
		if id == "" {
			return fmt.Errorf("no node %q", target)
		}
		target = id
	}
	path := "/api/diag"
	if target != "" {
		path += "?node=" + url.QueryEscape(target)
	}
	fmt.Fprintln(os.Stderr, "collecting...")
	cli := &http.Client{Timeout: 4 * time.Minute, Transport: local.Transport}
	resp, err := cli.Get("http://trellis" + path)
	if err != nil {
		return fmt.Errorf("is the daemon running? %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
		return fmt.Errorf("%s: %s", resp.Status, e.Error)
	}
	if out == "" {
		name := "trellis-diag.tar.gz"
		if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
			name = filepath.Base(params["filename"])
		}
		out = filepath.Join("/tmp", name)
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	fmt.Printf("%s (%d KB)\n", out, (n+1023)/1024)
	return nil
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// snmpPass serves TRELLIS-MIB to snmpd over the pass_persist protocol.
// snmpd waits on this process, so each fetch from the daemon is bounded.
func snmpPass() error {
	cli := &http.Client{Timeout: 3 * time.Second, Transport: local.Transport}
	src := func() ([]snmp.Var, error) {
		resp, err := cli.Get("http://trellis/api/snmp-data")
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("snmp-data: %s", resp.Status)
		}
		var d snmp.Data
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&d); err != nil {
			return nil, err
		}
		return snmp.Build(&d), nil
	}
	return snmp.Serve(os.Stdin, os.Stdout, src, 5*time.Second)
}

func upgrade(args []string) error {
	show := func() error {
		var st node.UpgradeStatus
		if err := call("GET", "/api/firmware", nil, &st); err != nil {
			return err
		}
		if st.Image != nil {
			fmt.Printf("image: %s, %d bytes, sha256 %s\n", st.Image.Name, st.Image.Size, st.Image.SHA256)
			if i := st.Image.Info; i != nil {
				fmt.Printf("       %s %s %s, valid for this board: %v %s\n", i.Dist, i.Version, i.Revision, i.Valid, i.Problem)
			}
		}
		state := "idle"
		if st.Running {
			state = "running"
		}
		if st.ScheduledAt != nil {
			who := "members only"
			if st.ScheduledSelf {
				who = "members, then this node"
			}
			state = fmt.Sprintf("scheduled for %s (%s, in %s)", st.ScheduledAt.Local().Format("Mon Jan 2 15:04 MST"), who,
				time.Until(*st.ScheduledAt).Round(time.Minute))
		}
		fmt.Println("rollout:", state)
		sync := ""
		if !st.ClockSynced {
			sync = " (not confirmed by NTP)"
		}
		fmt.Printf("clock:   %s%s\n", st.Now.Local().Format("Mon Jan 2 15:04:05 MST"), sync)
		for _, n := range st.Nodes {
			fmt.Printf("  %-20s %-12s %s %s\n", n.Name, n.State, versionArrow(n.From, n.To), n.Detail)
		}
		return nil
	}
	if len(args) == 0 || args[0] == "status" {
		return show()
	}
	if args[0] == "cancel" {
		if err := call("POST", "/api/firmware/cancel", nil, nil); err != nil {
			return err
		}
		return show()
	}
	file, self := args[0], true
	var at time.Time
	for i := 1; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--no-self":
			self = false
		case (a == "--at" || a == "--in") && i+1 < len(args):
			v := args[i+1]
			i++
			if a == "--in" {
				d, err := time.ParseDuration(v)
				if err != nil || d <= 0 {
					return fmt.Errorf("--in wants a duration such as 7h or 90m, not %q", v)
				}
				at = time.Now().Add(d)
			} else {
				t, err := time.Parse(time.RFC3339, v)
				if err != nil {
					return fmt.Errorf("--at wants a time with its offset, such as 2026-12-17T03:00:00-05:00, not %q", v)
				}
				at = t
			}
		default:
			return fmt.Errorf("unknown argument %q", a)
		}
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	req, err := http.NewRequest("PUT", "http://trellis/api/firmware?name="+url.QueryEscape(filepath.Base(file)), f)
	if err != nil {
		return err
	}
	cli := &http.Client{Timeout: 10 * time.Minute, Transport: local.Transport}
	resp, err := cli.Do(req)
	if err != nil {
		return err
	}
	var img node.FirmwareImage
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("upload: %s", strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, &img); err != nil {
		return err
	}
	if img.Info == nil || !img.Info.Valid {
		reason := "refused"
		if img.Info != nil {
			reason = img.Info.Problem
		}
		return fmt.Errorf("image check failed: %s", reason)
	}
	if img.Warning != "" {
		fmt.Println("warning:", img.Warning)
	}
	req2 := map[string]any{"include_self": self}
	if !at.IsZero() {
		req2["at"] = at.Format(time.RFC3339)
	}
	if err := call("POST", "/api/firmware/upgrade", req2, nil); err != nil {
		return err
	}
	return show()
}

func versionArrow(from, to string) string {
	if to == "" {
		return from
	}
	return from + " -> " + to
}
