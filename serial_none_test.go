// SPDX-License-Identifier: Apache-2.0

//go:build !windows && (!linux || android)

package panels

import (
	"errors"
	"testing"
)

func TestSerialOtherUnsupported(t *testing.T) {
	if _, err := openSerial(3, serialLine{Baud: 9600, DataBits: 8, Parity: "none", StopBits: 1}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}
