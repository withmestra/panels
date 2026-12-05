// SPDX-License-Identifier: Apache-2.0

package paneltest_test

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"withmestra.com/panels"
	"withmestra.com/panels/fakepanel"
	"withmestra.com/panels/paneltest"
	"withmestra.com/panels/profile"
)

func noSleep(context.Context, time.Duration) error { return nil }

func mdc(t *testing.T) profile.Profile {
	t.Helper()
	p, ok := profile.Builtin("samsung-mdc")
	if !ok {
		t.Fatal("no samsung-mdc profile")
	}
	return p
}

// rec wraps a driver: it forwards the Exchanger hook and records the commands in order.
type rec struct {
	panels.Driver
	ex    panels.Exchanger
	mu    sync.Mutex
	cmds  []string
	after func(cmd string) // called once the panel has been asked cmd
	stuck string           // if set, every query reports this power state
}

func (d *rec) Exchange(ctx context.Context, cmd string, value int) ([]byte, []byte, profile.Reply, int, error) {
	sent, reply, r, try, err := d.ex.Exchange(ctx, cmd, value)
	d.mu.Lock()
	if try > 0 {
		d.cmds = append(d.cmds, cmd)
	}
	hook := d.after
	d.mu.Unlock()
	if hook != nil {
		hook(cmd)
	}
	return sent, reply, r, try, err
}
func (d *rec) Query(ctx context.Context) (panels.State, error) {
	d.mu.Lock()
	d.cmds = append(d.cmds, "query")
	stuck := d.stuck
	d.mu.Unlock()
	if stuck != "" {
		return panels.State{Power: stuck}, nil
	}
	return d.Driver.Query(ctx)
}
func (d *rec) InputCode(n string) (int, bool) { return d.ex.InputCode(n) }

func (d *rec) sent() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(d.cmds), func(c string) bool { return c == "query" })
}

// events is every exchange and query, in order.
func (d *rec) events() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.cmds)
}

// sleeper counts its calls and never waits.
type sleeper struct{ n atomic.Int32 }

func (s *sleeper) sleep(ctx context.Context, _ time.Duration) error {
	s.n.Add(1)
	return ctx.Err()
}

// opts is a screen that wants to end on, with a counting sleeper that never waits.
func opts(prof profile.Profile) paneltest.Options {
	return paneltest.Options{Profile: prof, WantOn: true, Settle: 30 * time.Second, PollEvery: 5 * time.Second, Sleep: (&sleeper{}).sleep}
}

func rig(t *testing.T, fp *fakepanel.Panel) (*rec, profile.Profile) {
	t.Helper()
	prof := mdc(t)
	drv := panels.NewProfileDriver(fp.Port(), prof, 1, noSleep)
	return &rec{Driver: drv, ex: drv.(panels.Exchanger)}, prof
}

func step(t *testing.T, steps []paneltest.Step, cmd string) paneltest.Step {
	t.Helper()
	for _, s := range steps {
		if s.Command == cmd {
			return s
		}
	}
	t.Fatalf("no %s step in %+v", cmd, steps)
	return paneltest.Step{}
}

// wantedPlans are the plans of a screen that wants hdmi2, 30% brightness and sound on at volume 25.
func wantedPlans(prof profile.Profile, power bool) []paneltest.Plan {
	plans := paneltest.DefaultPlans(prof, power)
	for i, p := range plans {
		switch p.Command {
		case "input":
			plans[i].Value, plans[i].Skip = prof.Inputs["hdmi2"], false
		case "brightness":
			plans[i].Value, plans[i].Skip = 30, false
		case "volume":
			plans[i].Value, plans[i].Skip = 25, false
		case "mute":
			plans[i].Value, plans[i].Skip = 0, false
		}
	}
	return plans
}

