# Mestra Panels

Mestra Panels switches display panels on and off, picks their input and sets backlight, volume and mute, over RS-232 or the local network. It speaks the control protocols of Samsung, LG, NEC, Philips, Sony, Panasonic and PJLink projectors and displays. Each protocol is a small JSON file (a "profile"), so adding a panel does not need new code. It is a Go library and a command line tool, and runs on macOS, Linux and Windows.

## Install

With Go:

```
go install withmestra.com/panels/cmd/mestra-panels@latest
```

Or download a binary for your system from the [releases page](../../releases). Each release has zips for macOS (Apple silicon and Intel), Linux (amd64 and arm64) and Windows (amd64), and a `SHA256SUMS` file to check them against.

macOS blocks a downloaded binary that is not notarised. Either build it with `go install` as above, or clear the quarantine mark once after unzipping: `xattr -d com.apple.quarantine mestra-panels`.

## Quick start

You need a USB to RS-232 adapter and a null-modem or straight cable, as the panel's manual says.

1. See the models it knows:

   ```
   mestra-panels list
   ```

2. Find the adapter. On a Mac it shows up as `/dev/cu.usbserial-XXXX`:

   ```
   ls /dev/cu.usbserial-*
   ```

   On Linux it is usually `/dev/ttyUSB0`. On Windows it is `COM3` or similar.

3. Ask the panel how it is:

   ```
   mestra-panels status --model lg --serial /dev/cu.usbserial-XXXX
   ```

4. Then try a command:

   ```
   mestra-panels power off --model lg --serial /dev/cu.usbserial-XXXX
   mestra-panels input hdmi1 --model lg --serial /dev/cu.usbserial-XXXX
   mestra-panels brightness 60 --model lg --serial /dev/cu.usbserial-XXXX
   ```

5. To see every command of a model work, or find which one the panel does not like, run the test. It sends each command once and shows the bytes it sent and the panel's answer:

   ```
   mestra-panels test --model lg --serial /dev/cu.usbserial-XXXX
   ```

   Add `--power` to also switch the screen off and on again. It ends on.

For a panel on the network, use `--host` with its IP address in place of `--serial`:

```
mestra-panels status --model samsung-mdc --host 192.168.1.50
```

The port is the model's own and does not need to be given. If your panel has a set ID other than the model's lowest, add `--set-id`. The speed is the model's first unless you give `--baud`. Add `--json` to any command for machine-readable output.

### Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Done. |
| 1 | The panel failed: no reply, a refusal, or the port would not open. |
| 2 | The command line or the profile was refused. Nothing was sent. |
| 130 | Interrupted with Ctrl-C. During `test --power`, the screen is turned back on before the tool exits. |

### Try it without a panel

`fake` plays a panel on your network, so you can see how the tool behaves. In one terminal:

```
mestra-panels fake --model samsung-mdc --on
```

It listens on this computer's first private IPv4 address, on the model's own port, and prints a command to try, for example:

```
Playing a fake panel. Ctrl-C to stop. Try: mestra-panels status --model samsung-mdc --host 192.168.1.106:1515 --any-host
```

Run that command in another terminal. It needs `--any-host` because the fake panel is this computer, which the tool refuses to control otherwise. `127.0.0.1` is always refused. To listen on a specific address, give `--listen <ip:port>`.

The fake panel answers anyone on that network, so stop it with Ctrl-C when you are done. It cannot play `panasonic-lan` or `pjlink` yet, and says so.

To play a profile of your own (one with extra inputs, say) instead of a built-in, give `--profile <file.json>` in place of `--model`. The profile must have network control and no session of its own, and the fake takes its set ID range and port from it.

## Tested models

A profile is marked verified only when someone has run it against a real panel. The built-in profiles come from the makers' published protocol documents. Where a command was not in the document, it is left out rather than guessed.

| Brand | Profile id | Transports it supports | Result |
| --- | --- | --- | --- |
| Samsung | `samsung-mdc` | serial, network | passed on a real panel |
| LG | `lg` | serial, network | passed on a real panel |
| NEC | `nec` | serial, network | passed on a real panel |
| Philips | `philips-sicp` | serial, network | passed on a real panel |
| Sony | `sony` | network | passed on a real panel |
| Panasonic (serial) | `panasonic` | serial | passed on a real panel |
| Panasonic (network) | `panasonic-lan` | network | passed on a real panel |
| PJLink class 1 | `pjlink` | network | passed on a real panel |

