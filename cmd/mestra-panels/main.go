// SPDX-License-Identifier: Apache-2.0

// Command mestra-panels controls a display panel (Samsung MDC, LG, Sony, NEC, Panasonic, Philips, PJLink) over
// RS-232 or the network, and can play a panel for trying it out.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"withmestra.com/panels"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// Exit codes.
const (
	exitOK    = 0
	exitPanel = 1 // the panel failed: no reply, a refusal, a port that would not open
	exitUsage = 2 // the command line or the profile was refused; nothing was sent

	exitInterrupted = 130 // Ctrl-C ended the command
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// openFunc connects to the panel cfg names; a test replaces it to reach a fake panel on loopback.
type openFunc func(ctx context.Context, cfg panels.Config, device string, anyHost bool, sleep panels.Sleeper) (panels.Driver, io.Closer, error)

// app is what a command needs from outside: where output goes, how to open the panel and how to wait.
type app struct {
	stdout, stderr io.Writer
	open           openFunc
	sleep          panels.Sleeper
	transport      string // "serial" or "lan" once a command has resolved its flags, for the hint
	host           string // the panel's address ("ip:port") when it is on the network, for the message
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return (&app{stdout: stdout, stderr: stderr, open: openPanel, sleep: panels.RealSleeper}).run(ctx, args)
}

// usageError is a refusal of the command line or the profile: exit 2.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return usageError{fmt.Sprintf(format, a...)} }

const usageText = `mestra-panels controls a display panel over RS-232 or the network.

Usage:
  mestra-panels <command> [flags]

Commands:
  list                      show the built-in panel models
  status                    read power, input, brightness, volume and mute
  power on|off              switch the screen on or off
  input <name>              pick an input (hdmi1, dp1, ...; see "list" for a model's inputs)
  brightness <0-100>        set the backlight
  volume <0-100>            set the volume
  mute on|off               mute or unmute
  test                      send each command of the model once and show what the panel answered
  fake                      play a panel on the network, to try this tool without one
  version                   print the version

Reaching the panel (every command except list, fake and version):
  --model <id>              a built-in model (see "list"), or
  --profile <file.json>     a profile of your own
  --serial <device>         the serial port: COM3 on Windows, /dev/ttyUSB0 on Linux, /dev/cu.usbserial-... on macOS
  --host <ip[:port]>        the panel's address on your network (a private IP address; the port is the model's own)
  --baud <n>                serial speed (default: the model's first)
  --set-id <n>              the panel's set ID (default: the model's lowest)
  --any-host                skip the check that the panel is on this computer's own network
  --json                    print JSON instead of text

Examples:
  mestra-panels status --model samsung-mdc --serial COM3
  mestra-panels power off --model lg --host 192.168.1.50
  mestra-panels test --model samsung-mdc --serial /dev/ttyUSB0
  mestra-panels fake --model samsung-mdc --on        # plays a panel; prints the status command to try in another terminal
  mestra-panels fake --profile my-panel.json         # plays a profile of your own (network, no session)

Exit codes:
  0    done
  1    the panel failed: no reply, a refusal, or the port would not open
  2    the command line or the profile was refused; nothing was sent
  130  interrupted with Ctrl-C (during "test --power" the screen is turned back on first)

fake listens on this computer's first private IPv4 address and the model's (or profile's) own port (or --listen <ip:port>),
and answers anyone on that network. It plays --model <id> or --profile <file.json>, not both; it cannot play panasonic-lan,
pjlink or a profile with a session yet.
`

func (a *app) run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.stderr, usageText)
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "-h", "--help", "-help", "help":
		fmt.Fprint(a.stdout, usageText)
		return exitOK
	case "version", "--version":
		fmt.Fprintln(a.stdout, "mestra-panels", version)
		return exitOK
	case "list":
		err = a.list(rest)
	case "status":
		err = a.status(ctx, rest)
	case "power":
		err = a.power(ctx, rest)
	case "input":
		err = a.input(ctx, rest)
	case "brightness":
		err = a.level(ctx, "brightness", rest)
	case "volume":
		err = a.level(ctx, "volume", rest)
	case "mute":
		err = a.mute(ctx, rest)
	case "test":
		err = a.test(ctx, rest)
	case "fake":
		err = a.fake(ctx, rest)
	default:
		fmt.Fprintf(a.stderr, "mestra-panels: unknown command %q\n\n%s", cmd, usageText)
		return exitUsage
	}
	return a.finish(err)
}

// errHelp ends a command whose -h was asked for: exit 0, nothing more to print.
var errHelp = flag.ErrHelp

