// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

var bauds = map[int]uint32{
	1200: unix.B1200, 2400: unix.B2400, 4800: unix.B4800, 9600: unix.B9600, 19200: unix.B19200, 38400: unix.B38400,
	57600: unix.B57600, 115200: unix.B115200, 230400: unix.B230400,
}

type serialPort struct {
	fd    int
	reply time.Duration
}

// openSerial opens the port COMn names (serial_names_linux.go) with the profile's line settings, raw, 8N1-style as the
// profile says, DTR and RTS up and the port held for this program alone, as Windows' is.
func openSerial(com int, line serialLine) (Port, error) { return openSerialState(com, line, "") }

// openSerialState is openSerial with the adapters' numbers kept in stateDir ("" keeps them in memory).
func openSerialState(com int, line serialLine, stateDir string) (Port, error) {
	name := stateTable(stateDir).deviceName(com, scanTTYs(sysClassTTY))
	if name == "" {
		return nil, fmt.Errorf("%w: no serial port is COM%d", ErrPortFailed, com)
	}
	dev := filepath.Join(devDir, name)
	if fi, err := os.Stat(dev); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return nil, fmt.Errorf("%w: %s is not a serial device", ErrPortFailed, dev)
	}
	return openTTY(dev, line)
}

func openTTY(dev string, line serialLine) (Port, error) {
	speed, ok := bauds[line.Baud]
	if !ok {
		return nil, fmt.Errorf("%w: baud %d", ErrPortFailed, line.Baud)
	}
	fd, err := unix.Open(dev, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPortFailed, err)
	}
	reply := line.Reply
	if reply <= 0 {
		reply = time.Second
	}
	p := &serialPort{fd: fd, reply: reply}
	// Held for this program alone, as Windows opens a port (share mode 0): another program that opens it is refused. (Root is not.)
	if err := unix.IoctlSetInt(fd, unix.TIOCEXCL, 0); err != nil {
		p.Close()
		return nil, fmt.Errorf("%w: TIOCEXCL: %v", ErrPortFailed, err)
	}
	t, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		p.Close()
		return nil, fmt.Errorf("%w: TCGETS: %v", ErrPortFailed, err)
	}
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF | unix.IXANY | unix.INPCK
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB | unix.PARODD | unix.CSTOPB | unix.CRTSCTS | unix.CBAUD
	t.Cflag |= unix.CREAD | unix.CLOCAL | speed
	if line.DataBits == 7 {
		t.Cflag |= unix.CS7
	} else {
		t.Cflag |= unix.CS8
	}
	switch line.Parity {
	case "odd":
		t.Cflag |= unix.PARENB | unix.PARODD
		t.Iflag |= unix.INPCK
	case "even":
		t.Cflag |= unix.PARENB
		t.Iflag |= unix.INPCK
	}
	if line.StopBits == 2 {
		t.Cflag |= unix.CSTOPB
	}
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 0, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, t); err != nil {
		p.Close()
		return nil, fmt.Errorf("%w: TCSETS: %v", ErrPortFailed, err)
	}
	// DTR and RTS up; a pseudo-terminal has neither, so this is left to fail quietly.
	unix.IoctlSetPointerInt(fd, unix.TIOCMBIS, unix.TIOCM_DTR|unix.TIOCM_RTS)
	return p, nil
}

// wait polls the port for events for at most d (at least 1 ms); false when the time passed with none.
func (p *serialPort) wait(events int16, d time.Duration) (bool, error) {
	ms := int(d / time.Millisecond)
	if ms < 1 {
		ms = 1
	}
	fds := []unix.PollFd{{Fd: int32(p.fd), Events: events}}
	for {
		n, err := unix.Poll(fds, ms)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("%w: %v", ErrPortFailed, err)
		}
		return n > 0, nil
	}
}

// Write drops stale bytes, then sends: each Write starts one exchange.
func (p *serialPort) Write(b []byte) (int, error) {
	unix.IoctlSetInt(p.fd, unix.TCFLSH, unix.TCIOFLUSH)
	sent := 0
	for sent < len(b) {
		n, err := unix.Write(p.fd, b[sent:])
		if n > 0 {
			sent += n
		}
		if err == unix.EAGAIN {
			if ok, werr := p.wait(unix.POLLOUT, time.Second); werr != nil || !ok {
				return sent, fmt.Errorf("%w: the port did not take the bytes", ErrPortFailed)
			}
			continue
		}
		if err != nil && err != unix.EINTR {
			return sent, fmt.Errorf("%w: %v", ErrPortFailed, err)
		}
	}
	return sent, nil
}

func (p *serialPort) ReadFrame(ctx context.Context, max int, done func([]byte) bool) ([]byte, error) {
	deadline := time.Now().Add(p.reply)
	return readBounded(ctx, max, done, func(b []byte) (int, error) {
		for {
			left := time.Until(deadline)
			if left <= 0 {
				return 0, ErrTimeout
			}
			ready, err := p.wait(unix.POLLIN, left)
			if err != nil {
				return 0, err
			}
			if !ready {
				return 0, ErrTimeout
			}
			n, err := unix.Read(p.fd, b)
			switch {
			case err == unix.EAGAIN || err == unix.EINTR:
				continue
			case err != nil:
				return 0, fmt.Errorf("%w: %v", ErrPortFailed, err)
			case n == 0:
				return 0, ErrPortFailed // the device went away
			}
			return n, nil
		}
	})
}

func (p *serialPort) Close() error {
	if p.fd < 0 {
		return nil
	}
	err := unix.Close(p.fd)
	p.fd = -1
	return err
}
