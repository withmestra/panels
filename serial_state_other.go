// SPDX-License-Identifier: Apache-2.0

//go:build !linux || android

package panels

// openSerialState is openSerial. Only Linux makes up COM numbers, so there is no state to keep (WithSerialState does
// nothing here).
func openSerialState(com int, line serialLine, _ string) (Port, error) { return openSerial(com, line) }