Other models of the same brand often work, but not all do: panels differ in input codes, volume ranges and network settings. Run `mestra-panels test` on yours and read what comes back. The `source` field of each profile, in [profile/builtin](profile/builtin), names the document it came from. We didn't record the model numbers of the panels we tested on; if you run a profile on your own panel, open an issue with the model and what `mestra-panels test` showed, and we'll add it here.

Some panels need a setting changed before they answer. For example, the Panasonic network profile needs "LAN control Protocol 2" with no administrator password, and some Panasonic serial models need ECO mode set to Normal so they answer power on. Panels that ask for a network password (PJLink, Panasonic protected mode) are not supported: the command stops with "the panel asks for a network password, which this tool does not send", and the `test` command shows the step as `auth_required`. In Go the error is `panels.ErrAuthRequired`.

## Use it as a library

```go
package main

import (
	"context"
	"log"

	"withmestra.com/panels"
	"withmestra.com/panels/profile"
)

func main() {
	ctx := context.Background()

	prof, ok := profile.Builtin("samsung-mdc")
	if !ok {
		log.Fatal("no such profile")
	}
	cfg := panels.Config{
		Transport: "lan",
		Host:      "192.168.1.50:1515", // a private address on your own network
		SetID:     prof.SetID.Min,
		Profile:   prof,
	}
	panel, conn, err := panels.Open(ctx, cfg, panels.RealSleeper)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	if err := panel.SetPower(ctx, true); err != nil {
		log.Fatal(err)
	}
	state, err := panel.Query(ctx)
	if err != nil {
		log.Fatal(err)
	}
	log.Println("power:", state.Power)
}
```

For a serial port, set `Transport: "serial"`, `Baud` to one of the profile's speeds, and open it with `panels.OpenDevice(ctx, "/dev/ttyUSB0", cfg, panels.RealSleeper)`. `panels.Open` itself opens only `COM1` to `COM256` by number, so a config read from a file can never name a path. A program that cannot let the library read the system's network (an Android app, for example) passes it with `panels.WithLocalNet` (`panels.SystemLocalNet` is the library's own reader of the machine's subnets, addresses and default gateways, for a program that wants to ask the same question), and on Linux `panels.WithSerialState` keeps USB adapters' COM numbers across restarts. The package `paneltest` runs the same test as `mestra-panels test`, and `fakepanel` is the fake panel.

## Write your own profile

A profile is a JSON file. [SPEC.md](SPEC.md) describes every field, with the Samsung profile as a worked example. Check it and try it with:

```
mestra-panels test --profile my-panel.json --serial /dev/ttyUSB0
```

`--profile` works with every command, not only `test`. A profile that breaks a rule is refused with a message that names the field.

## Safety

This tool sends commands to real equipment, so it is careful about what it will touch.

- **Network panels must be local.** A panel address must be a literal private IP address (for example `192.168.x.x`, `10.x.x.x`), never a name, and never a public, loopback or link-local address. This holds even with `--any-host`. By default the address must also be on one of this computer's own networks, and may not be this computer, its gateway or a network or broadcast address.
- **`--any-host`** drops only that second rule (own subnet and gateway). Use it when the panel is on a network this computer reaches through a router, or to try the fake panel. The address must still be private.
- **Only panel ports.** The network port comes from the profile and must be one the panel makers document (1515, 9761, 7142, 5000, 20060, 1024, 4352). A program using the library can approve more; the command line cannot.
- **Reads are bounded.** Every reply is read a byte at a time up to a fixed size and a fixed time. A panel that sends too much, or nothing, cannot make the tool wait or grow without limit.
- **Profiles are data.** A profile cannot run code, open files or reach any address of its own. Its size, templates and timing are all limited.
- **No passwords.** The tool never sends or stores a network password.

To report a security problem, see [SECURITY.md](SECURITY.md).

## Mestra

[Mestra](https://withmestra.com) runs this for whole fleets of screens.

## Licence

Apache License 2.0. See [LICENSE](LICENSE).
