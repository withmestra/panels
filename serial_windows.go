// SPDX-License-Identifier: Apache-2.0

//go:build windows

package panels

import (
	"context"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	procGetCommState = kernel32.NewProc("GetCommState")
	procSetCommState = kernel32.NewProc("SetCommState")
	procSetTimeouts  = kernel32.NewProc("SetCommTimeouts")
	procPurgeComm    = kernel32.NewProc("PurgeComm")
)

type dcb struct {
	DCBlength  uint32
	BaudRate   uint32
	Flags      uint32
	WReserved  uint16
	XonLim     uint16
	XoffLim    uint16
	ByteSize   byte
	Parity     byte
	StopBits   byte
	XonChar    byte
	XoffChar   byte
	ErrorChar  byte
	EofChar    byte
	EvtChar    byte
	WReserved1 uint16
}

type commTimeouts struct {
	ReadIntervalTimeout         uint32
	ReadTotalTimeoutMultiplier  uint32
	ReadTotalTimeoutConstant    uint32
	WriteTotalTimeoutMultiplier uint32
	WriteTotalTimeoutConstant   uint32
}

const (
	purgeTxAbort = 0x0001
	purgeRxAbort = 0x0002
	purgeTxClear = 0x0004
	purgeRxClear = 0x0008

	// binary mode, DTR and RTS enabled, no software or hardware flow control.
	dcbFlags = 1 | 1<<4 | 1<<12

	dcbParity = 1 << 1 // fParity: check parity on input
)

type serialPort struct {
	h     windows.Handle
	reply time.Duration
}

// openSerial opens COMn as \\.\COMn (n already validated 1..256) with the profile's line settings.
func openSerial(com int, line serialLine) (Port, error) {
	name, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\COM%d`, com))
	if err != nil {
		return nil, ErrPortFailed
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPortFailed, err)
	}
	reply := line.Reply
	if reply <= 0 {
		reply = time.Second
	}
	p := &serialPort{h: h, reply: reply}
	var d dcb
	d.DCBlength = uint32(unsafe.Sizeof(d))
	if r, _, e := procGetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
		p.Close()
		return nil, fmt.Errorf("%w: GetCommState: %v", ErrPortFailed, e)
	}
	d.BaudRate = uint32(line.Baud)
	d.ByteSize = byte(line.DataBits)
	d.Flags = dcbFlags
	switch line.Parity {
	case "odd":
		d.Parity = 1
		d.Flags |= dcbParity
	case "even":
		d.Parity = 2
		d.Flags |= dcbParity
	default:
		d.Parity = 0 // none
	}
	d.StopBits = 0 // one
	if line.StopBits == 2 {
		d.StopBits = 2 // two
	}
	if r, _, e := procSetCommState.Call(uintptr(h), uintptr(unsafe.Pointer(&d))); r == 0 {
		p.Close()
		return nil, fmt.Errorf("%w: SetCommState: %v", ErrPortFailed, e)
	}
	to := commTimeouts{ReadTotalTimeoutConstant: uint32(reply / time.Millisecond), WriteTotalTimeoutConstant: 1000}
	if r, _, e := procSetTimeouts.Call(uintptr(h), uintptr(unsafe.Pointer(&to))); r == 0 {
		p.Close()
		return nil, fmt.Errorf("%w: SetCommTimeouts: %v", ErrPortFailed, e)
	}
	return p, nil
}

func (p *serialPort) purge() {
	procPurgeComm.Call(uintptr(p.h), purgeTxAbort|purgeRxAbort|purgeTxClear|purgeRxClear)
}

// Write purges stale bytes, then sends: each Write starts one exchange.
func (p *serialPort) Write(b []byte) (int, error) {
	p.purge()
	var n uint32
	if err := windows.WriteFile(p.h, b, &n, nil); err != nil {
		return int(n), fmt.Errorf("%w: %v", ErrPortFailed, err)
	}
	return int(n), nil
}

// readWithin sets the port's read timeout to d (at least 1 ms), so one ReadFile never waits past the frame's
// deadline (a fixed timeout let one exchange take nearly twice the reply time).
func (p *serialPort) readWithin(d time.Duration) error {
	ms := uint32(d / time.Millisecond)
	if ms < 1 {
		ms = 1
	}
	to := commTimeouts{ReadTotalTimeoutConstant: ms, WriteTotalTimeoutConstant: 1000}
	if r, _, e := procSetTimeouts.Call(uintptr(p.h), uintptr(unsafe.Pointer(&to))); r == 0 {
		return fmt.Errorf("%w: SetCommTimeouts: %v", ErrPortFailed, e)
	}
	return nil
}

func (p *serialPort) ReadFrame(ctx context.Context, max int, done func([]byte) bool) ([]byte, error) {
	deadline := time.Now().Add(p.reply)
	return readBounded(ctx, max, done, func(b []byte) (int, error) {
		left := time.Until(deadline)
		if left <= 0 {
			return 0, ErrTimeout
		}
		if err := p.readWithin(left); err != nil {
			return 0, err
		}
		var n uint32
		if err := windows.ReadFile(p.h, b, &n, nil); err != nil {
			return 0, fmt.Errorf("%w: %v", ErrPortFailed, err)
		}
		if n == 0 {
			return 0, ErrTimeout // the reply timeout passed with no byte
		}
		return int(n), nil
	})
}

func (p *serialPort) Close() error {
	if p.h == 0 {
		return nil
	}
	err := windows.CloseHandle(p.h)
	p.h = 0
	return err
}
