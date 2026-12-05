// SPDX-License-Identifier: Apache-2.0

package panels_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"withmestra.com/panels"
	"withmestra.com/panels/fakepanel"
)

// recSleeper records the gaps it was asked to wait; it never waits.
type recSleeper struct{ gaps []time.Duration }

func (r *recSleeper) sleep(_ context.Context, d time.Duration) error {
	r.gaps = append(r.gaps, d)
	return nil
}

// stubPort records writes and replies with fixed bytes through the real
// bounded-read contract.
type stubPort struct {
	wrote [][]byte
	reply []byte
}

func (s *stubPort) Write(p []byte) (int, error) {
	s.wrote = append(s.wrote, append([]byte(nil), p...))
	return len(p), nil
}

func (s *stubPort) ReadFrame(_ context.Context, max int, done func([]byte) bool) ([]byte, error) {
	var buf []byte
	for _, b := range s.reply {
		buf = append(buf, b)
		if done(buf) {
			return buf, nil
		}
		if len(buf) >= max {
			return nil, panels.ErrBadReply
		}
	}
	return nil, panels.ErrTimeout
}

func (s *stubPort) Close() error { return nil }

func TestMDCGoldenFrames(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		do   func(d panels.Driver) error
		want []byte
	}{
		{"power on", func(d panels.Driver) error { return d.SetPower(ctx, true) }, []byte{0xAA, 0x11, 0x01, 0x01, 0x01, 0x14}},
		{"power query", func(d panels.Driver) error { _, err := d.Query(ctx); return err }, []byte{0xAA, 0x11, 0x01, 0x00, 0x12}},
		{"hdmi1", func(d panels.Driver) error { return d.SetInput(ctx, "hdmi1") }, []byte{0xAA, 0x14, 0x01, 0x01, 0x21, 0x37}},
		// checksum (cmd+id+len+data) & FF: 0x58+1+1+0x32 = 0x8C; the lamp is read first (0x58+1+0 = 0x59)
		{"lamp read before set", func(d panels.Driver) error { return d.SetBrightness(ctx, 50) }, []byte{0xAA, 0x58, 0x01, 0x00, 0x59}},
		{"hdmi3", func(d panels.Driver) error { return d.SetInput(ctx, "hdmi3") }, []byte{0xAA, 0x14, 0x01, 0x01, 0x31, 0x47}},
		{"hdmi4", func(d panels.Driver) error { return d.SetInput(ctx, "hdmi4") }, []byte{0xAA, 0x14, 0x01, 0x01, 0x33, 0x49}},
	}
	for _, c := range cases {
		sp := &stubPort{} // silent: we only look at the first write
		rs := &recSleeper{}
		_ = c.do(newMDC(sp, 1, rs.sleep))
		if len(sp.wrote) == 0 || !bytes.Equal(sp.wrote[0], c.want) {
			t.Errorf("%s: wrote % X, want % X", c.name, sp.wrote, c.want)
		}
	}
}

func TestMDCParsesAck(t *testing.T) {
	// the canned reply from the brief parses; only the power step is asserted,
	// the input query that follows gets the same (mismatched) reply
	sp := &stubPort{reply: []byte{0xAA, 0xFF, 0x01, 0x03, 0x41, 0x11, 0x01, 0x56}}
	_, err := newMDC(sp, 1, (&recSleeper{}).sleep).Query(context.Background())
	if !errors.Is(err, panels.ErrBadReply) || len(sp.wrote) != 2 {
		t.Fatalf("err = %v, writes = %d (power parsed, input echo mismatch expected)", err, len(sp.wrote))
	}
	f := fakepanel.Panel{SetID: 1, Power: true}
	st, err := newMDC(f.Port(), 1, (&recSleeper{}).sleep).Query(context.Background())
	if err != nil || st.Power != "on" {
		t.Fatalf("fake: %v %+v", err, st)
	}
}

