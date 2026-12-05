// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestTemplateEncodings(t *testing.T) {
	cases := []struct {
		enc  Encoding
		v    int
		want []byte
	}{
		{EncU8, 50, []byte{0x32}},
		{EncHex2, 50, []byte("32")},
		{EncHEX2, 255, []byte("FF")},
		{EncHex2, 255, []byte("ff")},
		{EncHex4, 0xBEEF, []byte("beef")},
		{EncHEX4, 0xBEEF, []byte("BEEF")},
		{EncDec, 0, []byte("0")},
		{EncDec, 65535, []byte("65535")},
		{EncDec2, 7, []byte("07")},
		{EncDec3, 7, []byte("007")},
		{EncU16BE, 300, []byte{0x01, 0x2C}},
	}
	for _, c := range cases {
		got, err := encode(nil, c.enc, c.v)
		if err != nil || !bytes.Equal(got, c.want) {
			t.Errorf("%s %d: % X, %v; want % X", c.enc, c.v, got, err, c.want)
		}
		v, n, ok := decode(got, c.enc)
		if !ok || v != c.v || n != len(got) {
			t.Errorf("%s %d: decoded %d (%d bytes, %v)", c.enc, c.v, v, n, ok)
		}
	}
	for _, c := range []struct {
		enc Encoding
		v   int
	}{{EncU8, 256}, {EncDec2, 100}, {EncDec3, 1000}, {EncHex2, -1}, {EncU16BE, 65536}, {"exec", 1}} {
		if _, err := encode(nil, c.enc, c.v); err == nil {
			t.Errorf("%s %d: encoded", c.enc, c.v)
		}
	}
	// hex reads either case, as the panels' own parsers do
	if v, _, ok := decode([]byte("fF"), EncHEX2); !ok || v != 255 {
		t.Fatal("mixed-case hex refused")
	}
}

func TestTokeniseQuoted(t *testing.T) {
	toks, err := tokenise(`'ka ' {id} ' 01\r'`)
	if err != nil {
		t.Fatal(err)
	}
	b, err := build(toks, EncHex2, 1, 0, Checksum{Type: ChecksumNone})
	if err != nil || string(b) != "ka 01 01\r" {
		t.Fatalf("%q, %v", b, err)
	}
	for _, bad := range []string{"", "   ", "'open", "'bad\\t'", "''", "A", "AAA", "GG", "{x}", "{v:}", "'a''b'", "AA{id}", "'\x01'"} {
		if _, err := tokenise(bad); err == nil {
			t.Errorf("%q: tokenised", bad)
		}
	}
}

func TestMDCFixtureGoldenFrames(t *testing.T) {
	p := fixture(t, "mdc.json")
	cases := []struct {
		cmd       string
		id, value int
		want      []byte
	}{
		{"powerOn", 1, 0, []byte{0xAA, 0x11, 0x01, 0x01, 0x01, 0x14}},
		{"powerOn", 0, 0, []byte{0xAA, 0x11, 0xFF, 0x01, 0x01, 0x12}}, // set ID 0 is 0xFF on the wire
		{"powerQuery", 1, 0, []byte{0xAA, 0x11, 0x01, 0x00, 0x12}},
		{"brightness", 1, 50, []byte{0xAA, 0x58, 0x01, 0x01, 0x32, 0x8C}},
		{"input", 1, 0x21, []byte{0xAA, 0x14, 0x01, 0x01, 0x21, 0x37}},
	}
	for _, c := range cases {
		got, err := p.Encode(c.cmd, c.id, c.value)
		if err != nil || !bytes.Equal(got, c.want) {
			t.Errorf("%s: % X, %v; want % X", c.cmd, got, err, c.want)
		}
	}
	if _, err := p.Encode("input", 1, 0x99); !errors.Is(err, ErrBadValue) {
		t.Errorf("unknown input code: %v", err)
	}
	if _, err := p.Encode("powerOn", 254, 0); !errors.Is(err, ErrBadValue) {
		t.Errorf("set ID 254: %v", err)
	}
}

