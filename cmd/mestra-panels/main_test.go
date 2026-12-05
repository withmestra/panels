// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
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

// harness runs the command against an in-memory fake panel: nothing is dialled and nothing waits.
type harness struct {
	panel  *fakepanel.Panel
	opened atomic.Int32
	cfg    atomic.Pointer[panels.Config]
}

func newHarness(model string) *harness {
	return &harness{panel: &fakepanel.Panel{Model: model, SetID: 0, Power: true, Input: "hdmi1", Brightness: 40, Volume: 15}}
}

// run executes args and returns the exit code and what was written to stdout and stderr.
func (h *harness) run(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	a := &app{stdout: &out, stderr: &errb, sleep: noSleep, open: func(_ context.Context, cfg panels.Config, _ string, _ bool, sleep panels.Sleeper) (panels.Driver, io.Closer, error) {
		h.opened.Add(1)
		h.cfg.Store(&cfg)
		return panels.NewProfileDriver(h.panel.Port(), cfg.Profile, cfg.SetID, sleep), io.NopCloser(nil), nil
	}}
	code := a.run(context.Background(), args)
	return code, out.String(), errb.String()
}

var serialArgs = []string{"--model", "samsung-mdc", "--serial", "/dev/ttyUSB0"}

// with puts the command and its words first, then the flags that reach the panel.
func with(args []string, more ...string) []string {
	return append(append([]string{}, more...), args...)
}

func TestListShowsEveryBuiltin(t *testing.T) {
	t.Parallel()
	code, out, _ := newHarness("samsung-mdc").run("list")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, p := range profile.Builtins() {
		if !p.NoControl() && !strings.Contains(out, p.ID) {
			t.Errorf("list does not show %s:\n%s", p.ID, out)
		}
	}
	_, js, _ := newHarness("samsung-mdc").run("list", "--json")
	var entries []listEntry
	if err := json.Unmarshal([]byte(js), &entries); err != nil || len(entries) == 0 {
		t.Fatalf("list --json: %v\n%s", err, js)
	}
}

