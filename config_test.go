// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"errors"
	"net"
	"strings"
	"syscall"
	"testing"

	"withmestra.com/panels/profile"
)

func TestValidHostAcceptsPrivateOnly(t *testing.T) {
	t.Parallel()
	for _, h := range []string{"10.0.0.5:1515", "172.31.0.1:1515", "[fd00::1]:1515"} {
		if err := ValidHost(h); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
	for h, rule := range map[string]string{
		"[fe80::1]:1515":            "private",
		"169.254.1.1:1515":          "private", // link-local is refused
		"169.254.169.254:1515":      "private",
		"[fe80::1%eth0]:1515":       "zone",
		"[::ffff:127.0.0.1]:1515":   "private",
		"[::ffff:192.168.1.5]:1515": "canonical",
		"0x0a000005:1515":           "literal IP",
		"012.0.0.5:1515":            "literal IP",
		"167772165:1515":            "literal IP",
	} {
		err := ValidHost(h)
		if err == nil {
			t.Errorf("%s: accepted", h)
		} else if !strings.Contains(err.Error(), rule) {
			t.Errorf("%s: %q does not name rule %q", h, err, rule)
		}
	}
}

// Config.Profile is already resolved: an empty one, or one that does not fit the transport, is ErrBadConfig.
func TestConfigRefusesWhatDoesNotFitItsProfile(t *testing.T) {
	t.Parallel()
	mdc, _ := profile.Builtin("samsung-mdc")
	lg, _ := profile.Builtin("lg")
	cases := map[string]Config{
		"no profile":          {Transport: "lan", Host: "192.168.64.1:1515"},
		"no transport":        {Host: "192.168.64.1:1515", Profile: mdc},
		"set ID out of range": {Transport: "lan", Host: "192.168.64.1:1515", SetID: 100000, Profile: mdc},
		"host on serial":      {Transport: "serial", Port: "COM1", Baud: 9600, Host: "192.168.64.1:1515", Profile: mdc},
		"port on lan":         {Transport: "lan", Port: "COM1", Host: "192.168.64.1:1515", Profile: mdc},
		"baud on lan":         {Transport: "lan", Baud: 9600, Host: "192.168.64.1:1515", Profile: mdc},
		"wrong control port":  {Transport: "lan", Host: "192.168.64.1:80", Profile: mdc},
		"unknown baud":        {Transport: "serial", Port: "COM1", Baud: 1, Profile: lg},
		"bad COM name":        {Transport: "serial", Port: "COM0", Baud: 9600, Profile: lg},
	}
	for name, cfg := range cases {
		if err := cfg.valid(nil); !errors.Is(err, ErrBadConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// WithAnyHost skips the local-subnet check only: 10.9.9.9 is off the test machine's subnet, so it is refused
// without the option and dialled with it. A host that is not a private literal is refused either way.
func TestOpenAnyHostSkipsLocalNet(t *testing.T) {
	var dialled []string
	stubDial(t, func(_ context.Context, addr string) (net.Conn, error) {
		dialled = append(dialled, addr)
		return nil, errors.New("stop")
	})
	cfg := lanCfg("10.9.9.9:1515")
	if _, _, err := Open(context.Background(), cfg, noSleep); !errors.Is(err, ErrNotLocal) {
		t.Fatalf("without the option: %v, want ErrNotLocal", err)
	}
	d, c, err := Open(context.Background(), cfg, noSleep, WithAnyHost())
	if err != nil {
		t.Fatalf("with the option: %v", err)
	}
	defer c.Close()
	if len(dialled) != 0 {
		t.Fatal("dialled at Open")
	}
	if err := d.SetPower(context.Background(), true); !errors.Is(err, ErrTimeout) {
		t.Fatalf("got %v", err)
	}
	// The driver makes the profile's tries and each one dials afresh, so every dial is the same literal host.
	tries := cfg.Profile.Timing.Tries
	if len(dialled) != tries {
		t.Fatalf("%d dials, want one per try (%d)", len(dialled), tries)
	}
	for _, a := range dialled {
		if a != "10.9.9.9:1515" {
			t.Fatalf("dialled %v", dialled)
		}
	}
	for _, host := range []string{"8.8.8.8:1515", "127.0.0.1:1515", "panel.lan:1515"} {
		if _, _, err := Open(context.Background(), lanCfg(host), noSleep, WithAnyHost()); !errors.Is(err, ErrBadConfig) {
			t.Errorf("%s with the option: %v, want ErrBadConfig", host, err)
		}
	}
}

// The WithDialControl func runs once per dial of the real dialer; it refuses here so nothing leaves the machine.
func TestDialControlIsUsed(t *testing.T) {
	var calls []string
	control := func(network, address string, _ syscall.RawConn) error {
		calls = append(calls, network+" "+address)
		return errors.New("refused by the test")
	}
	cfg := lanCfg("192.168.64.1:1515")
	d, c, err := Open(context.Background(), cfg, noSleep, WithDialControl(control))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if len(calls) != 0 {
		t.Fatal("called at Open")
	}
	if err := d.SetPower(context.Background(), true); !errors.Is(err, ErrTimeout) {
		t.Fatalf("got %v", err)
	}
	// The driver makes the profile's tries; each failed dial calls control exactly once.
	tries := cfg.Profile.Timing.Tries
	if len(calls) != tries {
		t.Fatalf("%d control calls, want one per try (%d): %v", len(calls), tries, calls)
	}
	for _, c := range calls {
		if c != "tcp4 192.168.64.1:1515" {
			t.Fatalf("control call %q", c)
		}
	}
}
