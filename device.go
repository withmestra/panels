// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"fmt"
	"io"
)

// OpenDevice opens a panel's serial port by its device path (/dev/cu.* on macOS, /dev/tty* on Linux, COMn or \\.\COMn on
// Windows) instead of by COM number, and returns the driver as Open does. cfg is a serial config whose Port is empty: the
// path is the port. It is for a command-line tool whose user names the device. A program that takes its config from a
// file or a service uses Open, which opens COMn only, so a config can never name a path. Anything that is not a character
// device (on Unix) or a COM port (on Windows) is refused with ErrPortFailed; an invalid cfg wraps ErrBadConfig; a platform
// with no serial support returns ErrUnsupported. The options are those of Open (those about LAN panels have no effect here).
//
// The Driver and the closer are not safe for concurrent use: make one call at a time, and call Close only after
// every other call on the Driver has returned.
func OpenDevice(ctx context.Context, path string, cfg Config, sleep Sleeper, opts ...Option) (Driver, io.Closer, error) {
	var o options
	for _, f := range opts {
		f(&o)
	}
	if cfg.Transport != "serial" {
		return nil, nil, badConfig("transport", "OpenDevice opens a serial port")
	}
	if cfg.Port != "" {
		return nil, nil, badConfig("port", "the device path is the port")
	}
	check := cfg
	check.Port = "COM1" // valid() wants a COM name; the path stands in for it
	if err := check.valid(nil); err != nil {
		return nil, nil, err
	}
	if path == "" {
		return nil, nil, fmt.Errorf("%w: no device path", ErrPortFailed)
	}
	return connect(ctx, cfg, sleep, o, func(line serialLine) (Port, error) { return openByPath(path, line) })
}
