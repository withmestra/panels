// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"withmestra.com/panels/paneltest"
)

// test sends each command of the model once and shows what the panel answered.
func (a *app) test(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	t := &target{}
	t.register(fs)
	power := fs.Bool("power", false, "also switch the screen off and on again (it ends on)")
	input := fs.String("input", "", "also set this `input`")
	brightness := fs.Int("brightness", -1, "also set the backlight to `N` (0-100)")
	volume := fs.Int("volume", -1, "also set the volume to `N` (0-100)")
	words, err := parse(fs, args, a.stderr)
	if err != nil {
		return err
	}
	if len(words) > 0 {
		return usagef("test takes flags only, got %q", words[0])
	}
	prof, _, err := t.resolve()
	if err != nil {
		return err
	}
	plans := paneltest.DefaultPlans(prof, *power)
	// want turns a set command on, with the value the person gave.
	want := func(cmd, flagName string, value int) error {
		for i := range plans {
			if plans[i].Command == cmd {
				plans[i].Value, plans[i].Skip = value, false
				return nil
			}
		}
		return usagef("--%s: %s has no %s command", flagName, prof.ID, cmd)
	}
	if *input != "" {
		code, ok := prof.Inputs[*input]
		if !ok {
			return usagef("--input: %q is not an input of %s; it has: %s", *input, prof.ID, inputNames(prof))
		}
		if err := want("input", "input", code); err != nil {
			return err
		}
	}
	for _, l := range []struct {
		name string
		n    int
	}{{"brightness", *brightness}, {"volume", *volume}} {
		if l.n == -1 {
			continue
		}
		if l.n < 0 || l.n > 100 {
			return usagef("--%s: %d is not a number from 0 to 100", l.name, l.n)
		}
		if err := want(l.name, l.name, l.n); err != nil {
			return err
		}
	}
	if *power && (!prof.Has("powerOn") || !prof.Has("powerOff")) {
		return usagef("--power: %s lacks a power on or power off command", prof.ID)
	}

	drv, _, cfg, closer, err := a.connect(ctx, t)
	if err != nil {
		return err // refused settings or a port that would not open: nothing was sent
	}
	defer closer.Close()
	if !t.json {
		fmt.Fprintf(a.stdout, "Testing %s\n", where(prof, cfg, t))
	}
	opts := paneltest.Options{Profile: prof, WantOn: true, Sleep: a.sleep}
	if !t.json {
		opts.BeforePower = func() { fmt.Fprintln(a.stdout, "Switching the screen off, then on again (this can take a minute)...") }
		opts.AfterPower = func(restored bool) {
			if !restored {
				fmt.Fprintln(a.stderr, "mestra-panels: the screen was not seen coming back on; look at it, and run \"power on\" if it is dark")
			}
		}
	}
	steps := paneltest.Run(ctx, drv, nil, plans, *power, true, opts)
	res := paneltest.Result{Profile: prof.ID, At: time.Now().UTC().Format(time.RFC3339), Steps: steps}
	if t.json {
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return err
		}
	} else {
		a.table(steps)
	}
	if ctx.Err() != nil {
		return ctx.Err() // Ctrl-C: the steps above are what was done; no hint about cables
	}
	return a.verdict(steps, t.json)
}

// sentOrder puts the steps in the order they went out. paneltest.Run returns them in the order of the plans, but a
// power test sends the power cycle last, off then on. Without a power cycle (a power step skipped) nothing moves.
func sentOrder(steps []paneltest.Step) []paneltest.Step {
	isPower := func(s paneltest.Step) bool { return s.Command == "powerOn" || s.Command == "powerOff" }
	var rest, cycle []paneltest.Step
	for _, s := range steps {
		if isPower(s) {
			if s.Outcome == paneltest.OutcomeSkipped {
				return steps
			}
			cycle = append(cycle, s)
		} else {
			rest = append(rest, s)
		}
	}
	slices.SortStableFunc(cycle, func(x, y paneltest.Step) int { return strings.Compare(x.Command, y.Command) }) // "powerOff" < "powerOn": off, then on (the test always ends on)
	return append(rest, cycle...)
}

func (a *app) table(steps []paneltest.Step) {
	steps = sentOrder(steps)
	w := tabwriter.NewWriter(a.stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "COMMAND\tSENT\tREPLY\tOUTCOME")
	for _, s := range steps {
		out := strings.ReplaceAll(s.Outcome, "_", " ")
		switch {
		case s.Value != nil:
			out += " (" + strconv.Itoa(*s.Value) + "%)"
		case s.State != "":
			out += " (" + s.State + ")"
		}
		if s.Try > 1 {
			out += fmt.Sprintf(", try %d", s.Try)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.Command, dash(spaced(s.Sent)), dash(spaced(s.Reply)), out)
	}
	w.Flush()
	fmt.Fprintln(a.stdout, "\nSENT and REPLY are the raw bytes in hex.")
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// spaced writes hex bytes two characters at a time.
func spaced(hex string) string {
	var b strings.Builder
	for i := 0; i+1 < len(hex); i += 2 {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(hex[i : i+2])
	}
	return b.String()
}

// verdict says in words how the run went and picks the exit code: 0 when every command that was sent worked.
func (a *app) verdict(steps []paneltest.Step, quiet bool) error {
	var silent, bad int
	for _, s := range steps {
		switch s.Outcome {
		case paneltest.OutcomeNoReply:
			silent++
		case paneltest.OutcomeNAK, paneltest.OutcomeUnmatched, paneltest.OutcomeAuthRequired:
			bad++
		}
	}
	if silent > 0 {
		fmt.Fprintf(a.stderr, "mestra-panels: %d command(s) got no reply\n  %s\n", silent, silentHint(a.transport))
		return errReported
	}
	if bad > 0 {
		fmt.Fprintf(a.stderr, "mestra-panels: %d command(s) were refused or answered something the model cannot read; the table shows the bytes\n", bad)
		return errReported
	}
	if !quiet {
		fmt.Fprintln(a.stdout, "Every command that was sent got an answer the model understood.")
	}
	return nil
}
