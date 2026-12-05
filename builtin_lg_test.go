// SPDX-License-Identifier: Apache-2.0

package panels_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"withmestra.com/panels"
	"withmestra.com/panels/fakepanel"
)

func TestLGGoldenFrames(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		do   func(d panels.Driver) error
		want string
	}{
		{"power on", func(d panels.Driver) error { return d.SetPower(ctx, true) }, "ka 01 01\r"},
		{"power query", func(d panels.Driver) error { _, err := d.Query(ctx); return err }, "ka 01 ff\r"},
		{"hdmi1", func(d panels.Driver) error { return d.SetInput(ctx, "hdmi1") }, "xb 01 90\r"},
		{"brightness 50", func(d panels.Driver) error { return d.SetBrightness(ctx, 50) }, "mg 01 32\r"},
	}
	for _, c := range cases {
		sp := &stubPort{}
		_ = c.do(newLG(sp, 1, (&recSleeper{}).sleep))
		if len(sp.wrote) == 0 || string(sp.wrote[0]) != c.want {
			t.Errorf("%s: wrote %q, want %q", c.name, sp.wrote, c.want)
		}
	}
}

func TestLGParsesOK(t *testing.T) {
	// power parses; the input query that follows gets the same mismatched reply
	sp := &stubPort{reply: []byte("a 01 OK01x")}
	_, err := newLG(sp, 1, (&recSleeper{}).sleep).Query(context.Background())
	if !errors.Is(err, panels.ErrBadReply) || len(sp.wrote) != 2 {
		t.Fatalf("err = %v, writes = %d", err, len(sp.wrote))
	}
	f := fakepanel.Panel{Model: "lg", SetID: 1, Power: true, Input: "hdmi2", Brightness: 40}
	st, err := newLG(f.Port(), 1, (&recSleeper{}).sleep).Query(context.Background())
	if err != nil || st.Power != "on" || st.Input != "hdmi2" || st.Brightness == nil || *st.Brightness != 40 {
		t.Fatalf("state = %+v, err = %v", st, err)
	}
}

func TestLGNGIsNAK(t *testing.T) {
	sp := &stubPort{reply: []byte("a 01 NG00x")}
	rs := &recSleeper{}
	err := newLG(sp, 1, rs.sleep).SetPower(context.Background(), true)
	if !errors.Is(err, panels.ErrNAK) || len(sp.wrote) != 3 || len(rs.gaps) != 2 {
		t.Fatalf("err = %v, writes = %d, gaps = %v", err, len(sp.wrote), rs.gaps)
	}
}

func TestLGSilentTimeout(t *testing.T) {
	sp := &stubPort{}
	rs := &recSleeper{}
	err := newLG(sp, 1, rs.sleep).SetPower(context.Background(), true)
	if !errors.Is(err, panels.ErrTimeout) || len(rs.gaps) != 2 || rs.gaps[0] != 2*time.Second || rs.gaps[1] != 2*time.Second {
		t.Fatalf("err = %v, gaps = %v", err, rs.gaps)
	}
}

func TestLGReplyForOtherSetIDRejected(t *testing.T) {
	sp := &stubPort{reply: []byte("a 02 OK01x")}
	rs := &recSleeper{}
	err := newLG(sp, 1, rs.sleep).SetPower(context.Background(), true)
	if !errors.Is(err, panels.ErrBadReply) || len(sp.wrote) != 1 || len(rs.gaps) != 0 {
		t.Fatalf("err = %v, writes = %d, gaps = %v", err, len(sp.wrote), rs.gaps)
	}
}

func TestLGUnboundedReplyRejected(t *testing.T) {
	sp := &stubPort{reply: []byte("a 01 OK" + strings.Repeat("0", 400))}
	err := newLG(sp, 1, (&recSleeper{}).sleep).SetPower(context.Background(), true)
	if !errors.Is(err, panels.ErrBadReply) {
		t.Fatalf("err = %v", err)
	}
}

func TestLGMalformedRepliesRejected(t *testing.T) {
	for _, r := range []string{"x", "a 01 OK0x", "a 01 OKzzx", "a01 OK01x", "a 01 MAYBE01x", "a 0g OK01x", "A 01 OK01x"} {
		sp := &stubPort{reply: []byte(r)}
		err := newLG(sp, 1, (&recSleeper{}).sleep).SetPower(context.Background(), true)
		if !errors.Is(err, panels.ErrBadReply) {
			t.Errorf("%q: err = %v", r, err)
		}
	}
}

