package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jad3675/Linksys-LN1301-Trellis/internal/discovery"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/node"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/platform"
	"github.com/jad3675/Linksys-LN1301-Trellis/internal/uci"
)

type nopDisc struct{}

func (nopDisc) Send(discovery.Beacon)                                 {}
func (nopDisc) Receive(ctx context.Context, _ func(*discovery.Heard)) { <-ctx.Done() }

type sys struct{}

func (sys) ShowConfig(cfg string) (*uci.Config, error) {
	if cfg == "wireless" {
		return uci.ParseShow(cfg, "wireless.radio0=wifi-device\nwireless.radio0.band='5g'\nwireless.radio1=wifi-device\nwireless.radio1.band='2g'\n")
	}
	return &uci.Config{Name: cfg}, nil
}
func (sys) Radios(*uci.Config) ([]platform.Radio, error) {
	return []platform.Radio{{Name: "radio0", Band: "5g", HTFamily: "HE", MaxWidth: 80}, {Name: "radio1", Index: 1, Band: "2g", HTFamily: "HE", MaxWidth: 20}}, nil
}
func (sys) EthernetPorts() ([]string, error) { return []string{"lan"}, nil }
func (sys) Apply(string, []string) (*platform.ApplyResult, error) {
	return &platform.ApplyResult{}, nil
}
func (sys) Rollback(platform.Snapshot) error                          { return nil }
func (sys) CollectStatus([]string, []string, string) *platform.Status { return &platform.Status{} }
func (sys) SetLED(platform.LEDState)                                  {}
func (sys) Reboot()                                                   {}
func (sys) FirmwareCheck(string) (*platform.FirmwareInfo, error) {
	return &platform.FirmwareInfo{Valid: true, Trellis: "9.9.9-r1"}, nil
}
func (sys) Flash(string) error                                        { return nil }
func (sys) Clock() platform.ClockState                                { return platform.ClockState{Synced: true, At: time.Now()} }
func (sys) SetNeighbors(string, []platform.NREntry) error             { return nil }
func (sys) BSSTransition(string, string, []string) error              { return nil }
func (sys) BeaconRequest(string, string, int, int, int, string) error { return nil }
func (sys) Scan(string, bool) ([]platform.ScanBSS, []platform.Survey, error) {
	return []platform.ScanBSS{{BSSID: "11:22:33:44:55:66", SSID: "Neighbour", Freq: 5180, Channel: 36, Width: 80, Signal: -60}}, nil, nil
}
func (sys) SwitchChannel(string, platform.ChanSwitch) error { return nil }
func (sys) SetTxPower(string, int) error                    { return nil }
func (sys) Slots() (*platform.SlotInfo, error)              { return nil, nil }
func (sys) SetEnv(map[string]string) error                  { return nil }
func (sys) SlotConfirm() error                              { return nil }
func (sys) ApplyQuiet(string, []string) (*platform.ApplyResult, error) {
	return &platform.ApplyResult{}, nil
}
func (sys) Diag(context.Context) []platform.DiagFile {
	return []platform.DiagFile{{Name: "logs/logread.txt", Data: []byte("fake log\n")}}
}

