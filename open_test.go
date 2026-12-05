// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"withmestra.com/panels/profile"
)

func mustBuiltin(id string) profile.Profile {
	p, ok := profile.Builtin(id)
	if !ok {
		panic("no built-in " + id)
	}
	return p
}

func lanCfg(host string) Config {
	return Config{Transport: "lan", Host: host, Profile: mustBuiltin("samsung-mdc")}
}

func TestOpenRefusesInvalidWithoutDialling(t *testing.T) {
	dialled := false
	stubDial(t, func(context.Context, string) (net.Conn, error) { dialled = true; return nil, errors.New("x") })
	for _, host := range []string{"8.8.8.8:1515", "127.0.0.1:1515", "192.168.64.1:80", "[::ffff:192.168.1.1]:1515", "printer.local:1515"} {
		d, c, err := Open(context.Background(), lanCfg(host), nil)
		if !errors.Is(err, ErrBadConfig) || d != nil || c != nil {
			t.Fatalf("%s: got %v", host, err)
		}
		_ = c
	}
	if dialled {
		t.Fatal("dialled for an invalid config")
	}
}

func TestOpenLANUsesLiteral(t *testing.T) {
	var got string
	stubDial(t, func(_ context.Context, addr string) (net.Conn, error) {
		got = addr
		return nil, errors.New("stop")
	})
	d, c, err := Open(context.Background(), lanCfg("192.168.64.1:1515"), func(context.Context, time.Duration) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got != "" {
		t.Fatal("dialled at Open")
	}
	if err := d.SetPower(context.Background(), true); !errors.Is(err, ErrTimeout) {
		t.Fatalf("got %v", err)
	}
	if got != "192.168.64.1:1515" {
		t.Fatalf("dialled %q", got)
	}
}

func TestComNumber(t *testing.T) {
	for s, ok := range map[string]bool{"COM1": true, "COM256": true, "COM257": false, "COM0": false, "COM01": false, "COM3x": false, "com3": false, "COM": false} {
		if _, got := comNumber(s); got != ok {
			t.Errorf("%s: got %v", s, got)
		}
	}
}

// A config whose Body differs from the built-in runs the Body: the frames come from the Body's templates.
func TestOpenUsesBodyOverBuiltin(t *testing.T) {
	base, _ := profile.Builtin("samsung-mdc")
	body := base
	body.Commands = map[string]profile.Command{}
	for k, v := range base.Commands {
		body.Commands[k] = v
	}
	pw := body.Commands["powerOn"]
	pw.Send = "AA 11 {id} 01 01 {chk}"
	body.Commands["powerOn"] = pw
	body.Commands["powerOff"] = profile.Command{Send: "AA 11 {id} 01 05 {chk}", OK: base.Commands["powerOff"].OK, NAK: base.Commands["powerOff"].NAK}
	var wrote []byte
	stubDial(t, func(context.Context, string) (net.Conn, error) {
		return &stubConn{write: func(b []byte) (int, error) { wrote = append([]byte(nil), b...); return len(b), nil }, read: func([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }}, nil
	})
	cfg := lanCfg("192.168.64.1:1515")
	cfg.SetID = 1
	cfg.Profile = body
	d, c, err := Open(context.Background(), cfg, func(context.Context, time.Duration) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = d.SetPower(context.Background(), false)
	if want := []byte{0xAA, 0x11, 0x01, 0x01, 0x05, 0x18}; !bytes.Equal(wrote, want) {
		t.Fatalf("wrote % X, want % X (the Body's powerOff, not the built-in's)", wrote, want)
	}
}

// A serial link opens the one COM port the config names, and nothing else.
// It replaces package state (openSerialPort), so it runs serially.
func TestSerialOpensOnlyTheConfiguredPort(t *testing.T) {
	var opened []int
	old := openSerialPort
	openSerialPort = func(n int, _ serialLine, _ string) (Port, error) {
		opened = append(opened, n)
		return nil, ErrUnsupported
	}
	t.Cleanup(func() { openSerialPort = old })
	cfg := Config{Transport: "serial", Port: "COM7", Baud: 9600, SetID: 1, Profile: mustBuiltin("lg")}
	_, _, _ = Open(context.Background(), cfg, noSleep)
	for _, bad := range []string{"COM0", "COM257", `\\.\COM3`, "COM03", "LPT1", "COM3:"} {
		c := cfg
		c.Port = bad
		_, _, _ = Open(context.Background(), c, noSleep)
	}
	if len(opened) != 1 || opened[0] != 7 {
		t.Fatalf("opened %v, want only COM7", opened)
	}
}

// WithLocalNet gives one Open its own view of the network, without touching package state: a panel off that
// network is refused (ErrNotLocal) and one on it is accepted, whatever the default reads.
func TestWithLocalNetIsPerOpen(t *testing.T) {
	t.Parallel()
	other := func() (LocalNet, error) {
		return LocalNet{Prefixes: []netip.Prefix{netip.MustParsePrefix("10.7.0.2/24")}}, nil
	}
	if _, _, err := Open(context.Background(), lanCfg("192.168.64.1:1515"), nil, WithLocalNet(other)); !errors.Is(err, ErrNotLocal) {
		t.Fatalf("off the given network: %v", err)
	}
	_, c, err := Open(context.Background(), lanCfg("10.7.0.9:1515"), nil, WithLocalNet(other))
	if err != nil {
		t.Fatalf("on the given network: %v", err)
	}
	c.Close()
	failing := func() (LocalNet, error) { return LocalNet{}, errors.New("no interfaces") }
	if _, _, err := Open(context.Background(), lanCfg("192.168.64.1:1515"), nil, WithLocalNet(failing)); !errors.Is(err, ErrNotLocal) {
		t.Fatalf("a network that cannot be read: %v", err)
	}
	// A nil reader keeps the default (the test network) rather than panicking later.
	_, c, err = Open(context.Background(), lanCfg("192.168.64.1:1515"), nil, WithLocalNet(nil))
	if err != nil {
		t.Fatalf("nil reader: %v", err)
	}
	c.Close()
}

// The LAN port redials after Open's context has been cancelled: the caller's context only bounded the Open call.
// It replaces package state (dialLAN), so it runs serially.
func TestLANRedialSurvivesCancelledOpenContext(t *testing.T) {
	var dials int
	stubDial(t, func(ctx context.Context, _ string) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err // a dial under a cancelled context fails, as a real one would
		}
		dials++
		a, b := net.Pipe()
		go func() { // the peer drains
			buf := make([]byte, 64)
			for {
				if _, err := b.Read(buf); err != nil {
					return
				}
			}
		}()
		return a, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	_, c, err := Open(ctx, lanCfg("192.168.64.1:1515"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	port := c.(*lanPort)
	if _, err := port.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	cancel()
	port.drop() // the link dropped: the next write must dial again
	if _, err := port.Write([]byte{1}); err != nil {
		t.Fatalf("redial after cancel: %v", err)
	}
	if dials != 2 {
		t.Fatalf("%d dials, want 2", dials)
	}
}
