package platform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// diagRunner answers the commands a bundle runs from a table; anything not
// in the table fails like a missing tool.
type diagRunner struct{ out map[string]string }

func (d diagRunner) Run(_ context.Context, _ string, name string, args ...string) (string, string, error) {
	k := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if o, ok := d.out[k]; ok {
		return o, "", nil
	}
	return "", "", errors.New(k + ": not found")
}

const uciShow = `network.lan=interface
network.lan.proto='dhcp'
network.wg0.private_key='WGPRIVATE'
wireless.ap0=wifi-iface
wireless.ap0.ssid='EndersWorld2'
wireless.ap0.encryption='sae-mixed'
wireless.ap0.key='WIFIKEY'
wireless.ap0.key1='WEPKEY'
wireless.ap0.r1kh='00:11:22:33:44:55,00:11:22:33:44:55,FTSECRET'
wireless.mesh.sae_password='MESHPASS'
snmpd.v3user.auth_pass='AUTHPASS'
snmpd.v3user.privacy_pass='PRIVPASS'
snmpd.tr_v2c.community='COMMUNITY'
wireless.empty.key=''`

func TestRedactUCI(t *testing.T) {
	out := string(RedactUCI([]byte(uciShow)))
	for _, secret := range []string{"WGPRIVATE", "WIFIKEY", "WEPKEY", "FTSECRET", "MESHPASS", "AUTHPASS", "PRIVPASS", "COMMUNITY"} {
		if strings.Contains(out, secret) {
			t.Errorf("%s survived redaction:\n%s", secret, out)
		}
	}
	for _, keep := range []string{"network.lan.proto='dhcp'", "wireless.ap0.ssid='EndersWorld2'", "wireless.ap0.encryption='sae-mixed'",
		"wireless.ap0.key='<redacted>'", "wireless.empty.key=''", "network.lan=interface"} {
		if !strings.Contains(out, keep) {
			t.Errorf("missing %q:\n%s", keep, out)
		}
	}
}

func TestRedactJSON(t *testing.T) {
	in := `{"radio0":{"up":true,"interfaces":[{"config":{"ssid":"Home","key":"WIFIKEY","mode":"ap","sae_password":"MESHPASS"}}]},
		"admin_hash":"HASH","snmp":{"auth_pass":"AUTHPASS","priv_pass":"","community":"COMMUNITY","sources":["10.0.0.0/8"]},"big":12345678901234567890}`
	out := string(RedactJSON([]byte(in)))
	for _, secret := range []string{"WIFIKEY", "MESHPASS", "HASH\"", "AUTHPASS", "COMMUNITY"} {
		if strings.Contains(out, secret) {
			t.Errorf("%s survived redaction:\n%s", secret, out)
		}
	}
	for _, keep := range []string{`"ssid": "Home"`, `"10.0.0.0/8"`, `"priv_pass": ""`, `12345678901234567890`} {
		if !strings.Contains(out, keep) {
			t.Errorf("missing %s:\n%s", keep, out)
		}
	}
	if got := string(RedactJSON([]byte("not json WIFIKEY"))); strings.Contains(got, "WIFIKEY") {
		t.Errorf("unparseable output passed through: %s", got)
	}
}

func TestDiag(t *testing.T) {
	root := t.TempDir()
	must := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must("etc/openwrt_release", "DISTRIB_RELEASE='25.12.6'\n")
	must("sys/fs/pstore/dmesg-ramoops-0", "Kernel panic\n")
	p := &Platform{R: diagRunner{out: map[string]string{
		"logread":                           "Dec 16 trellis: hello\n",
		"uci show":                          uciShow,
		"iw dev":                            "phy#1\n\tInterface phy1-ap0\n\t\ttype AP\nphy#2\n\tInterface tr-mesh\n",
		"iw dev phy1-ap0 station dump":      "Station aa:bb\n",
		"ubus call network.wireless status": `{"radio0":{"config":{"key":"WIFIKEY"}}}`,
	}}, Root: root}
	files := map[string]string{}
	for _, f := range p.Diag(context.Background()) {
		files[f.Name] = string(f.Data)
	}
	check := func(name, want string) {
		t.Helper()
		got, ok := files[name]
		if !ok {
			t.Errorf("no %s", name)
		} else if !strings.Contains(got, want) {
			t.Errorf("%s = %q, want %q in it", name, got, want)
		}
	}
	check("logs/logread.txt", "trellis: hello")
	check("config/uci.txt", "wireless.ap0.key='<redacted>'")
	check("wireless/status.json", `"key": "<redacted>"`)
	check("wireless/stations-phy1-ap0.txt", "Station aa:bb")
	check("wireless/stations-tr-mesh.txt", "failed")
	check("system/release.txt", "25.12.6")
	check("system/meminfo.txt", "no such file")
	check("logs/pstore/dmesg-ramoops-0", "Kernel panic")
	check("mesh/batctl-neighbors.txt", "failed")
	for name, body := range files {
		for _, secret := range []string{"WIFIKEY", "MESHPASS", "AUTHPASS", "COMMUNITY", "WGPRIVATE"} {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaks %s", name, secret)
			}
		}
	}
}
