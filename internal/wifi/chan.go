// Package wifi holds Trellis's radio logic that does not touch the system:
// channel arithmetic, the channel planner and the client steering engine.
// The node package feeds it facts collected by the platform package and
// carries its decisions out.
package wifi

// Bands, matching config.Band2G / config.Band5G.
const (
	Band2G = "2g"
	Band5G = "5g"
)

// Freq returns the centre frequency in MHz of a 20 MHz channel, or 0.
func Freq(band string, ch int) int {
	switch band {
	case Band2G:
		switch {
		case ch == 14:
			return 2484
		case ch >= 1 && ch <= 13:
			return 2407 + 5*ch
		}
	case Band5G:
		if ch >= 32 && ch <= 177 {
			return 5000 + 5*ch
		}
	}
	return 0
}

// Channel returns band and channel number for a frequency in MHz.
func Channel(freq int) (string, int) {
	switch {
	case freq == 2484:
		return Band2G, 14
	case freq >= 2412 && freq <= 2472:
		return Band2G, (freq - 2407) / 5
	case freq >= 5160 && freq <= 5885:
		return Band5G, (freq - 5000) / 5
	}
	return "", 0
}

// DFS reports whether a 5 GHz channel needs radar detection (FCC and ETSI
// agree on 52-144).
func DFS(band string, ch int) bool { return band == Band5G && ch >= 52 && ch <= 144 }

// Weather reports the ETSI weather-radar channels, whose channel availability
// check takes ten minutes. The planner never picks them.
func Weather(band string, ch int) bool { return band == Band5G && ch >= 120 && ch <= 128 }

// Span is the frequency range [Lo, Hi] in MHz a transmission occupies.
type Span struct{ Lo, Hi int }

// Overlaps reports whether two spans share spectrum.
func (s Span) Overlaps(o Span) bool { return s.Lo < o.Hi && o.Lo < s.Hi }

// Center returns the centre frequency of a channel used at a width, following
// the 802.11 channelisation (40/80/160 MHz blocks are fixed, not sliding).
// 2.4 GHz 40 MHz uses the channel above when that fits, else below.
func Center(band string, ch, width int) int {
	f := Freq(band, ch)
	if f == 0 {
		return 0
	}
	if band == Band2G {
		if width >= 40 {
			if ch <= 9 {
				return f + 10
			}
			return f - 10
		}
		return f
	}
	if width < 40 {
		return f
	}
	// 5 GHz blocks start at channel 36 (5180); a block of width w MHz holds
	// w/20 channels. Channels 149+ start a new grid at 149 (5745).
	base := 5180
	if f >= 5745 {
		base = 5745
	}
	n := width / 20
	idx := (f - base) / 20 / n
	first := base + idx*n*20
	return first + (n-1)*10
}

// SpanOf returns the spectrum a channel occupies at a width. 2.4 GHz
// channels are 22 MHz wide in practice, which is why only 1, 6 and 11 do
// not overlap.
func SpanOf(band string, ch, width int) Span {
	c := Center(band, ch, width)
	if c == 0 {
		return Span{}
	}
	half := width / 2
	if width < 20 {
		half = 10
	}
	if band == Band2G && width <= 20 {
		half = 11
	}
	return Span{c - half, c + half}
}

// Members lists the 20 MHz channels inside a channel used at a width
// (just ch at 20 MHz, and on 2.4 GHz, where channels overlap anyway).
func Members(band string, ch, width int) []int {
	if band != Band5G || width <= 20 {
		return []int{ch}
	}
	sp := SpanOf(band, ch, width)
	var out []int
	// Two grids: 32-144 (even) and 149-177 (odd).
	for _, g := range [][2]int{{32, 144}, {149, 177}} {
		for c := g[0]; c <= g[1]; c += 4 {
			if s := SpanOf(band, c, 20); s.Lo >= sp.Lo && s.Hi <= sp.Hi {
				out = append(out, c)
			}
		}
	}
	return out
}

// Usable reports whether every 20 MHz channel inside ch at width is in
// allowed: 165 at 80 MHz, say, needs 169 to 177 as well.
func Usable(band string, ch, width int, allowed []int) bool {
	ok := map[int]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	ms := Members(band, ch, width)
	for _, m := range ms {
		if !ok[m] {
			return false
		}
	}
	return len(ms) > 0
}

// SpanDFS reports whether any part of ch at width needs radar detection
// (36 at 160 MHz takes in 52 to 64).
func SpanDFS(band string, ch, width int) bool {
	for _, m := range Members(band, ch, width) {
		if DFS(band, m) {
			return true
		}
	}
	return false
}

// OpClass is the global operating class (802.11 Annex E-4) for a 20 MHz
// channel, as used in beacon report requests.
func OpClass(band string, ch int) int {
	switch band {
	case Band2G:
		if ch == 14 {
			return 82
		}
		return 81
	case Band5G:
		switch {
		case ch >= 36 && ch <= 48:
			return 115
		case ch >= 52 && ch <= 64:
			return 118
		case ch >= 100 && ch <= 144:
			return 121
		case ch >= 149:
			return 125
		}
	}
	return 0
}

// SecOffset is the secondary 20 MHz channel's side (+1 above, -1 below) for
// a channel used at 40 MHz or more.
func SecOffset(band string, ch int) int {
	if band == Band2G {
		if ch <= 9 {
			return 1
		}
		return -1
	}
	f := Freq(band, ch)
	base := 5180
	if f >= 5745 {
		base = 5745
	}
	if ((f-base)/20)%2 == 0 {
		return 1
	}
	return -1
}
