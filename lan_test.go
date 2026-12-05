// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// stubDial replaces package state (dialLAN), so tests that use it run serially, never with t.Parallel.
func stubDial(t *testing.T, f func(ctx context.Context, addr string) (net.Conn, error)) {
	t.Helper()
	old := dialLAN
	dialLAN = f
	t.Cleanup(func() { dialLAN = old })
}

func newTestLAN(t *testing.T) Port {
	t.Helper()
	p, err := newLANPort(context.Background(), "192.168.64.1:1515", 1515, 0, options{})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLANDialsLazilyAndRedials(t *testing.T) {
	var dials []string
	var conns []net.Conn
	stubDial(t, func(ctx context.Context, addr string) (net.Conn, error) {
		dials = append(dials, addr)
		a, b := net.Pipe()
		go func() { // peer drains
			buf := make([]byte, 64)
			for {
				if _, err := b.Read(buf); err != nil {
					return
				}
			}
		}()
		conns = append(conns, a)
		return a, nil
	})
	p := newTestLAN(t)
	if len(dials) != 0 {
		t.Fatal("dialled before first Write")
	}
	if _, err := p.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	conns[0].Close() // next write fails
	if _, err := p.Write([]byte{1}); !errors.Is(err, ErrTimeout) {
		t.Fatalf("want ErrTimeout, got %v", err)
	}
	if _, err := p.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	if len(dials) != 2 || dials[0] != "192.168.64.1:1515" || dials[1] != dials[0] {
		t.Fatalf("dials = %v", dials)
	}
	p.Close()
	if _, err := conns[1].Write([]byte{1}); err == nil {
		t.Fatal("connection still open after Close")
	}
}

func TestLANConnectFailuresAllNoReply(t *testing.T) {
	for name, derr := range map[string]error{
		"refused":     errors.New("connection refused"),
		"timeout":     context.DeadlineExceeded,
		"unreachable": errors.New("no route to host"),
	} {
		t.Run(name, func(t *testing.T) {
			stubDial(t, func(context.Context, string) (net.Conn, error) { return nil, derr })
			_, err := newTestLAN(t).Write([]byte{1})
			if err != ErrTimeout {
				t.Fatalf("got %v", err)
			}
		})
	}
	t.Run("reset mid-read", func(t *testing.T) {
		stubDial(t, func(context.Context, string) (net.Conn, error) {
			a, b := net.Pipe()
			go func() {
				buf := make([]byte, 8)
				b.Read(buf)
				b.Close()
			}()
			return a, nil
		})
		p := newTestLAN(t)
		p.Write([]byte{1})
		_, err := p.ReadFrame(context.Background(), 256, func([]byte) bool { return false })
		if err != ErrTimeout {
			t.Fatalf("got %v", err)
		}
	})
}

// stubConn is a net.Conn with no deadlines of its own: reads and writes do what the test says, at once.
type stubConn struct {
	net.Conn
	read  func([]byte) (int, error)
	write func([]byte) (int, error)
}

func (c *stubConn) Read(b []byte) (int, error) { return c.read(b) }
func (c *stubConn) Write(b []byte) (int, error) {
	if c.write != nil {
		return c.write(b)
	}
	return len(b), nil
}
func (c *stubConn) Close() error                     { return nil }
func (c *stubConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stubConn) SetWriteDeadline(time.Time) error { return nil }

func TestLANReadBounded(t *testing.T) {
	var sent atomic.Int64
	stubDial(t, func(context.Context, string) (net.Conn, error) {
		return &stubConn{read: func(b []byte) (int, error) {
			sent.Add(1)
			b[0] = 0x41
			return 1, nil
		}}, nil
	})
	p := newTestLAN(t)
	p.Write([]byte{1})
	_, err := p.ReadFrame(context.Background(), 256, func([]byte) bool { return false })
	if !errors.Is(err, ErrBadReply) {
		t.Fatalf("got %v", err)
	}
	if n := sent.Load(); n > 256 {
		t.Fatalf("%d bytes read, want at most 256", n)
	}
}
