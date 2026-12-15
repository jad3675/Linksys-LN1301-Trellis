package uci

import (
	"reflect"
	"strings"
	"testing"
)

func TestQuoteRoundTrip(t *testing.T) {
	for _, v := range []string{"", "plain", "it's", "''", `back\slash`, `a "b" c`, "x' ; delete network.lan; '", "#hash"} {
		q := Quote(v)
		got, err := splitQuoted(q)
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		if len(got) != 1 || got[0] != v {
			t.Errorf("Quote(%q) = %s parsed back as %q", v, q, got)
		}
	}
}

func TestBatchRejectsNewlines(t *testing.T) {
	var b Batch
	b.Set("wireless", "x", "ssid", "evil\nset network.lan.proto='static'")
	if _, err := b.Script(); err == nil {
		t.Fatal("newline in value accepted")
	}
	var b2 Batch
	b2.Set("wireless", "x; rm", "ssid", "ok")
	if _, err := b2.Script(); err == nil {
		t.Fatal("bad identifier accepted")
	}
}

const sampleShow = `network.loopback=interface
network.loopback.device='lo'
network.loopback.proto='static'
network.loopback.ipaddr='127.0.0.1'
network.globals=globals
network.globals.ula_prefix='fd12:3456:789a::/48'
network.cfg030f15=device
network.cfg030f15.name='br-lan'
network.cfg030f15.type='bridge'
network.cfg030f15.ports='lan1' 'lan2' 'lan3'
network.lan=interface
network.lan.device='br-lan'
network.lan.proto='static'
network.lan.ipaddr='192.168.1.1'
wireless.ignored=nothing
`

func TestParseShow(t *testing.T) {
	_, err := ParseShow("network", sampleShow)
	if err == nil || !strings.Contains(err.Error(), "unexpected key") {
		t.Fatalf("expected error for foreign package line, got %v", err)
	}
	c, err := ParseShow("network", strings.Replace(sampleShow, "wireless.ignored=nothing\n", "", 1))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Sections) != 4 {
		t.Fatalf("got %d sections", len(c.Sections))
	}
	br := c.ByType("device")[0]
	if br.Name != "cfg030f15" || !reflect.DeepEqual(br.Options["ports"], []string{"lan1", "lan2", "lan3"}) {
		t.Fatalf("bridge parsed wrong: %+v", br)
	}
	if c.Find("lan").Get("ipaddr") != "192.168.1.1" {
		t.Fatal("lan ipaddr")
	}
}

func TestParseShowEscapedQuote(t *testing.T) {
	c, err := ParseShow("wireless", "wireless.a=wifi-iface\nwireless.a.ssid='it'\\''s'\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Find("a").Get("ssid"); got != "it's" {
		t.Fatalf("got %q", got)
	}
}
