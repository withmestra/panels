// SPDX-License-Identifier: Apache-2.0

package fakepanel_test

import (
	"bufio"
	"context"
	"net"
	"testing"
	"time"

	"withmestra.com/panels"
	"withmestra.com/panels/fakepanel"
	"withmestra.com/panels/profile"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time { return c.t }

func noSleep(context.Context, time.Duration) error { return nil }

func TestFakeBootDelayNAKs(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)}
	p := &fakepanel.Panel{SetID: 1, BootDelay: 30 * time.Second, Clock: clk}
	d := newMDC(p.Port(), 1, noSleep)
	ctx := context.Background()
	if err := d.SetPower(ctx, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Query(ctx); err != panels.ErrNAK {
		t.Fatalf("during boot: %v", err)
	}
	clk.t = clk.t.Add(31 * time.Second)
	st, err := d.Query(ctx)
	if err != nil || st.Power != "on" {
		t.Fatalf("after boot: %v %+v", err, st)
	}
}

func TestFakePressRemote(t *testing.T) {
	p := &fakepanel.Panel{SetID: 1, Power: true}
	d := newMDC(p.Port(), 1, noSleep)
	p.PressRemote(false)
	st, err := d.Query(context.Background())
	if err != nil || st.Power != "off" {
		t.Fatalf("%v %+v", err, st)
	}
}

// lanPort is a test-only TCP port.
type lanPort struct {
	c  net.Conn
	br *bufio.Reader
}

func (l *lanPort) Write(b []byte) (int, error) { return l.c.Write(b) }
func (l *lanPort) Close() error                { return l.c.Close() }
func (l *lanPort) ReadFrame(_ context.Context, max int, done func([]byte) bool) ([]byte, error) {
	var buf []byte
	for {
		b, err := l.br.ReadByte()
		if err != nil {
			return nil, panels.ErrPortFailed
		}
		buf = append(buf, b)
		if done(buf) {
			return buf, nil
		}
		if len(buf) >= max {
			return nil, panels.ErrBadReply
		}
	}
}

func TestFakeServesLAN(t *testing.T) {
	p := &fakepanel.Panel{SetID: 1, Power: true}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.ServeLAN(ctx, ln) }()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// Failure guard only: if the fake never answers, closing the conn ends the read instead of hanging the run.
	guard := time.AfterFunc(30*time.Second, func() { c.Close() })
	defer guard.Stop()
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

func TestFakeMDCMuteUnavailable(t *testing.T) {
	p := &fakepanel.Panel{SetID: 1, Power: true, MuteNA: true}
	st, err := newMDC(p.Port(), 1, noSleep).Query(context.Background())
	if err != nil || st.Muted != nil || st.Volume == nil {
		t.Fatalf("%+v, %v", st, err)
	}
}

func newMDC(p panels.Port, setID int, sleep panels.Sleeper) panels.Driver {
	prof, _ := profile.Builtin("samsung-mdc")
	return panels.NewProfileDriver(p, prof, setID, sleep)
}

// A well-formed request with a value the profile never sends (brightness 101) gets the profile's NAK, as the
// panel refuses it; a request for another set ID stays silence.
func TestFakeNAKsOutOfRangeValue(t *testing.T) {
	p := &fakepanel.Panel{SetID: 1, Power: true}
	frame := []byte{0xAA, 0x58, 0x01, 0x01, 101, 0}
	for _, c := range frame[1:5] {
		frame[5] += c
	}
	port := p.Port()
	if _, err := port.Write(frame); err != nil {
		t.Fatal(err)
	}
	prof, _ := profile.Builtin("samsung-mdc")
	got, err := port.ReadFrame(context.Background(), 256, prof.Complete)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := prof.Match("brightness", 1, got); err != nil || r.Kind != profile.ReplyNAK {
		t.Fatalf("reply % x: %+v %v", got, r, err)
	}
	other := append([]byte(nil), frame...)
	other[2], other[5] = 0x02, other[5]+1
	port.Write(other)
	if _, err := port.ReadFrame(context.Background(), 256, prof.Complete); err != panels.ErrTimeout {
		t.Fatalf("another set's request answered: %v", err)
	}
}

// State reads under the panel's lock, so a printer on a connection goroutine can run beside a remote press (go test -race).
func TestFakeStateIsLocked(t *testing.T) {
	p := &fakepanel.Panel{SetID: 1, Input: "hdmi1"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			p.PressRemote(i%2 == 0)
		}
	}()
	for i := 0; i < 200; i++ {
		p.State()
	}
	<-done
	if power, input, _, _, _ := p.State(); power || input != "hdmi1" {
		t.Fatalf("power %v input %q", power, input)
	}
}
