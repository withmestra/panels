// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"errors"
	"net/netip"
	"unsafe"

	"golang.org/x/sys/windows"
)

// systemLocalNet on Windows: every adapter that is up, with its unicast addresses (and their on-link prefix
// lengths) and its gateways, from GetAdaptersAddresses.
func systemLocalNet() (LocalNet, error) {
	const flags = windows.GAA_FLAG_INCLUDE_GATEWAYS | windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	size := uint32(16 << 10)
	var buf []byte
	for i := 0; i < 4; i++ {
		buf = make([]byte, size)
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) || i == 3 {
			return LocalNet{}, err
		}
	}
	var out LocalNet
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		if a.OperStatus != windows.IfOperStatusUp {
			continue
		}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			ip, ok := sockAddr(u.Address)
			if !ok {
				continue
			}
			out.Own = append(out.Own, ip)
			out.Prefixes = append(out.Prefixes, netip.PrefixFrom(ip, int(u.OnLinkPrefixLength)))
		}
		for g := a.FirstGatewayAddress; g != nil; g = g.Next {
			if ip, ok := sockAddr(g.Address); ok {
				out.Gateways = append(out.Gateways, ip)
			}
		}
	}
	return out, nil
}

func sockAddr(s windows.SocketAddress) (netip.Addr, bool) {
	ip, ok := netip.AddrFromSlice(s.IP())
	return ip.Unmap(), ok
}
