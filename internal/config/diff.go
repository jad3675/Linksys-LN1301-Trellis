package config

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// secretName matches field names whose values are secrets: Wi-Fi and mesh
// keys, passwords and passphrases (including SNMP auth and privacy
// passphrases), community strings, password hashes, tokens, private keys
// and URLs (alert webhooks carry their credentials in the URL).
var secretName = regexp.MustCompile(`(?i)(^|_)(key[0-9]?|keys|psk|secret|token|community|hash|salt|r0kh|r1kh|url)$|pass|private`)

// IsSecretName reports whether a UCI option or JSON field name holds a secret.
func IsSecretName(name string) bool { return secretName.MatchString(name) }

// bookkeeping fields change with every version and say nothing about
// what was changed.
var bookkeeping = map[string]bool{"version": true, "epoch": true, "primary": true, "backhaul_gen": true}

// Diff describes, one line per change, how b differs from a. Secrets are
// reported as changed without their values. Nodes and SSIDs are matched by
// ID and named by their name.
func Diff(a, b *Cluster) []string {
	var x, y any
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	_ = json.Unmarshal(ja, &x)
	_ = json.Unmarshal(jb, &y)
	var out []string
	diffValue("", x, y, &out)
	return out
}

func label(path string) string {
	r := strings.NewReplacer("_2g", " 2.4 GHz", "_5g", " 5 GHz", "_", " ", ".", " › ")
	return r.Replace(path)
}

func show(v any) string {
	switch t := v.(type) {
	case nil:
		return "(none)"
	case string:
		if t == "" {
			return "(empty)"
		}
		return t
	case bool:
		if t {
			return "on"
		}
		return "off"
	case float64:
		return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", t), "0"), ".")
	case []any:
		parts := make([]string, 0, len(t))
		for _, e := range t {
			parts = append(parts, show(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func diffValue(path string, a, b any, out *[]string) {
	last := path
	if i := strings.LastIndexAny(path, ".]"); i >= 0 {
		last = path[i+1:]
	}
	if bookkeeping[path] {
		return
	}
	ma, aok := a.(map[string]any)
	mb, bok := b.(map[string]any)
	if aok && bok {
		keys := map[string]bool{}
		for k := range ma {
			keys[k] = true
		}
		for k := range mb {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			p := k
			if path != "" {
				p = path + "." + k
			}
			diffValue(p, ma[k], mb[k], out)
		}
		return
	}
	la, aok := a.([]any)
	lb, bok := b.([]any)
	if (aok || a == nil) && (bok || b == nil) && keyed(la) && keyed(lb) && (len(la) > 0 || len(lb) > 0) {
		diffKeyed(path, la, lb, out)
		return
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) == string(jb) {
		return
	}
	if IsSecretName(last) {
		*out = append(*out, label(path)+": changed")
		return
	}
	*out = append(*out, fmt.Sprintf("%s: %s → %s", label(path), show(a), show(b)))
}

// keyed lists are lists of objects with an "id" (nodes, SSIDs).
func keyed(l []any) bool {
	for _, e := range l {
		m, ok := e.(map[string]any)
		if !ok {
			return false
		}
		if _, ok := m["id"].(string); !ok {
			return false
		}
	}
	return true
}

func diffKeyed(path string, la, lb []any, out *[]string) {
	name := func(m map[string]any) string {
		if n, _ := m["name"].(string); n != "" {
			return n
		}
		id, _ := m["id"].(string)
		if len(id) > 8 {
			id = id[:8]
		}
		return id
	}
	idx := func(l []any) (map[string]map[string]any, []string) {
		m := map[string]map[string]any{}
		var order []string
		for _, e := range l {
			o := e.(map[string]any)
			id := o["id"].(string)
			m[id] = o
			order = append(order, id)
		}
		return m, order
	}
	ma, oa := idx(la)
	mb, ob := idx(lb)
	for _, id := range oa {
		if _, ok := mb[id]; !ok {
			*out = append(*out, fmt.Sprintf("%s: removed %s", label(path), name(ma[id])))
		}
	}
	for _, id := range ob {
		o, ok := ma[id]
		if !ok {
			*out = append(*out, fmt.Sprintf("%s: added %s", label(path), name(mb[id])))
			continue
		}
		sub := path + "[" + name(o) + "]"
		if n := name(mb[id]); n != name(o) {
			*out = append(*out, fmt.Sprintf("%s: renamed %s → %s", label(path), name(o), n))
		}
		a2, b2 := map[string]any{}, map[string]any{}
		for k, v := range o {
			if k != "name" && k != "id" {
				a2[k] = v
			}
		}
		for k, v := range mb[id] {
			if k != "name" && k != "id" {
				b2[k] = v
			}
		}
		diffValue(sub, a2, b2, out)
	}
}