func TestRunEachCommandOnce(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	steps := paneltest.Run(context.Background(), d, nil, wantedPlans(prof, false), false, true, opts(prof))
	var want []string
	for _, n := range profile.CommandNames() {
		if prof.Has(n) && n != "powerOn" && n != "powerOff" {
			want = append(want, n)
		}
	}
	if got := d.sent(); !slices.Equal(got, want) { // each exactly once, in the profile's order
		t.Fatalf("exchanged %v, want %v", got, want)
	}
	if len(steps) != len(slices.DeleteFunc(profile.CommandNames(), func(n string) bool { return !prof.Has(n) })) {
		t.Fatalf("steps %+v", steps)
	}
	for _, n := range []string{"powerOn", "powerOff"} {
		if s := step(t, steps, n); s.Outcome != paneltest.OutcomeSkipped || s.Sent != "" || s.Try != 0 {
			t.Errorf("%s = %+v, want skipped", n, s)
		}
	}
	wantFrame := func(cmd string, value int) string {
		b, err := prof.Encode(cmd, 1, value)
		if err != nil {
			t.Fatal(err)
		}
		return hex.EncodeToString(b)
	}
	for cmd, value := range map[string]int{"input": prof.Inputs["hdmi2"], "brightness": 30, "volume": 25, "mute": 0, "powerQuery": 0} {
		s := step(t, steps, cmd)
		if s.Outcome != paneltest.OutcomeMatched || s.Sent != wantFrame(cmd, value) || s.Reply == "" || s.Try != 1 {
			t.Errorf("%s = %+v, want matched with the frame for %d", cmd, s, value)
		}
	}
	if s := step(t, steps, "powerQuery"); s.State != "on" {
		t.Errorf("powerQuery state %q", s.State)
	}
	if s := step(t, steps, "brightnessQuery"); s.Value == nil {
		t.Errorf("brightnessQuery read no level: %+v", s)
	}
	res := paneltest.Result{Profile: prof.ID, At: "2026-01-02T03:04:05Z", Steps: steps}
	if err := res.Valid(); err != nil {
		t.Errorf("a result Run made must pass the shape checks: %v", err)
	}
}

func TestRunSkipsUnwantedSets(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	steps := paneltest.Run(context.Background(), d, nil, paneltest.DefaultPlans(prof, false), false, true, opts(prof))
	for _, n := range []string{"input", "brightness", "volume", "mute"} {
		if s := step(t, steps, n); s.Outcome != paneltest.OutcomeSkipped || s.Sent != "" {
			t.Errorf("%s = %+v, want skipped", n, s)
		}
		if slices.Contains(d.sent(), n) {
			t.Errorf("%s was sent with nothing wanted", n)
		}
	}
	if s := step(t, steps, "inputQuery"); s.Outcome != paneltest.OutcomeMatched {
		t.Errorf("queries are still sent: %+v", s)
	}
}

func TestRunPowerCycle(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	steps := paneltest.Run(context.Background(), d, nil, wantedPlans(prof, true), true, true, opts(prof))
	var power []string
	for _, c := range d.sent() {
		if strings.HasPrefix(c, "power") && c != "powerQuery" {
			power = append(power, c)
		}
	}
	if !slices.Equal(power, []string{"powerOff", "powerOn"}) {
		t.Fatalf("power frames %v", power)
	}
	for _, n := range []string{"powerOn", "powerOff"} {
		if s := step(t, steps, n); s.Outcome != paneltest.OutcomeMatched || s.Sent == "" {
			t.Errorf("%s = %+v", n, s)
		}
	}
	if !fp.Power {
		t.Error("the panel was left off")
	}
}

// With power false the power plans are skipped even if the caller did not mark them.
func TestRunPowerOffUnlessAsked(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	plans := paneltest.DefaultPlans(prof, true)
	steps := paneltest.Run(context.Background(), d, nil, plans, false, true, opts(prof))
	for _, n := range []string{"powerOn", "powerOff"} {
		if s := step(t, steps, n); s.Outcome != paneltest.OutcomeSkipped {
			t.Errorf("%s = %+v", n, s)
		}
	}
	if !fp.Power || slices.Contains(d.sent(), "powerOff") {
		t.Error("power was sent without being asked")
	}
}

func TestRunSilentAllNoReply(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true, Faults: fakepanel.Faults{Silent: true}}
	d, prof := rig(t, fp)
	steps := paneltest.Run(context.Background(), d, nil, wantedPlans(prof, true), true, true, opts(prof))
	n := 0
	for _, s := range steps {
		n++
		if s.Outcome != paneltest.OutcomeNoReply || s.Try != prof.Timing.Tries || s.Reply != "" || s.Sent == "" {
			t.Errorf("%+v, want no_reply on try %d", s, prof.Timing.Tries)
		}
	}
	if n == 0 {
		t.Fatal("nothing was sent")
	}
}

