// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// maxCOM is the highest COM number accepted (COM1..COM256).
const maxCOM = 256

// comNumber reads a plain "COMn" name (COM1..COM256, no leading zero) and returns n.
func comNumber(name string) (int, bool) {
	if !strings.HasPrefix(name, "COM") {
		return 0, false
	}
	digits := name[3:]
	if digits == "" || digits[0] == '0' {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1 || n > maxCOM || strconv.Itoa(n) != digits {
		return 0, false
	}
	return n, true
}

// Open validates cfg and returns a driver over the configured transport plus a
// closer for the connection. cfg.Profile is already resolved. Nothing is opened or dialled when it refuses:
//   - an invalid config returns an error wrapping ErrBadConfig;
//   - a LAN host that is not on this machine's own network (or is the machine or its gateway) returns ErrNotLocal,
//     unless WithAnyHost is given;
//   - a serial config on a platform that has no COMn names (macOS, and Android) returns ErrUnsupported: use
//     OpenDevice there;
//   - a serial port that cannot be opened returns an error wrapping ErrPortFailed.
//
// The Driver and the closer are not safe for concurrent use: make one call at a time, and call Close only after
// every other call on the Driver has returned. The ctx is used for the dial only (a LAN redial after a drop does not
// stop when ctx is cancelled); give each call on the Driver its own context to bound it.
func Open(ctx context.Context, cfg Config, sleep Sleeper, opts ...Option) (Driver, io.Closer, error) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	if err := cfg.valid(o.extraPorts); err != nil {
		return nil, nil, err
	}
	return connect(ctx, cfg, sleep, o, func(line serialLine) (Port, error) {
		n, ok := comNumber(cfg.Port)
		if !ok {
			return nil, fmt.Errorf("%w: port: must be COM1 to COM%d", ErrBadConfig, maxCOM)
		}
		return openSerialPort(n, line, o.serialState) // only the COM port the config names is ever opened
	})
}

// connect opens the transport of an already validated cfg and wraps it in the profile's driver; serial opens the
// serial port when the transport is serial.
func connect(ctx context.Context, cfg Config, sleep Sleeper, o options, serial func(serialLine) (Port, error)) (Driver, io.Closer, error) {
	prof := cfg.Profile
	reply := time.Duration(prof.Timing.ReplyMs) * time.Millisecond
	var line serialLine
	if s := prof.Transport.Serial; s != nil {
		line = serialLine{Baud: cfg.Baud, DataBits: s.DataBits, Parity: s.Parity, StopBits: s.StopBits, Reply: reply}
	}
	var (
		port Port
		err  error
	)
	switch cfg.Transport {
	case "lan":
		port, err = newLANPort(ctx, cfg.Host, prof.Transport.LAN.Port, reply, o)
		if err == nil && prof.Transport.LAN.ReconnectPerCommand {
			port.(*lanPort).perCommand = true
		}
	case "serial":
		port, err = serial(line)
	default:
		return nil, nil, fmt.Errorf("%w: transport", ErrBadConfig)
	}
	if err != nil {
		return nil, nil, err
	}
	d := NewProfileDriver(port, prof, cfg.SetID, sleep)
	return d, port, nil
}

// openSerialPort opens COMn, keeping adapter numbers in stateDir; tests replace it to see which port a config opens.
var openSerialPort = openSerialState

// readBounded reads one byte at a time (so it never swallows bytes past a
// frame) until done(buf) is true. It returns ErrBadReply once max bytes are
// read without done, and whatever error read returns otherwise.
func readBounded(ctx context.Context, max int, done func([]byte) bool, read func([]byte) (int, error)) ([]byte, error) {
	buf := make([]byte, 0, max)
	one := make([]byte, 1)
	for len(buf) < max {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := read(one)
		if n > 0 {
			buf = append(buf, one[0])
			if done(buf) {
				return buf, nil
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, ErrBadReply
}
