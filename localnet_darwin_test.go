// SPDX-License-Identifier: Apache-2.0

//go:build darwin && !ios

package panels

import (
	"net/netip"
	"syscall"
	"testing"

	"golang.org/x/net/route"
)

func v4(a, b, c, d byte) *route.Inet4Addr { return &route.Inet4Addr{IP: [4]byte{a, b, c, d}} }

func routeBytes(t *testing.T, flags int, addrs ...route.Addr) []byte {
	t.Helper()
	m := &route.RouteMessage{Version: syscall.RTM_VERSION, Type: syscall.RTM_GET, Flags: flags, Index: 1, Addrs: addrs}
	b, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Only a default route with a gateway names one: not a host or subnet route, not one with no gateway (a directly
// connected link), and IPv6 as well as IPv4.
func TestDarwinGatewaysFromRIB(t *testing.T) {
	t.Parallel()
	gw6 := &route.Inet6Addr{IP: netip.MustParseAddr("fe80::1").As16()}
	var rib []byte
	rib = append(rib, routeBytes(t, syscall.RTF_UP|syscall.RTF_GATEWAY|syscall.RTF_STATIC,
		v4(0, 0, 0, 0), v4(192, 168, 1, 1), v4(0, 0, 0, 0))...) // the default route
	rib = append(rib, routeBytes(t, syscall.RTF_UP|syscall.RTF_GATEWAY,
		v4(0, 0, 0, 0), v4(10, 0, 0, 254), v4(0, 0, 0, 0))...) // a second default route (another interface)
	rib = append(rib, routeBytes(t, syscall.RTF_UP|syscall.RTF_GATEWAY,
		v4(172, 16, 0, 0), v4(192, 168, 1, 9), v4(255, 255, 0, 0))...) // a subnet route through a router
	rib = append(rib, routeBytes(t, syscall.RTF_UP|syscall.RTF_STATIC,
		v4(0, 0, 0, 0), v4(192, 168, 1, 7), v4(0, 0, 0, 0))...) // no RTF_GATEWAY
	rib = append(rib, routeBytes(t, syscall.RTF_UP|syscall.RTF_GATEWAY,
		&route.Inet6Addr{}, gw6, &route.Inet6Addr{})...) // the IPv6 default route
	rib = append(rib, routeBytes(t, syscall.RTF_UP|syscall.RTF_GATEWAY,
		v4(0, 0, 0, 0), &route.LinkAddr{Index: 4}, v4(0, 0, 0, 0))...) // default with a link as gateway, no address
	got, err := gatewaysFromRIB(rib)
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Addr{netip.MustParseAddr("192.168.1.1"), netip.MustParseAddr("10.0.0.254"), netip.MustParseAddr("fe80::1")}
	if len(got) != len(want) {
		t.Fatalf("gateways %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("gateway %d: %v, want %v", i, got[i], want[i])
		}
	}
	if _, err := gatewaysFromRIB([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9}); err == nil {
		t.Error("a torn RIB parsed")
	}
}

// On a machine with a default route, the real reader names its gateway, and the gateway is refused as a panel address.
func TestDarwinSystemLocalNetHasAGateway(t *testing.T) {
	t.Parallel()
	n, err := systemLocalNet()
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Gateways) == 0 {
		t.Skip("this machine has no default route")
	}
	for _, g := range n.Gateways {
		if !g.IsValid() || g.IsUnspecified() {
			t.Errorf("gateway %v", g)
		}
	}
	if len(n.Prefixes) == 0 || len(n.Own) == 0 {
		t.Errorf("prefixes %v own %v", n.Prefixes, n.Own)
	}
}
