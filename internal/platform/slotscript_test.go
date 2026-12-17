package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Exercises /usr/libexec/trellis-slot (openwrt/trellis/files) against fake
// fw_printenv, fw_setenv, mtd and reboot, under every shell available
// (the router runs busybox ash).

type slotRig struct {
	t     *testing.T
	dir   string
	shell string
}

const fakeTools = `
#!/bin/sh
# fw_printenv [-n name]
if [ "$1" = "-n" ]; then
	v=$(grep "^$2=" "$RIG/env" | head -n1)
	[ -n "$v" ] || exit 1
	echo "${v#*=}"
else
	cat "$RIG/env"
fi
`

const fakeSetenv = `#!/bin/sh
# fw_setenv -s file: "name value" sets, "name" deletes
[ "$1" = "-s" ] || exit 2
while IFS= read -r line; do
	[ -n "$line" ] || continue
	name=${line%% *}
	grep -v "^$name=" "$RIG/env" > "$RIG/env.new"
	mv "$RIG/env.new" "$RIG/env"
	case "$line" in
	*" "*) echo "$name=${line#* }" >> "$RIG/env" ;;
	esac
done < "$2"
echo "setenv" >> "$RIG/log"
`

func newRig(t *testing.T, shell string, slot int, env map[string]string, uptime string) *slotRig {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(strings.TrimLeft(body, "\n")), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("bin/fw_printenv", fakeTools, 0o755)
	write("bin/fw_setenv", fakeSetenv, 0o755)
	write("bin/mtd", "#!/bin/sh\necho \"mtd $*\" >> \"$RIG/log\"\n", 0o755)
	write("bin/logger", "#!/bin/sh\necho \"logger $*\" >> \"$RIG/log\"\n", 0o755)
	write("bin/reboot", "#!/bin/sh\necho reboot >> \"$RIG/log\"\n", 0o755)
	write("bin/sync", "#!/bin/sh\n", 0o755)
	var lines []string
	for k, v := range env {
		lines = append(lines, k+"="+v)
	}
	sort.Strings(lines)
	write("env", strings.Join(lines, "\n")+"\n", 0o644)
	write("log", "", 0o644)
	write("mtd", mx4300MTD, 0o644)
	ubi := "22"
	if slot == 2 {
		ubi = "24"
	}
	write("ubi", ubi+"\n", 0o644)
	write("uptime", uptime+".37 100.00\n", 0o644)
	return &slotRig{t: t, dir: dir, shell: shell}
}

func (r *slotRig) run(args ...string) (string, int) {
	script, err := filepath.Abs("../../openwrt/trellis/files/trellis-slot")
	if err != nil {
		r.t.Fatal(err)
	}
	cmd := exec.Command(r.shell, append([]string{script}, args...)...)
	cmd.Env = []string{
		"PATH=" + filepath.Join(r.dir, "bin") + ":" + os.Getenv("PATH"),
		"RIG=" + r.dir,
		"TMPDIR=" + r.dir,
		"TRELLIS_SLOT_OK=" + filepath.Join(r.dir, "ok"),
		"TRELLIS_SLOT_UBI=" + filepath.Join(r.dir, "ubi"),
		"TRELLIS_SLOT_MTD=" + filepath.Join(r.dir, "mtd"),
		"TRELLIS_SLOT_UPTIME=" + filepath.Join(r.dir, "uptime"),
		"TRELLIS_TRIAL_SECS=600",
		// busybox may run its own applets in preference to PATH: the test
		// must never reach a real reboot.
		"TRELLIS_SLOT_REBOOT=" + filepath.Join(r.dir, "bin", "reboot"),
	}
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		r.t.Fatal(err)
	}
	return string(out), code
}

func (r *slotRig) env() map[string]string {
	b, err := os.ReadFile(filepath.Join(r.dir, "env"))
	if err != nil {
		r.t.Fatal(err)
	}
	return parseEnv(string(b))
}

