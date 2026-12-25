// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"
)

// testNet is the host every test in this package runs on: 192.168.64.10/24 with its gateway at .254, so the
// panels the tests use (192.168.64.1) are on its subnet.
var testNet = LocalNet{
	Prefixes: []netip.Prefix{netip.MustParsePrefix("192.168.64.10/24"), netip.MustParsePrefix("127.0.0.1/8")},
	Own:      []netip.Addr{netip.MustParseAddr("192.168.64.10"), netip.MustParseAddr("127.0.0.1")},
	Gateways: []netip.Addr{netip.MustParseAddr("192.168.64.254")},
}

func TestMain(m *testing.M) {
	localNet = func() (LocalNet, error) { return testNet, nil }
	os.Exit(m.Run())
}

// stubNet replaces package state (localNet), so tests that use it run serially, never with t.Parallel.
func stubNet(t *testing.T, f func() (LocalNet, error)) {
	t.Helper()
	old := localNet
	localNet = f
	t.Cleanup(func() { localNet = old })
}

// The exported reader answers with well-formed addresses (what each platform's own test checks in more depth) and
// can be handed to WithLocalNet as it is.
func TestSystemLocalNetIsWellFormed(t *testing.T) {
	t.Parallel()
	var _ func() (LocalNet, error) = SystemLocalNet
	n, err := SystemLocalNet()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range append(append([]netip.Addr(nil), n.Own...), n.Gateways...) {
		if !a.IsValid() || a.Is4In6() {
			t.Errorf("bad address %v", a)
		}
	}
	for _, p := range n.Prefixes {
		if !p.IsValid() {
			t.Errorf("bad prefix %v", p)
		}
	}
}

func TestOnLocalNet(t *testing.T) {
	for addr, ok := range map[string]bool{
		"192.168.64.1":   true,
		"192.168.64.200": true,
		"192.168.65.1":   false, // another subnet
		"10.0.0.5":       false,
		"192.168.64.10":  false, // the host itself
		"192.168.64.254": false, // the gateway
		"192.168.64.0":   false, // the network address
		"192.168.64.255": false, // broadcast
		"127.0.0.1":      false,
		"169.254.10.10":  false,
		"224.0.0.1":      false,
	} {
		if err := onLocalNet(netip.MustParseAddr(addr), nil); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
	stubNet(t, func() (LocalNet, error) { return LocalNet{}, errors.New("no interfaces") })
	if onLocalNet(netip.MustParseAddr("192.168.64.1"), nil) == nil {
		t.Error("allowed with the network unreadable")
	}
}

// Probes through Open: nothing is dialled for any of these.
func TestOpenRefusesWhatIsNotAPanel(t *testing.T) {
	stubDial(t, func(context.Context, string) (net.Conn, error) { t.Fatal("dialled"); return nil, nil })
	docker := testProfile(t, "mdc.json")
	docker.ID = "lobby"
	docker.Transport.LAN.Port = 2375
	cases := map[string]struct {
		cfg  Config
		want error
	}{
		"a Docker API port":  {Config{Transport: "lan", Host: "192.168.64.1:2375", SetID: 1, Profile: docker}, ErrBadConfig},
		"off the subnet":     {lanCfg("192.168.65.7:1515"), ErrNotLocal},
		"the gateway":        {lanCfg("192.168.64.254:1515"), ErrNotLocal},
		"the host itself":    {lanCfg("192.168.64.10:1515"), ErrNotLocal},
		"a name, not an IP":  {lanCfg("panel.lan:1515"), ErrBadConfig},
		"a rebinding name":   {lanCfg("192.168.64.1.nip.io:1515"), ErrBadConfig},
		"IPv4 link-local":    {lanCfg("169.254.169.254:1515"), ErrBadConfig},
		"10.0.0.5:2375 body": {Config{Transport: "lan", Host: "10.0.0.5:2375", SetID: 1, Profile: docker}, ErrBadConfig},
	}
	for name, c := range cases {
		_, _, err := Open(context.Background(), c.cfg, noSleep)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// An extra port approved by the caller (WithExtraPorts) is allowed only when the option is passed.
func TestApprovedExtraPortOnlyWithItsList(t *testing.T) {
	p := testProfile(t, "mdc.json")
	p.ID = "lobby"
	p.Transport.LAN.Port = 4999
	cfg := Config{Transport: "lan", Host: "192.168.64.1:4999", SetID: 1, Profile: p}
	if _, _, err := Open(context.Background(), cfg, noSleep); !errors.Is(err, ErrBadConfig) {
		t.Fatalf("an unapproved port opened: %v", err)
	}
	var dialled string
	stubDial(t, func(_ context.Context, addr string) (net.Conn, error) {
		dialled = addr
		a, b := net.Pipe()
		go func() { bufio.NewReader(b).ReadByte(); b.Close() }()
		return a, nil
	})
	d, c, err := Open(context.Background(), cfg, noSleep, WithExtraPorts([]int{4999}))
	if err != nil {
		t.Fatalf("an approved port refused: %v", err)
	}
	defer c.Close()
	_ = d.SetPower(context.Background(), true)
	if dialled != "192.168.64.1:4999" {
		t.Fatalf("dialled %q", dialled)
	}
}

// The network is read again before each dial: a panel the host is no longer next to is not dialled.
func TestNetworkReadAgainBeforeEachDial(t *testing.T) {
	n := 0
	stubDial(t, func(context.Context, string) (net.Conn, error) {
		n++
		a, b := net.Pipe()
		go func() { b.Close() }()
		return a, nil
	})
	p, err := newLANPort(context.Background(), "192.168.64.1:1515", 1515, 50*time.Millisecond, options{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	stubNet(t, func() (LocalNet, error) {
		return LocalNet{Prefixes: []netip.Prefix{netip.MustParsePrefix("10.1.0.2/16")}}, nil
	})
	if _, err := p.Write([]byte{1}); !errors.Is(err, ErrNotLocal) || n != 0 {
		t.Fatalf("err %v after %d dials", err, n)
	}
}
