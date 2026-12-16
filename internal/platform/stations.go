package platform

import (
	"sort"
	"strconv"
	"strings"
)

// Station is one entry of `iw dev X station dump`.
type Station struct {
	MAC        string
	Signal     int     // dBm; the average when iw reports one
	TxRate     float64 // Mbit/s
	RxRate     float64 // Mbit/s
	TxBytes    uint64
	RxBytes    uint64
	Connected  int64 // seconds
	Inactive   int   // ms
	Authorized bool
}

// ParseStationDump parses iw's station dump. Unknown lines are ignored, so
// newer iw versions that add fields keep working.
func ParseStationDump(out string) []Station {
	var res []Station
	var cur *Station
	haveAvg := false
	for _, line := range strings.Split(out, "\n") {
		if rest, ok := strings.CutPrefix(line, "Station "); ok {
			f := strings.Fields(rest)
			if len(f) == 0 {
				continue
			}
			res = append(res, Station{MAC: strings.ToLower(f[0]), Authorized: true})
			cur = &res[len(res)-1]
			haveAvg = false
			continue
		}
		if cur == nil {
			continue
		}
		key, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		first := ""
		if f := strings.Fields(val); len(f) > 0 {
			first = f[0]
		}
		switch key {
		case "signal avg":
			if v, err := strconv.Atoi(first); err == nil {
				cur.Signal, haveAvg = v, true
			}
		case "signal":
			if v, err := strconv.Atoi(first); err == nil && !haveAvg {
				cur.Signal = v
			}
		case "tx bitrate":
			cur.TxRate, _ = strconv.ParseFloat(first, 64)
		case "rx bitrate":
			cur.RxRate, _ = strconv.ParseFloat(first, 64)
		case "tx bytes":
			cur.TxBytes, _ = strconv.ParseUint(first, 10, 64)
		case "rx bytes":
			cur.RxBytes, _ = strconv.ParseUint(first, 10, 64)
		case "connected time":
			cur.Connected, _ = strconv.ParseInt(first, 10, 64)
		case "inactive time":
			cur.Inactive, _ = strconv.Atoi(first)
		case "authorized":
			cur.Authorized = first == "yes"
		}
	}
	sort.Slice(res, func(i, j int) bool { return res[i].MAC < res[j].MAC })
	return res
}