func (r *slotRig) log() string {
	b, _ := os.ReadFile(filepath.Join(r.dir, "log"))
	return string(b)
}

func shells(t *testing.T) []string {
	var out []string
	for _, s := range []string{"busybox", "dash", "bash"} {
		if p, err := exec.LookPath(s); err == nil {
			if s == "busybox" {
				// busybox needs "sh" as its first argument; use a symlink.
				link := filepath.Join(t.TempDir(), "sh")
				if err := os.Symlink(p, link); err != nil {
					continue
				}
				p = link
			}
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		t.Skip("no shell")
	}
	return out
}

func TestSlotScript(t *testing.T) {
	base := map[string]string{"boot_part": "2", "auto_recovery": "yes"}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	for _, sh := range shells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			// Ordinary boot: the counter is reset, as upstream does.
			r := newRig(t, sh, 2, with(), "60")
			if _, code := r.run("boot"); code != 0 || !strings.Contains(r.log(), "mtd resetbc s_env") {
				t.Fatalf("plain boot: %d %q", code, r.log())
			}

			// Trial boot of the running slot: counter left alone, watch active.
			r = newRig(t, sh, 2, with("trellis_trial", "2:0.9.1"), "60")
			if _, code := r.run("boot"); code != 0 || strings.Contains(r.log(), "resetbc") {
				t.Fatalf("trial boot reset the counter: %q", r.log())
			}
			if _, code := r.run("active"); code != 0 {
				t.Fatal("trial not active")
			}
			// Confirmed: counter reset, trial and old failure cleared.
			r = newRig(t, sh, 2, with("trellis_trial", "2:0.9.1", "trellis_failed", "1:0.9.0"), "60")
			if out, code := r.run("confirm"); code != 0 {
				t.Fatalf("confirm: %d %s", code, out)
			}
			if e := r.env(); e["trellis_trial"] != "" || e["trellis_failed"] != "" || !strings.Contains(r.log(), "resetbc") {
				t.Fatalf("after confirm: %v %q", e, r.log())
			}
			if _, code := r.run("active"); code == 0 {
				t.Fatal("still active after confirm")
			}

			// Deadline passed without confirmation: back to the other slot.
			r = newRig(t, sh, 2, with("trellis_trial", "2:0.9.1"), "700")
			if out, code := r.run("watch"); code != 0 {
				t.Fatalf("watch: %d %s", code, out)
			}
			e := r.env()
			if e["boot_part"] != "1" || e["trellis_failed"] != "2:0.9.1" || e["trellis_trial"] != "" || e["boot_part_ready"] != "3" || !strings.Contains(r.log(), "reboot") {
				t.Fatalf("after expiry: %v %q", e, r.log())
			}
			// ...unless the agent confirmed in time.
			r = newRig(t, sh, 2, with("trellis_trial", "2:0.9.1"), "700")
			if err := os.WriteFile(filepath.Join(r.dir, "ok"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			r.run("watch")
			if strings.Contains(r.log(), "reboot") || r.env()["boot_part"] != "2" {
				t.Fatalf("confirmed node fell back: %q", r.log())
			}

			// U-Boot already went back (trial names the other slot): record
			// the failure, reset the counter on the good slot.
			r = newRig(t, sh, 1, with("boot_part", "1", "trellis_trial", "2:0.9.1"), "60")
			r.run("boot")
			e = r.env()
			if e["trellis_failed"] != "2:0.9.1" || e["trellis_trial"] != "" || !strings.Contains(r.log(), "resetbc") {
				t.Fatalf("after U-Boot fallback: %v %q", e, r.log())
			}
			// watch does nothing on a slot that is not on trial.
			r = newRig(t, sh, 1, with("boot_part", "1"), "700")
			r.run("watch")
			if strings.Contains(r.log(), "reboot") {
				t.Fatal("watch rebooted a node not on trial")
			}
		})
	}
}
