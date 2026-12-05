// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels

import (
	"errors"
	"testing"
)

// A port that isn't there, isn't a serial port or has gone away is a failed port.
func TestSerialFailures(t *testing.T) {
	if _, err := openSerial(9999, line()); !errors.Is(err, ErrPortFailed) {
		t.Errorf("no device: %v", err)
	}
	for _, dev := range []string{"/dev/null", "/dev/no-such-port"} {
		if _, err := openTTY(dev, line()); !errors.Is(err, ErrPortFailed) {
			t.Errorf("%s: %v", dev, err)
		}
	}
	_, dev, _ := pty(t)
	p, err := openTTY(dev, serialLine{Baud: 9600, DataBits: 8, Parity: "odd", StopBits: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(p.Close(), p.Close()); err != nil {
		t.Errorf("closing twice: %v", err)
	}
	if _, err := p.Write([]byte("x")); !errors.Is(err, ErrPortFailed) {
		t.Errorf("a write to a closed port: %v", err)
	}
}
