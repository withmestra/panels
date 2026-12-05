// SPDX-License-Identifier: Apache-2.0

// Package paneltest is the Test panel: it sends each command of a panel's profile once and keeps what it sent
// and what the panel answered, so a person can see whether the profile fits the panel.
//
// The raw bytes live in the returned steps only. A caller that shows them should show them to the person running the test
// and nobody else: never in a log line, a metric or a status report.
package paneltest

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"withmestra.com/panels"
	"withmestra.com/panels/profile"
)

// The outcome of one step.
const (
	OutcomeMatched      = "matched"       // the panel answered and the profile read the answer
	OutcomeUnmatched    = "unmatched"     // something came back that the profile cannot read
	OutcomeNAK          = "nak"           // the panel refused the command
	OutcomeNoReply      = "no_reply"      // nothing came back (or the panel could not be reached)
	OutcomeAuthRequired = "auth_required" // the panel asks for a network password
	OutcomeUnsupported  = "unsupported"   // the panel or profile cannot do this
	OutcomeSkipped      = "skipped"       // not sent: power not included, or nothing wanted to send
)

// outcomes is every outcome a step may hold.
var outcomes = []string{OutcomeMatched, OutcomeUnmatched, OutcomeNAK, OutcomeNoReply, OutcomeAuthRequired, OutcomeUnsupported, OutcomeSkipped}

// Outcomes returns every outcome a step may hold (a copy).
func Outcomes() []string { return slices.Clone(outcomes) }

const maxTries = 16

// Step is one command of the run.
type Step struct {
	Command string `json:"command"`         // a profile.CommandNames() entry
	Sent    string `json:"sent"`            // hex, at most 2*profile.MaxFrameBytes characters; "" if nothing was sent
	Reply   string `json:"reply"`           // hex, at most 2*profile.MaxReplyBytes characters; "" if none
	Outcome string `json:"outcome"`         // see Outcomes()
	Value   *int   `json:"value,omitempty"` // a level a query read, 0..100
	State   string `json:"state,omitempty"` // a map state the profile named, never raw text
	Try     int    `json:"try"`             // 1..tries; 0 when nothing was sent
}

// Result is one run on one panel.
type Result struct {
	Profile string `json:"profile"`
	Version int    `json:"version"` // the profile version that ran; 0 for a built-in
	At      string `json:"at"`      // RFC 3339 UTC
	Steps   []Step `json:"steps"`
}

// ErrBadResult is a result that fails its shape checks.
var ErrBadResult = errors.New("paneltest: bad result")

var (
	hexRe        = regexp.MustCompile(`^(?:[0-9a-f]{2})*$`)
	profileIDRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	stateRe      = regexp.MustCompile(`^[A-Za-z0-9_.-]{0,32}$`)
	maxTestSteps = len(profile.CommandNames())
)

// Valid checks a result received from another program: every field's shape, never its meaning. Hex only, the lengths above, enums
// only, each command at most once.
func (r Result) Valid() error {
	bad := func(what string) error { return fmt.Errorf("%w: %s", ErrBadResult, what) }
	if !profileIDRe.MatchString(r.Profile) {
		return bad("profile")
	}
	if r.Version < 0 || r.Version > 1<<20 {
		return bad("version")
	}
	if t, err := time.Parse(time.RFC3339, r.At); err != nil || t.IsZero() {
		return bad("at")
	}
	if len(r.Steps) > maxTestSteps {
		return bad("steps")
	}
	seen := map[string]bool{}
	for _, s := range r.Steps {
		switch {
		case !slices.Contains(profile.CommandNames(), s.Command) || seen[s.Command]:
			return bad("command")
		case len(s.Sent) > 2*profile.MaxFrameBytes || !hexRe.MatchString(s.Sent):
			return bad("sent")
		case len(s.Reply) > 2*profile.MaxReplyBytes || !hexRe.MatchString(s.Reply):
			return bad("reply")
		case !slices.Contains(outcomes, s.Outcome):
			return bad("outcome")
		case s.Value != nil && (*s.Value < 0 || *s.Value > 100):
			return bad("value")
		case !stateRe.MatchString(s.State):
			return bad("state")
		case s.Try < 0 || s.Try > maxTries:
			return bad("try")
		}
		seen[s.Command] = true
	}
	return nil
}

// cleanState is a reply's state as a step may hold it: the state a profile names (an on/off word, an input
// name), or "" for anything else. A state is never free text.
func cleanState(s string) string {
	if stateRe.MatchString(s) {
		return s
	}
	return ""
}

// Plan is one command of a run: what to send, or that it is skipped.
type Plan struct {
	Command string
	Value   int  // the level, input code or mute value a set carries
	Skip    bool // not sent; the step reads skipped
}