func TestLGFixtureFramesAndReplies(t *testing.T) {
	p := fixture(t, "lg.json")
	if b, _ := p.Encode("mute", 1, 1); string(b) != "ke 01 00\r" {
		t.Fatalf("mute: %q", b)
	}
	if r, err := p.Match("powerQuery", 1, []byte("a 01 OK01x")); err != nil || r.Kind != ReplyRead || r.State != "on" {
		t.Fatalf("power: %+v, %v", r, err)
	}
	if r, err := p.Match("powerOn", 1, []byte("a 01 NG00x")); err != nil || r.Kind != ReplyNAK {
		t.Fatalf("NG: %+v, %v", r, err)
	}
	for _, bad := range []string{"x", "a 01 OK0x", "a 01 OKzzx", "a01 OK01x", "a 01 MAYBE01x", "a 0g OK01x", "A 01 OK01x", "a 02 OK01x"} {
		if _, err := p.Match("powerOn", 1, []byte(bad)); !errors.Is(err, ErrNoMatch) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// replies end at the x; a first byte no reply starts with ends at once
	if !p.Complete([]byte("a 01 OK01x")) || p.Complete([]byte("a 01 OK01")) || !p.Complete([]byte("z")) {
		t.Fatal("terminator rule")
	}
}

func TestMDCFixtureReplies(t *testing.T) {
	p := fixture(t, "mdc.json")
	ack := func(cmd, v byte) []byte {
		b := []byte{0xAA, 0xFF, 0x01, 0x03, 'A', cmd, v, 0}
		for _, c := range b[1:7] {
			b[7] += c
		}
		return b
	}
	if r, err := p.Match("volumeQuery", 1, ack(0x12, 30)); err != nil || r.Value == nil || *r.Value != 30 {
		t.Fatalf("volume: %+v, %v", r, err)
	}
	if _, err := p.Match("volumeQuery", 1, ack(0x12, 101)); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("volume 101: %v", err)
	}
	if _, err := p.Match("muteQuery", 1, ack(0x13, 2)); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("mute 2: %v", err)
	}
	if r, _ := p.Match("muteQuery", 1, ack(0x13, 0xFF)); r.State != "unavailable" {
		t.Fatalf("mute 0xFF: %+v", r)
	}
	if r, _ := p.Match("brightnessQuery", 1, ack(0x58, 0xFF)); r.State != "auto" || r.Value != nil {
		t.Fatalf("auto lamp: %+v", r)
	}
	if r, _ := p.Match("inputQuery", 1, ack(0x14, 0x22)); r.State != "hdmi1" {
		t.Fatalf("get-only hdmi1: %+v", r)
	}
	if r, _ := p.Match("powerQuery", 1, ack(0x11, 2)); r.State != "turning_on" {
		t.Fatalf("reboot: %+v", r)
	}
	bad := ack(0x11, 1)
	bad[7]++
	if _, err := p.Match("powerQuery", 1, bad); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("bad checksum: %v", err)
	}
	// the length byte ends a reply; junk ends at once
	if p.Complete(ack(0x11, 1)[:7]) || !p.Complete(ack(0x11, 1)) || !p.Complete([]byte("g")) {
		t.Fatal("length rule")
	}
}

func TestScaleRoundTrip(t *testing.T) {
	p := fixture(t, "lg.json")
	c := p.Commands["brightness"]
	c.Scale = []int{0, 255}
	p.Commands["brightness"] = c
	if err := p.Valid(); err != nil {
		t.Fatal(err)
	}
	b, err := p.Encode("brightness", 1, 50)
	if err != nil || string(b) != "mg 01 80\r" { // 128
		t.Fatalf("%q, %v", b, err)
	}
	r, err := p.Match("brightnessQuery", 1, []byte("g 01 OK80x"))
	if err != nil || r.Value == nil || *r.Value != 50 {
		t.Fatalf("%+v, %v", r, err)
	}
	for _, pct := range []int{0, 1, 33, 99, 100} {
		b, _ := p.Encode("brightness", 1, pct)
		reply := "g 01 OK" + string(b[6:8]) + "x"
		if r, err := p.Match("brightnessQuery", 1, []byte(reply)); err != nil || *r.Value != pct {
			t.Errorf("%d: %+v, %v", pct, r, err)
		}
	}
}

