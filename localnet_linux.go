// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels

import (
	"encoding/binary"
	"net"
	"net/netip"
	"syscall"
)

// systemLocalNet on Linux: every interface that is up and running, with its addresses and their prefixes (the kernel's
// address list, as net.Interfaces reads it), and every default route's gateway. Both come over netlink from this
// process: no program is run, and nothing is read from /proc.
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
	rib, err := syscall.NetlinkRIB(syscall.RTM_GETROUTE, syscall.AF_UNSPEC)
	if err != nil {
		return LocalNet{}, err
	}
	msgs, err := syscall.ParseNetlinkMessage(rib)
	if err != nil {
		return LocalNet{}, err
	}
	if out.Gateways, err = routeGateways(msgs); err != nil {
		return LocalNet{}, err
	}
	return out, nil
}

// rtaTable and rtaMultipath are RTA_TABLE and RTA_MULTIPATH: the syscall package has no names for them.
const (
	rtaTable     = 15
	rtaMultipath = 9
)

// routeGateways is the gateway of every default route in a route dump: v4 and v6, on every interface, and each hop of a
// multipath route. A route that is not a default one, the local table and a default route with no gateway name none.
// More gateways is the safe side: a listed address is one a panel may not be dialled at.
func routeGateways(msgs []syscall.NetlinkMessage) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, m := range msgs {
		if m.Header.Type != syscall.RTM_NEWROUTE || len(m.Data) < syscall.SizeofRtMsg {
			continue
		}
		// rtmsg: family, dst_len, src_len, tos, table, protocol, scope, type, then 4 bytes of flags.
		if m.Data[1] != 0 || m.Data[7] != syscall.RTN_UNICAST {
			continue
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(&m)
		if err != nil {
			return nil, err
		}
		table := uint32(m.Data[4])
		var gws []netip.Addr
		for _, a := range attrs {
			switch a.Attr.Type {
			case rtaTable:
				if len(a.Value) >= 4 {
					table = binary.NativeEndian.Uint32(a.Value)
				}
			case syscall.RTA_GATEWAY:
				if ip, ok := netip.AddrFromSlice(a.Value); ok {
					gws = append(gws, ip.Unmap())
				}
			case rtaMultipath:
				gws = append(gws, multipathGateways(a.Value)...)
			}
		}
		if table != syscall.RT_TABLE_LOCAL {
			out = append(out, gws...)
		}
	}
	return out, nil
}

// multipathGateways reads the gateway of each next hop in an RTA_MULTIPATH value: an rtnexthop (8 bytes: length, flags,
// hops, interface) then its own attributes.
func multipathGateways(b []byte) []netip.Addr {
	var out []netip.Addr
	for len(b) >= 8 {
		n := int(binary.NativeEndian.Uint16(b))
		if n < 8 || n > len(b) {
			break
		}
		for attrs := b[8:n]; len(attrs) >= 4; {
			l := int(binary.NativeEndian.Uint16(attrs))
			if l < 4 || l > len(attrs) {
				break
			}
			if binary.NativeEndian.Uint16(attrs[2:]) == syscall.RTA_GATEWAY {
				if ip, ok := netip.AddrFromSlice(attrs[4:l]); ok {
					out = append(out, ip.Unmap())
				}
			}
			next := (l + 3) &^ 3
			if next > len(attrs) {
				break
			}
			attrs = attrs[next:]
		}
		next := (n + 3) &^ 3
		if next > len(b) {
			break
		}
		b = b[next:]
	}
	return out
}
