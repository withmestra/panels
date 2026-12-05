// SPDX-License-Identifier: Apache-2.0

//go:build !windows && !(linux && !android) && !(darwin && !ios)

package panels

// openByPath is for Windows, Linux and macOS; nowhere else opens a serial port.
func openByPath(path string, line serialLine) (Port, error) { return nil, ErrUnsupported }
