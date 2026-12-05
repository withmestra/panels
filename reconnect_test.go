// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"net"
	"os"
	"testing"
)

// panasonicPeer serves one Protocol 2 connection per dial: the greeting, then the answers in order, all on the
// first connection when the client keeps it, or one answer per connection when it reconnects per command.
func panasonicPeer(t *testing.T, perConn bool, answers ...string) (dials *int) {
	t.Helper()
	dials = new(int)
	next := 0
	stubDial(t, func(context.Context, string) (net.Conn, error) {
		*dials++
		out := []byte("NTCONTROL 0\r")
		switch {
		case perConn && next < len(answers):
			out = append(out, answers[next]...)
			next++
		case !perConn && *dials == 1:
			for _, a := range answers {
				out = append(out, a...)
			}
		}
		return &stubConn{read: func(b []byte) (int, error) {
			if len(out) == 0 {
				return 0, os.ErrDeadlineExceeded
			}
			b[0], out = out[0], out[1:]
			return 1, nil
		}}, nil
	})
	return dials
}

func panasonicLAN() Config {
	return Config{Transport: "lan", Host: "192.168.64.1:1024", Profile: mustBuiltin("panasonic-lan")}
}

// Panasonic "LAN Control Protocol", FAQ Q-4: some series disconnect after each answer, and for the rest "it is
// fine to connect each time you want to send a command". The built-in reconnects per command.
func TestPanasonicLANReconnectsPerCommand(t *testing.T) {
	dials := panasonicPeer(t, true, "00POF\r", "00AMT\r")
	d, c, err := Open(context.Background(), panasonicLAN(), noSleep)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := d.SetPower(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := d.SetMute(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if *dials != 2 {
		t.Fatalf("%d dials, want 2", *dials)
	}
}

// Off (the default), one connection serves every command of a check.
func TestLANKeepsConnectionByDefault(t *testing.T) {
	dials := panasonicPeer(t, false, "00POF\r", "00AMT\r")
	cfg := panasonicLAN()
	prof := cfg.Profile
	lan := *prof.Transport.LAN // the built-in's LAN is shared: change a copy
	lan.ReconnectPerCommand = false
	prof.Transport.LAN = &lan
	cfg.Profile = prof
	d, c, err := Open(context.Background(), cfg, noSleep)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := d.SetPower(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := d.SetMute(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if *dials != 1 {
		t.Fatalf("%d dials, want 1", *dials)
	}
}
