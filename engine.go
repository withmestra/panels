// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"withmestra.com/panels/profile"
)

// The one driver. Every frame is built by the profile's Encode and every reply
// read by its Match; this file adds only I/O, retries and the session greeting.
// Raw bytes never leave it: State holds enums and levels only.

// greeter is a Port that runs a session greeting on each fresh connection,
// after the dial and before the first byte is written (lanPort).
type greeter interface {
	setGreeting(g func(ctx context.Context, p Port) error)
}

type profileDriver struct {
	p     Port
	prof  profile.Profile
	setID int
	sleep Sleeper
	tries int
	gap   time.Duration
}

// NewProfileDriver returns the driver for a validated profile and set ID.
func NewProfileDriver(p Port, prof profile.Profile, setID int, sleep Sleeper) Driver {
	if sleep == nil {
		sleep = RealSleeper
	}
	if g, ok := p.(greeter); ok {
		switch prof.Session {
		case profile.SessionPJLink:
			g.setGreeting(pjlinkGreeting)
		case profile.SessionNTControl:
			g.setGreeting(ntcontrolGreeting)
		}
	}
	tries := prof.Timing.Tries
	if tries < 1 {
		tries = 1
	}
	return &profileDriver{p: p, prof: prof, setID: setID, sleep: sleep, tries: tries,
		gap: time.Duration(prof.Timing.GapMs) * time.Millisecond}
}

// pjlinkGreeting reads the PJLink greeting line. "PJLINK 0" goes on; "PJLINK 1
// <seed>" asks for a password this library does not send; anything else is a bad reply.
// (PJLink Specifications Version 1.04, §5.1 and §5.2.)
func pjlinkGreeting(ctx context.Context, p Port) error { return greeting(ctx, p, "PJLINK") }

// ntcontrolGreeting is Panasonic LAN control Protocol 2's: "NTCONTROL 0" (non-protected mode) goes on;
// "NTCONTROL 1 <random>" (protected mode) asks for a password this library does not send. (Panasonic "LAN Control
// Protocol", §3.1 and §3.2.)
func ntcontrolGreeting(ctx context.Context, p Port) error { return greeting(ctx, p, "NTCONTROL") }

// greeting reads one CR-ended greeting line: "<word> 0" goes on, "<word> 1 <seed>" is ErrAuthRequired, and
// anything else is a bad reply.
func greeting(ctx context.Context, p Port, word string) error {
	buf, err := p.ReadFrame(ctx, profile.MaxReplyBytes, func(b []byte) bool { return b[len(b)-1] == '\r' })
	if err != nil {
		if errors.Is(err, ErrBadReply) {
			return ErrBadReply
		}
		return ErrTimeout
	}
	s := string(buf)
	switch {
	case s == word+" 0\r":
		return nil
	case strings.HasPrefix(s, word+" 1 "):
		return ErrAuthRequired
	}
	return ErrBadReply
}

// Caps follows from which commands the profile has.
func (d *profileDriver) Caps() Caps {
	h := d.prof.Has
	return Caps{
		Power:      h("powerOn") && h("powerOff"),
		Input:      h("input"),
		InputRead:  h("input") && h("inputQuery"),
		Brightness: h("brightness"),
		Query:      h("powerQuery"),
		Volume:     h("volume"),
		Mute:       h("mute"),
	}
}

// trace is what one exchange put on the wire, kept for a panel test only.
type trace struct {
	sent, reply []byte // the frame built, and the last bytes read (the answer segment)
	try         int    // the try that ended it, 1..tries
}

// exchange sends one command and returns its matched reply. It sends up to
// timing.tries times, timing.gapMs apart through the Sleeper, retrying only on
// a NAK or a timeout; the last error wins.
func (d *profileDriver) exchange(ctx context.Context, cmd string, value int) (profile.Reply, error) {
	r, _, err := d.exchangeTraced(ctx, cmd, value, false)
	return r, err
}

