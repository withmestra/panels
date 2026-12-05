// SPDX-License-Identifier: Apache-2.0

// Package panels drives a display panel's own control port (power, input,
// brightness, sound) over a Port. Replies from a panel are untrusted bytes:
// every read is bounded, every length and checksum is checked, and anything
// odd fails closed with one of the errors below.
package panels

import (
	"context"
	"errors"
	"time"
)

// Port is a byte pipe to one panel (LAN or serial).
type Port interface {
	Write(p []byte) (int, error)
	// ReadFrame reads one reply: it returns when done(buf) is true, ErrTimeout after the
	// port's reply timeout, and ErrBadReply once max bytes are read without done.
	ReadFrame(ctx context.Context, max int, done func(buf []byte) bool) ([]byte, error)
	Close() error
}

// Caps says what a driver can do. InputRead: a query reports the input; without it the input can be set but
// never confirmed (write-only).
type Caps struct{ Power, Input, InputRead, Brightness, Query, Volume, Mute bool }

// State is what a query learned. Power is "on", "off", "turning_on" or
// "unknown". "turning_on" is transitional: the panel reports it is rebooting
// or starting (Samsung MDC power reply 2), so the controller should wait and
// ask again rather than send a command or count a failure. Input is a known
// input name or "" when the panel did not say or the code is unknown.
// Brightness is the backlight level, nil when unknown (for example while a
// Samsung panel's auto lamp or dynamic contrast owns the backlight).
type State struct {
	Power      string
	Input      string
	Brightness *int
	Volume     *int
	Muted      *bool
}

// Driver controls one panel. A Driver is not safe for concurrent use: make one call at a time, and close the
// connection it came from (the io.Closer that Open returns) only after every call has returned.
type Driver interface {
	Caps() Caps
	SetPower(ctx context.Context, on bool) error
	SetInput(ctx context.Context, input string) error // ErrUnsupported for an input the model lacks
	SetBrightness(ctx context.Context, percent int) error
	SetVolume(ctx context.Context, percent int) error // 0..100
	SetMute(ctx context.Context, muted bool) error
	Query(ctx context.Context) (State, error)
}

// Errors a Driver and a Port return. Test for them with errors.Is: an error may wrap one with more detail.
var (
	// ErrTimeout: the panel gave no reply in time. A LAN port reports every dial, write and read failure as this, so a
	// refused port, an unreachable host and a silent panel look the same.
	ErrTimeout = errors.New("panels: no reply in time")
	// ErrNAK: the panel answered, and the answer was a refusal of the command.
	ErrNAK = errors.New("panels: command refused")
	// ErrUnsupported: the panel, its profile or this platform cannot do what was asked (an input the model lacks, a
	// command the profile has no template for, a serial port by COM number on a platform without COM names).
	ErrUnsupported = errors.New("panels: not supported by this panel")
	// ErrBadReply: the panel's reply could not be trusted: it was longer than the bound, or its length, checksum or
	// shape was wrong.
	ErrBadReply = errors.New("panels: bad reply")
	// ErrAutoLamp: the backlight is under the panel's automatic control (Samsung
	// auto lamp or dynamic contrast), so a manual brightness set would do nothing.
	ErrAutoLamp = errors.New("panels: backlight is under automatic control")
	// ErrPortFailed: the serial port could not be opened, or failed while in use (missing, not a serial device,
	// unplugged, or held by another program).
	ErrPortFailed = errors.New("panels: port failed")
	// ErrAuthRequired: the panel asks for a network password (PJLink "PJLINK 1", Panasonic "NTCONTROL 1"),
	// which this library does not send.
	ErrAuthRequired = errors.New("panels: asks for a password")
	// ErrNotLocal: the panel's address is not on this host's own network (one of its interface subnets), or is the
	// host itself or its gateway. Nothing is dialled.
	ErrNotLocal = errors.New("panels: not on this computer's network")
)

// Sleeper waits d or until ctx ends. It is injected so retry gaps never use
// the wall clock in tests.
type Sleeper func(ctx context.Context, d time.Duration) error

// RealSleeper waits on the wall clock.
func RealSleeper(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
