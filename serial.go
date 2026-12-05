// SPDX-License-Identifier: Apache-2.0

package panels

import "time"

// serialLine is the line a profile asks for.
type serialLine struct {
	Baud     int
	DataBits int    // 7 or 8
	Parity   string // none | even | odd
	StopBits int    // 1 or 2
	Reply    time.Duration
}
