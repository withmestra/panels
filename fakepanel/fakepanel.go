// SPDX-License-Identifier: Apache-2.0

// Package fakepanel is an in-memory panel simulator, with a TCP server so a program on another machine can talk to it
// as if it were a panel. It speaks a panel profile: it knows a request by building every frame the profile can send
// (Encode) and answers with the profile's own reply templates (Respond). The profile is Profile, else the built-in
// named by Model ("" is "samsung-mdc").
//
// It plays any profile whose protocol has no session of its own (no greeting or password before the first command):
// the built-ins samsung-mdc, lg, nec, philips-sicp, sony and panasonic (serial, in memory only). It does not play
// pjlink or panasonic-lan, which open a session; CanPlay says which models Serve and ServeLAN can serve.
package fakepanel

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"withmestra.com/panels"
	"withmestra.com/panels/profile"
)

// Faults make the fake panel misbehave, to test how a controller copes with a bad panel. Set them before the panel
// is served.
type Faults struct {
	Silent        bool // answers nothing at all
	Garbage       bool // answers every request with bytes that are not a reply
	IgnorePowerOn bool // acknowledges a power-on but stays off
	NAKNext       bool // refuses the next command it understands, once (then cleared)
	IgnoreInput   bool // acknowledges an input set but keeps the old input
}

// Panel is a simulated display panel: its state (power, input, backlight, volume, mute), the protocol it speaks and the
// faults it has. Fill in the fields before first use; Port gives an in-memory connection to it and ServeLAN serves it
// over TCP. It is safe to use from several goroutines through those, and State reads its state under its lock.
type Panel struct {
	Model      string
	Profile    profile.Profile // the protocol; zero = the built-in for Model
	SetID      int
	Power      bool
	Input      string
	Brightness int  // backlight 0-100 (Samsung 0x58, LG mg)
	AutoLamp   bool // Samsung: auto lamp or dynamic contrast owns the backlight; 0x58 reads 0xFF
	Volume     int
	Muted      bool
	MuteNA     bool // Samsung: mute 0x13 reads 0xFF (unavailable)
	BootDelay  time.Duration
	Clock      interface{ Now() time.Time }
	Faults     Faults
	// OnFrame, if set, is told every whole frame ServeLAN reads and what the panel answered (nil for silence).
	OnFrame func(in, out []byte)

	mu        sync.Mutex
	bootUntil time.Time

	reqOnce sync.Once
	reqs    []request // every frame the profile can send, built on first use (Profile and SetID fixed from then on)
}

// request is one frame the profile can send, and what it means.
type request struct {
	cmd   string
	value int // the profile's value
	frame []byte
}

const maxFrame = 256

// prof is the profile the panel speaks, or an error when Model names no built-in.
func (p *Panel) prof() (profile.Profile, error) {
	if p.Profile.ID != "" {
		return p.Profile, nil
	}
	id := p.Model
	if id == "" {
		id = "samsung-mdc"
	}
	b, ok := profile.Builtin(id)
	if !ok {
		return profile.Profile{}, fmt.Errorf("fakepanel: no built-in profile %q", id)
	}
	return b, nil
}

// CanPlay says whether Serve can play the built-in model on the network: it exists, has a network transport, and its
// protocol has no session of its own (a greeting or password before the first command), which the fake does not play.
func CanPlay(model string) bool {
	p, ok := profile.Builtin(model)
	return ok && CanPlayProfile(p)
}

// CanPlayProfile says whether ServeProfile can play p on the network: it has a network transport, and its protocol has
// no session of its own (a greeting or password before the first command), which the fake does not play.
func CanPlayProfile(p profile.Profile) bool {
	return p.Transport.LAN != nil && (p.Session == profile.SessionNone || p.Session == "")
}

// requests builds every frame the profile can send for this panel's set ID.
func (p *Panel) requests() []request {
	p.reqOnce.Do(func() {
		pr, err := p.prof()
		if err != nil {
			return // no profile: no request is known, and every frame is met with silence
		}
		for _, cmd := range profile.CommandNames() {
			if !pr.Has(cmd) {
				continue
			}
			var values []int
			switch cmd {
			case "brightness", "volume":
				for v := 0; v <= 100; v++ {
					values = append(values, v)
				}
			case "mute":
				values = []int{0, 1}
			case "input":
				for _, code := range pr.Inputs {
					values = append(values, code)
				}
			default:
				values = []int{0}
			}
			for _, v := range values {
				if b, err := pr.Encode(cmd, p.SetID, v); err == nil {
					p.reqs = append(p.reqs, request{cmd, v, b})
				}
			}
		}
	})
	return p.reqs
}