func TestLGUnsupportedInput(t *testing.T) {
	d := newLG(&stubPort{}, 1, (&recSleeper{}).sleep)
	ctx := context.Background()
	if !errors.Is(d.SetInput(ctx, "hdmi9"), panels.ErrUnsupported) ||
		!errors.Is(d.SetBrightness(ctx, 101), panels.ErrUnsupported) {
		t.Fatal("want ErrUnsupported")
	}
	if c := d.Caps(); !c.Volume || !c.Mute {
		t.Fatalf("caps = %+v", c)
	}
}

func TestLGGoldenVolumeFrames(t *testing.T) {
	sp := &stubPort{}
	_ = newLG(sp, 1, (&recSleeper{}).sleep).SetVolume(context.Background(), 30)
	if len(sp.wrote) == 0 || string(sp.wrote[0]) != "kf 01 1e\r" {
		t.Fatalf("wrote %q", sp.wrote)
	}
}

// ke is inverted: mute on is 00, mute off is 01.
func TestLGMuteFrames(t *testing.T) {
	for muted, want := range map[bool]string{true: "ke 01 00\r", false: "ke 01 01\r"} {
		sp := &stubPort{}
		_ = newLG(sp, 1, (&recSleeper{}).sleep).SetMute(context.Background(), muted)
		if len(sp.wrote) == 0 || string(sp.wrote[0]) != want {
			t.Errorf("mute %v: wrote %q, want %q", muted, sp.wrote, want)
		}
	}
}

func TestLGQuerySoundBounds(t *testing.T) {
	for _, bad := range []struct{ kf, ke string }{{"65", "01"}, {"1e", "02"}} {
		f := &fakepanel.Panel{Model: "lg", SetID: 1, Power: true}
		sp := &lgSeq{f: f, kf: bad.kf, ke: bad.ke}
		if _, err := newLG(sp, 1, (&recSleeper{}).sleep).Query(context.Background()); !errors.Is(err, panels.ErrBadReply) {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
}

// lgSeq passes requests to a fake panel but forges the kf and ke replies.
type lgSeq struct {
	f      *fakepanel.Panel
	kf, ke string
	last   string
	p      panels.Port
}

func (l *lgSeq) Write(b []byte) (int, error) {
	if l.p == nil {
		l.p = l.f.Port()
	}
	l.last = string(b)
	return l.p.Write(b)
}

func (l *lgSeq) ReadFrame(ctx context.Context, max int, done func([]byte) bool) ([]byte, error) {
	buf, err := l.p.ReadFrame(ctx, max, done)
	switch {
	case strings.HasPrefix(l.last, "kf"):
		return []byte("f 01 OK" + l.kf + "x"), nil
	case strings.HasPrefix(l.last, "ke"):
		return []byte("e 01 OK" + l.ke + "x"), nil
	}
	return buf, err
}

func (l *lgSeq) Close() error { return nil }

// LG ke mute is inverted: 00 = muted, 01 = unmuted.
func TestLGMutePolarityPinned(t *testing.T) {
	f := &fakepanel.Panel{Model: "lg", SetID: 1, Power: true}
	p := f.Port()
	ask := func(req string) string {
		if _, err := p.Write([]byte(req)); err != nil {
			t.Fatal(err)
		}
		buf, err := p.ReadFrame(context.Background(), 64, func(b []byte) bool { return len(b) > 0 && b[len(b)-1] == 'x' })
		if err != nil {
			t.Fatal(err)
		}
		return string(buf)
	}
	if got := ask("ke 01 00\r"); got != "e 01 OK00x" || !f.Muted {
		t.Fatalf("ke 00: reply %q, muted = %v (00 must mute)", got, f.Muted)
	}
	if got := ask("ke 01 ff\r"); got != "e 01 OK00x" {
		t.Fatalf("query while muted = %q, want data 00", got)
	}
	if got := ask("ke 01 01\r"); got != "e 01 OK01x" || f.Muted {
		t.Fatalf("ke 01: reply %q, muted = %v (01 must unmute)", got, f.Muted)
	}
}
