// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"fmt"
	"net/netip"
)

// LocalNet is this host's own place on the network: the subnets of its interfaces that are up, its own addresses
// and its default gateways.
type LocalNet struct {
	Prefixes []netip.Prefix
	Own      []netip.Addr
	Gateways []netip.Addr
}

// SystemLocalNet reads this machine's own network the way the library does before every LAN dial: the subnets of
// its interfaces that are up, its own addresses (one per prefix) and its default gateways. It reads the system each
// call, so a network that moved is seen. An error means the system refused the read, and the result is then the zero
// LocalNet, which must not be taken as "no network". Every platform has a reader; where the gateway cannot be read
// (iOS and other systems without one) Gateways is empty. It can be passed to WithLocalNet as it is, or wrapped to
// adjust the answer.
func SystemLocalNet() (LocalNet, error) { return systemLocalNet() }

// localNet is how the host's network is read when WithLocalNet is not used; tests replace it. An error refuses
// every LAN panel (fail closed). The Windows reader is in localnet_windows.go.
var localNet = systemLocalNet

// onLocalNet says whether a panel may be dialled at addr: on one of the machine's own subnets, and
// not the machine itself, its gateway, a subnet's network or broadcast address, loopback, link-local or multicast.
// It is read again before every dial, so a network that moved is seen, and the address is always a literal
// (ValidHost), so no name lookup can move it.
func onLocalNet(addr netip.Addr, read func() (LocalNet, error)) error {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsMulticast() || addr.IsUnspecified() ||
		addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() {
		return ErrNotLocal
	}
	if read == nil {
		read = localNet
	}
	n, err := read()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNotLocal, err)
	}
	for _, a := range append(append([]netip.Addr(nil), n.Own...), n.Gateways...) {
		if a.Unmap() == addr {
			return ErrNotLocal
		}
	}
	for _, p := range n.Prefixes {
		p = p.Masked()
		if !p.Contains(addr) || p.Addr().IsLoopback() || p.Addr().IsLinkLocalUnicast() {
			continue
		}
		if addr.Is4() && p.Bits() <= 30 && (addr == p.Addr() || addr == lastAddr(p)) {
			return ErrNotLocal // the subnet's own network or broadcast address
		}
		return nil
	}
	return ErrNotLocal
}

// lastAddr is the highest address in an IPv4 prefix (its broadcast address).
func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Addr().As4()
	host := 32 - p.Bits()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v |= (1 << host) - 1
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}