// errReported is a failure the command has already explained: exit 1, nothing more to print.
var errReported = errors.New("reported")

// finish prints err for a person and picks the exit code.
func (a *app) finish(err error) int {
	switch {
	case errors.Is(err, errReported):
		return exitPanel
	case err == nil, errors.Is(err, errHelp):
		return exitOK
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(a.stderr, "mestra-panels: interrupted")
		return exitInterrupted
	case errors.As(err, new(usageError)):
		fmt.Fprintf(a.stderr, "mestra-panels: %s\n", err)
		return exitUsage
	}
	code := exitPanel
	if errors.Is(err, panels.ErrBadConfig) || errors.Is(err, panels.ErrNotLocal) || errors.Is(err, panels.ErrUnsupported) {
		code = exitUsage
	}
	fmt.Fprintf(a.stderr, "mestra-panels: %s\n", plain(err, a.host))
	if h := hint(err, a.transport); h != "" {
		fmt.Fprintf(a.stderr, "  %s\n", h)
	}
	return code
}

// parse reads flags that may come before or after the positional words ("power on --model x" and
// "power --model x on" both work) and returns the words.
func parse(fs *flag.FlagSet, args []string, stderr io.Writer) ([]string, error) {
	fs.SetOutput(stderr)
	var words, tail []string
	if i := slices.Index(args, "--"); i >= 0 { // after "--" everything is a word, never a flag
		args, tail = args[:i], args[i+1:]
	}
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			if n, ok := strings.CutPrefix(err.Error(), "flag provided but not defined: -"); ok {
				if _, e := strconv.Atoi(n); e == nil {
					return nil, usagef("-%s is read as a flag, not a word; \"--\" ends the flags, so put it before a word that starts with \"-\" (levels are 0 to 100, so a negative one is refused either way)", n)
				}
			}
			return nil, usageError{err.Error()}
		}
		if fs.NArg() == 0 {
			return append(words, tail...), nil
		}
		words = append(words, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// plain turns a panel error into a sentence for the person at the keyboard.
func plain(err error, host string) string {
	switch {
	case errors.Is(err, panels.ErrNotLocal):
		return "the panel's address is not on this computer's network (or it is this computer or its gateway). " +
			"If the address is right, add --any-host to skip that check."
	case errors.Is(err, panels.ErrBadConfig):
		return configMessage(err, host)
	case errors.Is(err, panels.ErrTimeout):
		return "no reply from the panel"
	case errors.Is(err, panels.ErrNAK):
		return "the panel refused the command (it answered with a refusal)"
	case errors.Is(err, panels.ErrPortFailed):
		return "could not open the serial port: " + strings.TrimPrefix(err.Error(), panels.ErrPortFailed.Error()+": ")
	case errors.Is(err, panels.ErrAuthRequired):
		return "the panel asks for a network password, which this tool does not send; turn the password off on the panel"
	case errors.Is(err, panels.ErrBadReply):
		return "the panel answered, but the reply does not fit the model; run \"test\" to see the raw bytes"
	case errors.Is(err, panels.ErrAutoLamp):
		return "the backlight is under the panel's automatic control (auto lamp); turn that off on the panel first"
	case errors.Is(err, panels.ErrUnsupported):
		return "this model cannot do that"
	}
	return err.Error()
}

// configMessage names the flag behind a refused config.
func configMessage(err error, host string) string {
	msg := strings.TrimPrefix(err.Error(), panels.ErrBadConfig.Error())
	msg = strings.TrimPrefix(msg, ": ")
	field, why, ok := strings.Cut(msg, ": ")
	if !ok {
		return "the panel's settings were refused"
	}
	flags := map[string]string{
		"host": "--host", "baud": "--baud", "setId": "--set-id", "port": "--serial",
		"profile": "--model/--profile", "transport": "--serial/--host",
	}
	if f, known := flags[field]; known {
		field = f
	}
	if ap, perr := netip.ParseAddrPort(host); perr == nil && ap.Addr().IsLoopback() && strings.Contains(why, "private address") {
		why += " (127.0.0.1 is not accepted either: to try the fake, use this computer's own network address)"
	}
	return field + ": " + why
}

// hint is what to try next when the panel did not answer.
func hint(err error, transport string) string {
	if !errors.Is(err, panels.ErrTimeout) {
		return ""
	}
	return silentHint(transport)
}

func silentHint(transport string) string {
	if transport == "lan" {
		return "Nothing came back: check the address, port and set ID, and that the panel's network control is switched on."
	}
	return "Nothing came back: check baud, set ID and cable (a null-modem or straight cable as the panel's manual says), and that RS-232 control is enabled."
}
