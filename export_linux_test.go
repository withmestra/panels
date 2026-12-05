// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels

import "testing"

// UseTTYForSerial makes the serial port Open opens be the terminal dev, whatever COM is asked for.
// It replaces package state (openSerialPort), so tests that use it run serially, never with t.Parallel.
func UseTTYForSerial(t *testing.T, dev string) {
	t.Helper()
	old := openSerialPort
	openSerialPort = func(_ int, line serialLine, _ string) (Port, error) { return openTTY(dev, line) }
	t.Cleanup(func() { openSerialPort = old })
}

// PtyPair makes a pseudo-terminal: the test holds the master fd, the port opens the slave named. The master is closed
// when the test ends; closeMaster closes it earlier and is safe to call again.
func PtyPair(t *testing.T) (master int, slave string, closeMaster func()) { return pty(t) }