func (p *Panel) now() time.Time {
	if p.Clock != nil {
		return p.Clock.Now()
	}
	return time.Now()
}

// State is the panel's power, input, backlight, volume and mute, read under its lock, for a printer that runs on
// another goroutine than the one serving a frame.
func (p *Panel) State() (power bool, input string, brightness, volume int, muted bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Power, p.Input, p.Brightness, p.Volume, p.Muted
}

// setPower must be called with mu held.
func (p *Panel) setPower(on bool) {
	if on && !p.Power {
		p.bootUntil = p.now().Add(p.BootDelay)
	}
	p.Power = on
}

// PressRemote is someone using the IR remote.
func (p *Panel) PressRemote(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.setPower(on)
}

func b2b(b bool) byte {
	if b {
		return 1
	}
	return 0
}

// handle answers one whole host frame, or returns nil for silence. A well-formed request for this set ID whose
// value is out of range (one the profile would never send: a level past the scale, an unknown input code, a
// mute value that is neither on nor off) gets a NAK, as a panel refuses it. Any other frame that is not one the
// profile can send for this set ID is silence, as a panel ignores another set's request.
func (p *Panel) handle(frame []byte) []byte {
	var r *request
	for i, q := range p.requests() {
		if bytes.Equal(q.frame, frame) {
			r = &p.reqs[i]
			break
		}
	}
	pr, err := p.prof()
	if err != nil {
		return nil
	}
	if r == nil {
		cmd, _, ok := pr.DecodeRequest(p.SetID, frame)
		if !ok {
			return nil
		}
		p.mu.Lock()
		silent := p.Faults.Silent
		p.mu.Unlock()
		if silent {
			return nil
		}
		b, _ := pr.Respond(cmd, p.SetID, profile.ReplyNAK, 0)
		return b
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.Faults.Silent {
		return nil
	}
	if p.Faults.Garbage {
		if pr.Reply.End.Kind == profile.EndTerminator {
			return []byte("garbage\x00\x01 not a reply")
		}
		return []byte{0xDE, 0xAD, 0xBE, 0xEF, 0x00, 0x01, 0x02, 0x03}
	}
	nak := func() []byte {
		b, _ := pr.Respond(r.cmd, p.SetID, profile.ReplyNAK, 0)
		return b
	}
	ok := func(wire int) []byte {
		b, _ := pr.Respond(r.cmd, p.SetID, profile.ReplyOK, wire)
		return b
	}
	read := func(wire int) []byte {
		b, _ := pr.Respond(r.cmd, p.SetID, profile.ReplyRead, wire)
		return b
	}
	// mapped is the wire value a special state is read as, from the query's map.
	mapped := func(state string) []byte {
		for k, v := range pr.Commands[r.cmd].Map {
			if v == state {
				if n, err := strconv.Atoi(k); err == nil {
					return read(n)
				}
			}
		}
		return nil
	}
	level := func(set string, v int) []byte {
		if v < 0 || v > 100 {
			v = 0
		}
		w, _ := pr.Wire(set, v)
		return read(w)
	}
	if p.Faults.NAKNext {
		p.Faults.NAKNext = false
		return nak()
	}
	if p.now().Before(p.bootUntil) && r.cmd != "powerOn" && r.cmd != "powerOff" {
		return nak()
	}
	switch r.cmd {
	case "powerOn", "powerOff":
		on := r.cmd == "powerOn"
		if !(on && p.Faults.IgnorePowerOn) {
			p.setPower(on)
		}
		return ok(int(b2b(on)))
	case "powerQuery":
		if p.Power {
			return mapped("on")
		}
		return mapped("off")
	case "input":
		for name, code := range pr.Inputs {
			if code == r.value && !p.Faults.IgnoreInput {
				p.Input = name
			}
		}
		return ok(r.value)
	case "inputQuery":
		in := p.Input
		if in == "" {
			in = "hdmi1"
		}
		return read(pr.Inputs[in])
	case "brightness":
		if p.AutoLamp {
			return nak()
		}
		p.Brightness = r.value
		w, _ := pr.Wire("brightness", r.value)
		return ok(w)
	case "brightnessQuery":
		if p.AutoLamp {
			return mapped("auto")
		}
		return level("brightness", p.Brightness)
	case "volume":
		p.Volume = r.value
		w, _ := pr.Wire("volume", r.value)
		return ok(w)
	case "volumeQuery":
		return level("volume", p.Volume)
	case "mute":
		p.Muted = r.value == 1
		w, _ := pr.Wire("mute", r.value)
		return ok(w)
	case "muteQuery":
		if p.MuteNA {
			return mapped("unavailable")
		}
		w, _ := pr.Wire("mute", int(b2b(p.Muted)))
		return read(w)
	}
	return nak()
}

// readFrame is the one bounded reader both the in-memory port and the LAN
// server use: stop when done, ErrBadReply past max.
func readFrame(next func() (byte, error), max int, done func([]byte) bool) ([]byte, error) {
	var buf []byte
	for {
		b, err := next()
		if err != nil {
			return nil, err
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

// Port is the in-memory connection to the panel.
func (p *Panel) Port() panels.Port { return &memPort{p: p} }

type memPort struct {
	mu  sync.Mutex
	p   *Panel
	out []byte
}

func (m *memPort) Write(b []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.out = nil // request/response: a stale reply never survives a new request
	r := bytes.NewReader(b)
	for r.Len() > 0 {
		f, err := readFrame(r.ReadByte, maxFrame, m.p.requestDone())
		if err != nil {
			break
		}
		m.out = append(m.out, m.p.handle(f)...)
	}
	return len(b), nil
}

func (m *memPort) ReadFrame(ctx context.Context, max int, done func([]byte) bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.p.Faults.Silent {
		return nil, panels.ErrTimeout
	}
	i := 0
	next := func() (byte, error) {
		if i >= len(m.out) {
			return 0, panels.ErrTimeout
		}
		b := m.out[i]
		i++
		return b, nil
	}
	buf, err := readFrame(next, max, done)
	m.out = m.out[i:]
	return buf, err
}

func (m *memPort) Close() error { return nil }

// ServeLAN serves the same panel over TCP until ctx ends or ln fails. It returns an error at once, without serving,
// when Model names no built-in profile.
func (p *Panel) ServeLAN(ctx context.Context, ln net.Listener) error {
	if _, err := p.prof(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	conns := map[net.Conn]struct{}{}
	stop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-stop:
		}
		ln.Close()
		mu.Lock()
		for c := range conns {
			c.Close()
		}
		mu.Unlock()
	}()
	defer func() { close(stop); wg.Wait() }()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		mu.Lock()
		if ctx.Err() != nil {
			mu.Unlock()
			c.Close()
			return nil
		}
		conns[c] = struct{}{}
		mu.Unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { mu.Lock(); delete(conns, c); mu.Unlock(); c.Close() }()
			br := bufio.NewReaderSize(c, maxFrame)
			for {
				f, err := readFrame(br.ReadByte, maxFrame, p.requestDone())
				if err != nil {
					if errors.Is(err, panels.ErrBadReply) {
						continue // oversize junk: drop it and keep listening
					}
					return // EOF or closed
				}
				out := p.handle(f)
				if p.OnFrame != nil {
					p.OnFrame(f, out)
				}
				if len(out) > 0 {
					if _, err := c.Write(out); err != nil {
						return
					}
				}
			}
		}()
	}
}

// requestDone is the end-of-request test: the buffer is a whole request when it is one of the frames the
// profile can send or a well-formed request with any value (DecodeRequest), and junk (which handle then
// ignores) when no such frame starts with it.
func (p *Panel) requestDone() func([]byte) bool {
	pr, err := p.prof()
	if err != nil {
		return func([]byte) bool { return true } // no profile: every byte is a frame, and handle ignores it
	}
	return func(b []byte) bool {
		for _, q := range p.requests() {
			if bytes.Equal(q.frame, b) {
				return true
			}
		}
		if _, _, ok := pr.DecodeRequest(p.SetID, b); ok {
			return true
		}
		for _, q := range p.requests() {
			if bytes.HasPrefix(q.frame, b) {
				return false
			}
		}
		return !pr.RequestPrefix(p.SetID, b)
	}
}