func TestMDCNAKThenAck(t *testing.T) {
	f := &fakepanel.Panel{SetID: 1, Faults: fakepanel.Faults{NAKNext: true}}
	rs := &recSleeper{}
	if err := newMDC(f.Port(), 1, rs.sleep).SetPower(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if len(rs.gaps) != 1 || rs.gaps[0] != 2*time.Second {
		t.Fatalf("gaps = %v", rs.gaps)
	}
	if !f.Power {
		t.Fatal("panel not on")
	}
}

func TestMDCSilentGivesTimeout(t *testing.T) {
	f := &fakepanel.Panel{SetID: 1, Power: true, Faults: fakepanel.Faults{Silent: true}}
	rs := &recSleeper{}
	_, err := newMDC(f.Port(), 1, rs.sleep).Query(context.Background())
	if !errors.Is(err, panels.ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if len(rs.gaps) != 2 || rs.gaps[0] != 2*time.Second || rs.gaps[1] != 2*time.Second {
		t.Fatalf("gaps = %v", rs.gaps)
	}
}

func TestMDCBadChecksumRejected(t *testing.T) {
	sp := &stubPort{reply: []byte{0xAA, 0xFF, 0x01, 0x03, 0x41, 0x11, 0x01, 0x57}}
	_, err := newMDC(sp, 1, (&recSleeper{}).sleep).Query(context.Background())
	if !errors.Is(err, panels.ErrBadReply) {
		t.Fatalf("err = %v", err)
	}
}

func TestMDCOversizeReplyRejected(t *testing.T) {
	// a header and a len byte that promises 255 data bytes, never satisfied in 256
	reply := append([]byte{0xAA, 0xFF, 0x01, 0xFF}, make([]byte, 400)...)
	sp := &stubPort{reply: reply}
	_, err := newMDC(sp, 1, (&recSleeper{}).sleep).Query(context.Background())
	if !errors.Is(err, panels.ErrBadReply) {
		t.Fatalf("err = %v", err)
	}
}

func TestMDCGarbageRejected(t *testing.T) {
	f := &fakepanel.Panel{SetID: 1, Power: true, Faults: fakepanel.Faults{Garbage: true}}
	_, err := newMDC(f.Port(), 1, (&recSleeper{}).sleep).Query(context.Background())
	if !errors.Is(err, panels.ErrBadReply) {
		t.Fatalf("err = %v", err)
	}
}

func TestMDCUnsupportedInput(t *testing.T) {
	sp := &stubPort{}
	err := newMDC(sp, 1, (&recSleeper{}).sleep).SetInput(context.Background(), "hdmi5")
	if !errors.Is(err, panels.ErrUnsupported) || len(sp.wrote) != 0 {
		t.Fatalf("err = %v, wrote %d", err, len(sp.wrote))
	}
}

func TestMDCSoundCaps(t *testing.T) {
	d := newMDC(&stubPort{}, 1, (&recSleeper{}).sleep)
	if c := d.Caps(); !c.Volume || !c.Mute {
		t.Fatalf("caps = %+v", c)
	}
}

func TestMDCGoldenVolumeFrames(t *testing.T) {
	ctx := context.Background()
	sp := &stubPort{}
	_ = newMDC(sp, 1, (&recSleeper{}).sleep).SetVolume(ctx, 30)
	if want := []byte{0xAA, 0x12, 0x01, 0x01, 0x1E, 0x32}; len(sp.wrote) == 0 || !bytes.Equal(sp.wrote[0], want) {
		t.Fatalf("set wrote % X, want % X", sp.wrote, want)
	}
	// the volume query is part of a Query
	f := &fakepanel.Panel{SetID: 1, Power: true}
	rec := &recPort{Port: f.Port()}
	if _, err := newMDC(rec, 1, (&recSleeper{}).sleep).Query(ctx); err != nil {
		t.Fatal(err)
	}
	want := []byte{0xAA, 0x12, 0x01, 0x00, 0x13}
	found := false
	for _, w := range rec.wrote {
		found = found || bytes.Equal(w, want)
	}
	if !found {
		t.Fatalf("no volume query % X among %X", want, rec.wrote)
	}
}

// recPort records writes and passes everything through to a real port.
type recPort struct {
	panels.Port
	wrote [][]byte
}

func (r *recPort) Write(p []byte) (int, error) {
	r.wrote = append(r.wrote, append([]byte(nil), p...))
	return r.Port.Write(p)
}

func TestMDCMuteFrames(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		muted bool
		want  []byte
	}{
		{true, []byte{0xAA, 0x13, 0x01, 0x01, 0x01, 0x16}},
		{false, []byte{0xAA, 0x13, 0x01, 0x01, 0x00, 0x15}},
	} {
		sp := &stubPort{}
		_ = newMDC(sp, 1, (&recSleeper{}).sleep).SetMute(ctx, c.muted)
		if len(sp.wrote) == 0 || !bytes.Equal(sp.wrote[0], c.want) {
			t.Errorf("mute %v: wrote % X, want % X", c.muted, sp.wrote, c.want)
		}
	}
}

func TestMDCQuerySound(t *testing.T) {
	ctx := context.Background()
	run := func(vol, mute byte) (panels.State, error) {
		sp := &seqPort{replies: [][]byte{mdcAckFrame(1, 0x11, 1), mdcAckFrame(1, 0x14, 0x21), mdcAckFrame(1, 0x58, 0x20),
			mdcAckFrame(1, 0x12, vol), mdcAckFrame(1, 0x13, mute)}}
		return newMDC(sp, 1, (&recSleeper{}).sleep).Query(ctx)
	}
	st, err := run(30, 1)
	if err != nil || st.Volume == nil || *st.Volume != 30 || st.Muted == nil || !*st.Muted {
		t.Fatalf("state = %+v, err = %v", st, err)
	}
	// 0xFF mute = unavailable: Muted stays unset
	if st, err = run(30, 0xFF); err != nil || st.Volume == nil || st.Muted != nil {
		t.Fatalf("mute 0xFF: %+v, %v", st, err)
	}
	// out-of-range replies are refused
	if _, err = run(101, 0); !errors.Is(err, panels.ErrBadReply) {
		t.Fatalf("volume 101: %v", err)
	}
	if _, err = run(30, 2); !errors.Is(err, panels.ErrBadReply) {
		t.Fatalf("mute 2: %v", err)
	}
}

func TestVolumeOutOfRangeWritesNothing(t *testing.T) {
	ctx := context.Background()
	for name, d := range map[string]func(panels.Port) panels.Driver{
		"mdc": func(p panels.Port) panels.Driver { return newMDC(p, 1, (&recSleeper{}).sleep) },
		"lg":  func(p panels.Port) panels.Driver { return newLG(p, 1, (&recSleeper{}).sleep) },
	} {
		for _, v := range []int{101, -1} {
			sp := &stubPort{}
			if err := d(sp).SetVolume(ctx, v); !errors.Is(err, panels.ErrUnsupported) || len(sp.wrote) != 0 {
				t.Errorf("%s %d: err = %v, wrote %d", name, v, err, len(sp.wrote))
			}
		}
	}
}

func TestFakePanelVolumeRoundTrip(t *testing.T) {
	ctx := context.Background()
	for _, model := range []string{"", "lg"} {
		f := &fakepanel.Panel{Model: model, SetID: 1, Power: true}
		var d panels.Driver
		if model == "lg" {
			d = newLG(f.Port(), 1, (&recSleeper{}).sleep)
		} else {
			d = newMDC(f.Port(), 1, (&recSleeper{}).sleep)
		}
		if err := d.SetVolume(ctx, 30); err != nil {
			t.Fatal(err)
		}
		if err := d.SetMute(ctx, true); err != nil {
			t.Fatal(err)
		}
		st, err := d.Query(ctx)
		if err != nil || st.Volume == nil || *st.Volume != 30 || st.Muted == nil || !*st.Muted {
			t.Fatalf("model %q: %+v, %v", model, st, err)
		}
		if err := d.SetMute(ctx, false); err != nil {
			t.Fatal(err)
		}
		if st, err = d.Query(ctx); err != nil || st.Muted == nil || *st.Muted {
			t.Fatalf("model %q unmute: %+v, %v", model, st, err)
		}
	}
}

// seqPort answers each ReadFrame with the next canned frame.
type seqPort struct {
	stubPort
	replies [][]byte
	n       int
}

func (s *seqPort) ReadFrame(ctx context.Context, max int, done func([]byte) bool) ([]byte, error) {
	if s.n >= len(s.replies) {
		return nil, panels.ErrTimeout
	}
	s.stubPort.reply = s.replies[s.n]
	s.n++
	return s.stubPort.ReadFrame(ctx, max, done)
}

func mdcAckFrame(id, cmd byte, vals ...byte) []byte {
	return mdcFrame(0xFF, id, append([]byte{'A', cmd}, vals...))
}

func TestMDCBrightnessSetsLamp(t *testing.T) {
	sp := &seqPort{replies: [][]byte{mdcAckFrame(1, 0x58, 0x20), mdcAckFrame(1, 0x58, 0x32)}}
	if err := newMDC(sp, 1, (&recSleeper{}).sleep).SetBrightness(context.Background(), 50); err != nil {
		t.Fatal(err)
	}
	if len(sp.wrote) != 2 || !bytes.Equal(sp.wrote[1], []byte{0xAA, 0x58, 0x01, 0x01, 0x32, 0x8C}) {
		t.Fatalf("wrote % X", sp.wrote)
	}
}

func TestMDCAutoLampBrightness(t *testing.T) {
	ctx := context.Background()
	f := &fakepanel.Panel{SetID: 1, Power: true, Brightness: 30, AutoLamp: true}
	d := newMDC(f.Port(), 1, (&recSleeper{}).sleep)
	st, err := d.Query(ctx)
	if err != nil || st.Power != "on" || st.Brightness != nil {
		t.Fatalf("state = %+v, err = %v (brightness must be unknown under auto lamp)", st, err)
	}
	if err := d.SetBrightness(ctx, 80); !errors.Is(err, panels.ErrAutoLamp) {
		t.Fatalf("err = %v, want ErrAutoLamp", err)
	}
	if f.Brightness != 30 {
		t.Fatalf("brightness = %d, want it untouched", f.Brightness)
	}
	f.AutoLamp = false
	if err := d.SetBrightness(ctx, 80); err != nil {
		t.Fatal(err)
	}
	if st, err = d.Query(ctx); err != nil || st.Brightness == nil || *st.Brightness != 80 {
		t.Fatalf("state = %+v, err = %v", st, err)
	}
}

func TestMDCSetIDZeroIsFFOnWire(t *testing.T) {
	// 0x11 + 0xFF + 1 + 1 = 0x112, checksum 0x12
	sp := &stubPort{}
	_ = newMDC(sp, 0, (&recSleeper{}).sleep).SetPower(context.Background(), true)
	if want := []byte{0xAA, 0x11, 0xFF, 0x01, 0x01, 0x12}; len(sp.wrote) == 0 || !bytes.Equal(sp.wrote[0], want) {
		t.Fatalf("wrote % X, want % X", sp.wrote, want)
	}
	f := &fakepanel.Panel{SetID: 0, Power: true, Input: "hdmi3"}
	st, err := newMDC(f.Port(), 0, (&recSleeper{}).sleep).Query(context.Background())
	if err != nil || st.Power != "on" || st.Input != "hdmi3" {
		t.Fatalf("set ID 0 round trip: %+v, %v", st, err)
	}
	// 0xFE (broadcast) is never sent
	for _, id := range []int{0, 1, 253} {
		sp := &stubPort{}
		_ = newMDC(sp, id, (&recSleeper{}).sleep).SetPower(context.Background(), true)
		if sp.wrote[0][2] == 0xFE {
			t.Fatalf("set ID %d sent 0xFE", id)
		}
	}
}

func TestMDCQueryMapsGetOnlyInputsAndReboot(t *testing.T) {
	ctx := context.Background()
	for code, want := range map[byte]string{0x22: "hdmi1", 0x24: "hdmi2", 0x31: "hdmi3", 0x33: "hdmi4"} {
		sp := &seqPort{replies: [][]byte{mdcAckFrame(1, 0x11, 1), mdcAckFrame(1, 0x14, code), mdcAckFrame(1, 0x58, 0x20), mdcAckFrame(1, 0x12, 30), mdcAckFrame(1, 0x13, 1)}}
		st, err := newMDC(sp, 1, (&recSleeper{}).sleep).Query(ctx)
		if err != nil || st.Input != want || st.Brightness == nil || *st.Brightness != 0x20 {
			t.Errorf("code %#x: %+v, %v", code, st, err)
		}
	}
	// power reply 2 = rebooting: transitional, and nothing more is asked
	sp := &seqPort{replies: [][]byte{mdcAckFrame(1, 0x11, 2)}}
	st, err := newMDC(sp, 1, (&recSleeper{}).sleep).Query(ctx)
	if err != nil || st.Power != "turning_on" || len(sp.wrote) != 1 {
		t.Fatalf("state = %+v, err = %v, writes = %d", st, err, len(sp.wrote))
	}
}
