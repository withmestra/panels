// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"syscall"

	"withmestra.com/panels/profile"
)

// ErrBadConfig is a panel config that cannot be opened: an invalid transport, port, host, set ID or profile. Open and
// OpenDevice return it, wrapped, for every config they refuse as invalid.
var ErrBadConfig = errors.New("panels: bad panel config")

// Config says how to reach one panel and which protocol it speaks.
type Config struct {
	Transport string          // "serial" or "lan"
	Port      string          // serial: "COM1" to "COM256"
	Baud      int             // serial: bits per second
	Host      string          // lan: canonical "ip:port"
	SetID     int             // the panel's set ID
	Profile   profile.Profile // the protocol, already resolved
}

func badConfig(field, why string) error {
	return fmt.Errorf("%w: %s: %s", ErrBadConfig, field, why)
}

// options are what Open's Option values set.
type options struct {
	dialControl func(network, address string, rc syscall.RawConn) error
	extraPorts  []int
	anyHost     bool
	localNet    func() (LocalNet, error) // nil: read the system's network at each dial
	serialState string                   // folder for the adapters' COM numbers; "" keeps them in memory only
}

// Option changes how Open reaches a panel.
type Option func(*options)

// WithDialControl sets the net.Dialer Control function for every LAN dial, for a caller that must bind or route
// the connection itself. The default has none.
func WithDialControl(c func(network, address string, rc syscall.RawConn) error) Option {
	return func(o *options) { o.dialControl = c }
}

// WithExtraPorts allows LAN control ports beyond profile.PanelPorts().
func WithExtraPorts(ports []int) Option {
	return func(o *options) { o.extraPorts = append([]int(nil), ports...) }
}

// WithLocalNet replaces how the host's own network is read, for a caller that cannot read it itself (an Android app is
// refused netlink, so it asks the platform and passes the answer). f is called before every LAN dial, and an error from
// it refuses the panel (ErrNotLocal). A nil f keeps the default, which reads the system's interfaces each time. It
// applies to this Open only.
func WithLocalNet(f func() (LocalNet, error)) Option {
	return func(o *options) { o.localNet = f }
}

// WithSerialState sets the folder where the COM numbers given to USB serial adapters are kept, so an adapter keeps its
// number across restarts. It matters only on Linux, where COMn names are made up by this library; on every other
// platform it does nothing. Without it the numbers last as long as the process.
func WithSerialState(dir string) Option {
	return func(o *options) { o.serialState = dir }
}

// WithAnyHost skips the check that a LAN host is on this machine's own subnet and is not its gateway. The host
// must still be a private literal address. It is for a command-line tool whose user names the panel; a
// long-running service should not use it.
func WithAnyHost() Option { return func(o *options) { o.anyHost = true } }

// valid checks cfg against its profile: the transport, the port or host, and the set ID.
func (c Config) valid(extra []int) error {
	p := c.Profile
	if p.ID == "" {
		return badConfig("profile", "none")
	}
	if err := p.ValidShape(); err != nil {
		return badConfig("profile", err.Error())
	}
	if p.NoControl() {
		return badConfig("profile", "the profile has no panel control")
	}
	if c.SetID < p.SetID.Min || c.SetID > p.SetID.Max {
		return badConfig("setId", "out of range for the profile")
	}
	switch c.Transport {
	case "serial":
		if c.Host != "" {
			return badConfig("host", "not allowed on a serial transport")
		}
		if p.Transport.Serial == nil {
			return badConfig("transport", "the profile has no serial transport")
		}
		if _, ok := comNumber(c.Port); !ok {
			return badConfig("port", fmt.Sprintf("must be COM1 to COM%d", maxCOM))
		}
		if !slices.Contains(p.Transport.Serial.Bauds, c.Baud) {
			return badConfig("baud", "must be one of the profile's speeds")
		}
	case "lan":
		if c.Port != "" {
			return badConfig("port", "not allowed on a lan transport")
		}
		if c.Baud != 0 {
			return badConfig("baud", "not allowed on a lan transport")
		}
		if p.Transport.LAN == nil {
			return badConfig("transport", "the profile has no lan transport")
		}
		if err := ValidHost(c.Host); err != nil {
			return badConfig("host", err.Error())
		}
		ap, _ := netip.ParseAddrPort(c.Host)
		if int(ap.Port()) != p.Transport.LAN.Port {
			return badConfig("host", "port must be the profile's control port")
		}
		if !profile.PortAllowed(p.Transport.LAN.Port, extra) {
			return badConfig("host", "not a known panel control port")
		}
	default:
		return badConfig("transport", "must be serial or lan")
	}
	return nil
}

// ValidHost checks a LAN panel address. Security limit: only a literal private address in canonical "ip:port"
// form is accepted, so a config cannot point at loopback, link-local (metadata services live there), a public
// host, a name, or an address spelled to dodge the check. Open also requires the address to be on the
// machine's own subnet (unless WithAnyHost).
func ValidHost(hostport string) error {
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		return errors.New("must be ip:port")
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return errors.New("must be a literal IP address, not a name")
	}
	if addr.Zone() != "" {
		return errors.New("an address zone is not allowed")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return errors.New("port must be 1..65535")
	}
	addr = addr.Unmap()
	if !addr.IsPrivate() {
		return errors.New("must be a private address")
	}
	if netip.AddrPortFrom(addr, uint16(port)).String() != hostport {
		return errors.New("must be in canonical form")
	}
	return nil
}
