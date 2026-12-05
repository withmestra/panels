// SPDX-License-Identifier: Apache-2.0

//go:build (linux && !android) || (darwin && !ios)

package panels

import (
	"fmt"
	"os"
)

// openByPath opens the terminal device at path: it must exist and be a character device. openTTY then refuses a device
// that is not a terminal.
func openByPath(path string, line serialLine) (Port, error) {
	// The stat check is advisory (it can race a swap); the TIOCGETA in openTTY is the real gate.
	if fi, err := os.Stat(path); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return nil, fmt.Errorf("%w: %s is not a serial device", ErrPortFailed, path)
	}
	return openTTY(path, line)
}