// DefaultPlans is every command the profile has, in the order of profile.CommandNames(). Queries are sent. A set is
// skipped, because no value is known for it; a caller that knows what the screen wants sets Value and clears Skip.
// The power commands are skipped unless power is true and the profile has both.
func DefaultPlans(p profile.Profile, power bool) []Plan {
	var plans []Plan
	for _, name := range profile.CommandNames() {
		if !p.Has(name) {
			continue
		}
		pl := Plan{Command: name}
		switch name {
		case "powerOn", "powerOff":
			pl.Skip = !power
		case "input", "brightness", "volume", "mute":
			pl.Skip = true
		}
		plans = append(plans, pl)
	}
	// A power test needs both frames; with only one, neither is sent.
	if !p.Has("powerOn") || !p.Has("powerOff") {
		for i := range plans {
			if plans[i].Command == "powerOn" || plans[i].Command == "powerOff" {
				plans[i].Skip = true
			}
		}
	}
	return plans
}

// Options are what a power test needs beyond the plans.
type Options struct {
	// Profile bounds the context that always sends the second power frame after powerOff: its reply timeout times
	// its tries. A zero Profile falls back to the longest a profile may ask for.
	Profile profile.Profile
	// WantOn is the state the screen should end in. The cycle is off then on when true, on then off when false.
	WantOn bool
	// Settle is how long a panel gets to reach each power state; zero is the profile's own settle timing.
	Settle time.Duration
	// PollEvery is how often the panel is asked while it settles; zero is five seconds.
	PollEvery time.Duration
	// Sleep waits between polls; nil waits on the wall clock, ending with the context.
	Sleep panels.Sleeper
	// BeforePower, if set, is called just before the first power frame is sent.
	BeforePower func()
	// AfterPower, if set, is called after the cycle ends; restored says the panel was seen in WantOn's state.
	AfterPower func(restored bool)
}

const (
	defaultPollEvery = 5 * time.Second
	defaultSettle    = 90 * time.Second // when the profile names none
)

// Run sends each plan once through drv's Exchanger, with the profile's own retries, and returns one step per plan,
// in order. A driver that is not an Exchanger answers every step unsupported.
//
// openErr is the error from opening the connection, if any: nothing could be sent, so every step that is not
// skipped gets the outcome for that error, on try 1. A ctx that has ended before a command is reached reports it as
// no reply, unsent.
//
// The power commands are sent only when power is true and both are planned and not skipped, after every other
// command: the opposite of what opts.WantOn asks for, then what it asks for. After the first frame is answered
// the panel is asked until it reports the new state or the settle window runs out, so the second frame is never
// sent mid-transition; the same wait follows the second. Once powerOff has been sent, powerOn is always
// attempted, even if ctx has ended meanwhile, so a run never leaves a panel dark; that frame gets a fresh
// context, bounded by opts.Profile's reply timeout times its tries.
//
// keepRaw false leaves Sent and Reply empty and keeps the outcomes only.
func Run(ctx context.Context, drv panels.Driver, openErr error, plans []Plan, power, keepRaw bool, opts Options) []Step {
	steps := make([]Step, len(plans))
	ex, canExchange := drv.(panels.Exchanger)
	if openErr == nil && !canExchange {
		openErr = panels.ErrUnsupported
	}
	// exchange runs one plan under c and says whether its frame went out.
	exchange := func(c context.Context, cmd string, value int) (Step, bool) {
		st := Step{Command: cmd}
		if openErr != nil { // nothing was sent: the connection never opened
			st.Outcome, st.Try = outcomeOf(openErr), 1
			return st, false
		}
		sent, reply, r, try, err := ex.Exchange(c, cmd, value)
		if keepRaw {
			st.Sent, st.Reply = hex.EncodeToString(sent), hex.EncodeToString(reply)
		}
		st.Try = max(try, 1)
		isQuery := strings.HasSuffix(cmd, "Query")
		switch {
		case err != nil:
			st.Outcome = outcomeOf(err)
		case isQuery && r.Kind == profile.ReplyRead, !isQuery && r.Kind == profile.ReplyOK:
			st.Outcome = OutcomeMatched
			if isQuery {
				st.State = cleanState(r.State)
				if r.Value != nil {
					v := *r.Value
					st.Value = &v
				}
			}
		default:
			st.Outcome = OutcomeUnmatched
		}
		return st, try >= 1
	}
	isPower := func(cmd string) bool { return cmd == "powerOn" || cmd == "powerOff" }
	for i, pl := range plans {
		switch {
		case pl.Skip || (isPower(pl.Command) && !power):
			steps[i] = Step{Command: pl.Command, Outcome: OutcomeSkipped}
		case isPower(pl.Command):
			// the power phase, after everything else
		case ctx.Err() != nil:
			steps[i] = Step{Command: pl.Command, Outcome: OutcomeNoReply, Try: 1}
		default:
			steps[i], _ = exchange(ctx, pl.Command, pl.Value)
		}
	}
	if power {
		testPower(ctx, drv, openErr, steps, plans, exchange, opts)
		for i, pl := range plans { // a power step the phase did not reach is skipped
			if steps[i].Command == "" {
				steps[i] = Step{Command: pl.Command, Outcome: OutcomeSkipped}
			}
		}
	}
	return steps
}