// An open error means nothing could be sent: every step that was not skipped carries the outcome for that error,
// on try 1, with no bytes.
func TestRunOpenError(t *testing.T) {
	t.Parallel()
	prof := mdc(t)
	for _, c := range []struct {
		err  error
		want string
	}{
		{panels.ErrPortFailed, paneltest.OutcomeNoReply},
		{panels.ErrNotLocal, paneltest.OutcomeNoReply},
		{panels.ErrUnsupported, paneltest.OutcomeUnsupported},
		{panels.ErrAuthRequired, paneltest.OutcomeAuthRequired},
		{fmt.Errorf("wrapped: %w", panels.ErrNAK), paneltest.OutcomeNAK},
	} {
		steps := paneltest.Run(context.Background(), nil, c.err, wantedPlans(prof, true), true, true, opts(prof))
		for _, s := range steps {
			if s.Outcome != c.want || s.Try != 1 || s.Sent != "" || s.Reply != "" {
				t.Errorf("%v: %+v, want %s on try 1", c.err, s, c.want)
			}
		}
		if len(steps) == 0 {
			t.Fatal("no steps")
		}
	}
	steps := paneltest.Run(context.Background(), nil, panels.ErrPortFailed, paneltest.DefaultPlans(prof, false), false, true, opts(prof))
	if s := step(t, steps, "input"); s.Outcome != paneltest.OutcomeSkipped || s.Try != 0 {
		t.Errorf("a skipped step stays skipped: %+v", s)
	}
}

// A driver that cannot exchange has nothing to run: every step is unsupported.
func TestRunDriverWithoutExchanger(t *testing.T) {
	t.Parallel()
	prof := mdc(t)
	drv := panels.NewProfileDriver((&fakepanel.Panel{SetID: 1}).Port(), prof, 1, noSleep)
	steps := paneltest.Run(context.Background(), struct{ panels.Driver }{drv}, nil, wantedPlans(prof, false), false, true, opts(prof))
	for _, s := range steps {
		if s.Outcome != paneltest.OutcomeUnsupported && s.Outcome != paneltest.OutcomeSkipped {
			t.Errorf("%+v", s)
		}
	}
	if s := step(t, steps, "powerQuery"); s.Outcome != paneltest.OutcomeUnsupported || s.Try != 1 {
		t.Errorf("%+v", s)
	}
}

func TestRunWithoutRawKeepsOutcomes(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	steps := paneltest.Run(context.Background(), d, nil, wantedPlans(prof, false), false, false, opts(prof))
	for _, s := range steps {
		if s.Sent != "" || s.Reply != "" {
			t.Errorf("%s kept bytes: %+v", s.Command, s)
		}
	}
	if s := step(t, steps, "powerQuery"); s.Outcome != paneltest.OutcomeMatched || s.State != "on" || s.Try != 1 {
		t.Errorf("outcome lost: %+v", s)
	}
}

// A context that ends before a command is reached reports that command as no reply, never sending it.
func TestRunCancelledBeforeStart(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	steps := paneltest.Run(ctx, d, nil, wantedPlans(prof, true), true, true, opts(prof))
	if got := d.sent(); len(got) != 0 {
		t.Fatalf("sent %v on a cancelled context", got)
	}
	for _, s := range steps {
		if s.Outcome != paneltest.OutcomeNoReply || s.Try != 1 {
			t.Errorf("%+v", s)
		}
	}
	if !fp.Power {
		t.Error("the panel was switched off")
	}
}

// Once powerOff has gone out, powerOn is always tried, even if the run's context ended in between: the panel is
// never left dark by the run itself.
func TestRunCancelledAfterPowerOffStillPowersOn(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.after = func(cmd string) {
		if cmd == "powerOff" {
			cancel()
		}
	}
	steps := paneltest.Run(ctx, d, nil, wantedPlans(prof, true), true, true, opts(prof))
	if ctx.Err() == nil {
		t.Fatal("the context was never cancelled")
	}
	if s := step(t, steps, "powerOff"); s.Outcome != paneltest.OutcomeMatched {
		t.Errorf("powerOff = %+v", s)
	}
	if s := step(t, steps, "powerOn"); s.Outcome != paneltest.OutcomeMatched || s.Sent == "" || s.Try != 1 {
		t.Errorf("powerOn = %+v, want matched", s)
	}
	if !fp.Power {
		t.Error("the panel was left off")
	}
	if got := d.sent(); !slices.Equal(got[len(got)-2:], []string{"powerOff", "powerOn"}) {
		t.Errorf("exchanged %v", got)
	}
}

