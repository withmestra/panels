// SPDX-License-Identifier: Apache-2.0

//go:build !windows && !(darwin && !ios) && (!linux || android)

package panels

// openSerial is for Windows and Linux. An Android app cannot open a serial device node (the system's SELinux policy gives an
// app no access to /dev/tty*: the only serial an app reaches is a USB one, through the USB Host API); macOS opens a port by device path (OpenDevice), never by COMn.
func openSerial(com int, line serialLine) (Port, error) { return nil, ErrUnsupported }
