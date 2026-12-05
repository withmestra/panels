// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels

import (
	"encoding/binary"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

type rt struct {
	family, dstLen, table, typ byte
	attrs                      [][]byte
}

func attr(typ uint16, val []byte) []byte {
	n := 4 + len(val)
	b := make([]byte, (n+3)&^3)
	binary.NativeEndian.PutUint16(b[0:], uint16(n))
	binary.NativeEndian.PutUint16(b[2:], typ)
	copy(b[4:], val)
	return b
}

func gw(s string) []byte { return attr(syscall.RTA_GATEWAY, netip.MustParseAddr(s).AsSlice()) }

// msg is one RTM_NEWROUTE message as the kernel writes it.
func (r rt) msg() []byte {
	body := []byte{r.family, r.dstLen, 0, 0, r.table, 3, 0, r.typ, 0, 0, 0, 0}
	for _, a := range r.attrs {
		body = append(body, a...)
	}
	h := make([]byte, 16)
	binary.NativeEndian.PutUint32(h[0:], uint32(16+len(body)))
	binary.NativeEndian.PutUint16(h[4:], syscall.RTM_NEWROUTE)
	return append(h, body...)
}

func parseRoutes(t *testing.T, routes ...rt) []syscall.NetlinkMessage {
	t.Helper()
	var all []byte
	for _, r := range routes {
		all = append(all, r.msg()...)
	}
	msgs, err := syscall.ParseNetlinkMessage(all)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

// Every default route's gateway is listed, v4 and v6, on every interface and in a multipath route; a route that
// is not a default one, and the local table, name no gateway. (A missed gateway would make that address dialable.)
func TestRouteGatewaysListsEveryDefaultRoute(t *testing.T) {
	multi := []byte{}
	for _, g := range []string{"10.9.0.1", "10.9.1.1"} {
		nh := binary.NativeEndian.AppendUint16(nil, 0) // length, set below
		nh = append(nh, 0, 0, 0, 0, 0, 0)              // flags, hops, ifindex
		nh = append(nh, gw(g)...)
		binary.NativeEndian.PutUint16(nh, uint16(len(nh)))
		multi = append(multi, nh...)
	}
	got, err := routeGateways(parseRoutes(t,
		rt{family: syscall.AF_INET, table: syscall.RT_TABLE_MAIN, typ: syscall.RTN_UNICAST, attrs: [][]byte{gw("192.168.1.1")}},
		rt{family: syscall.AF_INET, table: syscall.RT_TABLE_MAIN, typ: syscall.RTN_UNICAST, attrs: [][]byte{gw("10.0.0.1")}}, // a second interface
		rt{family: syscall.AF_INET6, table: syscall.RT_TABLE_MAIN, typ: syscall.RTN_UNICAST, attrs: [][]byte{gw("fe80::1")}},
		rt{family: syscall.AF_INET, table: syscall.RT_TABLE_MAIN, typ: syscall.RTN_UNICAST, attrs: [][]byte{attr(syscall.RTA_MULTIPATH, multi)}},
		rt{family: syscall.AF_INET, dstLen: 24, table: syscall.RT_TABLE_MAIN, typ: syscall.RTN_UNICAST, attrs: [][]byte{gw("192.168.1.5")}}, // not a default route
		rt{family: syscall.AF_INET, table: syscall.RT_TABLE_LOCAL, typ: syscall.RTN_UNICAST, attrs: [][]byte{gw("172.16.0.1")}},
		rt{family: syscall.AF_INET, table: syscall.RT_TABLE_MAIN, typ: syscall.RTN_UNICAST}, // on-link default: no gateway
	))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"192.168.1.1", "10.0.0.1", "fe80::1", "10.9.0.1", "10.9.1.1"}
	var have []string
	for _, a := range got {
		have = append(have, a.String())
	}
	slices.Sort(have)
	slices.Sort(want)
	if !slices.Equal(have, want) {
		t.Errorf("gateways %v, want %v", have, want)
	}
}

// A table number in the attribute wins over the byte (tables over 255 only have the attribute).
func TestRouteGatewaysReadsTheTableAttribute(t *testing.T) {
	tbl := attr(15, binary.NativeEndian.AppendUint32(nil, 255)) // RTA_TABLE: local
	got, err := routeGateways(parseRoutes(t,
		rt{family: syscall.AF_INET, table: 252, typ: syscall.RTN_UNICAST, attrs: [][]byte{gw("10.1.1.1"), tbl}}))
	if err != nil || len(got) != 0 {
		t.Errorf("%v %v", got, err)
	}
}

// What the kernel reports on this machine: the interfaces' own addresses and prefixes, and the gateway /proc/net/route
// shows, with no program run.
func TestSystemLocalNetReadsTheKernel(t *testing.T) {
	n, err := systemLocalNet()
	if err != nil {
		t.Fatal(err)
	}
	if len(n.Own) == 0 || len(n.Own) != len(n.Prefixes) {
		t.Fatalf("own %v prefixes %v", n.Own, n.Prefixes)
	}
	b, _ := os.ReadFile("/proc/net/route")
	if b == nil {
		t.Skip("no /proc/net/route")
	}
	routed, ok := procGateway(string(b))
	if !ok {
		t.Skip("no default route here")
	}
	if !slices.Contains(n.Gateways, netip.MustParseAddr(routed)) {
		t.Errorf("gateways %v lack %s (%s)", n.Gateways, routed, strings.TrimSpace(string(b)))
	}
}

// procGateway is the first default route's gateway in the text of /proc/net/route (little-endian hex): the check's own,
// second reading.
func procGateway(text string) (string, bool) {
	for i, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) < 8 || f[1] != "00000000" || f[2] == "00000000" {
			continue
		}
		v, err := strconv.ParseUint(f[2], 16, 32)
		if err != nil {
			continue
		}
		return netip.AddrFrom4([4]byte{byte(v), byte(v >> 8), byte(v >> 16), byte(v >> 24)}).String(), true
	}
	return "", false
}