// deadlineRec records how long the context of each powerOn had left when it was sent.
type deadlineRec struct {
	*rec
	left atomic.Int64
}

func (d *deadlineRec) Exchange(ctx context.Context, cmd string, value int) ([]byte, []byte, profile.Reply, int, error) {
	if dl, ok := ctx.Deadline(); ok && cmd == "powerOn" {
		d.left.Store(int64(time.Until(dl)))
	}
	return d.rec.Exchange(ctx, cmd, value)
}

// The fresh powerOn context covers every try's reply wait and the gaps between them, plus one reply of margin.
func TestRunFreshPowerOnBoundCoversRetries(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	r, prof := rig(t, fp)
	prof.Timing.ReplyMs, prof.Timing.Tries, prof.Timing.GapMs = 1000, 3, 500
	d := &deadlineRec{rec: r}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.after = func(cmd string) {
		if cmd == "powerOff" {
			cancel()
		}
	}
	paneltest.Run(ctx, d, nil, wantedPlans(prof, true), true, true, opts(prof))
	left := time.Duration(d.left.Load())
	// bound = 3*1s + 2*0.5s + 1s = 5s; the old bound (3s) would fail the lower limit
	if left <= 4*time.Second || left > 5*time.Second {
		t.Errorf("powerOn had %v left, want just under 5s", left)
	}
}

func TestDefaultPlans(t *testing.T) {
	t.Parallel()
	prof := mdc(t)
	byCmd := func(plans []paneltest.Plan) map[string]paneltest.Plan {
		m := map[string]paneltest.Plan{}
		for _, p := range plans {
			m[p.Command] = p
		}
		return m
	}
	plans := paneltest.DefaultPlans(prof, false)
	var names []string
	for _, p := range plans {
		names = append(names, p.Command)
	}
	var want []string
	for _, n := range profile.CommandNames() {
		if prof.Has(n) {
			want = append(want, n)
		}
	}
	if !slices.Equal(names, want) {
		t.Fatalf("commands %v, want every command of the profile in order %v", names, want)
	}
	m := byCmd(plans)
	for _, n := range []string{"powerOn", "powerOff", "input", "brightness", "volume", "mute"} {
		if !m[n].Skip {
			t.Errorf("%s not skipped", n)
		}
	}
	for _, n := range []string{"powerQuery", "inputQuery", "brightnessQuery", "volumeQuery", "muteQuery"} {
		if m[n].Skip {
			t.Errorf("%s skipped", n)
		}
	}
	m = byCmd(paneltest.DefaultPlans(prof, true))
	if m["powerOn"].Skip || m["powerOff"].Skip {
		t.Errorf("power asked for, both frames exist: %+v %+v", m["powerOn"], m["powerOff"])
	}
	if !m["input"].Skip {
		t.Error("input needs a value")
	}
	// Only one power frame: neither is sent.
	half := prof
	half.Commands = map[string]profile.Command{}
	for k, v := range prof.Commands {
		if k != "powerOff" {
			half.Commands[k] = v
		}
	}
	m = byCmd(paneltest.DefaultPlans(half, true))
	if !m["powerOn"].Skip || m["powerOff"].Command != "" {
		t.Errorf("one power frame: %+v %+v", m["powerOn"], m["powerOff"])
	}
}

func goodResult() paneltest.Result {
	v := 40
	return paneltest.Result{Profile: "samsung-mdc", Version: 2, At: "2026-01-02T03:04:05Z", Steps: []paneltest.Step{
		{Command: "powerQuery", Sent: "aa11", Reply: "00ff", Outcome: paneltest.OutcomeMatched, State: "on", Try: 1},
		{Command: "brightnessQuery", Outcome: paneltest.OutcomeMatched, Value: &v, Try: 2},
		{Command: "input", Outcome: paneltest.OutcomeSkipped},
	}}
}

