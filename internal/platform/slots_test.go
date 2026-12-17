package platform

import "testing"

// From an LN1301 (MX4300) running OpenWrt, trimmed to the partitions that
// matter and the boot variables.
const mx4300MTD = `dev:    size   erasesize  name
mtd18: 00100000 00040000 "u_env"
mtd19: 00100000 00040000 "s_env"
mtd21: 0af40000 00040000 "kernel"
mtd22: 0a740000 00040000 "rootfs"
mtd23: 0af40000 00040000 "alt_kernel"
mtd24: 0a740000 00040000 "alt_rootfs"
mtd27: 079c0000 00040000 "syscfg"
`

const mx4300Env = `altkern=c180000
auto_recovery=yes
bootcmd=if test $auto_recovery = no; then bootipq; elif test $boot_part = 1; then run bootpart1; else run bootpart2; fi
maxpartialboots=3
partbootargs=init=/sbin/init rootfstype=squashfs ubi.mtd=22,2048 ubi.block=0,0 root=/dev/ubiblock0_0 rootwait ro
boot_part_ready=3
boot_part=1
`

func TestSlotInfo(t *testing.T) {
	env := parseEnv(mx4300Env)
	if env["bootcmd"] == "" || env["partbootargs"] == "" || env["boot_part"] != "1" {
		t.Fatalf("env: %v", env)
	}
	si := slotInfo(mx4300MTD, 22, env)
	if si == nil || si.Current != 1 || si.Next != 1 || !si.Recovery || len(si.Slots) != 2 {
		t.Fatalf("slots: %+v", si)
	}
	if !si.Slots[0].Active || !si.Slots[0].Next || si.Slots[1].Active || si.Slots[0].Version != "" {
		t.Fatalf("slots: %+v", si.Slots)
	}

	// Booted from slot 2 after an upgrade, with a failed trial recorded for
	// slot 1 (still holding that version) and versions known.
	env["boot_part"] = "2"
	env["trellis_v1"] = "0.9.1"
	env["trellis_v2"] = "0.9.0"
	env["trellis_failed"] = "1:0.9.1"
	si = slotInfo(mx4300MTD, 24, env)
	if si.Current != 2 || si.Next != 2 || !si.Slots[0].Failed || si.Slots[1].Failed || si.Slots[1].Version != "0.9.0" {
		t.Fatalf("slots: %+v", si)
	}
	// Slot 1 reinstalled with another version: the old failure no longer
	// describes it.
	env["trellis_v1"] = "0.9.2"
	if si = slotInfo(mx4300MTD, 24, env); si.Slots[0].Failed {
		t.Fatalf("stale failure: %+v", si.Slots[0])
	}
	env["trellis_trial"] = "1:0.9.2"
	if si = slotInfo(mx4300MTD, 24, env); !si.Slots[0].Trial || si.Slots[1].Trial {
		t.Fatalf("trial: %+v", si.Slots)
	}

	// Single-image boards have no slots.
	if slotInfo("mtd5: 00100000 00040000 \"rootfs\"\n", 5, env) != nil {
		t.Fatal("single-slot board reported slots")
	}
}

func TestEnvScriptAndRef(t *testing.T) {
	got := envScript(map[string]string{"trellis_trial": "", "boot_part": "2", "trellis_v2": "0.9.0"})
	if got != "boot_part 2\ntrellis_trial\ntrellis_v2 0.9.0\n" {
		t.Fatalf("script: %q", got)
	}
	if n, v := ParseSlotRef("2:0.9.0"); n != 2 || v != "0.9.0" {
		t.Fatal(n, v)
	}
	if n, _ := ParseSlotRef("3:x"); n != 0 {
		t.Fatal("slot 3 accepted")
	}
}