func TestStatusReadsFakePanel(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	code, out, errs := h.run(with(serialArgs, "status")...)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	for _, want := range []string{"Power:      on", "Input:      hdmi1", "Brightness: 40%", "Volume:     15%"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if c := h.cfg.Load(); c.Transport != "serial" || c.Baud == 0 || c.SetID != 0 {
		t.Errorf("defaults not filled in: %+v", c)
	}
	_, js, _ := h.run(with(serialArgs, "status", "--json")...)
	var got queryOut
	if err := json.Unmarshal([]byte(js), &got); err != nil || got.Power != "on" || got.Input != "hdmi1" || got.Brightness == nil || *got.Brightness != 40 {
		t.Fatalf("status --json: %v %s", err, js)
	}
}

func TestStatusWhileOff(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	h.panel.Power = false
	code, out, _ := h.run(with(serialArgs, "status")...)
	if code != 0 || !strings.Contains(out, "Power:      off") || !strings.Contains(out, "not read while the screen is off") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

func TestPowerOnOff(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	h.panel.Power = false
	if code, _, errs := h.run(with(serialArgs, "power", "on")...); code != 0 {
		t.Fatalf("on: exit %d: %s", code, errs)
	}
	if on, _, _, _, _ := h.panel.State(); !on {
		t.Fatal("the panel is not on")
	}
	if code, _, errs := h.run("power", "off", "--model", "samsung-mdc", "--serial", "COM3"); code != 0 {
		t.Fatalf("off: exit %d: %s", code, errs)
	}
	if on, _, _, _, _ := h.panel.State(); on {
		t.Fatal("the panel is still on")
	}
	if code, _, errs := h.run(with(serialArgs, "power", "sideways")...); code != 2 || !strings.Contains(errs, "on or off") {
		t.Fatalf("exit %d: %s", code, errs)
	}
}

func TestInputSets(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	if code, _, errs := h.run(with(serialArgs, "input", "hdmi2")...); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if _, in, _, _, _ := h.panel.State(); in != "hdmi2" {
		t.Fatalf("input %q", in)
	}
}

func TestInputUnknownNameExit2(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	n := h.opened.Load()
	code, _, errs := h.run(with(serialArgs, "input", "scart")...)
	if code != 2 || !strings.Contains(errs, "scart") || !strings.Contains(errs, "hdmi1") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if h.opened.Load() != n {
		t.Fatal("an unknown input still opened the panel")
	}
}

func TestBrightnessRange(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	// "-1" reads as a flag, so it is refused as one.
	if code, _, _ := h.run(with(serialArgs, "brightness", "-1")...); code != 2 {
		t.Errorf("-1: exit %d", code)
	}
	for _, bad := range []string{"101", "abc", "5.5"} {
		code, _, errs := h.run(with(serialArgs, "brightness", bad)...)
		if code != 2 || !strings.Contains(errs, "0 to 100") {
			t.Errorf("%s: exit %d: %s", bad, code, errs)
		}
	}
	if h.opened.Load() != 0 {
		t.Fatal("a bad level opened the panel")
	}
	if code, _, errs := h.run(with(serialArgs, "brightness", "100")...); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if _, _, b, _, _ := h.panel.State(); b != 100 {
		t.Fatalf("brightness %d", b)
	}
}

func TestVolumeAndMute(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	if code, _, errs := h.run(with(serialArgs, "volume", "55")...); code != 0 {
		t.Fatalf("volume: exit %d: %s", code, errs)
	}
	if code, _, errs := h.run(with(serialArgs, "mute", "on")...); code != 0 {
		t.Fatalf("mute: exit %d: %s", code, errs)
	}
	if _, _, _, v, m := h.panel.State(); v != 55 || !m {
		t.Fatalf("volume %d muted %v", v, m)
	}
}

func TestFlagsMayFollowTheWords(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	if code, _, errs := h.run("power", "--model", "samsung-mdc", "off", "--serial", "COM3"); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
}

func TestTestJSONMatchesResultShape(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	code, out, errs := h.run(with(serialArgs, "test", "--json")...)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	var res paneltest.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := res.Valid(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if res.Profile != "samsung-mdc" || len(res.Steps) == 0 {
		t.Fatalf("%+v", res)
	}
}

func TestTestTableShowsBytes(t *testing.T) {
	t.Parallel()
	code, out, errs := newHarness("samsung-mdc").run(with(serialArgs, "test")...)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	for _, want := range []string{"COMMAND", "SENT", "REPLY", "OUTCOME", "powerQuery", "matched", "skipped", "AA 11 FF 00 10"} {
		if !strings.Contains(strings.ToUpper(out), strings.ToUpper(want)) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
}

func TestTestPowerEndsOn(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	code, out, errs := h.run(with(serialArgs, "test", "--power")...)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	if on, _, _, _, _ := h.panel.State(); !on {
		t.Fatal("the test left the screen off")
	}
	if !strings.Contains(out, "Switching the screen off") {
		t.Errorf("no warning before the power cycle:\n%s", out)
	}
}

func TestTestSetsWhatIsAsked(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	code, out, errs := h.run(with(serialArgs, "test", "--input", "hdmi2", "--brightness", "60", "--volume", "20")...)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	if _, in, b, v, _ := h.panel.State(); in != "hdmi2" || b != 60 || v != 20 {
		t.Fatalf("input %q brightness %d volume %d", in, b, v)
	}
	for _, args := range [][]string{{"--input", "scart"}, {"--brightness", "101"}, {"--volume", "300"}} {
		if code, _, errs := h.run(with(serialArgs, append([]string{"test"}, args...)...)...); code != 2 || !strings.Contains(errs, args[0]) {
			t.Errorf("%v: exit %d: %s", args, code, errs)
		}
	}
}

func TestSilentPanelHint(t *testing.T) {
	t.Parallel()
	// The serial case is TestSilentPanelHint/serial: a silent device behind the same driver.
	for _, c := range []struct {
		name  string
		args  []string
		hint  string
		other string
	}{
		{"lan", []string{"--model", "samsung-mdc", "--host", "192.168.1.50", "--any-host"}, "check the address, port and set ID", "check baud"},
		{"serial", serialArgs, "check baud, set ID and cable", "check the address"},
	} {
		for _, cmd := range []string{"status", "test"} {
			h := newHarness("samsung-mdc")
			h.panel.Faults.Silent = true
			code, _, errs := h.run(with(c.args, cmd)...)
			if code != 1 || !strings.Contains(errs, c.hint) || strings.Contains(errs, c.other) {
				t.Errorf("%s %s: exit %d: %s", c.name, cmd, code, errs)
			}
		}
	}
}

// failing is a driver whose every set fails with err.
type failing struct {
	panels.Driver
	err error
}

func (f failing) SetPower(context.Context, bool) error { return f.err }

func TestPanelErrorsAreNamedAndPickTheExitCode(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err  error
		code int
		want string
	}{
		{panels.ErrNAK, 1, "refused"},
		{panels.ErrAuthRequired, 1, "password"},
		{panels.ErrBadReply, 1, "does not fit"},
		{panels.ErrAutoLamp, 1, "automatic control"},
		{panels.ErrPortFailed, 1, "serial port"},
		{panels.ErrUnsupported, 2, "cannot do that"},
	} {
		var out, errb bytes.Buffer
		a := &app{stdout: &out, stderr: &errb, sleep: noSleep, open: func(context.Context, panels.Config, string, bool, panels.Sleeper) (panels.Driver, io.Closer, error) {
			return failing{err: c.err}, io.NopCloser(nil), nil
		}}
		code := a.run(context.Background(), with(serialArgs, "power", "on"))
		if code != c.code || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%v: exit %d: %s", c.err, code, errb.String())
		}
	}
}

// The tests below use the real opener: every one is refused or fails before anything is dialled.

func TestHostNameRefused(t *testing.T) {
	t.Parallel()
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"status", "--model", "samsung-mdc", "--host", "panel.lan:1515"}, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "--host") || !strings.Contains(errb.String(), "name") {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
}

// TestHostRefusedWithoutAnyHost replaces what openPanel calls (to give Open a network of its own), so it is serial.
func TestHostRefusedWithoutAnyHost(t *testing.T) {
	oldLAN := openLAN
	t.Cleanup(func() { openLAN = oldLAN })
	openLAN = func(ctx context.Context, cfg panels.Config, sleep panels.Sleeper, opts ...panels.Option) (panels.Driver, io.Closer, error) {
		net := func() (panels.LocalNet, error) {
			return panels.LocalNet{Prefixes: []netip.Prefix{netip.MustParsePrefix("10.9.0.0/24")}}, nil
		}
		return panels.Open(ctx, cfg, sleep, append(opts, panels.WithLocalNet(net))...)
	}
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"status", "--model", "samsung-mdc", "--host", "192.168.77.5"}, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "--any-host") {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
}

