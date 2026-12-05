// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"withmestra.com/panels/profile"
)

// A host that refuses the connection, one that never answers the dial, and one that connects and stays silent
// must look the same through a driver: the same error value and the same number of tries. Otherwise a user
// could map the network from the panel address field.
func TestLANFailuresIdenticalThroughDrivers(t *testing.T) {
	cases := map[string]func(context.Context, string) (net.Conn, error){
		"refused": func(context.Context, string) (net.Conn, error) { return nil, errors.New("connection refused") },
		"dial timeout": func(context.Context, string) (net.Conn, error) {
			return nil, context.DeadlineExceeded
		},
		"silent": func(context.Context, string) (net.Conn, error) {
			return &stubConn{read: func([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }}, nil
		},
	}
	drivers := map[string]func(Port) Driver{
		"samsung-mdc": func(p Port) Driver { return builtinDriver(t, "samsung-mdc", p) },
		"lg":          func(p Port) Driver { return builtinDriver(t, "lg", p) },
	}
	for dname, mk := range drivers {
		tries := -1
		for cname, dial := range cases {
			n := 0
			stubDial(t, func(ctx context.Context, addr string) (net.Conn, error) {
				n++
				return dial(ctx, addr)
			})
			host := "192.168.64.1:1515"
			if dname == "lg" {
				host = "192.168.64.1:9761"
			}
			p, err := newLANPort(context.Background(), host, map[string]int{"samsung-mdc": 1515, "lg": 9761}[dname], 0, options{})
			if err != nil {
				t.Fatal(err)
			}
			err = mk(p).SetPower(context.Background(), true)
			p.Close()
			if err != ErrTimeout {
				t.Errorf("%s %s: got %v, want exactly ErrTimeout", dname, cname, err)
			}
			if tries == -1 {
				tries = n
			}
			if n != tries || n != 3 {
				t.Errorf("%s %s: %d tries, want 3 for every case", dname, cname, n)
			}
		}
	}
}

func builtinDriver(t *testing.T, id string, p Port) Driver {
	t.Helper()
	prof, ok := profile.Builtin(id)
	if !ok {
		t.Fatalf("no built-in %s", id)
	}
	return NewProfileDriver(p, prof, 1, func(context.Context, time.Duration) error { return nil })
}
