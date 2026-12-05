// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"net"
	"os"
	"testing"
	"time"

	"withmestra.com/panels/profile"
)

// deadlineConn counts read deadlines and serves a script one byte per read.
type deadlineConn struct {
	stubConn
	deadlines int
}

func (c *deadlineConn) SetReadDeadline(time.Time) error { c.deadlines++; return nil }

// Over LAN, a skipped notify and the answer share one read deadline: skipping never buys the panel more time.
func TestIgnoreKeepsOneReadDeadline(t *testing.T) {
	out := []byte("*SNPOWR0000000000000000\n*SAAMUT0000000000000000\n")
	conn := &deadlineConn{}
	conn.read = func(b []byte) (int, error) {
		if len(out) == 0 {
			return 0, os.ErrDeadlineExceeded
		}
		b[0], out = out[0], out[1:]
		return 1, nil
	}
	stubDial(t, func(context.Context, string) (net.Conn, error) { return conn, nil })
	prof, _ := profile.Builtin("sony")
	port, err := newLANPort(context.Background(), "192.168.64.1:20060", 20060, time.Second, options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := NewProfileDriver(port, prof, 0, noSleep).SetMute(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if conn.deadlines != 1 {
		t.Fatalf("%d read deadlines, want 1", conn.deadlines)
	}
}