func TestMissingSerialDevice(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a Windows port is a COM name")
	}
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"status", "--model", "samsung-mdc", "--serial", filepath.Join(t.TempDir(), "ttyNone")}, &out, &errb)
	if code != 1 || !strings.Contains(errb.String(), "serial port") {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
}

func TestProfileFileInvalid(t *testing.T) {
	t.Parallel()
	base, _ := profile.Builtin("samsung-mdc")
	good, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	json.Unmarshal(good, &generic)
	with2 := func(mut func(map[string]any)) []byte {
		m := map[string]any{}
		json.Unmarshal(good, &m)
		mut(m)
		b, _ := json.Marshal(m)
		return b
	}
	cases := []struct {
		name, want string
		body       []byte
	}{
		{"unknown field", "bogusField", with2(func(m map[string]any) { m["bogusField"] = 1 })},
		{"schema 2", "schema", with2(func(m map[string]any) { m["schema"] = 2 })},
		{"oversize", "larger than", append(append([]byte{}, good[:len(good)-1]...), []byte(`,"name":"`+strings.Repeat("x", profile.MaxProfileBytes)+`"}`)...)},
		{"not json", "", []byte("{")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "p.json")
			if err := os.WriteFile(path, c.body, 0o600); err != nil {
				t.Fatal(err)
			}
			h := newHarness("samsung-mdc")
			code, _, errs := h.run("status", "--profile", path, "--serial", "COM3")
			if code != 2 || !strings.Contains(errs, c.want) || !strings.Contains(errs, "--profile") {
				t.Fatalf("exit %d: %s", code, errs)
			}
			if h.opened.Load() != 0 {
				t.Fatal("the panel was opened")
			}
		})
	}
	// A good file works.
	path := filepath.Join(t.TempDir(), "p.json")
	os.WriteFile(path, good, 0o600)
	if code, _, errs := newHarness("samsung-mdc").run("status", "--profile", path, "--serial", "COM3"); code != 0 {
		t.Fatalf("a good profile file: exit %d: %s", code, errs)
	}
	if code, _, errs := newHarness("samsung-mdc").run("status", "--profile", filepath.Join(t.TempDir(), "none.json"), "--serial", "COM3"); code != 2 {
		t.Fatalf("a missing file: exit %d: %s", code, errs)
	}
}

