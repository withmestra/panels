// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"errors"
	"testing"

	"withmestra.com/panels/profile"
)

// ntcontrolProfile is a minimal Panasonic Protocol 2 profile for the session tests.
func ntcontrolProfile(t *testing.T) profile.Profile {
	t.Helper()
	p, err := profile.Parse([]byte(`{
  "schema": 1, "id": "ntcontrol-test", "name": "NTCONTROL test", "verified": false, "source": "test",
  "transport": {"lan": {"port": 1024}},
  "session": "ntcontrol",
  "setId": {"min": 0, "max": 0, "enc": "dec"},
  "checksum": {"type": "none"},
  "reply": {"end": {"kind": "terminator", "bytes": "0D"}, "maxBytes": 64},
  "commands": {
    "powerOn":    {"send": "'00PON\\r'", "ok": ["'00PON\\r'"]},
    "powerOff":   {"send": "'00POF\\r'", "ok": ["'00POF\\r'"]},
    "powerQuery": {"send": "'00QPW\\r'", "read": "'00' {v:dec} '\\r'", "map": {"0": "off", "1": "on"}}
  },
  "timing": {"replyMs": 1000, "tries": 3, "gapMs": 2000, "settleS": 90}
}`))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSessionNTControlGreetings(t *testing.T) {
	// Panasonic "Sample of command communication via LAN for SQE2 series/CQE2 series" (May 2023), both modes.
	_, wrote := peer(t, "NTCONTROL 0\r00POF\r")
	p, _ := newLANPort(context.Background(), "192.168.64.1:1024", 1024, 0, options{})
	if err := NewProfileDriver(p, ntcontrolProfile(t), 0, noSleep).SetPower(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	p.Close()
	if wrote.String() != "00POF\r" {
		t.Fatalf("wrote %q", wrote.String())
	}
	dials, wrote := peer(t, "NTCONTROL 1 04563b31\r")
	p, _ = newLANPort(context.Background(), "192.168.64.1:1024", 1024, 0, options{})
	defer p.Close()
	err := NewProfileDriver(p, ntcontrolProfile(t), 0, noSleep).SetPower(context.Background(), false)
	if !errors.Is(err, ErrAuthRequired) || wrote.Len() != 0 || *dials != 1 {
		t.Fatalf("protected mode: err = %v, wrote %q, %d dials", err, wrote.String(), *dials)
	}
}

// TestPJLinkGreetingNoAuth: with "PJLINK 0" (PJLink 1.04 §5.2, 50 4a 4c 49 4e 4b 20 30 0d) the built-in
// profile's first command is written as is, with no password digest in front.
func TestPJLinkGreetingNoAuth(t *testing.T) {
	prof, ok := profile.Builtin("pjlink")
	if !ok {
		t.Fatal("no pjlink built-in")
	}
	_, wrote := peer(t, "PJLINK 0\r%1POWR=OK\r")
	p, _ := newLANPort(context.Background(), "192.168.64.1:4352", 4352, 0, options{})
	defer p.Close()
	if err := NewProfileDriver(p, prof, 0, noSleep).SetPower(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if wrote.String() != "\x25\x31\x50\x4f\x57\x52\x20\x31\x0d" {
		t.Fatalf("wrote %q", wrote.String())
	}
}

// With a password set (PJLink 1.04 §5.1, "PJLINK 1 498e4a67") nothing is written: auth_required.
func TestPJLinkBuiltinAuthRequired(t *testing.T) {
	prof, _ := profile.Builtin("pjlink")
	_, wrote := peer(t, "PJLINK 1 498e4a67\r")
	p, _ := newLANPort(context.Background(), "192.168.64.1:4352", 4352, 0, options{})
	defer p.Close()
	if err := NewProfileDriver(p, prof, 0, noSleep).SetPower(context.Background(), true); !errors.Is(err, ErrAuthRequired) || wrote.Len() != 0 {
		t.Fatalf("err = %v, wrote %q", err, wrote.String())
	}
}

// The Panasonic LAN built-in in protected mode ("NTCONTROL 1 <random>", LAN Control Protocol §3.1) is
// auth_required, and nothing is written.
func TestPanasonicLANBuiltinAuthRequired(t *testing.T) {
	prof, ok := profile.Builtin("panasonic-lan")
	if !ok {
		t.Fatal("no panasonic-lan built-in")
	}
	_, wrote := peer(t, "NTCONTROL 1 04563b31\r")
	p, _ := newLANPort(context.Background(), "192.168.64.1:1024", 1024, 0, options{})
	defer p.Close()
	if err := NewProfileDriver(p, prof, 0, noSleep).SetPower(context.Background(), false); !errors.Is(err, ErrAuthRequired) || wrote.Len() != 0 {
		t.Fatalf("err = %v, wrote %q", err, wrote.String())
	}
}
