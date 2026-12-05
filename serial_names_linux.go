// SPDX-License-Identifier: Apache-2.0

//go:build linux && !android

package panels

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// A panel is set up as COMn, as on Windows. On Linux:
//   - a built-in port is COM(n+1) for ttyS(n), when the kernel found a chip there (x86 makes ttyS0 to ttyS3 whether or not
//     there is a UART);
//   - a USB adapter (ttyUSB or ttyACM) is given the lowest free number from firstAdapterCOM the first time it is seen, and
//     keeps it: the kernel's ttyUSBn follows plug order and would swap two adapters. It is known by its serial number when
//     it has one, else by the socket it is in, as Windows does.

const (
	// firstAdapterCOM is the first number an adapter is given: COM1 and COM2 are the legacy built-in ports'.
	firstAdapterCOM = 3
	// serialNamesFile is where the adapters' numbers are kept, in the caller's state folder.
	serialNamesFile = "serial-ports.json"
	// maxSerialNamesFile bounds what is read back.
	maxSerialNamesFile = 64 << 10
	maxKeyLen          = 128
)

// Where the kernel lists its ttys and where the device nodes are; tests replace both.
var (
	sysClassTTY = "/sys/class/tty"
	devDir      = "/dev"
)

// serialNames is this program's table of adapter numbers.
var serialNames = &comTable{}

// stateTables holds a table for each state folder WithSerialState was given, so every Open on one folder shares it.
var (
	stateMu     sync.Mutex
	stateTables = map[string]*comTable{}
)

// stateTable is the table that keeps its numbers in dir; "" is the in-memory table.
func stateTable(dir string) *comTable {
	if dir == "" {
		return serialNames
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	t := stateTables[dir]
	if t == nil {
		t = &comTable{dir: dir}
		stateTables[dir] = t
	}
	return t
}

// tty is a serial port the kernel has: a built-in one has com set, an adapter has key set.
type tty struct {
	name string
	com  int
	key  string
}

var (
	builtinTTY = regexp.MustCompile(`^ttyS(\d{1,3})$`)
	adapterTTY = regexp.MustCompile(`^tty(USB|ACM)\d{1,3}$`)
)

// scanTTYs lists the built-in ports and adapters under the kernel's class folder, with no program run.
func scanTTYs(class string) []tty {
	ents, err := os.ReadDir(class)
	if err != nil {
		return nil
	}
	var out []tty
	for _, e := range ents {
		name := e.Name()
		if m := builtinTTY.FindStringSubmatch(name); m != nil {
			n, _ := strconv.Atoi(m[1])
			if typ, err := os.ReadFile(filepath.Join(class, name, "type")); err == nil && strings.TrimSpace(string(typ)) != "0" && n+1 <= maxCOM {
				out = append(out, tty{name: name, com: n + 1})
			}
		} else if adapterTTY.MatchString(name) {
			if key := adapterKey(class, name); key != "" {
				out = append(out, tty{name: name, key: key})
			}
		}
	}
	return out
}

// adapterKey is what tells an adapter from the others, whichever ttyUSB it is today: its USB vendor, product and serial
// number, else the socket it is in; with the interface and, for a many-port adapter, the port. "" when the port is not on
// the USB bus.
func adapterKey(class, name string) string {
	real, err := filepath.EvalSymlinks(filepath.Join(class, name))
	if err != nil {
		return ""
	}
	dev, ifc := real, ""
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(dev, "idVendor")); err == nil {
			break
		}
		ifc, dev = filepath.Base(dev), filepath.Dir(dev)
		if i > 12 || dev == "/" || dev == "." {
			return ""
		}
	}
	read := func(dir, f string) string {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	if _, after, ok := strings.Cut(ifc, ":"); ok {
		ifc = after
	}
	if port := read(filepath.Dir(filepath.Dir(real)), "port_number"); port != "" {
		ifc += ".p" + port
	}
	var key string
	if serial := read(dev, "serial"); serial != "" {
		key = fmt.Sprintf("usb:%s:%s:%s:%s", read(dev, "idVendor"), read(dev, "idProduct"), serial, ifc)
	} else {
		key = fmt.Sprintf("socket:%s:%s", filepath.Base(dev), ifc)
	}
	if len(key) > maxKeyLen {
		return ""
	}
	return key
}

// comTable keeps the number each adapter was given. It is read from and written to dir/serialNamesFile when dir is set.
type comTable struct {
	mu     sync.Mutex
	dir    string
	loaded bool
	ports  map[string]int
}

type namesFile struct {
	Ports map[string]int `json:"ports"`
}

func (c *comTable) load() {
	c.loaded, c.ports = true, map[string]int{}
	if c.dir == "" {
		return
	}
	f, err := os.Open(filepath.Join(c.dir, serialNamesFile))
	if err != nil {
		return
	}
	defer f.Close()
	var nf namesFile // a longer file is cut short, and does not read
	if json.NewDecoder(io.LimitReader(f, maxSerialNamesFile)).Decode(&nf) != nil {
		return
	}
	for k, n := range nf.Ports {
		if n >= firstAdapterCOM && n <= maxCOM && len(k) <= maxKeyLen {
			c.ports[k] = n
		}
	}
}

func (c *comTable) save() {
	if c.dir == "" {
		return
	}
	b, _ := json.Marshal(namesFile{Ports: c.ports})
	tmp := filepath.Join(c.dir, serialNamesFile+".tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, filepath.Join(c.dir, serialNamesFile))
	}
}

// deviceName is the tty (such as "ttyUSB1") that COMn is now, "" when none is there. An adapter seen for the first time
// is numbered first.
func (c *comTable) deviceName(com int, ttys []tty) string {
	for _, t := range ttys {
		if t.com == com {
			return t.name
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded {
		c.load()
	}
	taken := map[int]bool{}
	var keys []string
	for _, t := range ttys {
		if t.com != 0 {
			taken[t.com] = true
		} else {
			keys = append(keys, t.key)
		}
	}
	slices.Sort(keys)
	changed := false
	for k, n := range c.ports { // a built-in port that has appeared where an adapter was numbered wins it
		if taken[n] {
			delete(c.ports, k)
			changed = true
		}
	}
	for _, n := range c.ports {
		taken[n] = true
	}
	for _, k := range keys {
		if _, ok := c.ports[k]; ok {
			continue
		}
		for n := firstAdapterCOM; n <= maxCOM; n++ {
			if !taken[n] {
				c.ports[k], taken[n], changed = n, true, true
				break
			}
		}
	}
	if changed {
		c.save()
	}
	for _, t := range ttys {
		if t.com == 0 && c.ports[t.key] == com {
			return t.name
		}
	}
	return ""
}
