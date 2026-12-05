// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels

import (
	"os"
	"path/filepath"
	"testing"
)

// sysfs is a pretend /sys: devices under it, and class/tty holding a link for each tty.
type sysfs struct {
	t    *testing.T
	root string
}

func newSysfs(t *testing.T) *sysfs {
	t.Helper()
	s := &sysfs{t: t, root: t.TempDir()}
	if err := os.MkdirAll(s.class(), 0o755); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *sysfs) class() string { return filepath.Join(s.root, "class", "tty") }

func (s *sysfs) write(path, text string) {
	s.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// uart is a built-in port: type is what the kernel says of its chip (0 is no chip).
func (s *sysfs) uart(name, typ string) {
	s.t.Helper()
	dir := filepath.Join(s.root, "devices", "platform", "serial8250", "tty", name)
	s.write(filepath.Join(dir, "type"), typ)
	s.link(name, dir)
}

func (s *sysfs) link(name, dir string) {
	s.t.Helper()
	os.Remove(filepath.Join(s.class(), name))
	if err := os.Symlink(dir, filepath.Join(s.class(), name)); err != nil {
		s.t.Fatal(err)
	}
}

// adapter is a USB serial adapter named tty on USB port usbPath ("1-2"): a ttyUSB one (the usb-serial layer, with a port
// number) or a ttyACM one. serial may be "" (many cheap adapters have none).
func (s *sysfs) adapter(tty, usbPath, vid, pid, serial string) {
	s.t.Helper()
	dev := filepath.Join(s.root, "devices", "pci0000:00", "usb1", usbPath)
	s.write(filepath.Join(dev, "idVendor"), vid)
	s.write(filepath.Join(dev, "idProduct"), pid)
	if serial != "" {
		s.write(filepath.Join(dev, "serial"), serial)
	} else {
		os.Remove(filepath.Join(dev, "serial"))
	}
	ifc := filepath.Join(dev, usbPath+":1.0")
	var node string
	if len(tty) > 6 && tty[:6] == "ttyACM" {
		node = filepath.Join(ifc, "tty", tty)
	} else {
		s.write(filepath.Join(ifc, "ttyUSB9", "port_number"), "0") // the usb-serial port's own folder; its name is not the tty's
		node = filepath.Join(ifc, "ttyUSB9", "tty", tty)
	}
	if err := os.MkdirAll(node, 0o755); err != nil {
		s.t.Fatal(err)
	}
	s.link(tty, node)
}

func (s *sysfs) unplug(tty string) { os.Remove(filepath.Join(s.class(), tty)) }

func comTo(t *testing.T, tab *comTable, sys *sysfs, com int) string {
	t.Helper()
	return tab.deviceName(com, scanTTYs(sys.class()))
}

// A built-in port is COMn where the node is ttyS(n-1), and only when the kernel found a chip there: x86 makes ttyS0 to ttyS3
// whether or not there is a UART.
func TestSerialBuiltinPortsAreOnlyThoseWithAChip(t *testing.T) {
	sys := newSysfs(t)
	sys.uart("ttyS0", "0")
	sys.uart("ttyS1", "4")
	sys.uart("ttyS2", "0")
	sys.uart("ttyS4", "4")
	tab := &comTable{}
	for com, want := range map[int]string{1: "", 2: "ttyS1", 3: "", 5: "ttyS4"} {
		if got := comTo(t, tab, sys, com); got != want {
			t.Errorf("COM%d is %q, want %q", com, got, want)
		}
	}
}

// An adapter keeps its COM number whatever order the adapters are plugged in, and which ttyUSB the kernel gave it, and
// whether others come and go; the number is the same after the program restarts.
func TestSerialAdapterKeepsItsNumber(t *testing.T) {
	dir := t.TempDir()
	sys := newSysfs(t)
	tab := &comTable{dir: dir}
	sys.adapter("ttyUSB0", "1-2", "0403", "6001", "AAA")
	if got := comTo(t, tab, sys, 3); got != "ttyUSB0" {
		t.Fatalf("the first adapter is COM3: %q", got)
	}
	sys.adapter("ttyUSB1", "1-3", "0403", "6001", "BBB")
	if got := comTo(t, tab, sys, 4); got != "ttyUSB1" {
		t.Fatalf("the second is COM4: %q", got)
	}
	// Unplugged and plugged in the other order: the kernel now calls B ttyUSB0 and A ttyUSB1, and a new adapter C sits in
	// a socket that sorts before both.
	sys.unplug("ttyUSB0")
	sys.unplug("ttyUSB1")
	sys.adapter("ttyUSB0", "1-3", "0403", "6001", "BBB")
	sys.adapter("ttyUSB1", "1-2", "0403", "6001", "AAA")
	sys.adapter("ttyUSB2", "1-1", "0403", "6001", "CCC")
	tab = &comTable{dir: dir} // the program restarted
	for com, want := range map[int]string{3: "ttyUSB1", 4: "ttyUSB0", 5: "ttyUSB2"} {
		if got := comTo(t, tab, sys, com); got != want {
			t.Errorf("COM%d is %q, want %q", com, got, want)
		}
	}
}

// An adapter with no serial number is the socket it is in; two of one make are told apart by socket, and moving one to
// the other socket moves its number (as Windows does).
func TestSerialAdapterWithoutSerialIsItsSocket(t *testing.T) {
	sys := newSysfs(t)
	tab := &comTable{dir: t.TempDir()}
	sys.adapter("ttyUSB0", "1-2", "1a86", "7523", "")
	sys.adapter("ttyUSB1", "1-3", "1a86", "7523", "")
	if comTo(t, tab, sys, 3) != "ttyUSB0" || comTo(t, tab, sys, 4) != "ttyUSB1" {
		t.Fatal("first sight: sockets in order")
	}
	sys.unplug("ttyUSB0")
	sys.unplug("ttyUSB1")
	sys.adapter("ttyUSB0", "1-3", "1a86", "7523", "")
	sys.adapter("ttyUSB1", "1-2", "1a86", "7523", "")
	if got := comTo(t, tab, sys, 3); got != "ttyUSB1" {
		t.Errorf("COM3 follows socket 1-2: %q", got)
	}
}

// A number an adapter had stays its own while it is unplugged: another adapter does not take it.
func TestSerialUnpluggedAdapterKeepsItsNumber(t *testing.T) {
	sys := newSysfs(t)
	tab := &comTable{dir: t.TempDir()}
	sys.adapter("ttyUSB0", "1-2", "0403", "6001", "AAA")
	comTo(t, tab, sys, 3)
	sys.unplug("ttyUSB0")
	sys.adapter("ttyUSB0", "1-3", "0403", "6001", "BBB")
	if got := comTo(t, tab, sys, 3); got != "" {
		t.Errorf("COM3 is A's and A is away: %q", got)
	}
	if got := comTo(t, tab, sys, 4); got != "ttyUSB0" {
		t.Errorf("B is COM4: %q", got)
	}
	sys.unplug("ttyUSB0")
	sys.adapter("ttyUSB1", "1-2", "0403", "6001", "AAA")
	if got := comTo(t, tab, sys, 3); got != "ttyUSB1" {
		t.Errorf("A is back as COM3: %q", got)
	}
}

// A modem-class adapter (ttyACM) is numbered the same way, and adapters are numbered round the built-in ports.
func TestSerialAdaptersNumberAroundBuiltinPorts(t *testing.T) {
	sys := newSysfs(t)
	sys.uart("ttyS2", "4") // COM3
	sys.adapter("ttyACM0", "1-4", "2341", "0043", "ACM1")
	tab := &comTable{dir: t.TempDir()}
	if got := comTo(t, tab, sys, 3); got != "ttyS2" {
		t.Errorf("COM3 is the built-in port: %q", got)
	}
	if got := comTo(t, tab, sys, 4); got != "ttyACM0" {
		t.Errorf("the adapter is COM4: %q", got)
	}
}

// With nowhere to keep numbers the table still answers, for this run.
func TestSerialNumbersWithoutAStateFolder(t *testing.T) {
	sys := newSysfs(t)
	sys.adapter("ttyUSB0", "1-2", "0403", "6001", "AAA")
	if got := comTo(t, &comTable{}, sys, 3); got != "ttyUSB0" {
		t.Errorf("%q", got)
	}
}

// A damaged or oversized numbers file is ignored, never trusted.
func TestSerialNumbersFileDamaged(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, serialNamesFile), []byte(`{"ports":{"usb:x":9999,"usb:y":-1,"usb:z":4`), 0o600)
	sys := newSysfs(t)
	sys.adapter("ttyUSB0", "1-2", "0403", "6001", "AAA")
	if got := comTo(t, &comTable{dir: dir}, sys, 3); got != "ttyUSB0" {
		t.Errorf("%q", got)
	}
	os.WriteFile(filepath.Join(dir, serialNamesFile), []byte(`{"ports":{"usb:0403:6001:AAA:1.0.p0":9999,"usb:y":-1}}`), 0o600)
	if got := comTo(t, &comTable{dir: dir}, sys, 3); got != "ttyUSB0" {
		t.Errorf("a number past COM256 or below 1: %q", got)
	}
}

// WithSerialState keeps an adapter's number in the folder given, and every Open on that folder shares one table.
// It replaces package state (sysClassTTY, devDir), so it runs serially.
func TestSerialStateFolderKeepsNumbers(t *testing.T) {
	sys := newSysfs(t)
	sys.adapter("ttyUSB0", "1-2", "0403", "6001", "AAA")
	dev := t.TempDir()
	oldSys, oldDev := sysClassTTY, devDir
	sysClassTTY, devDir = sys.class(), dev
	t.Cleanup(func() { sysClassTTY, devDir = oldSys, oldDev })
	state := t.TempDir()
	if stateTable(state) != stateTable(state) || stateTable("") != serialNames || stateTable(state) == stateTable(t.TempDir()) {
		t.Fatal("tables are not shared per folder")
	}
	_, _ = openSerialState(3, line(), state) // no device node: it fails, but the number is given and kept
	if _, err := os.Stat(filepath.Join(state, serialNamesFile)); err != nil {
		t.Fatalf("the number was not kept in the folder: %v", err)
	}
}
