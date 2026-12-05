// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"time"

	"withmestra.com/panels/profile"
)

const (
	lanDialTimeout = 3 * time.Second
	lanIODefault   = 1 * time.Second
)

// lanIOTimeout bounds each write, and each read frame when the profile sets no reply time. A variable so a test
// with a slow machine can raise it.
var lanIOTimeout = lanIODefault

// dialLAN, when set, replaces the real dial; tests set it. There is no resolver on the real path: the address
// is always an IP literal.
var dialLAN func(ctx context.Context, addr string) (net.Conn, error)

// dial connects to a validated literal "ip:port".
func (p *lanPort) dial(ctx context.Context, addr string) (net.Conn, error) {
	if dialLAN != nil {
		return dialLAN(ctx, addr)
	}
	d := net.Dialer{Timeout: lanDialTimeout, Control: p.opts.dialControl}
	return d.DialContext(ctx, "tcp", addr)
}

// lanPort is a Port over TCP to the panel's control port. It dials lazily on
// the first Write and drops the connection on any error. Every dial, write and
// read failure is ErrTimeout, so a refused port, an unreachable host and a silent
// one look the same. That alone does not stop a panel test being used to find
// open services: what does is that only known panel control ports (or ones
// the caller approved) on the machine's own subnet are ever dialled
// (lanAddrOK), and raw reply bytes reach the caller only from such a destination.
type lanPort struct {
	ctx   context.Context
	addr  string
	opts  options       // extra ports, dial control, any-host
	reply time.Duration // read timeout per frame; 0 = lanIOTimeout
	conn  net.Conn
	greet func(ctx context.Context, p Port) error // session greeting on each fresh connection
	// perCommand drops the connection before each command, so every command gets a fresh one (the profile's
	// transport.lan.reconnectPerCommand).
	perCommand bool
}

// newLANPort checks host and the expected control port. Security limit: host must pass ValidHost, its port
// must be the profile's port and a known panel control port or one of extra, and the address must be on this
// host's own subnet (onLocalNet). Checked again just before every dial.
func newLANPort(ctx context.Context, host string, port int, reply time.Duration, o options) (Port, error) {
	if err := lanAddrOK(host, port, o); err != nil {
		return nil, err
	}
	// The port redials on later writes, after the Open call has returned, so it must not stop when the caller's
	// context is cancelled; every dial is bounded by lanDialTimeout.
	return &lanPort{ctx: context.WithoutCancel(ctx), addr: host, reply: reply, opts: o}, nil
}

func lanAddrOK(host string, port int, o options) error {
	if err := ValidHost(host); err != nil {
		return ErrBadConfig
	}
	ap, err := netip.ParseAddrPort(host)
	if err != nil || int(ap.Port()) != port || !profile.PortAllowed(port, o.extraPorts) {
		return ErrBadConfig
	}
	if o.anyHost {
		return nil
	}
	return onLocalNet(ap.Addr(), o.localNet)
}

func (p *lanPort) setGreeting(g func(ctx context.Context, p Port) error) { p.greet = g }

func (p *lanPort) drop() {
	if p.conn != nil {
		p.conn.Close()
		p.conn = nil
	}
}

func (p *lanPort) Write(b []byte) (int, error) {
	if p.perCommand {
		p.drop()
	}
	if p.conn == nil {
		_, ps, _ := net.SplitHostPort(p.addr)
		port, _ := strconv.Atoi(ps)
		if err := lanAddrOK(p.addr, port, p.opts); err != nil {
			if errors.Is(err, ErrNotLocal) {
				return 0, err // the host's own network moved: say so, nothing was dialled
			}
			return 0, ErrTimeout // never dial a port that is not allowed
		}
		c, err := p.dial(p.ctx, p.addr)
		if err != nil {
			return 0, ErrTimeout
		}
		p.conn = c
		if p.greet != nil {
			if err := p.greet(p.ctx, p); err != nil {
				p.drop()
				return 0, err
			}
		}
	}
	p.conn.SetWriteDeadline(time.Now().Add(lanIOTimeout))
	n, err := p.conn.Write(b)
	if err != nil {
		p.drop()
		return n, ErrTimeout
	}
	return n, nil
}

func (p *lanPort) ReadFrame(ctx context.Context, max int, done func([]byte) bool) ([]byte, error) {
	if p.conn == nil {
		return nil, ErrTimeout
	}
	to := lanIOTimeout
	if p.reply > 0 {
		to = p.reply
	}
	p.conn.SetReadDeadline(time.Now().Add(to))
	buf, err := readBounded(ctx, max, done, p.conn.Read)
	if err != nil {
		if err != ErrBadReply && ctx.Err() == nil {
			err = ErrTimeout
		}
		p.drop()
		return nil, err
	}
	return buf, nil
}

func (p *lanPort) Close() error {
	p.drop()
	return nil
}
