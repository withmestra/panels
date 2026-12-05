// SPDX-License-Identifier: Apache-2.0

//go:build !windows && !(darwin && !ios) && (!linux || android)

package panels

import (
	"net"
	"net/netip"
)

// systemLocalNet off other systems (iOS and others; a caller that cannot read the network passes its own with WithLocalNet): the interface subnets and addresses. The
// gateway is not read here.
func systemLocalNet() (LocalNet, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return LocalNet{}, err
	}
	var out LocalNet
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 {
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
	return out, nil
}
