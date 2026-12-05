// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels_test

import (
	"context"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"withmestra.com/panels"
	"withmestra.com/panels/fakepanel"
)

// A whole panel session over a pseudo-terminal, through Open as a caller does: the fake panel answers at the other
// end of the cable, the profile's frames go out raw and come back, and the power and input change.
func TestSerialPanelSessionOverAPty(t *testing.T) {
	master, slave, _ := panels.PtyPair(t)
	panels.UseTTYForSerial(t, slave)
	fp := &fakepanel.Panel{SetID: 1}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go fp.ServeLAN(ctx, ln)
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// The cable owns its own copy of the master descriptor, so closing the File never closes the one PtyPair's cleanup
	// closes. It is non-blocking so that closing it ends a read in progress.
	fd, err := unix.Dup(master)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		t.Fatal(err)
	}
	m := os.NewFile(uintptr(fd), "ptmx")
	var cable sync.WaitGroup
	cable.Add(2)
	go func() { defer cable.Done(); io.Copy(conn, m) }() // the cable, both ways
	go func() { defer cable.Done(); io.Copy(m, conn) }()
	defer func() { // runs after the port is closed: end the cable and wait for both copiers
		conn.Close()
		m.Close()
		cable.Wait()
	}()

	cfg := panels.Config{Transport: "serial", Port: "COM3", Baud: 9600, SetID: 1, Profile: builtin(t, "samsung-mdc")}
	d, closer, err := panels.Open(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closer.Close()
	cctx, ccancel := context.WithTimeout(ctx, 20*time.Second)
	defer ccancel()
	if err := d.SetPower(cctx, true); err != nil {
		t.Fatal(err)
	}
	st, err := d.Query(cctx)
	if err != nil || st.Power != "on" {
		t.Fatalf("after power on: %+v %v", st, err)
	}
	if err := d.SetPower(cctx, false); err != nil {
		t.Fatal(err)
	}
	if on, _, _, _, _ := fp.State(); on {
		t.Error("the fake panel is still on")
	}
}
