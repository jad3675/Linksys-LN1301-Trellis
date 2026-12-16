package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"
)

// DiagFile is one file in a diagnostic bundle.
type DiagFile struct {
	Name string
	Data []byte
}

// diagCmd is a command whose output becomes a bundle file.
type diagCmd struct {
	file string
	name string
	args []string
	// redact is applied to stdout before it is stored.
	redact func([]byte) []byte
}

// What a bundle holds, in the order it is listed in the archive. Missing
// tools are recorded in the file rather than skipped, so a reader can tell
// "not installed" from "not collected".
var diagCmds = []diagCmd{
	{file: "logs/logread.txt", name: "logread"},
	{file: "logs/dmesg.txt", name: "dmesg"},
	{file: "system/ps.txt", name: "ps", args: []string{"w"}},
	{file: "system/top.txt", name: "top", args: []string{"-b", "-n", "1"}},
	{file: "system/free.txt", name: "free"},
	{file: "system/df.txt", name: "df", args: []string{"-h"}},
	{file: "system/packages.txt", name: "apk", args: []string{"list", "--installed"}},
	{file: "system/bootenv.txt", name: "fw_printenv"},
	{file: "system/board.json", name: "ubus", args: []string{"call", "system", "board"}},
	{file: "config/uci.txt", name: "uci", args: []string{"show"}, redact: RedactUCI},
	// The image has busybox ip: no -d, -s or "show master". Counters come
	// from /proc/net/dev and bridge ports from sysfs instead.
	{file: "network/addr.txt", name: "ip", args: []string{"addr"}},
	{file: "network/link.txt", name: "ip", args: []string{"link"}},
	{file: "network/route4.txt", name: "ip", args: []string{"-4", "route", "show", "table", "all"}},
	{file: "network/route6.txt", name: "ip", args: []string{"-6", "route", "show", "table", "all"}},
	{file: "network/rules.txt", name: "ip", args: []string{"rule"}},
	{file: "network/neigh.txt", name: "ip", args: []string{"neigh"}},
	{file: "network/interfaces.json", name: "ubus", args: []string{"call", "network.interface", "dump"}},
	{file: "wireless/status.json", name: "ubus", args: []string{"call", "network.wireless", "status"}, redact: RedactJSON},
	{file: "wireless/iw-dev.txt", name: "iw", args: []string{"dev"}},
	{file: "wireless/iw-reg.txt", name: "iw", args: []string{"reg", "get"}},
	{file: "wireless/iw-list.txt", name: "iw", args: []string{"list"}},
	{file: "mesh/batctl-if.txt", name: "batctl", args: []string{"meshif", "bat0", "interface"}},
	{file: "mesh/batctl-neighbors.txt", name: "batctl", args: []string{"meshif", "bat0", "neighbors"}},
	{file: "mesh/batctl-originators.txt", name: "batctl", args: []string{"meshif", "bat0", "originators"}},
	{file: "mesh/batctl-translocal.txt", name: "batctl", args: []string{"meshif", "bat0", "translocal"}},
	{file: "mesh/batctl-transglobal.txt", name: "batctl", args: []string{"meshif", "bat0", "transglobal"}},
}

var diagFiles = map[string]string{
	"system/release.txt":     "etc/openwrt_release",
	"system/version.txt":     "proc/version",
	"system/uptime.txt":      "proc/uptime",
	"system/loadavg.txt":     "proc/loadavg",
	"system/meminfo.txt":     "proc/meminfo",
	"system/cmdline.txt":     "proc/cmdline",
	"system/mtd.txt":         "proc/mtd",
	"network/dev.txt":        "proc/net/dev",
	"network/if_inet6.txt":   "proc/net/if_inet6",
	"network/ipv6_route.txt": "proc/net/ipv6_route",
}

// maxDiagOutput caps one command's output; logread with a 1 MiB buffer and
// iw list are the largest, well under this.
const maxDiagOutput = 8 << 20

var iwIface = regexp.MustCompile(`(?m)^\s*Interface\s+(\S+)`)