func TestResultValid(t *testing.T) {
	t.Parallel()
	if err := goodResult().Valid(); err != nil {
		t.Fatal(err)
	}
	if err := (paneltest.Result{Profile: "p", At: "2026-01-02T03:04:05Z"}).Valid(); err != nil {
		t.Fatalf("no steps: %v", err)
	}
	over := 101
	neg := -1
	cases := map[string]func(r *paneltest.Result){
		"profile":  func(r *paneltest.Result) { r.Profile = "Bad Id" },
		"profile2": func(r *paneltest.Result) { r.Profile = "" },
		"version":  func(r *paneltest.Result) { r.Version = -1 },
		"version2": func(r *paneltest.Result) { r.Version = 1<<20 + 1 },
		"at":       func(r *paneltest.Result) { r.At = "yesterday" },
		"at2":      func(r *paneltest.Result) { r.At = "" },
		"steps": func(r *paneltest.Result) {
			r.Steps = nil
			for range len(profile.CommandNames()) + 1 {
				r.Steps = append(r.Steps, paneltest.Step{Command: "input", Outcome: paneltest.OutcomeSkipped})
			}
		},
		"command":  func(r *paneltest.Result) { r.Steps[0].Command = "shell" },
		"dup":      func(r *paneltest.Result) { r.Steps[1].Command = "powerQuery" },
		"sent":     func(r *paneltest.Result) { r.Steps[0].Sent = "AA11" },
		"sentodd":  func(r *paneltest.Result) { r.Steps[0].Sent = "aa1" },
		"sentlong": func(r *paneltest.Result) { r.Steps[0].Sent = strings.Repeat("aa", profile.MaxFrameBytes+1) },
		"reply":    func(r *paneltest.Result) { r.Steps[0].Reply = "zz" },
		"replylong": func(r *paneltest.Result) {
			r.Steps[0].Reply = strings.Repeat("aa", profile.MaxReplyBytes+1)
		},
		"outcome": func(r *paneltest.Result) { r.Steps[0].Outcome = "great" },
		"value":   func(r *paneltest.Result) { r.Steps[1].Value = &over },
		"value2":  func(r *paneltest.Result) { r.Steps[1].Value = &neg },
		"state":   func(r *paneltest.Result) { r.Steps[0].State = "free text with spaces" },
		"try":     func(r *paneltest.Result) { r.Steps[0].Try = 17 },
		"try2":    func(r *paneltest.Result) { r.Steps[0].Try = -1 },
	}
	for name, mut := range cases {
		r := goodResult()
		mut(&r)
		if err := r.Valid(); !errors.Is(err, paneltest.ErrBadResult) {
			t.Errorf("%s: %v, want ErrBadResult", name, err)
		}
	}
}

func TestOutcomesListsEveryOutcome(t *testing.T) {
	t.Parallel()
	want := []string{"matched", "unmatched", "nak", "no_reply", "auth_required", "unsupported", "skipped"}
	if !slices.Equal(paneltest.Outcomes(), want) {
		t.Fatalf("%v", paneltest.Outcomes())
	}
}

// betweenFrames counts the queries between the first and second power frames.
func betweenFrames(ev []string, first, second string) int {
	i, j := slices.Index(ev, first), slices.Index(ev, second)
	return strings.Count(strings.Join(ev[i:j], ","), "query")
}

func TestRunPowerSettleReached(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	sl := &sleeper{}
	var before int
	var restored []bool
	o := opts(prof)
	o.Sleep = sl.sleep
	o.BeforePower = func() { before++; d.mu.Lock(); d.cmds = append(d.cmds, "before"); d.mu.Unlock() }
	o.AfterPower = func(r bool) { restored = append(restored, r) }
	steps := paneltest.Run(context.Background(), d, nil, wantedPlans(prof, true), true, true, o)
	if step(t, steps, "powerOff").Outcome != paneltest.OutcomeMatched || step(t, steps, "powerOn").Outcome != paneltest.OutcomeMatched {
		t.Fatalf("%+v", steps)
	}
	ev := d.events()
	if got := betweenFrames(ev, "powerOff", "powerOn"); got != 1 {
		t.Errorf("%d queries between the frames, want 1 (the panel was already off): %v", got, ev)
	}
	if sl.n.Load() != 0 {
		t.Errorf("slept %d times though the panel settled at once", sl.n.Load())
	}
	if before != 1 || !slices.Equal(restored, []bool{true}) {
		t.Errorf("hooks: before %d, restored %v", before, restored)
	}
	if i, j := slices.Index(ev, "before"), slices.Index(ev, "powerOff"); i < 0 || i > j {
		t.Errorf("BeforePower not before the first frame: %v", ev)
	}
}

