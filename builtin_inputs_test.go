// SPDX-License-Identifier: Apache-2.0

package panels_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"withmestra.com/panels"
	"withmestra.com/panels/profile"
)

// Input set commands added once the controller could drive a write-only input. None of these profiles
// has an input query: each panel's read either does not cover every input it can be on, or is unreliable, and a
// read that matches nothing would fail the whole check.

func inputFrame(t *testing.T, id string, setID int, input string) []byte {
	t.Helper()
	p := builtin(t, id)
	b, err := p.Encode("input", setID, p.Inputs[input])
	if err != nil {
		t.Fatalf("%s %s: %v", id, input, err)
	}
	return b
}

func writeOnly(t *testing.T, id string) {
	t.Helper()
	p := builtin(t, id)
	d := panels.NewProfileDriver(&stubPort{}, p, 1, nil)
	if c := d.Caps(); !c.Input || c.InputRead || p.Has("inputQuery") {
		t.Fatalf("%s caps %+v", id, c)
	}
}

// Sony "Simple IP control", setInput: *SCINPT 0000000 1 (HDMI) 0000 XXXX (1–9999), answer 0×16, error F×16,
// "Not Found" N×16.
func TestSonyInputFrames(t *testing.T) {
	writeOnly(t, "sony")
	for in, want := range map[string]string{
		"hdmi1": "*SCINPT0000000100000001\n",
		"hdmi4": "*SCINPT0000000100000004\n",
	} {
		if got := inputFrame(t, "sony", 0, in); string(got) != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	p := builtin(t, "sony")
	for reply, kind := range map[string]string{
		"*SAINPT0000000000000000\n": profile.ReplyOK,
		"*SAINPTFFFFFFFFFFFFFFFF\n": profile.ReplyNAK,
		"*SAINPTNNNNNNNNNNNNNNNN\n": profile.ReplyNAK,
	} {
		if r, err := p.Match("input", 0, []byte(reply)); err != nil || r.Kind != kind {
			t.Errorf("%q: %+v %v", reply, r, err)
		}
	}
}

// The case the ignore templates are for: the monitor's fireInputChange notify (*SNINPT…) lands between the
// input answer and the mute answer on the same connection, and is skipped.
func TestSonyInputThenMuteSkipsInputNotify(t *testing.T) {
	sp := &seqPort{replies: [][]byte{
		[]byte("*SAINPT0000000000000000\n"),
		[]byte("*SNINPT0000000100000002\n*SAAMUT0000000000000000\n"),
	}}
	d := panels.NewProfileDriver(sp, builtin(t, "sony"), 0, (&recSleeper{}).sleep)
	if err := d.SetInput(context.Background(), "hdmi2"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetMute(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(sp.wrote) != 2 || string(sp.wrote[0]) != "*SCINPT0000000100000002\n" {
		t.Fatalf("wrote %q", sp.wrote)
	}
}

// Panasonic RS232C command list TH-55LFV9: "Changing input HDMI1" is STX I M S : H M 1 ETX, answered IMS; the
// TH-xxCQ1 list has the same HM1/HM2 codes. DisplayPort (DP1) and the rest need other letters, which one numeric
// slot cannot carry, so they are left out.
func TestPanasonicInputFrames(t *testing.T) {
	writeOnly(t, "panasonic")
	writeOnly(t, "panasonic-lan")
	if got := inputFrame(t, "panasonic", 0, "hdmi1"); !bytes.Equal(got, hexb(t, "02 49 4D 53 3A 48 4D 31 03")) {
		t.Errorf("serial hdmi1: % x", got)
	}
	if got := inputFrame(t, "panasonic", 0, "hdmi2"); string(got) != "\x02IMS:HM2\x03" {
		t.Errorf("serial hdmi2: %q", got)
	}
	if got := inputFrame(t, "panasonic-lan", 0, "hdmi1"); string(got) != "00IMS:HM1\r" {
		t.Errorf("lan hdmi1: %q", got)
	}
	if r, err := builtin(t, "panasonic").Match("input", 0, []byte("\x02IMS\x03")); err != nil || r.Kind != profile.ReplyOK {
		t.Errorf("serial answer: %+v %v", r, err)
	}
	if r, err := builtin(t, "panasonic-lan").Match("input", 0, []byte("00IMS\r")); err != nil || r.Kind != profile.ReplyOK {
		t.Errorf("lan answer: %+v %v", r, err)
	}
	for _, id := range []string{"panasonic", "panasonic-lan"} {
		if _, ok := builtin(t, id).Inputs["displayport"]; ok {
			t.Errorf("%s: displayport has no HM code", id)
		}
	}
}

// Philips SICP V1.99 §4.4.1.1, the "Source command examples" at display address 01, every byte printed, and
// their ack 06 01 01 00 06 00.
func TestPhilipsSICPInputFrames(t *testing.T) {
	writeOnly(t, "philips-sicp")
	for in, want := range map[string]string{
		"hdmi1":       "09 01 00 AC 0D 09 01 00 A1",
		"hdmi2":       "09 01 00 AC 06 09 01 00 AA",
		"hdmi3":       "09 01 00 AC 0F 09 01 00 A3",
		"dvi":         "09 01 00 AC 0E 09 01 00 A2",
		"displayport": "09 01 00 AC 0A 09 01 00 A6",
	} {
		if got := inputFrame(t, "philips-sicp", 1, in); !bytes.Equal(got, hexb(t, want)) {
			t.Errorf("%s: % x, want %s", in, got, want)
		}
	}
	if r, err := builtin(t, "philips-sicp").Match("input", 1, hexb(t, "06 01 01 00 06 00")); err != nil || r.Kind != profile.ReplyOK {
		t.Errorf("ack: %+v %v", r, err)
	}
}

// PJLink class 1 INPT names DIGITAL 1–9 but never which connector each is, so it maps no input reliably.
func TestPJLinkHasNoInput(t *testing.T) {
	p := builtin(t, "pjlink")
	if p.Has("input") || len(p.Inputs) != 0 {
		t.Fatal("pjlink has an input")
	}
	err := panels.NewProfileDriver(&stubPort{}, p, 0, nil).SetInput(context.Background(), "hdmi1")
	if !errors.Is(err, panels.ErrUnsupported) {
		t.Fatal(err)
	}
}

func TestInputFakeRoundTrips(t *testing.T) {
	roundTrip(t, "sony", 0, "hdmi3")
	roundTrip(t, "panasonic", 0, "hdmi2")
	roundTrip(t, "panasonic-lan", 0, "hdmi1")
	roundTrip(t, "philips-sicp", 1, "hdmi1")
}