func TestMatchNoBacktracking(t *testing.T) {
	toks, err := tokenise(strings.TrimSpace(strings.Repeat(".. ", 95)) + " {v:dec}")
	if err != nil || len(toks) != MaxTemplateTokens {
		t.Fatalf("%d tokens, %v", len(toks), err)
	}
	reply := bytes.Repeat([]byte("9"), MaxReplyBytes)
	steps := 0
	if _, _, ok := match(toks, EncU8, 0, Checksum{Type: ChecksumNone}, reply, &steps); ok {
		t.Fatal("matched")
	}
	if steps > len(toks) {
		t.Fatalf("%d token comparisons for %d tokens", steps, len(toks))
	}
	// the same bound through Match, over every template a command has
	p := fixture(t, "lg.json")
	steps = 0
	if _, err := p.match("powerOn", 1, reply, &steps); !errors.Is(err, ErrNoMatch) {
		t.Fatal(err)
	}
	c := p.Commands["powerOn"]
	limit := 0
	for _, s := range append(c.OK, c.NAK...) {
		tt, _ := tokenise(s)
		limit += len(tt)
	}
	if steps > limit {
		t.Fatalf("%d comparisons, want at most %d", steps, limit)
	}
}

func TestValuesMapInverts(t *testing.T) {
	p := fixture(t, "lg.json") // values {"on": 0, "off": 1}
	if b, err := p.Encode("mute", 1, 1); err != nil || string(b) != "ke 01 00\r" {
		t.Fatalf("muted: %q, %v", b, err)
	}
	if b, err := p.Encode("mute", 1, 0); err != nil || string(b) != "ke 01 01\r" {
		t.Fatalf("unmuted: %q, %v", b, err)
	}
	if r, err := p.Match("muteQuery", 1, []byte("e 01 OK00x")); err != nil || r.State != "on" {
		t.Fatalf("read 00: %+v, %v", r, err)
	}
	if _, err := p.Match("muteQuery", 1, []byte("e 01 OK02x")); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("read 02: %v", err)
	}
}

func TestUnmappedReadIsUnknown(t *testing.T) {
	p := fixture(t, "lg.json")
	r, err := p.Match("powerQuery", 1, []byte("a 01 OK07x"))
	if err != nil || r.Kind != ReplyRead || r.State != "unknown" || r.Value != nil {
		t.Fatalf("power 07: %+v, %v", r, err)
	}
	r, err = p.Match("inputQuery", 1, []byte("b 01 OK42x"))
	if err != nil || r.State != "unknown" || r.Value != nil {
		t.Fatalf("input 0x42: %+v, %v", r, err)
	}
}

func TestReplyWrongLengthRefused(t *testing.T) {
	p := fixture(t, "mdc.json")
	ok := []byte{0xAA, 0xFF, 0x01, 0x03, 'A', 0x11, 0x01, 0x57}
	ok[7] = 0
	for _, c := range ok[1:7] {
		ok[7] += c
	}
	if _, err := p.Match("powerOn", 1, ok); err != nil {
		t.Fatal(err)
	}
	for _, b := range [][]byte{ok[:7], append(append([]byte(nil), ok...), 0), {}, {0xAA}} {
		if _, err := p.Match("powerOn", 1, b); !errors.Is(err, ErrNoMatch) {
			t.Errorf("% X: %v", b, err)
		}
	}
}
