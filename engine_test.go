// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"withmestra.com/panels/profile"
)

// testProfile reads a profile fixture.
func testProfile(t *testing.T, name string) profile.Profile {
	t.Helper()
	b, err := os.ReadFile("profile/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	p, err := profile.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// pjlinkProfile is a minimal PJLink-shaped profile for the session tests.
func pjlinkProfile(t *testing.T) profile.Profile {
	t.Helper()
	p, err := profile.Parse([]byte(`{
  "schema": 1, "id": "pjlink-test", "name": "PJLink test", "verified": false, "source": "test",
  "transport": {"lan": {"port": 4352}},
  "session": "pjlink",
  "setId": {"min": 0, "max": 0, "enc": "dec"},
  "checksum": {"type": "none"},
  "reply": {"end": {"kind": "terminator", "bytes": "0D"}, "maxBytes": 64},
  "nak": ["'%1POWR=ERR' {v:dec} '\\r'"],
  "commands": {
    "powerOn":    {"send": "'%1POWR 1\\r'", "ok": ["'%1POWR=OK\\r'"]},
    "powerOff":   {"send": "'%1POWR 0\\r'", "ok": ["'%1POWR=OK\\r'"]},
    "powerQuery": {"send": "'%1POWR ?\\r'", "read": "'%1POWR=' {v:dec} '\\r'", "map": {"0": "off", "1": "on"}}
  },
  "timing": {"replyMs": 1000, "tries": 3, "gapMs": 2000, "settleS": 90}
}`))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// peer is a LAN peer that sends script on connect and records what it is sent.
func peer(t *testing.T, script string) (dials *int, wrote *strings.Builder) {
	t.Helper()
	dials, wrote = new(int), &strings.Builder{}
	stubDial(t, func(context.Context, string) (net.Conn, error) {
		*dials++
		out := []byte(script)
		return &stubConn{
			read: func(b []byte) (int, error) {
				if len(out) == 0 {
					return 0, os.ErrDeadlineExceeded
				}
				b[0] = out[0]
				out = out[1:]
				return 1, nil
			},
			write: func(b []byte) (int, error) { wrote.Write(b); return len(b), nil },
		}, nil
	})
	return dials, wrote
}

func noSleep(context.Context, time.Duration) error { return nil }

func TestSessionPJLinkAuthRefused(t *testing.T) {
	dials, wrote := peer(t, "PJLINK 1 498e4a67\r")
	p, err := newLANPort(context.Background(), "192.168.64.1:4352", 4352, 0, options{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	err = NewProfileDriver(p, pjlinkProfile(t), 0, noSleep).SetPower(context.Background(), true)
	if !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("err = %v, want ErrAuthRequired", err)
	}
	if wrote.Len() != 0 {
		t.Fatalf("wrote %q before the greeting was accepted", wrote.String())
	}
	if *dials != 1 {
		t.Fatalf("%d dials: auth_required is not retried", *dials)
	}
}

func TestSessionPJLinkGreetingNoAuth(t *testing.T) {
	_, wrote := peer(t, "PJLINK 0\r%1POWR=OK\r")
	p, _ := newLANPort(context.Background(), "192.168.64.1:4352", 4352, 0, options{})
	defer p.Close()
	if err := NewProfileDriver(p, pjlinkProfile(t), 0, noSleep).SetPower(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if wrote.String() != "%1POWR 1\r" {
		t.Fatalf("wrote %q", wrote.String())
	}
}

func TestSessionPJLinkBadGreeting(t *testing.T) {
	_, wrote := peer(t, "HELLO\r")
	p, _ := newLANPort(context.Background(), "192.168.64.1:4352", 4352, 0, options{})
	defer p.Close()
	err := NewProfileDriver(p, pjlinkProfile(t), 0, noSleep).SetPower(context.Background(), true)
	if !errors.Is(err, ErrBadReply) || wrote.Len() != 0 {
		t.Fatalf("err = %v, wrote %q", err, wrote.String())
	}
}

func TestLANPortRefusesDeniedPort(t *testing.T) {
	stubDial(t, func(context.Context, string) (net.Conn, error) { t.Fatal("dialled"); return nil, nil })
	for _, port := range []int{445, 3389, 9100, 2375} {
		host := "192.168.64.1:" + strconv.Itoa(port)
		if _, err := newLANPort(context.Background(), host, port, 0, options{}); err == nil {
			t.Errorf("port %d accepted", port)
		}
	}
	if _, err := newLANPort(context.Background(), "192.168.64.1:1515", 9761, 0, options{}); err == nil {
		t.Error("host port differing from the profile's accepted")
	}
}

// TestEngineLANFailuresStillNoReply is TestLANFailuresIdenticalThroughDrivers through the engine, with both
// profiles: a refused host, one that never answers the dial and a silent one give exactly ErrTimeout, 3 tries.
func TestEngineLANFailuresStillNoReply(t *testing.T) {
	cases := map[string]func(context.Context, string) (net.Conn, error){
		"refused":      func(context.Context, string) (net.Conn, error) { return nil, errors.New("connection refused") },
		"dial timeout": func(context.Context, string) (net.Conn, error) { return nil, context.DeadlineExceeded },
		"silent": func(context.Context, string) (net.Conn, error) {
			return &stubConn{read: func([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }}, nil
		},
	}
	for _, name := range []string{"mdc.json", "lg.json"} {
		prof := testProfile(t, name)
		port := prof.Transport.LAN.Port
		for cname, dial := range cases {
			n := 0
			stubDial(t, func(ctx context.Context, addr string) (net.Conn, error) {
				n++
				return dial(ctx, addr)
			})
			p, err := newLANPort(context.Background(), "192.168.64.1:"+strconv.Itoa(port), port, time.Second, options{})
			if err != nil {
				t.Fatal(err)
			}
			err = NewProfileDriver(p, prof, 1, noSleep).SetPower(context.Background(), true)
			p.Close()
			if err != ErrTimeout {
				t.Errorf("%s %s: got %v, want exactly ErrTimeout", name, cname, err)
			}
			if n != 3 {
				t.Errorf("%s %s: %d tries, want 3", name, cname, n)
			}
		}
	}
}
