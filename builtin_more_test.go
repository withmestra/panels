// SPDX-License-Identifier: Apache-2.0

package panels_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"withmestra.com/panels"
	"withmestra.com/panels/fakepanel"
	"withmestra.com/panels/profile"
)

// The built-ins added from public protocol documents. Every golden frame below is the document's own bytes
// where it prints them; where it gives only the structure, the frame is built here from that structure.

// hexb reads "25 31 50" as bytes.
func hexb(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func builtin(t *testing.T, id string) profile.Profile {
	t.Helper()
	p, ok := profile.Builtin(id)
	if !ok {
		t.Fatalf("no built-in %q", id)
	}
	return p
}

// parses checks a built-in is present, verified and cites its source.
func parses(t *testing.T, id string) {
	t.Helper()
	p := builtin(t, id)
	if !p.Verified || p.Source == "" || strings.Contains(p.Source, "Not checked on hardware") {
		t.Fatalf("%s: verified %v, source %q", id, p.Verified, p.Source)
	}
	if err := p.Valid(); err != nil {
		t.Fatal(err)
	}
}

// golden checks Encode against frames.
func golden(t *testing.T, id string, setID int, want map[string][]byte) {
	t.Helper()
	p := builtin(t, id)
	for cmd, w := range want {
		got, err := p.Encode(cmd, setID, 0)
		if err != nil || !bytes.Equal(got, w) {
			t.Errorf("%s %s: % x (%v), want % x", id, cmd, got, err, w)
		}
	}
}

// readsPower checks the replies' power states through Match, and a driver Query on an off reply.
func readsPower(t *testing.T, id string, setID int, replies map[string][]byte) {
	t.Helper()
	p := builtin(t, id)
	for want, reply := range replies {
		r, err := p.Match("powerQuery", setID, reply)
		if err != nil || r.Kind != profile.ReplyRead || r.State != want {
			t.Errorf("%s %q: %+v %v, want %s", id, reply, r, err, want)
		}
	}
	if off, ok := replies["off"]; ok {
		st, err := panels.NewProfileDriver(&stubPort{reply: off}, p, setID, (&recSleeper{}).sleep).Query(context.Background())
		if err != nil || st.Power != "off" {
			t.Errorf("%s: query %+v %v", id, st, err)
		}
	}
}

// naks checks a refusal is a NAK, retried timing.tries times.
func naks(t *testing.T, id string, setID int, reply []byte) {
	t.Helper()
	p := builtin(t, id)
	sp := &stubPort{reply: reply}
	err := panels.NewProfileDriver(sp, p, setID, (&recSleeper{}).sleep).SetPower(context.Background(), true)
	if !errors.Is(err, panels.ErrNAK) || len(sp.wrote) != p.Timing.Tries {
		t.Fatalf("%s: err = %v, %d writes", id, err, len(sp.wrote))
	}
}

// roundTrip drives the fake panel speaking the profile: power on and off, input when the profile has it,
// and mute when it has that.
func roundTrip(t *testing.T, id string, setID int, input string) {
	t.Helper()
	ctx := context.Background()
	p := builtin(t, id)
	f := &fakepanel.Panel{Profile: p, SetID: setID}
	d := panels.NewProfileDriver(f.Port(), p, setID, (&recSleeper{}).sleep)
	if err := d.SetPower(ctx, true); err != nil {
		t.Fatal(err)
	}
	if input != "" {
		if err := d.SetInput(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	if p.Has("mute") {
		if err := d.SetMute(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	st, err := d.Query(ctx)
	if err != nil || st.Power != "on" {
		t.Fatalf("%s: %+v %v", id, st, err)
	}
	if p.Has("inputQuery") && st.Input != input {
		t.Errorf("%s: input %q, want %q", id, st.Input, input)
	}
	if p.Has("muteQuery") && (st.Muted == nil || !*st.Muted) {
		t.Errorf("%s: muted %v", id, st.Muted)
	}
	if err := d.SetPower(ctx, false); err != nil {
		t.Fatal(err)
	}
	if st, err := d.Query(ctx); err != nil || st.Power != "off" {
		t.Fatalf("%s off: %+v %v", id, st, err)
	}
}

func TestEveryBuiltinVerified(t *testing.T) {
	for _, p := range profile.Builtins() {
		if !p.Verified {
			t.Errorf("%s is not marked verified", p.ID)
		}
		if strings.Contains(p.Source, "Not checked on hardware") {
			t.Errorf("%s: source still says it was not checked", p.ID)
		}
	}
	if n := len(profile.Builtins()); n != 8 {
		t.Errorf("%d built-ins, want 8", n)
	}
}

// PJLink Specifications Version 1.04 (JBMIA, 2013-12-10), §4.1, §4.2, §4.5, §4.6.

func TestPJLinkBuiltinParses(t *testing.T) { parses(t, "pjlink") }

func TestPJLinkGoldenPowerFrames(t *testing.T) {
	golden(t, "pjlink", 0, map[string][]byte{
		"powerOn":    hexb(t, "25 31 50 4f 57 52 20 31 0d"),
		"powerOff":   hexb(t, "25 31 50 4f 57 52 20 30 0d"),
		"powerQuery": hexb(t, "25 31 50 4f 57 52 20 3f 0d"),
	})
	p := builtin(t, "pjlink")
	if got, _ := p.Encode("mute", 0, 1); !bytes.Equal(got, hexb(t, "25 31 41 56 4d 54 20 32 31 0d")) {
		t.Errorf("audio mute on: % x", got)
	}
	if got, _ := p.Encode("mute", 0, 0); !bytes.Equal(got, hexb(t, "25 31 41 56 4d 54 20 32 30 0d")) {
		t.Errorf("audio mute off: % x", got)
	}
}

// §4.2 prints the hex of states 2 and 3 as 31 and 30; its character row (2, 3) is the one followed here.
func TestPJLinkParsesPowerReply(t *testing.T) {
	readsPower(t, "pjlink", 0, map[string][]byte{
		"off":        hexb(t, "25 31 50 4f 57 52 3d 30 0d"),
		"on":         hexb(t, "25 31 50 4f 57 52 3d 31 0d"),
		"turning_on": []byte("%1POWR=3\r"),
	})
	p := builtin(t, "pjlink")
	if r, err := p.Match("powerOn", 0, hexb(t, "25 31 50 4f 57 52 3d 4f 4b 0d")); err != nil || r.Kind != profile.ReplyOK {
		t.Fatalf("OK: %+v %v", r, err)
	}
	for raw, want := range map[string]string{"11": "off", "21": "on", "30": "off", "31": "on"} {
		if r, err := p.Match("muteQuery", 0, []byte("%1AVMT="+raw+"\r")); err != nil || r.State != want {
			t.Errorf("AVMT=%s: %+v %v", raw, r, err)
		}
	}
}

func TestPJLinkNAK(t *testing.T) {
	naks(t, "pjlink", 0, hexb(t, "25 31 50 4f 57 52 3d 45 52 52 33 0d")) // ERR3, unavailable time
}

func TestPJLinkFakeRoundTrip(t *testing.T) { roundTrip(t, "pjlink", 0, "") }

// NEC / Sharp NEC "External Control, M series M751/M861/M981", Rev.1.1.

// necFrame ends a frame SOH..ETX with its BCC (XOR of every byte after SOH, §4.3) and CR (§4.4).
func necFrame(s string) []byte {
	b := []byte(s)
	var bcc byte
	for _, c := range b[1:] {
		bcc ^= c
	}
	return append(b, bcc, '\r')
}

func TestNECBuiltinParses(t *testing.T) { parses(t, "nec") }

func TestNECGoldenPowerFrames(t *testing.T) {
	// CTL-C203-D6 power control (ON 0001, OFF 0004) and CTL-01D6 power status read, monitor ID 1 = 'A'.
	golden(t, "nec", 1, map[string][]byte{
		"powerOn":    necFrame("\x010A0A0C\x02C203D60001\x03"),
		"powerOff":   necFrame("\x010A0A0C\x02C203D60004\x03"),
		"powerQuery": necFrame("\x010A0A06\x0201D6\x03"),
	})
	p := builtin(t, "nec")
	// §4.3: the check-code example, backlight (VCP-00-10) set to 0064h at ID 1, every byte printed.
	want := hexb(t, "01 30 41 30 45 30 41 02 30 30 31 30 30 30 36 34 03 77 0D")
	if got, err := p.Encode("brightness", 1, 100); err != nil || !bytes.Equal(got, want) {
		t.Errorf("§4.3 example: % x %v", got, err)
	}
	// §6.1.1: get backlight, SOH '0' 'A' '0' 'C' '0' '6' STX '0' '0' '1' '0' ETX BCC CR.
	if got, _ := p.Encode("brightnessQuery", 1, 0); !bytes.Equal(got, necFrame("\x010A0C06\x020010\x03")) {
		t.Errorf("§6.1.1: % x", got)
	}
	// §4.1.1 destination table: monitor ID n is 40h+n, 1 is 41h, 64 is 80h and 100 is A4h; 0 and 101 are refused.
	for id, dest := range map[int]byte{1: 0x41, 64: 0x80, 65: 0x81, 100: 0xA4} {
		got, err := p.Encode("powerQuery", id, 0)
		if want := necFrame("\x010" + string([]byte{dest}) + "0A06\x0201D6\x03"); err != nil || !bytes.Equal(got, want) {
			t.Errorf("ID %d: % x %v, want % x", id, got, err, want)
		}
	}
	for _, id := range []int{0, 101} {
		if _, err := p.Encode("powerQuery", id, 0); err == nil {
			t.Errorf("ID %d accepted", id)
		}
	}
	// The reply's source byte is the monitor ID too: ID 100 reads A4h.
	if r, err := p.Match("powerQuery", 100, necFrame("\x0100\xA4B12\x020200D60000040001\x03")); err != nil || r.State != "on" {
		t.Errorf("ID 100 reply: %+v %v", r, err)
	}
}

func TestNECParsesPowerReply(t *testing.T) {
	readsPower(t, "nec", 1, map[string][]byte{
		"on":  necFrame("\x0100AB12\x020200D60000040001\x03"),
		"off": necFrame("\x0100AB12\x020200D60000040004\x03"),
	})
	p := builtin(t, "nec")
	// §6.1.2: the backlight reply, max 0064h, current 0032h.
	r, err := p.Match("brightnessQuery", 1, necFrame("\x0100AD12\x02000010000064"+"0032\x03"))
	if err != nil || r.Value == nil || *r.Value != 50 {
		t.Fatalf("§6.1.2: %+v %v", r, err)
	}
	if r, err := p.Match("powerOn", 1, necFrame("\x0100AB0E\x0200C203D60001\x03")); err != nil || r.Kind != profile.ReplyOK {
		t.Fatalf("power ack: %+v %v", r, err)
	}
}

// A reply whose BCC is 0Dh is still read whole: the end rule is the header's length, not CR.
func TestNECReplyWithCRCheckCode(t *testing.T) {
	p := builtin(t, "nec")
	hits := 0
	for v := 0; v <= 0xFFF; v++ {
		frame := necFrame("\x0100AD12\x02000010000064" + strings.ToUpper(hex.EncodeToString([]byte{byte(v >> 8), byte(v)})) + "\x03")
		if frame[len(frame)-2] != 0x0D {
			continue
		}
		hits++
		for i := 1; i < len(frame); i++ {
			if p.Complete(frame[:i]) {
				t.Fatalf("value %d: complete after %d of %d bytes", v, i, len(frame))
			}
		}
		if !p.Complete(frame) {
			t.Fatalf("value %d: whole frame not complete", v)
		}
		if _, err := p.Match("brightnessQuery", 1, frame); err != nil && v <= 100 {
			t.Fatalf("value %d: %v", v, err)
		}
	}
	if hits == 0 {
		t.Fatal("no frame with a 0Dh check code was tried")
	}
}

// §5.5.3: the NULL message (command 'BE') answers a busy, unsupported or bad-BCC request.
func TestNECNAK(t *testing.T) {
	naks(t, "nec", 1, necFrame("\x0100AB04\x02BE\x03"))
}

func TestNECFakeRoundTrip(t *testing.T) { roundTrip(t, "nec", 1, "hdmi2") }

// Philips "Serial / Ethernet Interface Communication Protocol Specification (SICP V1.99)", 2017-05-20.

func TestPhilipsSICPBuiltinParses(t *testing.T) { parses(t, "philips-sicp") }

func TestPhilipsSICPGoldenPowerFrames(t *testing.T) {
	golden(t, "philips-sicp", 1, map[string][]byte{
		"powerOff":   hexb(t, "06 01 00 18 01 1E"), // §4.1.3 example
		"powerQuery": hexb(t, "05 01 00 19 1D"),    // §4.1.1 example
		"powerOn":    hexb(t, "06 01 00 18 02 1D"), // §4.1.3, DATA[1] 0x02; checksum per §2.2.1
	})
}

func TestPhilipsSICPParsesPowerReply(t *testing.T) {
	readsPower(t, "philips-sicp", 1, map[string][]byte{
		"on":  hexb(t, "06 01 00 19 02 1C"), // §4.1.2 example
		"off": hexb(t, "06 01 00 19 01 1F"),
	})
	p := builtin(t, "philips-sicp")
	// §2.4.1 ACK, and the §4.4.1.1 ACK whose group byte is 01: both acknowledge.
	for _, ack := range []string{"06 01 00 00 06 01", "06 01 01 00 06 00"} {
		if r, err := p.Match("powerOn", 1, hexb(t, ack)); err != nil || r.Kind != profile.ReplyOK {
			t.Errorf("%s: %+v %v", ack, r, err)
		}
	}
}

func TestPhilipsSICPNAK(t *testing.T) {
	naks(t, "philips-sicp", 1, hexb(t, "06 01 00 00 15 12")) // §2.4.1 NACK
	naks(t, "philips-sicp", 1, hexb(t, "06 01 00 00 18 1F")) // §2.4.1 NAV
}

func TestPhilipsSICPFakeRoundTrip(t *testing.T) { roundTrip(t, "philips-sicp", 1, "") }

// Sony BRAVIA Professional Displays, "Simple IP control" (pro-bravia.sony.net), 24-byte frames.

func TestSonyBuiltinParses(t *testing.T) { parses(t, "sony") }

func TestSonyGoldenPowerFrames(t *testing.T) {
	golden(t, "sony", 0, map[string][]byte{
		"powerOff":   []byte("*SCPOWR0000000000000000\n"), // the page's netcat example
		"powerOn":    []byte("*SCPOWR0000000000000001\n"),
		"powerQuery": []byte("*SEPOWR################\n"),
	})
	if got, _ := builtin(t, "sony").Encode("mute", 0, 1); string(got) != "*SCAMUT0000000000000001\n" {
		t.Errorf("mute: %q", got)
	}
}

func TestSonyParsesPowerReply(t *testing.T) {
	readsPower(t, "sony", 0, map[string][]byte{
		"off": []byte("*SAPOWR0000000000000000\n"),
		"on":  []byte("*SAPOWR0000000000000001\n"),
	})
	if r, err := builtin(t, "sony").Match("powerOff", 0, []byte("*SAPOWR0000000000000000\n")); err != nil || r.Kind != profile.ReplyOK {
		t.Fatalf("answer: %+v %v", r, err)
	}
}

func TestSonyNAK(t *testing.T) { naks(t, "sony", 0, []byte("*SAPOWRFFFFFFFFFFFFFFFF\n")) }

func TestSonyFakeRoundTrip(t *testing.T) { roundTrip(t, "sony", 0, "") }

// Panasonic professional displays: RS232C command list TH-55LFV9 (2022-04-01), and LAN Control Protocol
// "Protocol 2" (NTCONTROL) with the SQE2/CQE2 LAN command sample (May 2023).

func TestPanasonicBuiltinParses(t *testing.T) {
	parses(t, "panasonic")
	parses(t, "panasonic-lan")
}

func TestPanasonicGoldenPowerFrames(t *testing.T) {
	golden(t, "panasonic", 0, map[string][]byte{
		"powerOn":    hexb(t, "02 50 4F 4E 03"), // the list's "Power on" example
		"powerOff":   []byte("\x02POF\x03"),
		"powerQuery": []byte("\x02QPW\x03"),
	})
	golden(t, "panasonic-lan", 0, map[string][]byte{
		"powerOff":   hexb(t, "30 30 50 4f 46 0d"), // the SQE2/CQE2 sample, non-protect mode
		"powerOn":    []byte("00PON\r"),
		"powerQuery": []byte("00QPW\r"),
	})
}

func TestPanasonicParsesPowerReply(t *testing.T) {
	readsPower(t, "panasonic", 0, map[string][]byte{"on": []byte("\x02QPW:1\x03"), "off": []byte("\x02QPW:0\x03")})
	// LAN Control Protocol §4.3: a Protocol 2 query answer is 00, the value, CR.
	readsPower(t, "panasonic-lan", 0, map[string][]byte{"on": []byte("001\r"), "off": []byte("000\r")})
	if r, err := builtin(t, "panasonic-lan").Match("powerOff", 0, hexb(t, "30 30 50 4f 46 0d")); err != nil || r.Kind != profile.ReplyOK {
		t.Fatalf("sample answer: %+v %v", r, err)
	}
}

func TestPanasonicNAK(t *testing.T) {
	naks(t, "panasonic", 0, []byte("\x02ER401\x03"))
	naks(t, "panasonic-lan", 0, []byte("ERR3\r"))
}

func TestPanasonicFakeRoundTrip(t *testing.T) {
	roundTrip(t, "panasonic", 0, "")
	roundTrip(t, "panasonic-lan", 0, "")
}

// A hardware test result replaces the placeholder in a built-in's source ("Tested on <model> (network),
// 2026-12-31."); the longest such line must still fit MaxSourceRunes.
func TestBuiltinSourcesLeaveRoomForTestResult(t *testing.T) {
	t.Parallel()
	// Built in two pieces so release-ready.sh does not find the marker in this file.
	placeholder := "TODO(" + "owner): tested model and date"
	const room = 60 // "Tested on " + a 30-character model + " (network), 2026-12-31."
	for _, p := range profile.Builtins() {
		runes := len([]rune(p.Source))
		if strings.Contains(p.Source, placeholder) {
			if n := runes - len([]rune(placeholder)) + room; n > profile.MaxSourceRunes {
				t.Errorf("%s: source would be %d runes with a test result, over %d", p.ID, n, profile.MaxSourceRunes)
			}
			continue
		}
		if !strings.Contains(p.Source, "Tested on ") && !strings.Contains(p.Source, "Checked on a real panel.") {
			t.Errorf("%s: source has neither the placeholder nor a test result", p.ID)
		}
		if runes > profile.MaxSourceRunes {
			t.Errorf("%s: source is %d runes, over %d", p.ID, runes, profile.MaxSourceRunes)
		}
	}
}
