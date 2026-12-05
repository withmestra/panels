// SPDX-License-Identifier: Apache-2.0

//go:build windows

package panels

import (
	"fmt"
	"strings"
)

// openByPath opens the COM port named COMn or \\.\COMn, n from 1 to 256 with no leading zero.
func openByPath(path string, line serialLine) (Port, error) {
	n, ok := comNumber(strings.TrimPrefix(path, `\\.\`))
	if !ok {
		return nil, fmt.Errorf("%w: %s is not COM1 to COM%d", ErrPortFailed, path, maxCOM)
	}
	return openSerial(n, line)
}
