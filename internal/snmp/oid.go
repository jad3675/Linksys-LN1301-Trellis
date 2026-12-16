// Package snmp implements Trellis' SNMP surface: the TRELLIS-MIB tree served
// to net-snmp through pass_persist, and notifications sent by the primary.
package snmp

import (
	"fmt"
	"strconv"
	"strings"
)

// OID is a numeric object identifier.
type OID []uint32

// ParseOID reads ".1.3.6..." or "1.3.6...".
func ParseOID(s string) (OID, error) {
	s = strings.TrimPrefix(strings.TrimSpace(s), ".")
	if s == "" {
		return OID{}, nil
	}
	parts := strings.Split(s, ".")
	o := make(OID, len(parts))
	for i, p := range parts {
		v, err := strconv.ParseUint(p, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("bad oid %q", s)
		}
		o[i] = uint32(v)
	}
	return o, nil
}

func (o OID) String() string {
	var b strings.Builder
	for _, v := range o {
		b.WriteByte('.')
		b.WriteString(strconv.FormatUint(uint64(v), 10))
	}
	return b.String()
}

// Compare orders OIDs lexicographically by sub-identifier.
func (o OID) Compare(p OID) int {
	for i := 0; i < len(o) && i < len(p); i++ {
		switch {
		case o[i] < p[i]:
			return -1
		case o[i] > p[i]:
			return 1
		}
	}
	return len(o) - len(p)
}

// Append returns o with more sub-identifiers.
func (o OID) Append(v ...uint32) OID {
	n := make(OID, 0, len(o)+len(v))
	return append(append(n, o...), v...)
}

// HasPrefix reports whether p is a prefix of o.
func (o OID) HasPrefix(p OID) bool {
	return len(o) >= len(p) && o[:len(p)].Compare(p) == 0
}
