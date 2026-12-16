package snmp

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// Source returns the current tree.
type Source func() ([]Var, error)

// cached serves one snapshot for ttl so a walk sees a consistent table and
// the daemon is asked once per walk, not once per object.
type cached struct {
	src Source
	ttl time.Duration
	now func() time.Time

	mu   sync.Mutex
	vars []Var
	at   time.Time
}

func (c *cached) get() []Var {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.vars != nil && c.now().Sub(c.at) < c.ttl {
		return c.vars
	}
	vs, err := c.src()
	if err != nil {
		// Serve nothing rather than stale data from long ago; snmpd turns
		// NONE into noSuchObject / end of subtree.
		if c.now().Sub(c.at) > 4*c.ttl {
			c.vars = []Var{}
		}
		return c.vars
	}
	c.vars, c.at = vs, c.now()
	return vs
}

func lookup(vs []Var, o OID, next bool) (Var, bool) {
	i := sort.Search(len(vs), func(i int) bool { return vs[i].OID.Compare(o) >= 0 })
	if next {
		if i < len(vs) && vs[i].OID.Compare(o) == 0 {
			i++
		}
		if i < len(vs) {
			return vs[i], true
		}
		return Var{}, false
	}
	if i < len(vs) && vs[i].OID.Compare(o) == 0 {
		return vs[i], true
	}
	return Var{}, false
}

// Serve speaks net-snmp's pass_persist protocol on r/w until EOF. Only
// objects under Root are answered.
func Serve(r io.Reader, w io.Writer, src Source, ttl time.Duration) error {
	c := &cached{src: src, ttl: ttl, now: time.Now}
	in := bufio.NewScanner(r)
	out := bufio.NewWriter(w)
	line := func() (string, bool) {
		if !in.Scan() {
			return "", false
		}
		return strings.TrimSpace(in.Text()), true
	}
	reply := func(lines ...string) error {
		for _, l := range lines {
			out.WriteString(l)
			out.WriteByte('\n')
		}
		return out.Flush()
	}
	for {
		cmd, ok := line()
		if !ok {
			return in.Err()
		}
		var err error
		switch strings.ToLower(cmd) {
		case "":
			return nil
		case "ping":
			err = reply("PONG")
		case "get", "getnext":
			arg, ok := line()
			if !ok {
				return in.Err()
			}
			o, perr := ParseOID(arg)
			if perr != nil {
				err = reply("NONE")
				break
			}
			v, found := lookup(c.get(), o, cmd == "getnext")
			if !found || !v.OID.HasPrefix(Root) {
				err = reply("NONE")
				break
			}
			err = reply(v.OID.String(), v.Type, v.Value)
		case "set":
			// OID and "type value" follow; everything here is read-only.
			line()
			line()
			err = reply("not-writable")
		default:
			err = reply("NONE")
		}
		if err != nil {
			return fmt.Errorf("pass_persist: %w", err)
		}
	}
}