// A panel that never reaches the state: the wait is bounded by Settle/PollEvery, the second frame still goes, and
// the cycle is not reported restored.
func TestRunPowerSettleNeverReached(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	d.stuck = "turning_on"
	sl := &sleeper{}
	var restored []bool
	o := opts(prof) // 30 s window, polled every 5 s: 7 asks
	o.Sleep = sl.sleep
	o.AfterPower = func(r bool) { restored = append(restored, r) }
	steps := paneltest.Run(context.Background(), d, nil, wantedPlans(prof, true), true, true, o)
	if got := betweenFrames(d.events(), "powerOff", "powerOn"); got != 7 {
		t.Errorf("%d queries before the second frame, want 7", got)
	}
	if s := step(t, steps, "powerOn"); s.Outcome != paneltest.OutcomeMatched {
		t.Errorf("the second frame was not sent: %+v", s)
	}
	if sl.n.Load() != 14 { // seven polls before the second frame, seven after
		t.Errorf("slept %d times, want 14", sl.n.Load())
	}
	if !slices.Equal(restored, []bool{false}) {
		t.Errorf("restored %v", restored)
	}
}

func TestRunPowerSettleDefaultsToProfile(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	d.stuck = "turning_on"
	o := opts(prof)
	o.Settle, o.PollEvery = 0, 0
	paneltest.Run(context.Background(), d, nil, wantedPlans(prof, true), true, true, o)
	want := prof.Timing.SettleS/5 + 1
	if got := betweenFrames(d.events(), "powerOff", "powerOn"); got != want {
		t.Errorf("%d queries, want %d (the profile's %d s settle, polled every 5 s)", got, want, prof.Timing.SettleS)
	}
}

func TestRunPowerWantOffOrder(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	var restored []bool
	o := opts(prof)
	o.WantOn = false
	o.AfterPower = func(r bool) { restored = append(restored, r) }
	steps := paneltest.Run(context.Background(), d, nil, wantedPlans(prof, true), true, true, o)
	var power []string
	for _, c := range d.sent() {
		if strings.HasPrefix(c, "power") && c != "powerQuery" {
			power = append(power, c)
		}
	}
	if !slices.Equal(power, []string{"powerOn", "powerOff"}) {
		t.Fatalf("power frames %v", power)
	}
	if step(t, steps, "powerOff").Outcome != paneltest.OutcomeMatched || fp.Power {
		t.Errorf("panel should end off: %+v", steps)
	}
	if !slices.Equal(restored, []bool{true}) {
		t.Errorf("restored %v", restored)
	}
}

// When the cycle starts with powerOn and the context ends after it, the second frame is recorded as no reply.
func TestRunCancelledAfterPowerOnWhenWantingOff(t *testing.T) {
	t.Parallel()
	fp := &fakepanel.Panel{SetID: 1, Power: true}
	d, prof := rig(t, fp)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.after = func(cmd string) {
		if cmd == "powerOn" {
			cancel()
		}
	}
	o := opts(prof)
	o.WantOn = false
	steps := paneltest.Run(ctx, d, nil, wantedPlans(prof, true), true, true, o)
	if s := step(t, steps, "powerOff"); s.Outcome != paneltest.OutcomeNoReply || s.Try != 1 || s.Sent != "" {
		t.Errorf("powerOff = %+v", s)
	}
	if !fp.Power {
		t.Error("powerOff was sent after the context ended")
	}
}

func TestOutcomesIsACopy(t *testing.T) {
	t.Parallel()
	o := paneltest.Outcomes()
	o[0] = "changed"
	if paneltest.Outcomes()[0] == "changed" {
		t.Fatal("changing the returned list changed the package's")
	}
}
