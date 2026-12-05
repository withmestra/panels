// SPDX-License-Identifier: Apache-2.0

//go:build darwin && !ios

package panels

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// bauds are the speeds a profile may ask for (profile.serialBauds) and no others. macOS keeps the speed in the
// termios as the number itself; a speed outside this list would need IOSSIOSPEED, and no profile names one.
var bauds = map[int]bool{1200: true, 2400: true, 4800: true, 9600: true, 19200: true, 38400: true, 57600: true, 115200: true}

// Hardware flow-control bits in cflag that x/sys does not name: DTR input, DSR output and carrier (MDMBUF) flow control.
const (
	cdtrIflow = 0x40000
	cdsrOflow = 0x80000
	ccarOflow = 0x100000
)

type serialPort struct {
	fd    int
	reply time.Duration
}

// openSerial is for COMn names, which macOS has none of: a port is opened by its device path (OpenDevice).
func openSerial(com int, line serialLine) (Port, error) { return nil, ErrUnsupported }

// openTTY opens the terminal device dev with the profile's line settings: raw, no flow control, DTR and RTS up and the
// port held for this program alone, as Windows' is.
func openTTY(dev string, line serialLine) (Port, error) {
	if !bauds[line.Baud] {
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
	// Another program that opens it is refused. (Root is not.)
	if err := unix.IoctlSetInt(fd, unix.TIOCEXCL, 0); err != nil {
		p.Close()
		return nil, fmt.Errorf("%w: TIOCEXCL: %v", ErrPortFailed, err)
	}
	t, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		p.Close()
		return nil, fmt.Errorf("%w: TIOCGETA: %v", ErrPortFailed, err)
	}
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON | unix.IXOFF | unix.IXANY | unix.INPCK
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB | unix.PARODD | unix.CSTOPB | unix.CRTSCTS | cdtrIflow | cdsrOflow | ccarOflow
	t.Cflag |= unix.CREAD | unix.CLOCAL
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
	t.Ispeed, t.Ospeed = uint64(line.Baud), uint64(line.Baud)
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 0, 0
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, t); err != nil {
		p.Close()
		return nil, fmt.Errorf("%w: TIOCSETA: %v", ErrPortFailed, err)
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
		if n > 0 && fds[0].Revents&unix.POLLNVAL != 0 {
			return false, fmt.Errorf("%w: the port is not pollable", ErrPortFailed)
		}
		return n > 0, nil
	}
}

// Write drops stale bytes, then sends: each Write starts one exchange.
func (p *serialPort) Write(b []byte) (int, error) {
	unix.IoctlSetPointerInt(p.fd, unix.TIOCFLUSH, unix.TCIOFLUSH)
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