// Diag collects this node's diagnostic files. Secrets in configuration are
// redacted here, before anything leaves the node. Each command gets its own
// timeout so one hung tool cannot stall the bundle.
func (p *Platform) Diag(ctx context.Context) []DiagFile {
	var out []DiagFile
	run := func(c diagCmd) {
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		stdout, stderr, err := p.R.Run(cctx, "", c.name, c.args...)
		data := []byte(stdout)
		if len(data) > maxDiagOutput {
			data = append(data[:maxDiagOutput:maxDiagOutput], "\n[truncated]\n"...)
		}
		if c.redact != nil {
			data = c.redact(data)
		}
		if err != nil {
			// The runner's error already carries stderr.
			data = append(data, fmt.Sprintf("\n[%s %s failed: %v]\n", c.name, strings.Join(c.args, " "), err)...)
		} else if s := strings.TrimSpace(stderr); s != "" && c.redact == nil {
			data = append(data, fmt.Sprintf("\n[stderr]\n%s\n", s)...)
		}
		out = append(out, DiagFile{Name: c.file, Data: data})
	}
	for _, c := range diagCmds {
		if ctx.Err() != nil {
			break
		}
		run(c)
	}

	// Per-interface station dumps, for whatever interfaces exist now.
	if dev, _, err := p.R.Run(ctx, "", "iw", "dev"); err == nil {
		for _, m := range iwIface.FindAllStringSubmatch(dev, -1) {
			run(diagCmd{file: "wireless/stations-" + safeName(m[1]) + ".txt", name: "iw", args: []string{"dev", m[1], "station", "dump"}})
		}
	}

	names := make([]string, 0, len(diagFiles))
	for n := range diagFiles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		b, err := p.readFile(diagFiles[n])
		if err != nil {
			b = []byte(fmt.Sprintf("[%v]\n", err))
		}
		out = append(out, DiagFile{Name: n, Data: b})
	}

	out = append(out, p.diagBridges()...)

	// Kernel crash records survive a reboot in pstore when the board has a
	// ramoops region; they are the only trace of a panic.
	if ents, err := os.ReadDir(p.path("sys/fs/pstore")); err == nil {
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			if b, err := p.readFile("sys/fs/pstore/" + e.Name()); err == nil {
				out = append(out, DiagFile{Name: "logs/pstore/" + safeName(e.Name()), Data: b})
			}
		}
	}
	return out
}

// diagBridges lists each bridge's ports and its forwarding table: which MAC
// was learned on which port, which is how wired clients are attributed.
func (p *Platform) diagBridges() []DiagFile {
	ents, err := os.ReadDir(p.path("sys/class/net"))
	if err != nil {
		return nil
	}
	var b strings.Builder
	for _, e := range ents {
		br := e.Name()
		if _, err := os.Stat(p.path("sys/class/net/" + br + "/bridge")); err != nil {
			continue
		}
		var ports []string
		if pe, err := os.ReadDir(p.path("sys/class/net/" + br + "/brif")); err == nil {
			for _, x := range pe {
				ports = append(ports, x.Name())
			}
		}
		fmt.Fprintf(&b, "bridge %s ports: %s\n", br, strings.Join(ports, " "))
		fdb, err := BridgeFDB(br)
		if err != nil {
			fmt.Fprintf(&b, "  [forwarding table: %v]\n\n", err)
			continue
		}
		sort.Slice(fdb, func(i, j int) bool {
			if fdb[i].Port != fdb[j].Port {
				return fdb[i].Port < fdb[j].Port
			}
			return fdb[i].MAC < fdb[j].MAC
		})
		fmt.Fprintf(&b, "  %-17s  %-12s %4s  %s\n", "MAC", "PORT", "VLAN", "AGE")
		for _, f := range fdb {
			fmt.Fprintf(&b, "  %-17s  %-12s %4d  %ds\n", f.MAC, f.Port, f.VLAN, f.Age)
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return nil
	}
	return []DiagFile{{Name: "network/bridges.txt", Data: []byte(b.String())}}
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '_'
	}, s)
}

// Redacted replaces a secret value.
const Redacted = "<redacted>"

// secretName matches option and field names whose values are secrets:
// Wi-Fi and mesh keys, passwords and passphrases (including SNMP auth and
// privacy passphrases), community strings, password hashes, tokens and
// private keys.
var secretName = regexp.MustCompile(`(?i)(^|_)(key[0-9]?|keys|psk|secret|token|community|hash|salt|r0kh|r1kh)$|pass|private`)

// IsSecretName reports whether a UCI option or JSON field name holds a secret.
func IsSecretName(name string) bool { return secretName.MatchString(name) }

// The optional prefix covers uci batch scripts as well as `uci show`.
var uciLine = regexp.MustCompile(`^((?:set |add_list )?[^.=\s]+\.[^.=\s]+\.([^.=\s]+))=(.*)$`)

// RedactJSON blanks secret fields at any depth of a JSON document. Output
// that does not parse is withheld rather than passed through, since it
// could not be checked.
func RedactJSON(b []byte) []byte {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		if len(bytes.TrimSpace(b)) == 0 {
			return b
		}
		return []byte(fmt.Sprintf("[withheld: output was not JSON and could not be checked for secrets: %v]\n", err))
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(redactValue(v)); err != nil {
		return []byte("[withheld]\n")
	}
	return out.Bytes()
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if IsSecretName(k) && !empty(x) {
				t[k] = Redacted
			} else {
				t[k] = redactValue(x)
			}
		}
	case []any:
		for i := range t {
			t[i] = redactValue(t[i])
		}
	}
	return v
}

func empty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case []any:
		return len(t) == 0
	}
	return false
}

// RedactUCI blanks secret options in `uci show` output or a uci batch.
func RedactUCI(b []byte) []byte {
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		if m := uciLine.FindStringSubmatch(l); m != nil && IsSecretName(m[2]) && m[3] != "" && m[3] != "''" {
			lines[i] = m[1] + "='" + Redacted + "'"
		}
	}
	return []byte(strings.Join(lines, "\n"))
}
