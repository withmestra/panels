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

	"withmestra.com/panels"
	"withmestra.com/panels/profile"
)

// session parses the common flags and the command's words, then opens the panel. The caller closes it.
type session struct {
	drv  panels.Driver
	prof profile.Profile
	cfg  panels.Config
	t    *target
	done func()
}

// begin parses args for a command that takes `want` words (usage names them for the error) and opens the panel.
func (a *app) begin(ctx context.Context, name, usage string, want int, args []string, check func(words []string, prof profile.Profile) error) (*session, []string, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	t := &target{}
	t.register(fs)
	words, err := parse(fs, args, a.stderr)
	if err != nil {
		return nil, nil, err
	}
	if len(words) != want {
		return nil, nil, usagef("usage: mestra-panels %s %s [flags]", name, usage)
	}
	// The words are checked against the model before anything is sent.
	prof, _, err := t.resolve()
	if err != nil {
		return nil, nil, err
	}
	if check != nil {
		if err := check(words, prof); err != nil {
			return nil, nil, err
		}
	}
	drv, prof, cfg, closer, err := a.connect(ctx, t)
	if err != nil {
		return nil, nil, err
	}
	return &session{drv: drv, prof: prof, cfg: cfg, t: t, done: func() { closer.Close() }}, words, nil
}

type queryOut struct {
	Power      string `json:"power"`
	Input      string `json:"input,omitempty"`
	Brightness *int   `json:"brightness,omitempty"`
	Volume     *int   `json:"volume,omitempty"`
	Muted      *bool  `json:"muted,omitempty"`
}

func (a *app) status(ctx context.Context, args []string) error {
	s, _, err := a.begin(ctx, "status", "", 0, args, nil)
	if err != nil {
		return err
	}
	defer s.done()
	st, err := s.drv.Query(ctx)
	if err != nil {
		return err
	}
	power := st.Power
	if power == "" {
		power = "unknown"
	}
	if s.t.json {
		return json.NewEncoder(a.stdout).Encode(queryOut{power, st.Input, st.Brightness, st.Volume, st.Muted})
	}
	power = strings.ReplaceAll(power, "_", " ")
	caps := s.drv.Caps()
	// field says what a line holds when the panel gave no value: this model cannot be asked, or it was not read.
	field := func(label string, has bool, v string, known bool) {
		switch {
		case known:
		case !has:
			v = "not available on this model"
		case power != "on":
			v = "not read while the screen is " + power
		default:
			v = "the panel did not say"
		}
		fmt.Fprintf(a.stdout, "%-11s %s\n", label+":", v)
	}
	fmt.Fprintf(a.stdout, "%s\n", where(s.prof, s.cfg, s.t))
	fmt.Fprintf(a.stdout, "%-11s %s\n", "Power:", power)
	field("Input", caps.InputRead, st.Input, st.Input != "")
	field("Brightness", caps.Brightness && s.prof.Has("brightnessQuery"), pct(st.Brightness), st.Brightness != nil)
	field("Volume", caps.Volume && s.prof.Has("volumeQuery"), pct(st.Volume), st.Volume != nil)
	muted := "no"
	if st.Muted != nil && *st.Muted {
		muted = "yes"
	}
	field("Muted", caps.Mute && s.prof.Has("muteQuery"), muted, st.Muted != nil)
	return nil
}

func pct(v *int) string {
	if v == nil {
		return ""
	}
	return strconv.Itoa(*v) + "%"
}

// ok says what a set command did.
func (a *app) ok(s *session, command, value string) error {
	if s.t.json {
		return json.NewEncoder(a.stdout).Encode(map[string]any{"ok": true, "command": command, "value": value})
	}
	fmt.Fprintf(a.stdout, "%s %s: the panel acknowledged\n", command, value)
	return nil
}

func onOff(word string) (bool, error) {
	switch word {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	return false, usagef("expected on or off, got %q", word)
}

func (a *app) power(ctx context.Context, args []string) error {
	s, w, err := a.begin(ctx, "power", "on|off", 1, args, func(w []string, _ profile.Profile) error {
		_, err := onOff(w[0])
		return err
	})
	if err != nil {
		return err
	}
	defer s.done()
	on, _ := onOff(w[0])
	if err := s.drv.SetPower(ctx, on); err != nil {
		return err
	}
	return a.ok(s, "power", w[0])
}

func (a *app) mute(ctx context.Context, args []string) error {
	s, w, err := a.begin(ctx, "mute", "on|off", 1, args, func(w []string, _ profile.Profile) error {
		_, err := onOff(w[0])
		return err
	})
	if err != nil {
		return err
	}
	defer s.done()
	on, _ := onOff(w[0])
	if err := s.drv.SetMute(ctx, on); err != nil {
		return err
	}
	return a.ok(s, "mute", w[0])
}

func (a *app) input(ctx context.Context, args []string) error {
	s, w, err := a.begin(ctx, "input", "<name>", 1, args, func(w []string, p profile.Profile) error {
		if _, ok := p.Inputs[w[0]]; !ok || !p.Has("input") {
			return usagef("input: %q is not an input of %s; it has: %s", w[0], p.ID, inputNames(p))
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer s.done()
	if err := s.drv.SetInput(ctx, w[0]); err != nil {
		return err
	}
	return a.ok(s, "input", w[0])
}

// level runs brightness or volume.
func (a *app) level(ctx context.Context, name string, args []string) error {
	s, w, err := a.begin(ctx, name, "<0-100>", 1, args, func(w []string, _ profile.Profile) error {
		_, err := percent(name, w[0])
		return err
	})
	if err != nil {
		return err
	}
	defer s.done()
	n, _ := percent(name, w[0])
	if name == "brightness" {
		err = s.drv.SetBrightness(ctx, n)
	} else {
		err = s.drv.SetVolume(ctx, n)
	}
	if err != nil {
		return err
	}
	return a.ok(s, name, w[0])
}

func percent(name, word string) (int, error) {
	n, err := strconv.Atoi(word)
	if err != nil || n < 0 || n > 100 {
		return 0, usagef("%s: %q is not a number from 0 to 100", name, word)
	}
	return n, nil
}

func inputNames(p profile.Profile) string {
	if len(p.Inputs) == 0 {
		return "none"
	}
	names := make([]string, 0, len(p.Inputs))
	for n := range p.Inputs {
		names = append(names, n)
	}
	slices.Sort(names)
	return strings.Join(names, ", ")
}