func TestUsageRefusals(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"no command", nil, "Usage"},
		{"unknown command", []string{"explode"}, "explode"},
		{"no model", []string{"status", "--serial", "COM3"}, "--model"},
		{"both models", []string{"status", "--model", "samsung-mdc", "--profile", "x.json", "--serial", "COM3"}, "not both"},
		{"unknown model", []string{"status", "--model", "nope", "--serial", "COM3"}, "nope"},
		{"no transport", []string{"status", "--model", "samsung-mdc"}, "--serial"},
		{"both transports", []string{"status", "--model", "samsung-mdc", "--serial", "COM3", "--host", "192.168.1.5"}, "not both"},
		{"bad flag", []string{"status", "--wibble"}, "wibble"},
		{"missing word", []string{"power", "--model", "samsung-mdc", "--serial", "COM3"}, "usage: mestra-panels power"},
		{"baud on lan", []string{"status", "--model", "samsung-mdc", "--host", "192.168.1.5", "--baud", "9600"}, "--baud"},
		{"bad baud", []string{"status", "--model", "samsung-mdc", "--serial", "COM3", "--baud", "7"}, "--baud"},
		{"bad set id", []string{"status", "--model", "samsung-mdc", "--serial", "COM3", "--set-id", "9999"}, "--set-id"},
	} {
		h := newHarness("samsung-mdc")
		h.panel.Faults.Silent = true
		// The harness opener is used for the first ones; the config checks for baud and set ID are the library's, so those
		// two run the real opener.
		var code int
		var errs string
		if c.name == "bad baud" || c.name == "bad set id" {
			var out, eb bytes.Buffer
			code = run(context.Background(), c.args, &out, &eb)
			errs = eb.String()
		} else {
			code, _, errs = h.run(c.args...)
		}
		if code != 2 || !strings.Contains(errs, c.want) {
			t.Errorf("%s: exit %d: %s", c.name, code, errs)
		}
		if h.opened.Load() != 0 {
			t.Errorf("%s: the panel was opened", c.name)
		}
	}
}

func TestHelpVersionAndExamples(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	if code, out, _ := h.run("version"); code != 0 || !strings.Contains(out, version) {
		t.Fatalf("version: %d %s", code, out)
	}
	if code, out, _ := h.run("--help"); code != 0 || !strings.Contains(out, "Examples") {
		t.Fatalf("help: %d %s", code, out)
	}
	if code, _, errs := h.run("status", "-h"); code != 0 {
		t.Fatalf("status -h: %d %s", code, errs)
	}
}

