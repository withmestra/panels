// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// fixture parses a test profile from testdata.
func fixture(t *testing.T, name string) Profile {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(b)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return p
}

func TestFixturesParse(t *testing.T) {
	for _, n := range []string{"mdc.json", "lg.json"} {
		fixture(t, n)
	}
}

func TestParseRefusesUnknownField(t *testing.T) {
	b, _ := os.ReadFile("testdata/mdc.json")
	for name, mod := range map[string]func([]byte) []byte{
		"top": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema": 1,`), []byte(`"schema": 1, "exec": "calc",`), 1)
		},
		"command": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"send": "AA 11 {id} 01 01 {chk}",`), []byte(`"send": "AA 11 {id} 01 01 {chk}", "script": "x",`), 1)
		},
		"timing": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"replyMs": 1000,`), []byte(`"replyMs": 1000, "loop": 9,`), 1)
		},
	} {
		mb := mod(b)
		if bytes.Equal(mb, b) {
			t.Fatalf("%s: fixture text changed; the test edits nothing", name)
		}
		if _, err := Parse(mb); !errors.Is(err, ErrBadProfile) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestParseRefusesOversize(t *testing.T) {
	b, _ := os.ReadFile("testdata/mdc.json")
	pad := MaxProfileBytes + 1 - len(b)
	big := append(bytes.Repeat([]byte(" "), pad), b...) // valid JSON, one byte too long
	if len(big) != MaxProfileBytes+1 {
		t.Fatal("bad padding")
	}
	if _, err := Parse(big); !errors.Is(err, ErrBadProfile) || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("err = %v", err)
	}
	if _, err := Parse(big[1:]); err != nil {
		t.Fatalf("at the cap: %v", err)
	}
}

func TestParseRefusesSchema2(t *testing.T) {
	b, _ := os.ReadFile("testdata/mdc.json")
	b = bytes.Replace(b, []byte(`"schema": 1,`), []byte(`"schema": 2,`), 1)
	if _, err := Parse(b); !errors.Is(err, ErrBadProfile) || !strings.Contains(err.Error(), "schema") {
		t.Fatalf("err = %v", err)
	}
}