// exchangeTraced is exchange; with keep it also holds the bytes read (a panel test's), which cost a copy.
func (d *profileDriver) exchangeTraced(ctx context.Context, cmd string, value int, keep bool) (profile.Reply, trace, error) {
	var tr trace
	frame, err := d.prof.Encode(cmd, d.setID, value)
	if err != nil {
		return profile.Reply{}, tr, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	tr.sent = frame
	for try := 0; try < d.tries; try++ {
		if try > 0 {
			if serr := d.sleep(ctx, d.gap); serr != nil {
				return profile.Reply{}, tr, serr
			}
		}
		if cerr := ctx.Err(); cerr != nil {
			return profile.Reply{}, tr, cerr
		}
		tr.try, tr.reply = try+1, nil
		var r profile.Reply
		var raw *[]byte
		if keep {
			raw = &tr.reply
		}
		r, err = d.once(ctx, cmd, frame, raw)
		if err == nil {
			return r, tr, nil
		}
		if !errors.Is(err, ErrNAK) && !errors.Is(err, ErrTimeout) {
			return profile.Reply{}, tr, err
		}
	}
	return profile.Reply{}, tr, err
}

// Exchanger is a panel test's hook on a profile driver: one command with the profile's own retries, with the
// bytes it sent and the last it read. It is for a panel test only; nothing else in this library reads raw bytes.
type Exchanger interface {
	// Exchange sends cmd once (value is the level, input code or mute value a set carries) and returns the frame
	// sent, the last reply read (at most MaxReplyBytes), the matched reply and the try that ended it.
	Exchange(ctx context.Context, cmd string, value int) (sent, reply []byte, r profile.Reply, try int, err error)
	// InputCode is the wire code of a named input of the profile.
	InputCode(name string) (int, bool)
}

func (d *profileDriver) Exchange(ctx context.Context, cmd string, value int) (sent, reply []byte, r profile.Reply, try int, err error) {
	r, tr, err := d.exchangeTraced(ctx, cmd, value, true)
	reply = tr.reply
	if len(reply) > profile.MaxReplyBytes {
		reply = reply[:profile.MaxReplyBytes]
	}
	return tr.sent, reply, r, tr.try, err
}

func (d *profileDriver) InputCode(name string) (int, bool) {
	c, ok := d.prof.Inputs[name]
	return c, ok
}

// once is one try. raw, when not nil, receives the bytes the try read, whether or not they matched.
func (d *profileDriver) once(ctx context.Context, cmd string, frame []byte, raw *[]byte) (profile.Reply, error) {
	if _, err := d.p.Write(frame); err != nil {
		switch {
		case errors.Is(err, ErrTimeout), errors.Is(err, ErrPortFailed), errors.Is(err, ErrAuthRequired), errors.Is(err, ErrBadReply), errors.Is(err, ErrNotLocal):
			return profile.Reply{}, err // unchanged: a LAN host that refuses, is unreachable or is silent must look the same
		}
		return profile.Reply{}, fmt.Errorf("%w: %v", ErrPortFailed, err)
	}
	max := d.prof.Reply.MaxBytes
	if max < 1 || max > profile.MaxReplyBytes {
		max = profile.MaxReplyBytes
	}
	// Unsolicited frames the profile names in ignore are skipped inside this one read, so the answer still has
	// to arrive within the same read (one LAN read deadline) and at most MaxIgnoredFrames are skipped.
	off, skipped := 0, 0
	done := d.prof.Complete
	if len(d.prof.Ignore) > 0 {
		max *= 1 + profile.MaxIgnoredFrames
		done = func(b []byte) bool {
			seg := b[off:]
			if !d.prof.Complete(seg) {
				return false
			}
			if skipped < profile.MaxIgnoredFrames && d.prof.Ignorable(cmd, d.setID, seg) {
				off, skipped = len(b), skipped+1
				return false
			}
			return true
		}
	}
	buf, err := d.p.ReadFrame(ctx, max, done)
	if err != nil {
		switch {
		case errors.Is(err, ErrTimeout), errors.Is(err, ErrBadReply), errors.Is(err, ErrPortFailed):
			return profile.Reply{}, err
		case ctx.Err() != nil:
			return profile.Reply{}, ctx.Err()
		}
		return profile.Reply{}, fmt.Errorf("%w: %v", ErrPortFailed, err)
	}
	if raw != nil {
		*raw = append([]byte(nil), buf[off:]...)
	}
	r, err := d.prof.Match(cmd, d.setID, buf[off:])
	if err != nil {
		// Bytes that did not match may be followed by more (a second status frame): drop the connection so
		// they are never read as the next command's answer. Serial purges before each write.
		if dp, ok := d.p.(interface{ drop() }); ok {
			dp.drop()
		}
		return profile.Reply{}, ErrBadReply
	}
	if r.Kind == profile.ReplyNAK {
		return profile.Reply{}, ErrNAK
	}
	return r, nil
}

// set sends a set command and wants an acknowledgement.
func (d *profileDriver) set(ctx context.Context, cmd string, value int) error {
	if !d.prof.Has(cmd) {
		return ErrUnsupported
	}
	r, err := d.exchange(ctx, cmd, value)
	if err != nil {
		return err
	}
	if r.Kind != profile.ReplyOK {
		return ErrBadReply
	}
	return nil
}

// query sends a query and wants a read reply.
func (d *profileDriver) query(ctx context.Context, cmd string) (profile.Reply, error) {
	r, err := d.exchange(ctx, cmd, 0)
	if err != nil {
		return profile.Reply{}, err
	}
	if r.Kind != profile.ReplyRead {
		return profile.Reply{}, ErrBadReply
	}
	return r, nil
}

func (d *profileDriver) SetPower(ctx context.Context, on bool) error {
	if on {
		return d.set(ctx, "powerOn", 0)
	}
	return d.set(ctx, "powerOff", 0)
}

func (d *profileDriver) SetInput(ctx context.Context, input string) error {
	code, ok := d.prof.Inputs[input]
	if !ok || !d.prof.Has("input") {
		return ErrUnsupported
	}
	return d.set(ctx, "input", code)
}

// canReadAuto reports whether the profile can say the backlight is under the
// panel's automatic control (a brightnessQuery map state "auto").
func (d *profileDriver) canReadAuto() bool {
	c, ok := d.prof.Commands["brightnessQuery"]
	if !ok {
		return false
	}
	for _, s := range c.Map {
		if s == "auto" {
			return true
		}
	}
	return false
}

func (d *profileDriver) SetBrightness(ctx context.Context, percent int) error {
	if percent < 0 || percent > 100 {
		return fmt.Errorf("%w: brightness %d", ErrUnsupported, percent)
	}
	if !d.prof.Has("brightness") {
		return ErrUnsupported
	}
	// When the panel can report auto lamp, read first: under automatic control a
	// manual value would do nothing, so say so instead of reporting success.
	if d.canReadAuto() {
		r, err := d.query(ctx, "brightnessQuery")
		if err != nil {
			return err
		}
		if r.State == "auto" {
			return ErrAutoLamp
		}
	}
	return d.set(ctx, "brightness", percent)
}

func (d *profileDriver) SetVolume(ctx context.Context, percent int) error {
	if percent < 0 || percent > 100 {
		return fmt.Errorf("%w: volume %d", ErrUnsupported, percent)
	}
	return d.set(ctx, "volume", percent)
}

func (d *profileDriver) SetMute(ctx context.Context, muted bool) error {
	v := 0
	if muted {
		v = 1
	}
	return d.set(ctx, "mute", v)
}

// Query asks power first and stops unless the panel is on. Input, brightness,
// volume and mute follow in that order, each only if the profile has it; a NAK
// leaves that field unset, and any other error fails the whole query.
func (d *profileDriver) Query(ctx context.Context) (State, error) {
	st := State{Power: "unknown"}
	r, err := d.query(ctx, "powerQuery")
	if err != nil {
		return State{}, err
	}
	switch r.State {
	case "on", "off", "turning_on":
		st.Power = r.State // turning_on is transitional: the controller waits and asks again
	}
	if st.Power != "on" {
		return st, nil
	}
	// best runs an optional query; ok false means skip (absent or NAK).
	best := func(cmd string) (profile.Reply, bool, error) {
		if !d.prof.Has(cmd) {
			return profile.Reply{}, false, nil
		}
		r, err := d.query(ctx, cmd)
		switch {
		case err == nil:
			return r, true, nil
		case errors.Is(err, ErrNAK):
			return profile.Reply{}, false, nil
		}
		return profile.Reply{}, false, err
	}
	if r, ok, err := best("inputQuery"); err != nil {
		return State{}, err
	} else if ok && r.State != "unknown" {
		st.Input = r.State
	}
	if r, ok, err := best("brightnessQuery"); err != nil {
		return State{}, err
	} else if ok && r.Value != nil { // "auto": the panel owns the backlight, brightness unknown
		b := *r.Value
		st.Brightness = &b
	}
	// Sound: anything unread stays nil; the controller reads an unknown sound
	// state as muted and never invents a level.
	if r, ok, err := best("volumeQuery"); err != nil {
		return State{}, err
	} else if ok && r.Value != nil {
		v := *r.Value
		st.Volume = &v
	}
	if r, ok, err := best("muteQuery"); err != nil {
		return State{}, err
	} else if ok {
		switch r.State {
		case "on", "off":
			m := r.State == "on"
			st.Muted = &m
		} // "unavailable": Muted stays unset
	}
	return st, nil
}
