// Package uci builds `uci batch` scripts and parses `uci -X show` output.
//
// Quoting follows libuci's parser (file.c: parse_str), which concatenates
// adjacent quoted and unquoted segments like a shell. A single quote inside
// a value is written as '\” . Newlines are rejected outright; nothing
// Trellis writes legitimately contains one.
package uci

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Quote returns v quoted for uci batch input.
func Quote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

func checkValue(v string) error {
	if strings.ContainsAny(v, "\n\r\x00") {
		return fmt.Errorf("value %q contains a line break or NUL", v)
	}
	return nil
}

func checkName(n string) error {
	if n == "" {
		return errors.New("empty name")
	}
	for _, r := range n {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return fmt.Errorf("invalid uci identifier %q", n)
		}
	}
	return nil
}

// checkType validates a section type; libuci additionally allows '-' there
// (wifi-iface, bridge-vlan).
func checkType(t string) error {
	if err := checkName(strings.ReplaceAll(t, "-", "_")); err != nil {
		return fmt.Errorf("invalid uci section type %q", t)
	}
	return nil
}

// Batch accumulates uci commands. Errors are sticky so call sites stay terse.
type Batch struct {
	lines []string
	err   error
}

func (b *Batch) fail(err error) {
	if b.err == nil {
		b.err = err
	}
}

// Err returns the first error recorded.
func (b *Batch) Err() error { return b.err }

// Section creates or retypes a named section.
func (b *Batch) Section(cfg, name, typ string) {
	for _, n := range []string{cfg, name} {
		if err := checkName(n); err != nil {
			b.fail(err)
			return
		}
	}
	if err := checkType(typ); err != nil {
		b.fail(err)
		return
	}
	b.lines = append(b.lines, fmt.Sprintf("set %s.%s=%s", cfg, name, typ))
}

// Set sets a single option.
func (b *Batch) Set(cfg, sec, opt, val string) {
	for _, n := range []string{cfg, sec, opt} {
		if err := checkName(n); err != nil {
			b.fail(err)
			return
		}
	}
	if err := checkValue(val); err != nil {
		b.fail(err)
		return
	}
	b.lines = append(b.lines, fmt.Sprintf("set %s.%s.%s=%s", cfg, sec, opt, Quote(val)))
}

// SetBool writes 1 or 0.
func (b *Batch) SetBool(cfg, sec, opt string, v bool) {
	if v {
		b.Set(cfg, sec, opt, "1")
	} else {
		b.Set(cfg, sec, opt, "0")
	}
}

// List appends vals to a list option. The renderer only calls this on
// sections it has just recreated, so there is nothing to clear first.
func (b *Batch) List(cfg, sec, opt string, vals []string) {
	for _, n := range []string{cfg, sec, opt} {
		if err := checkName(n); err != nil {
			b.fail(err)
			return
		}
	}
	for _, v := range vals {
		if err := checkValue(v); err != nil {
			b.fail(err)
			return
		}
		b.lines = append(b.lines, fmt.Sprintf("add_list %s.%s.%s=%s", cfg, sec, opt, Quote(v)))
	}
}

// Delete removes a whole section.
func (b *Batch) Delete(cfg, sec string) {
	if err := checkName(cfg); err != nil {
		b.fail(err)
		return
	}
	if err := checkName(sec); err != nil {
		b.fail(err)
		return
	}
	b.lines = append(b.lines, fmt.Sprintf("delete %s.%s", cfg, sec))
}

// DeleteOption removes an option. Callers only delete options that the
// parsed current config shows exist, so the batch stays error-free.
func (b *Batch) DeleteOption(cfg, sec, opt string) {
	for _, n := range []string{cfg, sec, opt} {
		if err := checkName(n); err != nil {
			b.fail(err)
			return
		}
	}
	b.lines = append(b.lines, fmt.Sprintf("delete %s.%s.%s", cfg, sec, opt))
}

// Lines returns the commands without a trailing commit.
func (b *Batch) Lines() []string { return append([]string(nil), b.lines...) }

// Script returns the batch text.
func (b *Batch) Script() (string, error) {
	if b.err != nil {
		return "", b.err
	}
	return strings.Join(b.lines, "\n") + "\n", nil
}

// Section is one section from `uci -X show`.
type Section struct {
	Name    string
	Type    string
	Options map[string][]string // lists have several values
}

// Get returns the first value of opt.
func (s *Section) Get(opt string) string {
	if v := s.Options[opt]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// Config is a parsed configuration package in file order.
type Config struct {
	Name     string
	Sections []*Section
}

// ByType returns sections of typ in order.
func (c *Config) ByType(typ string) []*Section {
	var out []*Section
	for _, s := range c.Sections {
		if s.Type == typ {
			out = append(out, s)
		}
	}
	return out
}

// Find returns the named section.
func (c *Config) Find(name string) *Section {
	for _, s := range c.Sections {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// ParseShow parses the output of `uci -X show <cfg>`. Section names are the
// real (possibly anonymous cfgXXXXXX) names because of -X.
func ParseShow(cfg, out string) (*Config, error) {
	c := &Config{Name: cfg}
	idx := map[string]*Section{}
	for ln, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			return nil, fmt.Errorf("line %d: no '='", ln+1)
		}
		key, val := line[:eq], line[eq+1:]
		parts := strings.Split(key, ".")
		if len(parts) < 2 || parts[0] != cfg {
			return nil, fmt.Errorf("line %d: unexpected key %q", ln+1, key)
		}
		switch len(parts) {
		case 2:
			s := &Section{Name: parts[1], Type: val, Options: map[string][]string{}}
			idx[s.Name] = s
			c.Sections = append(c.Sections, s)
		case 3:
			s := idx[parts[1]]
			if s == nil {
				return nil, fmt.Errorf("line %d: option for unknown section %q", ln+1, parts[1])
			}
			vals, err := splitQuoted(val)
			if err != nil {
				return nil, fmt.Errorf("line %d: %v", ln+1, err)
			}
			s.Options[parts[2]] = vals
		default:
			return nil, fmt.Errorf("line %d: malformed key %q", ln+1, key)
		}
	}
	return c, nil
}

// splitQuoted splits uci show's value syntax: one or more space separated
// words, each possibly made of quoted and '\” segments.
func splitQuoted(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inWord, inQuote := false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case inQuote:
			if ch == '\'' {
				inQuote = false
			} else {
				cur.WriteByte(ch)
			}
		case ch == '\'':
			inQuote, inWord = true, true
		case ch == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			inWord = true
		case ch == ' ':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(ch)
			inWord = true
		}
	}
	if inQuote {
		return nil, errors.New("unterminated quote")
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out, nil
}

// SortedKeys is a helper for deterministic output.
func SortedKeys[M ~map[string]V, V any](m M) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