func TestAuthFlow(t *testing.T) {
	dir := t.TempDir()
	a, err := node.New(node.Options{StateDir: dir, ClusterAddr: "127.0.0.1:0", Sys: sys{}, Disc: nopDisc{}, Logf: t.Logf, FirmwareDir: dir + "/fw"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.Run(ctx)
	}()
	// The agent saves state as it stops: wait, before the directory goes.
	defer func() {
		cancel()
		<-done
	}()

	s := New(a)
	ts := httptest.NewTLSServer(s.routes(false))
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	c := ts.Client()
	c.Jar = jar

	do := func(method, path, body string, csrf bool) (*http.Response, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if csrf {
			req.Header.Set("X-Trellis", "1")
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&m)
		return resp, m
	}

	if r, m := do("GET", "/api/info", "", false); r.StatusCode != 200 || m["role"] != "seeking" {
		t.Fatalf("info: %d %v", r.StatusCode, m)
	}
	setup := `{"password":"correct horse battery","network_name":"Home","node_name":"office","country":"US","ssid":"HomeNet","security":"wpa2-wpa3","key":"hunter2hunter2"}`
	if r, _ := do("POST", "/api/setup", setup, false); r.StatusCode != 403 {
		t.Fatalf("setup without CSRF header: %d", r.StatusCode)
	}
	if r, m := do("POST", "/api/setup", setup, true); r.StatusCode != 200 {
		t.Fatalf("setup: %d %v", r.StatusCode, m)
	}
	if r, _ := do("POST", "/api/setup", setup, true); r.StatusCode != 409 {
		t.Fatalf("second setup: %d", r.StatusCode)
	}
	// Setup logged us in.
	if r, m := do("GET", "/api/view", "", false); r.StatusCode != 200 {
		t.Fatalf("view after setup: %d %v", r.StatusCode, m)
	} else if cl := m["cluster"].(map[string]any); cl["admin_hash"] != "" {
		t.Fatal("admin hash exposed")
	}

	// Fresh client: must log in; wrong password triggers backoff.
	jar2, _ := cookiejar.New(nil)
	c.Jar = jar2
	if r, _ := do("GET", "/api/view", "", false); r.StatusCode != 401 {
		t.Fatalf("view without session: %d", r.StatusCode)
	}
	if r, _ := do("POST", "/api/login", `{"password":"nope"}`, true); r.StatusCode != 403 {
		t.Fatalf("bad login: %d", r.StatusCode)
	}
	if r, _ := do("POST", "/api/login", `{"password":"correct horse battery"}`, true); r.StatusCode != 429 {
		t.Fatalf("expected backoff, got %d", r.StatusCode)
	}
	time.Sleep(2100 * time.Millisecond)
	if r, _ := do("POST", "/api/login", `{"password":"correct horse battery"}`, true); r.StatusCode != 200 {
		t.Fatalf("good login: %d", r.StatusCode)
	}
	if r, _ := do("PUT", "/api/ssids", `[{"id":"","name":"Guest","security":"open","bands":["2g"],"vlan":30}]`, true); r.StatusCode != 200 {
		t.Fatalf("ssids: %d", r.StatusCode)
	}
	// Diagnostics: this node's bundle and the all-nodes bundle download as
	// gzipped tars with no secrets in them; without a session, nothing.
	getDiag := func(q string) (*http.Response, []platform.DiagFile) {
		t.Helper()
		resp, err := c.Get(ts.URL + "/api/diag" + q)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return resp, nil
		}
		files, err := platform.ReadDiagArchive(resp.Body, 64<<20)
		if err != nil {
			t.Fatal(err)
		}
		return resp, files
	}
	for _, q := range []string{"", "?node=all"} {
		r, files := getDiag(q)
		if r.StatusCode != 200 || r.Header.Get("Content-Type") != "application/gzip" ||
			!strings.HasPrefix(r.Header.Get("Content-Disposition"), `attachment; filename="trellis-`) {
			t.Fatalf("diag%s: %d %v", q, r.StatusCode, r.Header)
		}
		var state bool
		for _, f := range files {
			if strings.HasSuffix(f.Name, "/trellis/state.json") {
				state = true
			}
			if bytes.Contains(f.Data, []byte("hunter2hunter2")) {
				t.Errorf("diag%s: %s leaks the Wi-Fi key", q, f.Name)
			}
		}
		if !state {
			t.Errorf("diag%s: no trellis/state.json in %d files", q, len(files))
		}
	}
	if r, _ := getDiag("?node=nosuch"); r.StatusCode != 404 {
		t.Fatalf("diag unknown node: %d", r.StatusCode)
	}
	saved := c.Jar
	c.Jar, _ = cookiejar.New(nil)
	if r, _ := getDiag(""); r.StatusCode != 401 {
		t.Fatalf("diag without session: %d", r.StatusCode)
	}
	c.Jar = saved
	if r, m := do("PUT", "/api/ssids", `[{"id":"","name":"Bad","security":"wpa3","key":"short","bands":["2g"]}]`, true); r.StatusCode != 400 || !strings.Contains(m["error"].(string), "passphrase") {
		t.Fatalf("invalid ssid accepted: %d %v", r.StatusCode, m)
	}
	// Firmware: a 3 MB raw body (well past the JSON limit) is accepted,
	// checked, and can be started; the upload needs the CSRF header.
	big := strings.Repeat("x", 3<<20)
	if r, _ := do("PUT", "/api/firmware?name=trellis-up.bin", big, false); r.StatusCode != 403 {
		t.Fatalf("firmware upload without CSRF header: %d", r.StatusCode)
	}
	if r, m := do("PUT", "/api/firmware?name=trellis-up.bin", big, true); r.StatusCode != 200 || m["size"].(float64) != 3<<20 || len(m["sha256"].(string)) != 64 {
		t.Fatalf("firmware upload: %d %v", r.StatusCode, m)
	}
	if r, m := do("POST", "/api/firmware/upgrade", `{"include_self":false}`, true); r.StatusCode != 400 || !strings.Contains(m["error"].(string), "nothing to upgrade") {
		t.Fatalf("rollout with no members and no self: %d %v", r.StatusCode, m)
	}
	if r, _ := do("DELETE", "/api/firmware", "", true); r.StatusCode != 200 {
		t.Fatalf("discard: %d", r.StatusCode)
	}

	// Alerts: validation, save, a test send to a local receiver.
	got := make(chan string, 4)
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Title")
	}))
	defer recv.Close()
	if r, _ := do("PUT", "/api/alerts", `{"targets":[{"id":"a1","kind":"pager","url":"https://x.example"}]}`, true); r.StatusCode != 400 {
		t.Fatalf("bad alert kind accepted: %d", r.StatusCode)
	}
	if r, m := do("PUT", "/api/alerts", `{"targets":[{"id":"a1","name":"phone","kind":"ntfy","url":"`+recv.URL+`/t","events":["node_down","radar_detected"]}]}`, true); r.StatusCode != 200 || len(m["targets"].([]any)) != 1 {
		t.Fatalf("save alerts: %d %v", r.StatusCode, m)
	}
	if r, m := do("POST", "/api/alerts/test", `{"id":"a1"}`, true); r.StatusCode != 200 {
		t.Fatalf("test alert: %d %v", r.StatusCode, m)
	}
	if title := <-got; !strings.Contains(title, "Test alert") {
		t.Errorf("test alert title %q", title)
	}
	if r, _ := do("POST", "/api/alerts/test", `{"id":"nope"}`, true); r.StatusCode != 502 {
		t.Errorf("unknown target: %d", r.StatusCode)
	}

	// Configuration history, export and import.
	if r, m := do("GET", "/api/history", "", false); r.StatusCode != 200 || len(m["versions"].([]any)) == 0 {
		t.Fatalf("history: %d %v", r.StatusCode, m)
	}
	req, _ := http.NewRequest("GET", ts.URL+"/api/config/export", nil)
	er, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	exported, _ := io.ReadAll(er.Body)
	er.Body.Close()
	if er.StatusCode != 200 || !strings.Contains(er.Header.Get("Content-Disposition"), "trellis-config-v") || !strings.Contains(string(exported), "admin_hash") {
		t.Fatalf("export: %d %q", er.StatusCode, er.Header.Get("Content-Disposition"))
	}
	if r, m := do("POST", "/api/config/import?dry=1", string(exported), true); r.StatusCode != 200 || len(m["changes"].([]any)) != 0 {
		t.Fatalf("import own export: %d %v", r.StatusCode, m)
	}
	if r, _ := do("POST", "/api/config/import", `{"nope":true}`, true); r.StatusCode != 400 {
		t.Fatalf("junk import: %d", r.StatusCode)
	}
	if r, _ := do("POST", "/api/history/99999/restore?dry=1", "", true); r.StatusCode != 404 {
		t.Fatalf("unknown version: %d", r.StatusCode)
	}

	// Wi-Fi: view, settings validation, a survey of this single node.
	if r, m := do("GET", "/api/wifi", "", false); r.StatusCode != 200 || m["mode"] == nil {
		t.Fatalf("wifi view: %d %v", r.StatusCode, m)
	}
	if r, _ := do("PUT", "/api/wifi", `{"steer":"aggressive"}`, true); r.StatusCode != 400 {
		t.Fatalf("bad steer mode accepted: %d", r.StatusCode)
	}
	if r, m := do("PUT", "/api/wifi", `{"steer":"on","survey_at":"03:30","tz":"America/New_York","roaming":true}`, true); r.StatusCode != 200 || m["mode"] != "on" || m["roaming"] != true {
		t.Fatalf("wifi settings: %d %v", r.StatusCode, m)
	}
	if r, _ := do("PUT", "/api/wifi", `{"tz":"Mars/Olympus"}`, true); r.StatusCode != 400 {
		t.Fatal("unknown time zone accepted")
	}
	// Hands off: steering drops to observe; a settings save (an older app
	// knows nothing of the switch) leaves it on; switching it twice is fine.
	if r, m := do("POST", "/api/wifi/handsoff", `{"on":true}`, true); r.StatusCode != 200 || m["mode"] != "observe" ||
		m["settings"].(map[string]any)["hands_off"] != true {
		t.Fatalf("hands off: %d %v", r.StatusCode, m)
	}
	if r, _ := do("POST", "/api/wifi/handsoff", `{"on":true}`, true); r.StatusCode != 200 {
		t.Fatalf("hands off twice: %d", r.StatusCode)
	}
	if r, m := do("PUT", "/api/wifi", `{"steer":"on","roaming":true}`, true); r.StatusCode != 200 || m["settings"].(map[string]any)["hands_off"] != true || m["mode"] != "observe" {
		t.Fatalf("settings save cleared hands off: %d %v", r.StatusCode, m["settings"])
	}
	if r, m := do("POST", "/api/wifi/handsoff", `{"on":false}`, true); r.StatusCode != 200 || m["mode"] != "on" {
		t.Fatalf("hands off off: %d %v", r.StatusCode, m)
	}
	if r, _ := do("POST", "/api/wifi/survey", "", false); r.StatusCode != 403 {
		t.Fatal("survey without CSRF header")
	}
	if r, m := do("POST", "/api/wifi/survey", "", true); r.StatusCode != 200 {
		t.Fatalf("survey: %d %v", r.StatusCode, m)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		r, m := do("GET", "/api/wifi", "", false)
		if r.StatusCode != 200 || m["survey"] == nil {
			t.Fatalf("wifi view during survey: %d %v", r.StatusCode, m)
		}
		if sv := m["survey"].(map[string]any); sv["running"] == false && sv["last"] != nil && sv["last"] != "0001-01-01T00:00:00Z" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("survey did not finish: %v", m["survey"])
		}
		time.Sleep(100 * time.Millisecond)
	}
	if r, _ := do("POST", "/api/wifi/backhaul/apply", "", true); r.StatusCode != 409 {
		t.Fatalf("backhaul apply without advice: %d", r.StatusCode)
	}
	if r, _ := do("GET", "/api/clients/aa:bb:cc:dd:ee:ff", "", false); r.StatusCode != 404 {
		t.Fatalf("unknown client: %d", r.StatusCode)
	}

	// Device history and speed tests.
	if r, m := do("GET", "/api/devices", "", false); r.StatusCode != 200 || m["usage"] == nil {
		t.Fatalf("devices: %d %v", r.StatusCode, m)
	}
	if r, _ := do("GET", "/api/devices/aa:bb:cc:dd:ee:ff", "", false); r.StatusCode != 404 {
		t.Fatalf("unknown device: %d", r.StatusCode)
	}
	if r, m := do("GET", "/api/speedtest", "", false); r.StatusCode != 200 || m["results"] == nil {
		t.Fatalf("speed results: %d %v", r.StatusCode, m)
	}
	if r, _ := do("POST", "/api/speedtest", `{"from":"x","to":"x"}`, true); r.StatusCode != 400 {
		t.Fatalf("same-node test: %d", r.StatusCode)
	}
	if r, m := do("POST", "/api/speedtest/device", "", true); r.StatusCode != 200 || m["nodes"] == nil {
		t.Fatalf("device speed: %d %v", r.StatusCode, m)
	}
	testSpeedHandler(t, s, a)

	if r, _ := do("POST", "/api/button", "", true); r.StatusCode != 404 && r.StatusCode != 405 {
		t.Fatalf("button must be local-only, got %d", r.StatusCode)
	}
	if r, _ := do("POST", "/api/logout", "", true); r.StatusCode != 200 {
		t.Fatal("logout")
	}
	if r, _ := do("GET", "/api/view", "", false); r.StatusCode != 401 {
		t.Fatal("session survived logout")
	}
}

