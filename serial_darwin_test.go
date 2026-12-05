// SPDX-License-Identifier: Apache-2.0

//go:build darwin && !ios

package panels

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// pty makes a pseudo-terminal pair: the test holds the master (the panel's end), the port opens the slave.
func pty(t *testing.T) (master int, slave string, closeMaster func()) {
	t.Helper()
	m, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Skipf("no pseudo-terminals here: %v", err)
	}
	var once sync.Once
	closeMaster = func() { once.Do(func() { unix.Close(m) }) }
	t.Cleanup(closeMaster)
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(m), unix.TIOCPTYGRANT, 0); e != 0 {
		t.Fatal(e)
	}
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(m), unix.TIOCPTYUNLK, 0); e != 0 {
		t.Fatal(e)
	}
	var name [128]byte
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(m), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name[0]))); e != 0 {
		t.Fatal(e)
	}
	n := 0
	for n < len(name) && name[n] != 0 {
		n++
	}
	return m, string(name[:n]), closeMaster
}

func line() serialLine {
	return serialLine{Baud: 9600, DataBits: 8, Parity: "none", StopBits: 1, Reply: 200 * time.Millisecond}
}

// A command goes out as written (raw: no newline translation), and the reply is read back to its end mark.
func TestDarwinSerialRoundTrip(t *testing.T) {
	t.Parallel()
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
func TestDarwinSerialTimeoutAndBadReply(t *testing.T) {
	t.Parallel()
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

// The line settings land on the port: speed, two stop bits, no line editing, no flow control. (A pseudo-terminal may keep
// 8 data bits and no parity whatever is asked, so those two are not read back here.)
func TestDarwinSerialLineSettings(t *testing.T) {
	t.Parallel()
	_, dev, _ := pty(t)
	// Every flow-control bit set beforehand: the open must clear them all.
	pre, err := unix.Open(dev, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	pt, err := unix.IoctlGetTermios(pre, unix.TIOCGETA)
	if err != nil {
		t.Fatal(err)
	}
	pt.Cflag |= unix.CRTSCTS | cdtrIflow | cdsrOflow | ccarOflow
	pt.Iflag |= unix.IXON | unix.IXOFF
	if err := unix.IoctlSetTermios(pre, unix.TIOCSETA, pt); err != nil {
		t.Fatal(err)
	}
	unix.Close(pre)
	p, err := openTTY(dev, serialLine{Baud: 19200, DataBits: 7, Parity: "even", StopBits: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	tm, err := unix.IoctlGetTermios(p.(*serialPort).fd, unix.TIOCGETA)
	if err != nil {
		t.Fatal(err)
	}
	if tm.Ispeed != 19200 || tm.Ospeed != 19200 || tm.Cflag&unix.CSTOPB == 0 || tm.Lflag&unix.ICANON != 0 {
		t.Errorf("speed %d/%d cflag %o lflag %o", tm.Ispeed, tm.Ospeed, tm.Cflag, tm.Lflag)
	}
	if tm.Cflag&(unix.CRTSCTS|cdtrIflow|cdsrOflow|ccarOflow) != 0 || tm.Iflag&(unix.IXON|unix.IXOFF) != 0 {
		t.Errorf("flow control is on: cflag %o iflag %o", tm.Cflag, tm.Iflag)
	}
	if _, err := openTTY(dev, serialLine{Baud: 12345, DataBits: 8}); !errors.Is(err, ErrPortFailed) {
		t.Errorf("an unknown baud: %v", err)
	}
}

// 8N1 is what is asked for in the profile's usual case: the settings read back as 8 data bits, no parity, one stop bit.
func TestDarwinSerialEightNOne(t *testing.T) {
	t.Parallel()
	_, dev, _ := pty(t)
	p, err := openTTY(dev, line())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	tm, err := unix.IoctlGetTermios(p.(*serialPort).fd, unix.TIOCGETA)
	if err != nil {
		t.Fatal(err)
	}
	if tm.Cflag&unix.CSIZE != unix.CS8 || tm.Cflag&(unix.PARENB|unix.CSTOPB) != 0 {
		t.Errorf("cflag %o", tm.Cflag)
	}
}

// A device that is not a serial port is refused: a file, and a device that is not a terminal.
func TestDarwinSerialOpenRefusesNonTTY(t *testing.T) {
	t.Parallel()
	f := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dev := range []string{f, "/dev/null", "/nonexistent"} {
		if _, err := openTTY(dev, line()); !errors.Is(err, ErrPortFailed) {
			t.Errorf("%s: %v", dev, err)
		}
	}
}

// The port is held for this program alone (as Windows opens a COM port with sharing off): another open is refused. Root is
// never refused, so the second open is only tried as another user.
func TestDarwinSerialPortIsHeldExclusively(t *testing.T) {
	t.Parallel()
	_, dev, _ := pty(t)
	p, err := openTTY(dev, line())
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if os.Geteuid() == 0 {
		t.Log("root: the second open is not refused for root, so it is not tried")
		return
	}
	if fd, err := unix.Open(dev, unix.O_RDWR|unix.O_NOCTTY, 0); err == nil {
		unix.Close(fd)
		// macOS does not enforce exclusive mode on a pseudo-terminal slave (a real /dev/cu.* port does). Control: set
		// TIOCEXCL by hand on another pair; if that second open succeeds too, this host cannot show the refusal.
		_, other, _ := pty(t)
		fd, cerr := unix.Open(other, unix.O_RDWR|unix.O_NOCTTY, 0)
		if cerr != nil {
			t.Fatal(cerr)
		}
		defer unix.Close(fd)
		if err := unix.IoctlSetInt(fd, unix.TIOCEXCL, 0); err != nil {
			t.Fatal(err)
		}
		if fd2, err := unix.Open(other, unix.O_RDWR|unix.O_NOCTTY, 0); err == nil {
			unix.Close(fd2)
			t.Skip("this host does not enforce TIOCEXCL on a pseudo-terminal")
		}
		t.Error("a second program opened the port")
	} else if err != unix.EBUSY {
		t.Errorf("second open: %v", err)
	}
}

// The device going away during a read (the master closed) is a failed port, found within the read's own bound.
func TestSerialUnpluggedMidRead(t *testing.T) {
	t.Parallel()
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

// OpenDevice opens a pseudo-terminal's slave by its path and hands back a driver; the config's baud rides along.
func TestDarwinOpenDeviceByPath(t *testing.T) {
	t.Parallel()
	_, dev, _ := pty(t)
	cfg := deviceConfig(t)
	d, c, err := OpenDevice(context.Background(), dev, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if d == nil {
		t.Fatal("no driver")
	}
}
