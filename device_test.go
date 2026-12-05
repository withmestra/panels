// SPDX-License-Identifier: Apache-2.0

package panels

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"withmestra.com/panels/profile"
)

func deviceConfig(t *testing.T) Config {
	t.Helper()
	for _, p := range profile.Builtins() {
		if p.Transport.Serial != nil && !p.NoControl() {
			return Config{Transport: "serial", Baud: p.Transport.Serial.Bauds[0], SetID: p.SetID.Min, Profile: p}
		}
	}
	t.Fatal("no serial profile")
	return Config{}
}

// OpenDevice names its port by path, so only a real serial device passes: not a file, a directory or a missing path,
// and not a COM name where paths are used.
func TestOpenDeviceRefusesWhatIsNotADevice(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := []string{"", file, dir, filepath.Join(dir, "missing"), "COM0", "COM257"}
	if runtime.GOOS != "windows" {
		paths = append(paths, "COM1", "../dev/null/x")
	}
	for _, path := range paths {
		d, c, err := OpenDevice(context.Background(), path, deviceConfig(t), nil)
		if err == nil {
			c.Close()
			t.Errorf("%q opened %v", path, d)
		} else if !errors.Is(err, ErrPortFailed) && !errors.Is(err, ErrUnsupported) {
			t.Errorf("%q: %v", path, err)
		}
	}
}

// A config that is not a serial one, or that already names a COM port, is a bad config: the path is the port.
func TestOpenDeviceChecksTheConfig(t *testing.T) {
	t.Parallel()
	cfg := deviceConfig(t)
	cfg.Transport = "lan"
	if _, _, err := OpenDevice(context.Background(), "/dev/null", cfg, nil); !errors.Is(err, ErrBadConfig) {
		t.Errorf("lan: %v", err)
	}
	cfg = deviceConfig(t)
	cfg.Port = "COM3"
	if _, _, err := OpenDevice(context.Background(), "/dev/null", cfg, nil); !errors.Is(err, ErrBadConfig) {
		t.Errorf("port set: %v", err)
	}
	cfg = deviceConfig(t)
	cfg.Baud = 1
	if _, _, err := OpenDevice(context.Background(), "/dev/null", cfg, nil); !errors.Is(err, ErrBadConfig) {
		t.Errorf("baud: %v", err)
	}
}
