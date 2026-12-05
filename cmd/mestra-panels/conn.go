// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"

	"withmestra.com/panels"
	"withmestra.com/panels/profile"
)

// target is the common flags: which model, and how to reach the panel.
type target struct {
	model, profileFile, serial, host string
	baud, setID                      int
	anyHost, json                    bool
}

func (t *target) register(fs *flag.FlagSet) {
	fs.StringVar(&t.model, "model", "", "built-in model id (see list)")
	fs.StringVar(&t.profileFile, "profile", "", "profile `file.json`")
	fs.StringVar(&t.serial, "serial", "", "serial `device` (COM3, /dev/ttyUSB0, ...)")
	fs.StringVar(&t.host, "host", "", "panel `address` on the network (ip or ip:port)")
	fs.IntVar(&t.baud, "baud", 0, "serial speed (default: the model's first)")
	setIDVar(fs, &t.setID)
	fs.BoolVar(&t.anyHost, "any-host", false, "skip the check that the panel is on this computer's network")
	fs.BoolVar(&t.json, "json", false, "print JSON")
}

// setIDFlag is the --set-id flag. Unset, it holds -1 (use the model's lowest), and prints no "(default -1)" in the
// help, which flag does for a value whose String is not empty.
type setIDFlag struct{ p *int }

func (f setIDFlag) String() string {
	if f.p == nil || *f.p < 0 {
		return ""
	}
	return strconv.Itoa(*f.p)
}

func (f setIDFlag) Set(s string) error {
	n, err := strconv.Atoi(s)
	if err != nil {
		return errors.New("not a number")
	}
	*f.p = n
	return nil
}

// setIDVar registers --set-id on fs, storing into *p (-1 until given).
func setIDVar(fs *flag.FlagSet, p *int) {
	*p = -1
	fs.Var(setIDFlag{p}, "set-id", "set `ID` (default: the model's lowest)")
}

// resolve turns the flags into a profile and a config, refusing with a usage error when they do not fit.
func (t *target) resolve() (profile.Profile, panels.Config, error) {
	var prof profile.Profile
	switch {
	case t.model != "" && t.profileFile != "":
		return prof, panels.Config{}, usagef("use --model or --profile, not both")
	case t.model == "" && t.profileFile == "":
		return prof, panels.Config{}, usagef("say which panel with --model <id> (see \"mestra-panels list\") or --profile <file.json>")
	case t.model != "":
		p, ok := profile.Builtin(t.model)
		if !ok {
			return prof, panels.Config{}, usagef("--model: %q is not a built-in model (see \"mestra-panels list\")", t.model)
		}
		prof = p
	default:
		p, err := readProfile(t.profileFile)
		if err != nil {
			return prof, panels.Config{}, err
		}
		prof = p
	}
	if prof.NoControl() {
		return prof, panels.Config{}, usagef("--model/--profile: %s has no panel control", prof.ID)
	}
	cfg := panels.Config{Profile: prof, SetID: t.setID, Baud: t.baud}
	if t.setID < 0 {
		cfg.SetID = prof.SetID.Min
	}
	switch {
	case t.serial != "" && t.host != "":
		return prof, cfg, usagef("use --serial or --host, not both")
	case t.serial == "" && t.host == "":
		return prof, cfg, usagef("say how to reach the panel with --serial <device> or --host <ip>")
	case t.serial != "":
		cfg.Transport = "serial"
		if s := prof.Transport.Serial; s == nil {
			return prof, cfg, usagef("--serial: %s has no serial control; use --host", prof.ID)
		} else if t.baud == 0 {
			cfg.Baud = s.Bauds[0]
		}
		if t.anyHost {
			return prof, cfg, usagef("--any-host: only for --host")
		}
	default:
		cfg.Transport = "lan"
		l := prof.Transport.LAN
		if l == nil {
			return prof, cfg, usagef("--host: %s has no network control; use --serial", prof.ID)
		}
		cfg.Host = t.host
		if _, err := netip.ParseAddr(t.host); err == nil { // a bare IP address: the model's own port
			cfg.Host = netip.AddrPortFrom(netip.MustParseAddr(t.host), uint16(l.Port)).String()
		}
		if t.baud != 0 {
			return prof, cfg, usagef("--baud: only for --serial")
		}
	}
	return prof, cfg, nil
}

// readProfile reads and checks a profile file, refusing one larger than a profile may be.
func readProfile(path string) (profile.Profile, error) {
	f, err := os.Open(path)
	if err != nil {
		return profile.Profile{}, usagef("--profile: %v", errors.Unwrap(err))
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, profile.MaxProfileBytes+1))
	if err != nil {
		return profile.Profile{}, usagef("--profile: %v", err)
	}
	p, err := profile.Parse(b)
	if err != nil {
		return profile.Profile{}, usagef("--profile %s: %v", path, err)
	}
	return p, nil
}

// What openPanel calls; tests replace them to see what it passes on.
var (
	openLAN    = panels.Open
	openDevice = panels.OpenDevice
)

// openPanel connects for real: by device path on serial, through panels.Open on the network.
func openPanel(ctx context.Context, cfg panels.Config, device string, anyHost bool, sleep panels.Sleeper) (panels.Driver, io.Closer, error) {
	if cfg.Transport == "serial" {
		return openDevice(ctx, device, cfg, sleep)
	}
	var opts []panels.Option
	if anyHost {
		opts = append(opts, panels.WithAnyHost())
	}
	return openLAN(ctx, cfg, sleep, opts...)
}

// connect resolves the flags and opens the panel. The caller closes the connection.
func (a *app) connect(ctx context.Context, t *target) (panels.Driver, profile.Profile, panels.Config, io.Closer, error) {
	prof, cfg, err := t.resolve()
	if err != nil {
		return nil, prof, cfg, nil, err
	}
	a.transport = cfg.Transport
	// The connection outlives Ctrl-C: a LAN port redials with the context it was opened with, and a power test must
	// still be able to send its last frame (screen back on) after the run's own context has ended.
	a.host = cfg.Host
	drv, closer, err := a.open(context.WithoutCancel(ctx), cfg, t.serial, t.anyHost, a.sleep)
	if err != nil {
		return nil, prof, cfg, nil, err
	}
	return drv, prof, cfg, closer, nil
}

// where describes the connection for the first line of output.
func where(prof profile.Profile, cfg panels.Config, t *target) string {
	via := cfg.Host
	if cfg.Transport == "serial" {
		via = t.serial + " at " + strconv.Itoa(cfg.Baud) + " baud"
	}
	return fmt.Sprintf("%s (%s) via %s, set ID %d", prof.Name, prof.ID, via, cfg.SetID)
}
