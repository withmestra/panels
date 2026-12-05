// SPDX-License-Identifier: Apache-2.0

package panels_test

import (
	"withmestra.com/panels"
	"withmestra.com/panels/profile"
)

// newBuiltin runs the engine over a built-in profile: the one path the Samsung MDC and LG panels take.
func newBuiltin(id string, p panels.Port, setID int, sleep panels.Sleeper) panels.Driver {
	prof, ok := profile.Builtin(id)
	if !ok {
		panic("no built-in " + id)
	}
	return panels.NewProfileDriver(p, prof, setID, sleep)
}

func newMDC(p panels.Port, setID int, sleep panels.Sleeper) panels.Driver {
	return newBuiltin("samsung-mdc", p, setID, sleep)
}

func newLG(p panels.Port, setID int, sleep panels.Sleeper) panels.Driver {
	return newBuiltin("lg", p, setID, sleep)
}

// mdcFrame is a Samsung MDC frame: AA cmd id len data chk, the checksum leaving out the header.
func mdcFrame(cmd, id byte, data []byte) []byte {
	b := append([]byte{0xAA, cmd, id, byte(len(data))}, data...)
	var sum byte
	for _, c := range b[1:] {
		sum += c
	}
	return append(b, sum)
}
