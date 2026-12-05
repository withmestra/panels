// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// pty makes a pseudo-terminal pair: the test holds the master (the panel's end), the port opens the slave.
// closeMaster closes the master and may be called more than once (the test's cleanup calls it too), so a test that
// closes it early never closes a descriptor that has since been given to something else.
func pty(t *testing.T) (master int, slave string, closeMaster func()) {
	t.Helper()
	m, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	var once sync.Once
	closeMaster = func() { once.Do(func() { unix.Close(m) }) }
	t.Cleanup(closeMaster)
	if err := unix.IoctlSetPointerInt(m, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(m, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	return m, "/dev/pts/" + itoa(n), closeMaster
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func line() serialLine {
	return serialLine{Baud: 9600, DataBits: 8, Parity: "none", StopBits: 1, Reply: 200 * time.Millisecond}
}

// A command goes out as written (raw: no newline translation), and the reply is read back to its end mark.
func TestSerialRoundTrip(t *testing.T) {
	m, dev, _ := pty(t)
	p, err := openTTY(dev, line())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Write([]byte("ka 01 01\r")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 16)
	n, err := unix.Read(m, got)
	if err != nil || string(got[:n]) != "ka 01 01\r" {
		t.Fatalf("the panel got %q, %v", got[:n], err)
	}
	if _, err := unix.Write(m, []byte("a 01 OK01x\n")); err != nil {
		t.Fatal(err)
	}
	reply, err := p.ReadFrame(context.Background(), 32, func(b []byte) bool { return b[len(b)-1] == 'x' })
	if err != nil || string(reply) != "a 01 OK01x" {
		t.Fatalf("%q %v", reply, err)
	}
}

// No reply is a timeout, and more than max bytes with no end mark is a bad reply.
func TestSerialTimeoutAndBadReply(t *testing.T) {
	m, dev, _ := pty(t)
	p, err := openTTY(dev, line())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.ReadFrame(context.Background(), 8, func([]byte) bool { return false }); !errors.Is(err, ErrTimeout) {
		t.Fatalf("%v", err)
	}
	unix.Write(m, []byte("0123456789"))
	if _, err := p.ReadFrame(context.Background(), 8, func([]byte) bool { return false }); !errors.Is(err, ErrBadReply) {
		t.Fatalf("%v", err)
	}
}

// The line settings land on the port: speed, two stop bits, no line editing. (A pseudo-terminal keeps 8 data bits and no
// parity whatever is asked, so those two can't be read back here.)
func TestSerialLineSettings(t *testing.T) {
	_, dev, _ := pty(t)
	p, err := openTTY(dev, serialLine{Baud: 19200, DataBits: 7, Parity: "even", StopBits: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	tm, err := unix.IoctlGetTermios(p.(*serialPort).fd, unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	if tm.Cflag&unix.CBAUD != unix.B19200 || tm.Cflag&unix.CSTOPB == 0 || tm.Lflag&unix.ICANON != 0 {
		t.Errorf("cflag %o lflag %o", tm.Cflag, tm.Lflag)
	}
	if _, err := openTTY(dev, serialLine{Baud: 12345, DataBits: 8}); !errors.Is(err, ErrPortFailed) {
		t.Errorf("an unknown baud: %v", err)
	}
}

// A device that is not a serial port is refused: a file, and a device that is not a terminal.
func TestSerialOpenRefusesNonTTY(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	os.WriteFile(f, []byte("x"), 0o600)
	for _, dev := range []string{f, "/dev/null", "/nonexistent"} {
		if _, err := openTTY(dev, line()); !errors.Is(err, ErrPortFailed) {
			t.Errorf("%s: %v", dev, err)
		}
	}
}

// openSerial opens only what the kernel lists as a port, and only a character device: a plain file in /dev's place is refused.
func TestSerialOpenRefusesWhatIsNotADeviceNode(t *testing.T) {
	sys := newSysfs(t)
	sys.adapter("ttyUSB0", "1-2", "0403", "6001", "AAA")
	dev := t.TempDir()
	oldSys, oldDev, oldNames := sysClassTTY, devDir, serialNames
	sysClassTTY, devDir, serialNames = sys.class(), dev, &comTable{}
	t.Cleanup(func() { sysClassTTY, devDir, serialNames = oldSys, oldDev, oldNames })
	if _, err := openSerial(3, line()); !errors.Is(err, ErrPortFailed) {
		t.Errorf("no node: %v", err)
	}
	os.WriteFile(filepath.Join(dev, "ttyUSB0"), nil, 0o600)
	if _, err := openSerial(3, line()); !errors.Is(err, ErrPortFailed) {
		t.Errorf("a plain file: %v", err)
	}
	if _, err := openSerial(4, line()); !errors.Is(err, ErrPortFailed) {
		t.Errorf("no such COM: %v", err)
	}
}

// The port is held for this program alone (as Windows opens a COM port with sharing off): another open is refused. Root is
// never refused, so the second open is only tried as another user.
func TestSerialPortIsHeldExclusively(t *testing.T) {
	_, dev, _ := pty(t)
	p, err := openTTY(dev, line())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if n, err := unix.IoctlGetInt(p.(*serialPort).fd, unix.TIOCGEXCL); err != nil || n != 1 {
		t.Fatalf("exclusive mode %d, %v", n, err)
	}
	if os.Geteuid() == 0 {
		t.Log("root: the second open is not refused for root, so it is not tried")
		return
	}
	if fd, err := unix.Open(dev, unix.O_RDWR|unix.O_NOCTTY, 0); err == nil {
		unix.Close(fd)
		t.Error("a second program opened the port")
	} else if err != unix.EBUSY {
		t.Errorf("second open: %v", err)
	}
}

// The device going away during a read (the master closed) is a failed port, found within the read's own bound.
func TestSerialUnpluggedMidRead(t *testing.T) {
	_, dev, closeMaster := pty(t)
	p, err := openTTY(dev, line())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	closeMaster()
	if _, err := p.ReadFrame(context.Background(), 8, func([]byte) bool { return false }); !errors.Is(err, ErrPortFailed) {
		t.Fatalf("%v", err)
	}
}
