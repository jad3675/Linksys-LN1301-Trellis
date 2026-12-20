package diag

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// LineRunner runs a program and emits each line of its output as it
// comes. Tests replace it.
type LineRunner func(ctx context.Context, emit Emit, name string, args ...string) error

// ExecLines runs a program directly (no shell) and streams stdout and
// stderr as lines.
func ExecLines(ctx context.Context, emit Emit, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			emit(sc.Text())
		}
	}()
	err := cmd.Wait()
	pw.Close()
	wg.Wait()
	return err
}

// MeshPing runs batman-adv's ping to another node's originator address:
// a ping through the mesh, hop by hop as batman routes it.
func MeshPing(ctx context.Context, run LineRunner, mac string, count int, emit Emit) error {
	if err := ValidMAC(mac); err != nil {
		return err
	}
	if count == 0 {
		count = DefaultCount
	}
	if count < 1 || count > MaxMeshCount {
		return fmt.Errorf("count must be 1 to %d", MaxMeshCount)
	}
	return run(ctx, emit, "batctl", "meshif", "bat0", "ping", "-c", strconv.Itoa(count), "-i", "1", mac)
}

// MeshTrace runs batman-adv's traceroute to another node: the mesh hops
// on the way, with three round trips each.
func MeshTrace(ctx context.Context, run LineRunner, mac string, emit Emit) error {
	if err := ValidMAC(mac); err != nil {
		return err
	}
	return run(ctx, emit, "batctl", "meshif", "bat0", "traceroute", "-n", mac)
}

// NameMACs replaces known MAC addresses in a line with "name (mac)".
func NameMACs(line string, names map[string]string) string {
	for mac, name := range names {
		if i := strings.Index(strings.ToLower(line), mac); i >= 0 && name != "" {
			line = line[:i] + name + " (" + line[i:i+len(mac)] + ")" + line[i+len(mac):]
		}
	}
	return line
}