// lines is a writer that hands over each line it is given.
type lines struct {
	mu  sync.Mutex
	all strings.Builder
	ch  chan string
}

func (l *lines) Write(b []byte) (int, error) {
	l.mu.Lock()
	l.all.Write(b)
	l.mu.Unlock()
	select {
	case l.ch <- string(b):
	default:
	}
	return len(b), nil
}

func TestFakeServesUntilCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &lines{ch: make(chan string, 4)}
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"fake", "--model", "samsung-mdc", "--listen", "127.0.0.1:0", "--on"}, out, &errb)
	}()
	select {
	case first := <-out.ch:
		if !strings.Contains(first, "samsung-mdc") || !strings.Contains(first, "127.0.0.1:") {
			t.Fatalf("first line: %q", first)
		}
	case code := <-done:
		t.Fatalf("fake ended with %d: %s", code, errb.String())
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d after Ctrl-C: %s", code, errb.String())
	}
}

func TestFakeRefusals(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"fake", "--model", "nope"}, {"fake", "--model", "samsung-mdc", "--set-id", "9999"},
		{"fake", "--model", "samsung-mdc", "--listen", "not an address"}, {"fake", "--model", "samsung-mdc", "--listen", "1.2.3.4:99999"},
		{"fake", "--model", "samsung-mdc", "--listen", "host.lan:1515"}} {
		var out, errb bytes.Buffer
		if code := run(context.Background(), args, &out, &errb); code != 2 {
			t.Errorf("%v: exit %d: %s", args, code, errb.String())
		}
	}
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"fake"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "--model") {
		t.Errorf("no model: exit %d: %s", code, errb.String())
	}
}

// A model that opens a session before its first command (a greeting, a password) is not something the fake plays.
func TestFakeRefusesModelsItCannotPlay(t *testing.T) {
	t.Parallel()
	for _, p := range profile.Builtins() {
		if p.Session == profile.SessionNone || p.Session == "" {
			continue
		}
		var out, errb bytes.Buffer
		code := run(context.Background(), []string{"fake", "--model", p.ID, "--listen", "127.0.0.1:0"}, &out, &errb)
		if code != 2 || !strings.Contains(errb.String(), "the fake panel can't play "+p.ID+" yet") {
			t.Errorf("%s: exit %d: %s", p.ID, code, errb.String())
		}
	}
}

