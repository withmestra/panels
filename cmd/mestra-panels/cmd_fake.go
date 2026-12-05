// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"strconv"

	"withmestra.com/panels/fakepanel"
	"withmestra.com/panels/profile"
)

// fake plays a panel on the network until Ctrl-C, logging every frame to stdout.
func (a *app) fake(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("fake", flag.ContinueOnError)
	model := fs.String("model", "", "built-in model id (see list)")
	profileFile := fs.String("profile", "", "profile `file.json` to play instead of a built-in")
	listen := fs.String("listen", "", "`address` to listen on (default: this computer's first private network address and the model's port). "+
		"The fake answers anyone on that network, so use it on a network you trust")
	var setID int
	setIDVar(fs, &setID)
	on := fs.Bool("on", false, "start with the screen on")
	words, err := parse(fs, args, a.stderr)
	if err != nil {
		return err
	}
	if len(words) > 0 {
		return usagef("fake takes flags only, got %q", words[0])
	}
	var p profile.Profile
	switch {
	case *model != "" && *profileFile != "":
		return usagef("use --model or --profile, not both")
	case *model == "" && *profileFile == "":
		return usagef("say which panel to play with --model <id> (see \"mestra-panels list\") or --profile <file.json>")
	case *profileFile != "":
		pr, err := readProfile(*profileFile)
		if err != nil {
			return err
		}
		p = pr
	default:
		pr, ok := profile.Builtin(*model)
		if !ok {
			return usagef("--model: %q is not a built-in model (see \"mestra-panels list\")", *model)
		}
		p = pr
	}
	if !fakepanel.CanPlayProfile(p) {
		via := "--model"
		if *profileFile != "" {
			via = "--profile"
		}
		if p.Transport.LAN == nil {
			return usagef("%s: %s has no network control, so it cannot be played here", via, p.ID)
		}
		return usagef("the fake panel can't play %s yet", p.ID)
	}
	if setID < 0 {
		setID = p.SetID.Min
	}
	if setID < p.SetID.Min || setID > p.SetID.Max {
		return usagef("--set-id: %s takes set IDs %d to %d", p.ID, p.SetID.Min, p.SetID.Max)
	}
	if *listen == "" {
		ip, err := ownPrivateIPv4()
		if err != nil {
			return usagef("--listen: %v; say where to listen, for example --listen 192.168.1.20:%d", err, p.Transport.LAN.Port)
		}
		*listen = netip.AddrPortFrom(ip, uint16(p.Transport.LAN.Port)).String()
	} else if err := validListen(*listen); err != nil {
		return usagef("--listen: %v", err)
	}
	panelFlag := "--model " + p.ID
	if *profileFile != "" {
		panelFlag = "--profile " + *profileFile
	}
	if host, _, err := net.SplitHostPort(*listen); err == nil && host != "" {
		fmt.Fprintf(a.stderr, "Playing a fake panel. Ctrl-C to stop. Try: mestra-panels status %s --host %s --any-host\n", panelFlag, *listen)
	} else {
		fmt.Fprintln(a.stderr, "Playing a fake panel. Ctrl-C to stop. Point a command at this computer's network address with --any-host.")
	}
	err = fakepanel.ServeProfile(ctx, p, *listen, setID, *on, a.stdout)
	if err != nil && ctx.Err() == nil {
		return fmt.Errorf("could not play the panel on %s: %w", *listen, err)
	}
	return nil
}

// validListen checks a listen address is host:port (host may be empty for every interface) with a real port.
func validListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q is not host:port", addr)
	}
	if host != "" {
		if _, err := netip.ParseAddr(host); err != nil {
			return fmt.Errorf("%q is not an IP address", host)
		}
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fmt.Errorf("%q is not a port", port)
	}
	return nil
}

// iface is a network interface as far as choosing a listen address goes.
type iface struct {
	up, loopback bool
	addrs        []netip.Addr
}

// firstPrivateIPv4 is the first private IPv4 address of an interface that is up and not loopback.
func firstPrivateIPv4(ifaces []iface) (netip.Addr, error) {
	for _, i := range ifaces {
		if !i.up || i.loopback {
			continue
		}
		for _, a := range i.addrs {
			if a = a.Unmap(); a.Is4() && a.IsPrivate() {
				return a, nil
			}
		}
	}
	return netip.Addr{}, errors.New("this computer has no private IPv4 network address to listen on")
}

// ownPrivateIPv4 reads this computer's interfaces for firstPrivateIPv4.
func ownPrivateIPv4() (netip.Addr, error) {
	nics, err := net.Interfaces()
	if err != nil {
		return netip.Addr{}, err
	}
	var ifaces []iface
	for _, n := range nics {
		i := iface{up: n.Flags&net.FlagUp != 0, loopback: n.Flags&net.FlagLoopback != 0}
		addrs, _ := n.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				i.addrs = append(i.addrs, p.Addr())
			}
		}
		ifaces = append(ifaces, i)
	}
	return firstPrivateIPv4(ifaces)
}