// testSpeedHandler exercises the device test endpoints on the plain-HTTP
// side: token, ping, a short download and upload, the redirect for
// everything else.
func testSpeedHandler(t *testing.T, s *Server, a *node.Agent) {
	ts := httptest.NewServer(s.speedHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example/", http.StatusMovedPermanently)
	})))
	defer ts.Close()
	c := ts.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	get := func(path string) *http.Response {
		r, err := c.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := get("/"); r.StatusCode != 301 {
		t.Fatalf("redirect: %d", r.StatusCode)
	}
	if r := get("/speedtest"); r.StatusCode != 200 || !strings.Contains(r.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("page: %d", r.StatusCode)
	}
	if r := get("/speedtest/ping?k=nope"); r.StatusCode != 403 {
		t.Fatalf("bad token: %d", r.StatusCode)
	}
	k := url.QueryEscape(a.SpeedToken(a.ID(), time.Minute))
	if r := get("/speedtest/ping?k=" + k); r.StatusCode != 204 {
		t.Fatalf("ping: %d", r.StatusCode)
	}
	r := get("/speedtest/down?ms=1000&k=" + k)
	n, _ := io.Copy(io.Discard, r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || n < 1<<20 {
		t.Fatalf("download: %d, %d bytes", r.StatusCode, n)
	}
	up, err := c.Post(ts.URL+"/speedtest/up?k="+k, "application/octet-stream", bytes.NewReader(make([]byte, 3<<20)))
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Bytes int64 }
	_ = json.NewDecoder(up.Body).Decode(&got)
	up.Body.Close()
	if up.StatusCode != 200 || got.Bytes != 3<<20 {
		t.Fatalf("upload: %d, %d bytes", up.StatusCode, got.Bytes)
	}
	// A second device while all streams are taken is told to wait.
	for i := 0; i < cap(speedSem); i++ {
		speedSem <- struct{}{}
	}
	if r := get("/speedtest/down?ms=1000&k=" + k); r.StatusCode != 503 {
		t.Fatalf("busy: %d", r.StatusCode)
	}
	for i := 0; i < cap(speedSem); i++ {
		<-speedSem
	}
}