func TestFirstPrivateIPv4(t *testing.T) {
	t.Parallel()
	a := func(s string) netip.Addr { return netip.MustParseAddr(s) }
	got, err := firstPrivateIPv4([]iface{
		{up: true, loopback: true, addrs: []netip.Addr{a("127.0.0.1")}},
		{up: false, addrs: []netip.Addr{a("192.168.9.9")}},
		{up: true, addrs: []netip.Addr{a("fe80::1"), a("8.8.8.8"), a("10.1.2.3"), a("192.168.1.5")}},
	})
	if err != nil || got != a("10.1.2.3") {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := firstPrivateIPv4([]iface{{up: true, addrs: []netip.Addr{a("8.8.8.8")}}}); err == nil || !strings.Contains(err.Error(), "no private") {
		t.Fatalf("%v", err)
	}
	if ip, err := ownPrivateIPv4(); err == nil && !ip.IsPrivate() { // whatever this machine has
		t.Fatalf("%v is not private", ip)
	}
}

// ---- Ctrl-C, the open context and what openPanel passes on ----

// gated is a port that refuses a write once the context its panel was opened with has ended, as a LAN port does when
// it must redial; after forwards each frame's bytes once they have gone out.
type gated struct {
	panels.Port
	open  context.Context
	after func(frame []byte)
}

func (g gated) Write(b []byte) (int, error) {
	if g.open.Err() != nil {
		return 0, panels.ErrTimeout
	}
	n, err := g.Port.Write(b)
	if g.after != nil {
		g.after(b)
	}
	return n, err
}

func TestOpenContextSurvivesCtrlC(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	prof, _ := profile.Builtin("samsung-mdc")
	powerOff, err := prof.Encode("powerOff", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var openCtx context.Context
	var out, errb bytes.Buffer
	a := &app{stdout: &out, stderr: &errb, sleep: noSleep, open: func(c context.Context, cfg panels.Config, _ string, _ bool, sleep panels.Sleeper) (panels.Driver, io.Closer, error) {
		openCtx = c
		port := gated{Port: h.panel.Port(), open: c, after: func(f []byte) {
			if bytes.Equal(f, powerOff) {
				cancel() // Ctrl-C right after the screen went dark
			}
		}}
		return panels.NewProfileDriver(port, cfg.Profile, cfg.SetID, sleep), io.NopCloser(nil), nil
	}}
	code := a.run(ctx, with(serialArgs, "test", "--power"))
	if openCtx == nil || openCtx.Err() != nil {
		t.Fatalf("the panel was opened with a context that Ctrl-C ended (%v)", openCtx)
	}
	if on, _, _, _, _ := h.panel.State(); !on {
		t.Fatalf("the screen was left dark; exit %d\n%s%s", code, out.String(), errb.String())
	}
	if code != exitInterrupted || !strings.Contains(errb.String(), "interrupted") || strings.Contains(errb.String(), "check ") {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
}

func TestInterruptedCommandExits130(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, cmd := range []string{"status", "test"} {
		var out, errb bytes.Buffer
		h := newHarness("samsung-mdc")
		a := &app{stdout: &out, stderr: &errb, sleep: noSleep, open: func(_ context.Context, cfg panels.Config, _ string, _ bool, sleep panels.Sleeper) (panels.Driver, io.Closer, error) {
			return panels.NewProfileDriver(h.panel.Port(), cfg.Profile, cfg.SetID, sleep), io.NopCloser(nil), nil
		}}
		code := a.run(ctx, with(serialArgs, cmd))
		if code != 130 || !strings.Contains(errb.String(), "interrupted") || strings.Contains(errb.String(), "check ") {
			t.Errorf("%s: exit %d: %s", cmd, code, errb.String())
		}
	}
}

// TestOpenPanelWiring replaces what openPanel calls, so it is serial.
func TestOpenPanelWiring(t *testing.T) {
	var gotDevice string
	var devCfg, lanCfg panels.Config
	var lanOpts []int // option count per call
	oldLAN, oldDev := openLAN, openDevice
	t.Cleanup(func() { openLAN, openDevice = oldLAN, oldDev })
	openDevice = func(_ context.Context, path string, cfg panels.Config, _ panels.Sleeper, _ ...panels.Option) (panels.Driver, io.Closer, error) {
		gotDevice, devCfg = path, cfg
		return nil, nil, panels.ErrPortFailed
	}
	openLAN = func(_ context.Context, cfg panels.Config, _ panels.Sleeper, opts ...panels.Option) (panels.Driver, io.Closer, error) {
		lanCfg = cfg
		lanOpts = append(lanOpts, len(opts))
		return nil, nil, panels.ErrTimeout
	}
	var out, errb bytes.Buffer
	if code := run(context.Background(), []string{"status", "--model", "samsung-mdc", "--serial", "/dev/ttyUSB7", "--baud", "19200"}, &out, &errb); code != 1 {
		t.Fatalf("serial: exit %d: %s", code, errb.String())
	}
	if gotDevice != "/dev/ttyUSB7" || devCfg.Port != "" || devCfg.Transport != "serial" || devCfg.Baud != 19200 {
		t.Fatalf("OpenDevice got %q %+v", gotDevice, devCfg)
	}
	for _, args := range [][]string{
		{"status", "--model", "samsung-mdc", "--host", "192.168.1.50:1515"},
		{"status", "--model", "samsung-mdc", "--host", "192.168.1.50:1515", "--any-host"},
	} {
		run(context.Background(), args, &out, &errb)
	}
	if lanCfg.Transport != "lan" || lanCfg.Host != "192.168.1.50:1515" || lanCfg.Port != "" {
		t.Fatalf("Open got %+v", lanCfg)
	}
	if len(lanOpts) != 2 || lanOpts[1] != lanOpts[0]+1 {
		t.Fatalf("--any-host should add exactly one option: %v", lanOpts)
	}
}

func TestStatusNamesEveryPowerState(t *testing.T) {
	t.Parallel()
	for power, want := range map[string]string{"turning_on": "turning on", "": "unknown", "unknown": "unknown"} {
		var out, errb bytes.Buffer
		a := &app{stdout: &out, stderr: &errb, sleep: noSleep, open: func(context.Context, panels.Config, string, bool, panels.Sleeper) (panels.Driver, io.Closer, error) {
			return stateDriver{power: power}, io.NopCloser(nil), nil
		}}
		if code := a.run(context.Background(), with(serialArgs, "status")); code != 0 {
			t.Fatalf("%q: exit %d: %s", power, code, errb.String())
		}
		if !strings.Contains(out.String(), "Power:      "+want+"\n") || strings.Contains(out.String(), "_") || strings.Contains(out.String(), "screen is \n") {
			t.Errorf("%q:\n%s", power, out.String())
		}
		out.Reset()
		a.run(context.Background(), with(serialArgs, "status", "--json"))
		if !strings.Contains(out.String(), `"power":"`+strings.ReplaceAll(want, " ", "_")+`"`) {
			t.Errorf("%q json: %s", power, out.String())
		}
	}
}

type stateDriver struct {
	panels.Driver
	power string
}

func (d stateDriver) Caps() panels.Caps { return panels.Caps{Query: true} }
func (d stateDriver) Query(context.Context) (panels.State, error) {
	return panels.State{Power: d.power}, nil
}

func TestDoubleDashEndsFlags(t *testing.T) {
	t.Parallel()
	h := newHarness("samsung-mdc")
	// "-1" after -- is a word, so it is refused as a level, not as a flag.
	code, _, errs := h.run("brightness", "--model", "samsung-mdc", "--serial", "COM3", "--", "-1")
	if code != 2 || !strings.Contains(errs, "0 to 100") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if code, _, errs := h.run("input", "--model", "samsung-mdc", "--serial", "COM3", "--", "hdmi2"); code != 0 {
		t.Fatalf("exit %d: %s", code, errs)
	}
}

// The note about trying the fake on this computer's address belongs to a loopback host only.
func TestLoopbackNoteOnlyForLoopback(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]bool{"127.0.0.1": true, "8.8.8.8": false} {
		var out, errb bytes.Buffer
		code := run(context.Background(), []string{"status", "--model", "samsung-mdc", "--host", host}, &out, &errb)
		if code != 2 || !strings.Contains(errb.String(), "private address") {
			t.Fatalf("%s: exit %d: %s", host, code, errb.String())
		}
		if got := strings.Contains(errb.String(), "127.0.0.1 is not accepted"); got != want {
			t.Errorf("%s: note shown = %v: %s", host, got, errb.String())
		}
	}
}

// --set-id's help does not claim a default of -1, and a bare negative number says what "--" is for.
func TestSetIDHelpAndNegativeNumbers(t *testing.T) {
	t.Parallel()
	for _, cmd := range []string{"status", "fake"} {
		var out, errb bytes.Buffer
		run(context.Background(), []string{cmd, "-h"}, &out, &errb)
		if strings.Contains(errb.String(), "default -1") || !strings.Contains(errb.String(), "-set-id") {
			t.Errorf("%s help: %s", cmd, errb.String())
		}
	}
	var out, errb bytes.Buffer
	code := run(context.Background(), []string{"brightness", "--model", "samsung-mdc", "--serial", "COM3", "-1"}, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), `"--" ends the flags`) {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
}

// The table lists the steps in the order they were sent: after the other commands, the power cycle in its real
// order (off, then on).
func TestTestTableShowsPowerCycleInSentOrder(t *testing.T) {
	t.Parallel()
	code, out, errs := newHarness("samsung-mdc").run(with(serialArgs, "test", "--power")...)
	if code != 0 {
		t.Fatalf("exit %d: %s\n%s", code, errs, out)
	}
	row := func(cmd string) int {
		for i, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, cmd+" ") {
				return i
			}
		}
		t.Fatalf("no %s row:\n%s", cmd, out)
		return -1
	}
	off, on := row("powerOff"), row("powerOn")
	if off > on {
		t.Errorf("powerOn is listed before powerOff:\n%s", out)
	}
	for _, other := range []string{"powerQuery", "inputQuery", "brightnessQuery", "volumeQuery", "muteQuery"} {
		if i := row(other); i > off {
			t.Errorf("%s is listed after the power cycle:\n%s", other, out)
		}
	}
	// Without --power nothing moves: the plan's own order.
	_, plain, _ := newHarness("samsung-mdc").run(with(serialArgs, "test")...)
	if strings.Index(plain, "powerOn") > strings.Index(plain, "powerOff") {
		t.Errorf("without --power the rows are in plan order:\n%s", plain)
	}
}