// testPower sends the opposite of what the screen wants, waits for the panel to get there (or the settle window to
// run out), then sends what it wants and waits again. With either frame missing or skipped, neither is sent and
// both stay skipped.
func testPower(ctx context.Context, drv panels.Driver, openErr error, steps []Step, plans []Plan,
	exchange func(context.Context, string, int) (Step, bool), opts Options) {
	at := func(cmd string) int {
		return slices.IndexFunc(plans, func(p Plan) bool { return p.Command == cmd })
	}
	first, second := "powerOff", "powerOn"
	if !opts.WantOn {
		first, second = second, first
	}
	i, j := at(first), at(second)
	if i < 0 || j < 0 || plans[i].Skip || plans[j].Skip {
		return
	}
	poll, settle, sleep := opts.PollEvery, opts.Settle, opts.Sleep
	if poll <= 0 {
		poll = defaultPollEvery
	}
	if settle <= 0 {
		settle = defaultSettle
		if s := opts.Profile.Timing.SettleS; s > 0 {
			settle = time.Duration(s) * time.Second
		}
	}
	if sleep == nil {
		sleep = panels.RealSleeper
	}
	if opts.BeforePower != nil {
		opts.BeforePower()
	}
	restored := false
	if opts.AfterPower != nil {
		defer func() { opts.AfterPower(restored) }()
	}
	// waitFor polls until the panel reports on (or off), at most the settle window.
	waitFor := func(on bool) bool {
		want := "off"
		if on {
			want = "on"
		}
		for n := 0; n <= int(settle/poll); n++ {
			if st, err := drv.Query(ctx); err == nil && st.Power == want {
				return true
			}
			if sleep(ctx, poll) != nil {
				return false
			}
		}
		return false
	}
	var firstSent bool
	steps[i], firstSent = exchange(ctx, first, plans[i].Value)
	if openErr == nil && steps[i].Outcome == OutcomeMatched && ctx.Err() == nil {
		waitFor(!opts.WantOn) // let the first switch settle before the second
	}
	switch {
	case first == "powerOff" && firstSent && ctx.Err() != nil:
		// The panel may be dark now: put it back whatever became of ctx.
		steps[j] = exchangeFresh(ctx, exchange, second, plans[j].Value, opts.Profile)
	case ctx.Err() != nil:
		steps[j] = Step{Command: second, Outcome: OutcomeNoReply, Try: 1}
	default:
		steps[j], _ = exchange(ctx, second, plans[j].Value)
	}
	if openErr != nil || steps[j].Outcome != OutcomeMatched {
		return
	}
	restored = waitFor(opts.WantOn)
}

// exchangeFresh runs one command on a context that ignores ctx's end, bounded by every try's reply timeout plus the
// gaps between tries plus one more reply as a margin, so a retry is never cut mid-read (the longest a profile may
// ask for when none is given).
func exchangeFresh(ctx context.Context, exchange func(context.Context, string, int) (Step, bool), cmd string, value int, p profile.Profile) Step {
	reply, tries, gap := time.Duration(p.Timing.ReplyMs)*time.Millisecond, p.Timing.Tries, time.Duration(p.Timing.GapMs)*time.Millisecond
	if reply <= 0 || tries <= 0 {
		reply, tries, gap = profile.MaxReplyMs*time.Millisecond, profile.MaxTries, profile.MaxGapMs*time.Millisecond
	}
	fresh, cancel := context.WithTimeout(context.WithoutCancel(ctx), reply*time.Duration(tries)+gap*time.Duration(tries-1)+reply)
	defer cancel()
	st, _ := exchange(fresh, cmd, value)
	return st
}

// outcomeOf names a panel error as a step's outcome.
func outcomeOf(err error) string {
	switch {
	case errors.Is(err, panels.ErrNAK):
		return OutcomeNAK
	case errors.Is(err, panels.ErrAuthRequired):
		return OutcomeAuthRequired
	case errors.Is(err, panels.ErrBadReply):
		return OutcomeUnmatched
	case errors.Is(err, panels.ErrUnsupported), errors.Is(err, panels.ErrAutoLamp):
		return OutcomeUnsupported
	}
	return OutcomeNoReply // a timeout, a port that would not open, a panel that cannot be reached
}