func TestValidRefuses(t *testing.T) {
	cmd := func(p *Profile, name string, f func(*Command)) {
		c := p.Commands[name]
		f(&c)
		p.Commands[name] = c
	}
	many := func(n int, s string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = s
		}
		return out
	}
	cases := []struct {
		name string
		mod  func(p *Profile)
		path string
	}{
		{"no powerQuery", func(p *Profile) { delete(p.Commands, "powerQuery") }, "commands.powerQuery"},
		{"unknown command", func(p *Profile) { p.Commands["reboot"] = p.Commands["powerOn"] }, "commands"},
		{"encoding exec", func(p *Profile) { cmd(p, "input", func(c *Command) { c.Send = "AA 14 {id} 01 {v:exec} {chk}" }) }, "commands.input.send: unknown encoding"},
		{"setId encoding", func(p *Profile) { p.SetID.Enc = "exec" }, "setId.enc"},
		{"checksum crc32", func(p *Profile) { p.Checksum.Type = "crc32" }, "checksum.type"},
		{"session ssh", func(p *Profile) { p.Session = "ssh" }, "session"},
		{"send with ..", func(p *Profile) { cmd(p, "powerOn", func(c *Command) { c.Send = "AA 11 {id} 01 .. {chk}" }) }, "commands.powerOn.send"},
		{"second chk", func(p *Profile) { cmd(p, "powerOn", func(c *Command) { c.Send = "AA 11 {id} 01 01 {chk} {chk}" }) }, "commands.powerOn.send"},
		{"no chk", func(p *Profile) { cmd(p, "powerOn", func(c *Command) { c.Send = "AA 11 {id} 01 01" }) }, "commands.powerOn.send"},
		{"v in powerOn send", func(p *Profile) { cmd(p, "powerOn", func(c *Command) { c.Send = "AA 11 {id} 01 {v:u8} {chk}" }) }, "commands.powerOn.send"},
		{"97 tokens", func(p *Profile) {
			cmd(p, "powerOn", func(c *Command) { c.Send = "AA 11 {id} " + strings.Repeat("00 ", 93) + "{chk}" })
		}, "commands.powerOn.send: too many tokens"},
		{"9 ok matchers", func(p *Profile) {
			cmd(p, "powerOn", func(c *Command) { c.OK = many(9, c.OK[0]); c.NAK = nil })
		}, "commands.powerOn"},
		{"9 profile naks", func(p *Profile) { p.NAK = many(9, "AA FF {id} 03 'N' .. .. {chk}") }, "nak"},
		{"2 captures", func(p *Profile) {
			cmd(p, "powerQuery", func(c *Command) { c.Read = "AA FF {id} 03 'A' {v:u8} {v:u8} {chk}" })
		}, "commands.powerQuery.read"},
		{"read without capture", func(p *Profile) {
			cmd(p, "powerQuery", func(c *Command) { c.Read = "AA FF {id} 03 'A' 11 .. {chk}" })
		}, "commands.powerQuery.read"},
		{"65 map entries", func(p *Profile) {
			cmd(p, "powerQuery", func(c *Command) {
				c.Map = map[string]string{}
				for i := 0; i < 65; i++ {
					c.Map[itoa(i)] = "on"
				}
			})
		}, "commands.powerQuery.map"},
		{"free-text state", func(p *Profile) {
			cmd(p, "powerQuery", func(c *Command) { c.Map = map[string]string{"3": "<script>"} })
		}, "commands.powerQuery.map"},
		{"non-canonical map key", func(p *Profile) { cmd(p, "powerQuery", func(c *Command) { c.Map = map[string]string{"01": "on"} }) }, "commands.powerQuery.map"},
		{"replyMs 6000", func(p *Profile) { p.Timing.ReplyMs = 6000 }, "timing.replyMs"},
		{"tries 0", func(p *Profile) { p.Timing.Tries = 0 }, "timing.tries"},
		{"gapMs 20000", func(p *Profile) { p.Timing.GapMs = 20000 }, "timing.gapMs"},
		{"settleS 5", func(p *Profile) { p.Timing.SettleS = 5 }, "timing.settleS"},
		{"lan 0", func(p *Profile) { p.Transport.LAN.Port = 0 }, "transport.lan.port"},
		{"no transport", func(p *Profile) { p.Transport = Transport{} }, "transport"},
		{"baud 300", func(p *Profile) { p.Transport.Serial.Bauds = []int{9600, 300} }, "transport.serial.bauds"},
		{"data bits 6", func(p *Profile) { p.Transport.Serial.DataBits = 6 }, "transport.serial.dataBits"},
		{"parity mark", func(p *Profile) { p.Transport.Serial.Parity = "mark" }, "transport.serial.parity"},
		{"stop bits 3", func(p *Profile) { p.Transport.Serial.StopBits = 3 }, "transport.serial.stopBits"},
		{"input HDMI 1", func(p *Profile) { p.Inputs["HDMI 1"] = 0x40 }, "inputs"},
		{"input code 70000", func(p *Profile) { p.Inputs["vga"] = 70000 }, "inputs"},
		{"input code too big for u8", func(p *Profile) { p.Inputs["vga"] = 0x1FF }, "commands.input.send"},
		{"inputsRead unknown name", func(p *Profile) { p.InputsRead["40"] = "usb" }, "inputsRead"},
		{"internalMedia unknown name", func(p *Profile) { p.InternalMedia = []string{"usb"} }, "internalMedia"},
		{"internalMedia twice", func(p *Profile) { p.InternalMedia = []string{"hdmi1", "hdmi1"} }, "internalMedia"},
		{"checksum.to beyond the end", func(p *Profile) { p.Checksum.To = 10 }, "checksum.to"},
		{"source too long", func(p *Profile) { p.Source = strings.Repeat("x", 201) }, "source"},
		{"bad id", func(p *Profile) { p.ID = "Samsung MDC" }, "id"},
		{"scale on mute", func(p *Profile) { cmd(p, "mute", func(c *Command) { c.Scale = []int{0, 1} }) }, "commands.mute.scale"},
		{"values on volume", func(p *Profile) { cmd(p, "volume", func(c *Command) { c.Values = map[string]int{"on": 1, "off": 0} }) }, "commands.volume.values"},
		{"pjlink on serial", func(p *Profile) { p.Session = SessionPJLink }, "session"},
		{"ntcontrol on serial", func(p *Profile) { p.Session = SessionNTControl }, "session"},
		{"hexLength past maxBytes", func(p *Profile) { p.Reply.End = ReplyEnd{Kind: EndHexLength, At: 255} }, "reply.end"},
		{"hexLength with bytes", func(p *Profile) { p.Reply.End = ReplyEnd{Kind: EndHexLength, At: 5, Bytes: "0D"} }, "reply.end"},
		{"reply maxBytes 257", func(p *Profile) { p.Reply.MaxBytes = 257 }, "reply.maxBytes"},
	}
	for _, tc := range cases {
		p := fixture(t, "mdc.json")
		tc.mod(&p)
		err := p.Valid()
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if !errors.Is(err, ErrBadProfile) || !strings.Contains(err.Error(), tc.path) {
			t.Errorf("%s: error %q should wrap ErrBadProfile and name %q", tc.name, err, tc.path)
		}
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

// Only the makers' documented control ports, or ports the caller approved, are allowed.
func TestOnlyPanelPortsAllowed(t *testing.T) {
	for _, port := range []int{0, -1, 65536, 445, 3389, 9100, 22, 23, 80, 443, 2375, 2376, 5555, 502, 102, 44818, 20000, 1883, 11211, 9200, 3128, 8888} {
		if PortAllowed(port, nil) {
			t.Errorf("port %d allowed", port)
		}
	}
	for _, port := range []int{1515, 9761, 7142, 5000, 20060, 1024, 4352} {
		if !PortAllowed(port, nil) {
			t.Errorf("panel port %d refused", port)
		}
	}
	if !PortAllowed(4999, []int{4999}) || PortAllowed(4998, []int{4999}) {
		t.Error("an approved extra port is not honoured exactly")
	}
	if ValidExtraPorts([]int{0}) == nil || ValidExtraPorts(make([]int, MaxExtraPorts+1)) == nil || ValidExtraPorts([]int{4999}) != nil {
		t.Error("extra ports not checked")
	}
}

// Every built-in's LAN port is on the makers' list, so no built-in needs an approval.
func TestBuiltinPortsAreKnown(t *testing.T) {
	for _, p := range Builtins() {
		if l := p.Transport.LAN; l != nil && !PortAllowed(l.Port, nil) {
			t.Errorf("%s: port %d is not in PanelPorts()", p.ID, l.Port)
		}
	}
}

func TestIgnoreTemplatesBounded(t *testing.T) {
	p := fixture(t, "mdc.json")
	p.Ignore = []string{"AA FF .. .."}
	if err := p.Valid(); err != nil {
		t.Fatalf("one ignore template: %v", err)
	}
	for name, ign := range map[string][]string{
		"too many": {"AA 01", "AA 02", "AA 03", "AA 04", "AA 05"},
		"capture":  {"AA FF {v:u8}"},
		"bad":      {"ZZ"},
	} {
		q := p
		q.Ignore = ign
		if err := q.Valid(); !errors.Is(err, ErrBadProfile) || !strings.Contains(err.Error(), "ignore") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if MaxIgnore != 4 {
		t.Fatal("the too-many case assumes MaxIgnore 4")
	}
}

func TestSetIDOffset(t *testing.T) {
	p := fixture(t, "mdc.json")
	p.SetID = SetIDRule{Min: 1, Max: 100, Offset: 64, Enc: EncU8}
	if err := p.Valid(); err != nil {
		t.Fatal(err)
	}
	if id, err := p.wireID(100); err != nil || id != 0xA4 {
		t.Fatalf("wireID(100) = %x %v", id, err)
	}
	for name, r := range map[string]SetIDRule{
		"over the encoding": {Min: 1, Max: 200, Offset: 64, Enc: EncU8},
		"below zero":        {Min: 0, Max: 10, Offset: -1, Enc: EncU8},
		"with wire":         {Min: 1, Max: 10, Offset: 64, Wire: map[string]int{"1": 2}, Enc: EncU8},
	} {
		q := p
		q.SetID = r
		if err := q.Valid(); !errors.Is(err, ErrBadProfile) || !strings.Contains(err.Error(), "setId.offset") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The decode cap after the author's bytes were checked (a stored copy, a message from another program) is one no
// profile under MaxProfileBytes can exceed, however its encoder escapes it: every byte an escapable one.
func TestWireCapCoversAnyCappedProfile(t *testing.T) {
	var p Profile
	p.Source = strings.Repeat("<", MaxProfileBytes-600)
	p.Commands = map[string]Command{"powerOn": {}}
	authored := new(bytes.Buffer)
	enc := json.NewEncoder(authored)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil || authored.Len() > MaxProfileBytes {
		t.Fatalf("set-up: %d %v", authored.Len(), err)
	}
	sent, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) <= MaxProfileBytes || len(sent) > MaxWireProfileBytes {
		t.Fatalf("sent %d bytes", len(sent))
	}
	var q Profile
	if err := json.Unmarshal(sent, &q); err != nil || q.Source != p.Source {
		t.Fatalf("decoding failed: %v", err)
	}
	if MaxWireProfileBytes < 6*MaxProfileBytes {
		t.Fatal("MaxWireProfileBytes is under the worst re-encoding of a capped profile")
	}
}

// internalMedia is optional, is kept through a decode (unknown fields are refused), and names inputs
// the profile defines.
func TestInternalMediaDecodesAndMustBeInputs(t *testing.T) {
	p := fixture(t, "mdc.json")
	if p.InternalMedia != nil {
		t.Fatalf("a profile without it has %v", p.InternalMedia)
	}
	p.InternalMedia = []string{"hdmi1"}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var back Profile
	if err := json.Unmarshal(b, &back); err != nil || len(back.InternalMedia) != 1 || back.InternalMedia[0] != "hdmi1" {
		t.Fatalf("device decode: %+v %v", back.InternalMedia, err)
	}
	if err := back.Valid(); err != nil {
		t.Fatal(err)
	}
	back.InternalMedia = []string{"hdmi1", "no-such-input"}
	if err := back.Valid(); err == nil || !strings.Contains(err.Error(), "internalMedia") {
		t.Fatalf("an unknown input was accepted: %v", err)
	}
}

// The lists the package exposes are copies: changing one changes nothing the safety rules read.
func TestListsAreCopies(t *testing.T) {
	t.Parallel()
	ports := PanelPorts()
	ports[0] = 22
	if PortAllowed(22, nil) || !PortAllowed(1515, nil) {
		t.Error("changing the returned port list changed the allow-list")
	}
	names := CommandNames()
	names[0] = "other"
	if CommandNames()[0] != "powerOn" {
		t.Error("changing the returned command list changed the package's")
	}
}