// customLANProfile writes a copy of a built-in profile under a new id, with one more input, and returns its path.
func customLANProfile(t *testing.T, mut func(map[string]any)) string {
	t.Helper()
	base, _ := profile.Builtin("samsung-mdc")
	b, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["id"] = "my-mdc"
	m["name"] = "My MDC"
	m["verified"] = false
	if mut != nil {
		mut(m)
	}
	b, _ = json.Marshal(m)
	path := filepath.Join(t.TempDir(), "my.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFakePlaysAProfileFile(t *testing.T) {
	t.Parallel()
	path := customLANProfile(t, nil)
	prof, err := readProfile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &lines{ch: make(chan string, 8)}
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"fake", "--profile", path, "--listen", "127.0.0.1:0", "--on"}, out, &errb)
	}()
	var addr string
	select {
	case first := <-out.ch:
		if !strings.Contains(first, "my-mdc") || !strings.Contains(first, "127.0.0.1:") {
			t.Fatalf("first line: %q", first)
		}
		addr = strings.TrimSpace(first[strings.LastIndex(first, " on ")+len(" on "):])
	case code := <-done:
		t.Fatalf("fake ended with %d: %s", code, errb.String())
	}
	frame, err := prof.Encode("powerQuery", prof.SetID.Min, 0)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(frame); err != nil {
		t.Fatal(err)
	}
	select {
	case line := <-out.ch:
		if !strings.Contains(line, "power=true") {
			t.Fatalf("frame line: %q", line)
		}
	case code := <-done:
		t.Fatalf("fake ended with %d: %s", code, errb.String())
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d after Ctrl-C: %s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "--profile "+path) {
		t.Errorf("hint does not name the profile: %s", errb.String())
	}
}

func TestFakeProfileRefusals(t *testing.T) {
	t.Parallel()
	good := customLANProfile(t, nil)
	bad := filepath.Join(t.TempDir(), "bad.json")
	os.WriteFile(bad, []byte("{"), 0o600)
	serial := customLANProfile(t, func(m map[string]any) { delete(m["transport"].(map[string]any), "lan") })
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"both", []string{"fake", "--model", "samsung-mdc", "--profile", good}, "not both"},
		{"neither", []string{"fake"}, "--profile"},
		{"bad file", []string{"fake", "--profile", bad}, "--profile"},
		{"missing file", []string{"fake", "--profile", filepath.Join(t.TempDir(), "none.json")}, "--profile"},
		{"serial only", []string{"fake", "--profile", serial, "--listen", "127.0.0.1:0"}, "no network control"},
		{"set id", []string{"fake", "--profile", good, "--set-id", "9999", "--listen", "127.0.0.1:0"}, "--set-id"},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		if code := run(context.Background(), c.args, &out, &errb); code != 2 || !strings.Contains(errb.String(), c.want) {
			t.Errorf("%s: exit %d: %s", c.name, code, errb.String())
		}
	}
}
