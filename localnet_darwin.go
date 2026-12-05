// SPDX-License-Identifier: Apache-2.0

//go:build darwin && !ios

package panels

import (
	"net"
	"net/netip"
	"syscall"

	"golang.org/x/net/route"
)

// systemLocalNet on macOS: every interface that is up and running, with its addresses and their prefixes, and every default
// route's gateway, read from the kernel's routing table in this process: no program is run.
func systemLocalNet() (LocalNet, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return LocalNet{}, err
	}
	var out LocalNet
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagRunning == 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			return LocalNet{}, err
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ones, _ := ipn.Mask.Size()
			ip = ip.Unmap()
			out.Own = append(out.Own, ip)
			out.Prefixes = append(out.Prefixes, netip.PrefixFrom(ip, ones))
		}
	}
	rib, err := route.FetchRIB(syscall.AF_UNSPEC, route.RIBTypeRoute, 0)
	if err != nil {
		return LocalNet{}, err
	}
	if out.Gateways, err = gatewaysFromRIB(rib); err != nil {
		return LocalNet{}, err
	}
	return out, nil
}

// gatewaysFromRIB is the gateway address of every default route in a routing table dump: v4 and v6, on every interface
// (scoped ones too). A route that is not a default one, one with no RTF_GATEWAY and one whose gateway is a link, not an
// address, name none. More gateways is the safe side: a listed address is one a panel may not be dialled at.
func gatewaysFromRIB(rib []byte) ([]netip.Addr, error) {
	msgs, err := route.ParseRIB(route.RIBTypeRoute, rib)
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, m := range msgs {
		rm, ok := m.(*route.RouteMessage)
		if !ok || rm.Flags&syscall.RTF_GATEWAY == 0 || len(rm.Addrs) <= syscall.RTAX_GATEWAY {
			continue
		}
		dst, ok := routeAddr(rm.Addrs[syscall.RTAX_DST])
		if !ok || !dst.IsUnspecified() {
			continue
		}
		if len(rm.Addrs) > syscall.RTAX_NETMASK {
			if mask, ok := routeAddr(rm.Addrs[syscall.RTAX_NETMASK]); ok && !mask.IsUnspecified() {
				continue
			}
		}
		if gw, ok := routeAddr(rm.Addrs[syscall.RTAX_GATEWAY]); ok && !gw.IsUnspecified() {
			out = append(out, gw)
		}
	}
	return out, nil
}

// routeAddr is the IP address of a route message's address slot; false for a link-layer address or an empty slot.
func routeAddr(a route.Addr) (netip.Addr, bool) {
	switch a := a.(type) {
	case *route.Inet4Addr:
		return netip.AddrFrom4(a.IP), true
	case *route.Inet6Addr:
		return netip.AddrFrom16(a.IP).Unmap(), true
	}
	return netip.Addr{}, false
}
