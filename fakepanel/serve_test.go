// SPDX-License-Identifier: Apache-2.0

package fakepanel_test

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"

	"withmestra.com/panels/fakepanel"
	"withmestra.com/panels/profile"
)

// listenLog is a log writer that hands over its first line (the one that names the listening address).
type listenLog struct {
	first chan string
	lines []string
}

func (l *listenLog) Write(b []byte) (int, error) {
	if len(l.lines) == 0 {
		l.first <- string(b)
	}
	l.lines = append(l.lines, string(b))
	return len(b), nil
}

func TestServeAnswersAStatusQuery(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lg := &listenLog{first: make(chan string, 1)}
	done := make(chan error, 1)
	go func() { done <- fakepanel.Serve(ctx, "samsung-mdc", "127.0.0.1:0", 1, true, lg) }()
	var line string
	select {
	case line = <-lg.first:
	case err := <-done:
		t.Fatalf("Serve returned before listening: %v", err)
	}
	addr := strings.TrimSpace(line[strings.LastIndex(line, " on ")+len(" on "):])
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial %q: %v", addr, err)
	}
	port := &lanPort{c: c, br: bufio.NewReader(c)}
	st, err := newMDC(port, 1, noSleep).Query(ctx)
	if err != nil || st.Power != "on" {
		t.Fatalf("%v %+v", err, st)
	}
	port.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestServeRefusesAnUnknownModel(t *testing.T) {
	t.Parallel()
	if err := fakepanel.Serve(context.Background(), "no-such-panel", "127.0.0.1:0", 1, false, nil); err == nil {
		t.Fatal("served an unknown model")
	}
}

// CanPlay is the one rule for which built-ins can be played over the network, and Serve holds to it.
func TestCanPlayMatchesWhatServeAccepts(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"samsung-mdc", "lg", "nec", "philips-sicp", "sony"} {
		if !fakepanel.CanPlay(id) {
			t.Errorf("%s cannot be played", id)
		}
	}
	for _, id := range []string{"pjlink", "panasonic-lan", "panasonic", "", "no-such-panel"} {
		if fakepanel.CanPlay(id) {
			t.Errorf("%q can be played", id)
		}
		if err := fakepanel.Serve(context.Background(), id, "127.0.0.1:0", 1, false, nil); err == nil {
			t.Errorf("Serve played %q", id)
		}
	}
}

// A panel whose Model names no built-in answers nothing and refuses to serve, instead of panicking.
func TestUnknownModelDoesNotPanic(t *testing.T) {
	t.Parallel()
	p := &fakepanel.Panel{Model: "no-such-panel", SetID: 1}
	port := p.Port()
	if _, err := port.Write([]byte{0xAA, 0x11, 0x01, 0x00, 0x12}); err != nil {
		t.Fatal(err)
	}
	if _, err := port.ReadFrame(context.Background(), 8, func([]byte) bool { return true }); err == nil {
		t.Error("an unknown model answered")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := p.ServeLAN(context.Background(), ln); err == nil {
		t.Error("ServeLAN served an unknown model")
	}
}

func TestCanPlayProfileAndServeProfile(t *testing.T) {
	t.Parallel()
	for _, b := range profile.Builtins() {
		if got, want := fakepanel.CanPlayProfile(b), fakepanel.CanPlay(b.ID); got != want {
			t.Errorf("%s: CanPlayProfile %v, CanPlay %v", b.ID, got, want)
		}
	}
	mdc, _ := profile.Builtin("samsung-mdc")
	serial := mdc
	serial.Transport.LAN = nil
	if fakepanel.CanPlayProfile(serial) {
		t.Error("a serial-only profile can be played")
	}
	if err := fakepanel.ServeProfile(context.Background(), serial, "127.0.0.1:0", 1, false, nil); err == nil {
		t.Error("ServeProfile played a serial-only profile")
	}
	custom := mdc
	custom.ID = "my-mdc"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lg := &listenLog{first: make(chan string, 1)}
	done := make(chan error, 1)
	go func() { done <- fakepanel.ServeProfile(ctx, custom, "127.0.0.1:0", 1, true, lg) }()
	var line string
	select {
	case line = <-lg.first:
	case err := <-done:
		t.Fatalf("ServeProfile returned before listening: %v", err)
	}
	if !strings.Contains(line, "my-mdc") {
		t.Errorf("first line: %q", line)
	}
	addr := strings.TrimSpace(line[strings.LastIndex(line, " on ")+len(" on "):])
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	port := &lanPort{c: c, br: bufio.NewReader(c)}
	st, err := newMDC(port, 1, noSleep).Query(ctx)
	if err != nil || st.Power != "on" {
		t.Fatalf("%v %+v", err, st)
	}
	port.Close()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
