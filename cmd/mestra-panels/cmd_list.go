// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"withmestra.com/panels/profile"
)

type listEntry struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Verified bool     `json:"verified"`
	Bauds    []int    `json:"bauds,omitempty"` // serial speeds; absent without serial control
	LANPort  int      `json:"lanPort,omitempty"`
	Inputs   []string `json:"inputs,omitempty"`
}

func (a *app) list(args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	words, err := parse(fs, args, a.stderr)
	if err != nil {
		return err
	}
	if len(words) > 0 {
		return usagef("list takes no arguments, got %q", words[0])
	}
	var entries []listEntry
	for _, p := range profile.Builtins() {
		if p.NoControl() {
			continue
		}
		e := listEntry{ID: p.ID, Name: p.Name, Verified: p.Verified}
		if s := p.Transport.Serial; s != nil {
			e.Bauds = s.Bauds
		}
		if l := p.Transport.LAN; l != nil {
			e.LANPort = l.Port
		}
		for name := range p.Inputs {
			e.Inputs = append(e.Inputs, name)
		}
		slices.Sort(e.Inputs)
		entries = append(entries, e)
	}
	if *asJSON {
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	w := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "MODEL\tNAME\tSERIAL (baud)\tNETWORK (port)\tTESTED ON A REAL PANEL")
	for _, e := range entries {
		serial, lan, verified := "-", "-", "no"
		if len(e.Bauds) > 0 {
			serial = joinInts(e.Bauds)
		}
		if e.LANPort > 0 {
			lan = strconv.Itoa(e.LANPort)
		}
		if e.Verified {
			verified = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.ID, e.Name, serial, lan, verified)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(a.stdout, "\nTry one: mestra-panels status --model <model> --serial <device>   (or --host <ip>)")
	return nil
}

func joinInts(v []int) string {
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}
