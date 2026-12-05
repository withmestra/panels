# Panel profile format, schema 1

A profile is a JSON file that describes how to talk to one kind of display panel: how to reach it, what bytes to send, and how to read what comes back. It is data only. There is no script, regular expression, shell command or file path in it. Everything that could be open-ended (checksums, number encodings, sessions) is a fixed list in the Go code, and a profile picks from the list by name.

The Go package `withmestra.com/panels/profile` reads and checks profiles. This document is written from that package. If the two ever disagree, the package is right and this document has a bug.

**Compatibility promise.** A profile with `"schema": 1` that loads today loads in every later version of this library. New versions may add new optional fields, checksum types, encodings, sessions and commands. They will not remove or change the meaning of anything here.

A profile that fails a check is refused with an error that names the field, for example `bad panel profile: timing.tries: must be 1..5`. The error never repeats the text you wrote.

## Limits

These are fixed security limits, not tuning knobs.

| Limit | Value |
| --- | --- |
| Profile size (JSON, as you write it) | 32768 bytes (`MaxProfileBytes`) |
| Profile size where a profile is read back from storage or sent | 200704 bytes (`MaxWireProfileBytes`) |
| Inputs | 32 (`MaxInputs`) |
| Tokens in one template | 96 (`MaxTemplateTokens`) |
| Bytes in one frame you send | 256 (`MaxFrameBytes`) |
| `reply.maxBytes` | 1 to 256 (`MaxReplyBytes`) |
| `ok`, `nak` and `read` templates per command, and `nak` templates at profile level | 8 (`MaxMatchers`) |
| `{v}` captures per reply template | 1 (`MaxCaptures`) |
| Entries in one map (`map`, `values`, `inputsRead`, `setId.wire`) | 64 (`MaxMapEntries`) |
| `ignore` templates | 4 (`MaxIgnore`) |
| Unsolicited frames skipped in one exchange | 4 (`MaxIgnoredFrames`) |
| `timing.replyMs` | 100 to 5000 (`MinReplyMs`, `MaxReplyMs`) |
| `timing.tries` | 1 to 5 (`MinTries`, `MaxTries`) |
| `timing.gapMs` | 0 to 10000 (`MinGapMs`, `MaxGapMs`) |
| `timing.settleS` | 10 to 600 (`MinSettleS`, `MaxSettleS`) |
| `name` | 1 to 80 printable characters (`MaxNameRunes`) |
| `source` | 0 to 200 printable characters (`MaxSourceRunes`) |
| Window position | 0 to 16384 (`MaxWindowSide`) |
| Window width and height | 16 to 16384 (`MinWindowSide`, `MaxWindowSide`) |

Unknown fields are refused anywhere in a profile.

## Names

A profile `id`, an input name and a `commands` key follow different rules, so keep them apart.

- `id` and input names match `^[a-z0-9][a-z0-9-]{0,47}$`: lower case letters, digits and hyphens, at most 48 characters, starting with a letter or digit.
- Map keys (`inputsRead`, `map`, `setId.wire`) are whole numbers from 0 to 65535 written in plain decimal. `"7"` is fine. `"07"` and `"+7"` are not.

## Top-level fields

"Required" below is for a profile that drives a panel. A window-only profile (see the end) needs only `schema`, `id` and `name`.

| Field | Type | Required | Meaning |
| --- | --- | --- | --- |
| `schema` | number | yes | Must be `1`. |
| `id` | string | yes | The profile's id. See Names. |
| `name` | string | yes | A label for people, up to 80 printable characters. |
| `verified` | boolean | no (false) | `true` only if someone has run the profile against a real panel. It changes nothing at run time. |
| `source` | string | no (empty) | The document the bytes came from, and what it was tested on. Up to 200 printable characters. |
| `transport` | object | yes | How the panel is reached. See Transport. |
| `session` | string | yes | `none`, `pjlink` or `ntcontrol`. See Sessions. |
| `setId` | object | yes | The range of set IDs and how one goes on the wire. See Set ID. |
| `checksum` | object | yes | See Checksums. |
| `reply` | object | yes | Where a reply ends. See Replies. |
| `nak` | array of strings | no | Reply templates that mean "refused", tried for every command. Up to 8. |
| `ignore` | array of strings | no | Frames to skip while waiting for an answer. Up to 4. See Ignore templates. |
| `inputs` | object | no | Input name to the number the panel uses for it. Up to 32. |
| `inputsRead` | object | no | Extra numbers the panel may report, mapped to input names. |
| `internalMedia` | array of strings | no | Names of inputs that play from the panel's own storage rather than a cable. |
| `commands` | object | yes | The commands. See Commands. |
| `timing` | object | yes | See Timing. |
| `control` | string | no | Empty, or `none`. See Window-only profiles. |
| `window` | object | no | See Window-only profiles. |

`inputs` rules: every code is 0 to 65535 and each code is used once. Every name in `inputsRead` values and in `internalMedia` must be a name in `inputs`, and `internalMedia` names are not repeated. A profile with an `input` command needs at least one input.

## Transport

At least one of `serial` and `lan` is needed. Give both if the panel can be reached either way.

`transport.serial`:

| Field | Type | Meaning |
| --- | --- | --- |
| `bauds` | array of numbers | 1 to 8 speeds the panel may use, each one of 1200, 2400, 4800, 9600, 19200, 38400, 57600, 115200, none repeated. The first is the default. |
| `dataBits` | number | 7 or 8. |
| `parity` | string | `none`, `even` or `odd`. |
| `stopBits` | number | 1 or 2. |

`transport.lan`:

| Field | Type | Meaning |
| --- | --- | --- |
| `port` | number | The panel's TCP control port, 1 to 65535. |
| `reconnectPerCommand` | boolean | Open a new connection for every command and every retry. For panels that close the connection after each answer. Default false: one connection serves a whole run. |

Naming a port in a profile is not enough to use it. The library only dials TCP ports from a fixed list that panel makers document: 1515, 9761, 7142, 5000, 20060, 1024 and 4352. A program using the library may approve more ports with `panels.WithExtraPorts` (at most 16). The `mestra-panels` command does not.

## Sessions

`session` says what happens when a new network connection opens.

- `none`: nothing. The first command goes straight out. Works with serial and with LAN.
- `pjlink`: the panel sends `PJLINK 0` first. That is read and the connection goes on. `PJLINK 1 <seed>` means the panel wants a password. The library does not send passwords, so the command fails with `panels.ErrAuthRequired` (the `mestra-panels` command says the panel asks for a network password, and a `test` step is `auth_required`).
- `ntcontrol`: the same, with the word `NTCONTROL` (Panasonic's LAN protocol).

`pjlink` and `ntcontrol` need a `lan` transport and no `serial` transport. The greeting is read on every new connection, including each reconnect.

## Set ID

Many panels share one serial line and answer only to their own set ID. `setId`:

| Field | Type | Meaning |
| --- | --- | --- |
| `min`, `max` | numbers | The range of IDs a person may choose, `0 <= min <= max`, and `max` must fit `enc`. |
| `enc` | string | How the ID is written into a frame. See Encodings. |
| `wire` | object | Optional. Set IDs that go on the wire as a different number. Keys are IDs in range, values fit `enc`. Up to 64 entries. |
| `offset` | number | Optional. Added to every ID before it goes on the wire. |

Use `wire` or `offset`, not both. With `offset`, every ID plus the offset must fit `enc`. The wire ID is what `{id}` writes, and what `{id}` must equal in a reply.

Example: the Samsung profile sends set ID 0 as 255 (`"wire": {"0": 255}`). The NEC profile sends set ID `n` as `n + 64` (`"offset": 64`).

## Encodings

An encoding says how a number becomes bytes. The set is closed. The table gives the largest value each can carry.

| Name | Written as | Bytes | Largest value |
| --- | --- | --- | --- |
| `u8` | one byte | 1 | 255 |
| `u16be` | two bytes, big-endian | 2 | 65535 |
| `hex2` | two ASCII hex digits, lower case | 2 | 255 |
| `HEX2` | two ASCII hex digits, upper case | 2 | 255 |
| `hex4` | four ASCII hex digits, lower case | 4 | 65535 |
| `HEX4` | four ASCII hex digits, upper case | 4 | 65535 |
| `dec` | ASCII decimal, no padding | 1 to 5 | 65535 |
| `dec2` | two ASCII decimal digits, zero-padded | 2 | 99 |
| `dec3` | three ASCII decimal digits, zero-padded | 3 | 999 |

When reading a reply, hex digits are accepted in either case. `dec` reads as many digits as there are, up to five.

## Checksums

`checksum.type` is one of:

- `none`: no checksum. `from` and `to` must be left out (or 0), and no template may hold `{chk}`.
- `sum8`: the sum of the covered bytes, modulo 256.
- `xor8`: the exclusive-or of the covered bytes.

`from` is a byte offset from the start of the frame, where 0 is the first byte. `to` is the offset of the last covered byte, counted from the start, or negative to count back from the checksum byte: `-1` is the byte just before it. Both ends are included. `from` is 0 or more and less than 256, and `to` is between -255 and 255.

With a checksum type other than `none`, every send template holds exactly one `{chk}`. The covered range must fall inside the frame for every value the frame can take. Reply templates hold at most one `{chk}`, and if they do, it is checked.

Example: Samsung uses `"type": "sum8", "from": 1, "to": -1`. The header byte `AA` at offset 0 is left out and everything up to the byte before `{chk}` is summed.

## Templates

Frames and replies are written as templates: a list of tokens separated by spaces. There is no regular expression, repetition or choice. A reply is matched token by token and the match has no backtracking. Every token has a fixed width, except a `dec` value.

| Token | Meaning |
| --- | --- |
| `AA` | One literal byte, two hex digits (either case). |
| `'text'` | Literal ASCII, characters 0x20 to 0x7E. The escapes `\r` and `\n` are the only escapes. Cannot be empty. A quoted token may hold spaces. |
| `..` | Any one byte. Replies only. |
| `{id}` | The set ID as it goes on the wire, in `setId.enc`. |
| `{v:ENC}` | The command's value in encoding `ENC`. In a reply it captures a value. |
| `{chk}` | The checksum byte. |

A template has at most 96 tokens and cannot be empty. A frame you send is at most 256 bytes, counting the longest the value can make it. A reply template cannot be longer than `reply.maxBytes`.

A token must be followed by a space or the end of the template. `'A'11` is an error; `'A' 11` is right.

## Replies

`reply` tells the engine when it has read a whole reply:

| Field | Meaning |
| --- | --- |
| `maxBytes` | 1 to 256. The most bytes read for one reply. A reply that is not complete by then fails with a bad reply. |
| `end.kind` | One of the four rules below. |

The four rules:

- `lengthByte` with `at` and `plus`: total length is the byte at offset `at`, plus `plus`. `at` is 0 or more and less than `maxBytes`, `plus` is 0 to `maxBytes`.
- `hexLength` with `at` and `plus`: total length is the two ASCII hex digits at `at` and `at+1`, read as a number, plus `plus`. Used by NEC. Not hex digits means junk, and the read stops at once.
- `terminator` with `bytes`: the reply ends with 1 to 4 bytes written as hex, for example `"0D"` or `"0D 0A"`.
- `fixed` with `length`: exactly this many bytes, 1 to `maxBytes`.

Each rule takes only its own fields. The engine reads one byte at a time, so it never reads into the next frame. Reading is always bounded by `maxBytes` and by `timing.replyMs`. A profile with `ignore` templates may read up to five frames' worth, one answer and up to four skipped frames.

If the first byte of a reply cannot begin any of the profile's reply templates, the reply counts as complete at once and fails to match. Junk fails fast instead of waiting for the timeout.

## Commands

`commands` is an object. The only keys allowed are:

`powerOn`, `powerOff`, `powerQuery`, `input`, `inputQuery`, `brightness`, `brightnessQuery`, `volume`, `volumeQuery`, `mute`, `muteQuery`.

`powerOn`, `powerOff` and `powerQuery` are required. The rest are optional. A command the profile leaves out is reported as not supported.

Each command is an object:

| Field | Type | Used by | Meaning |
| --- | --- | --- | --- |
| `send` | string | all | The frame to send. A template with no `..`. |
| `ok` | array of strings | set commands | Replies that mean "done". At least one. |
| `nak` | array of strings | any | This command's refusals. Tried before the profile-level `nak`. |
| `read` | string | queries | The reply, with exactly one `{v}` capture. |
| `map` | object | queries | Captured number to a special state. |
| `values` | object | `mute` | Wire numbers for `on` (muted) and `off`. |
| `scale` | array of two numbers | `brightness`, `volume` | The panel's range, `[lo, hi]`. |

Rules:

- A set command (`powerOn`, `powerOff`, `input`, `brightness`, `volume`, `mute`) has `ok` and no `read`.
- A query (`powerQuery`, `inputQuery`, `brightnessQuery`, `volumeQuery`, `muteQuery`) has `read` and no `ok`.
- `ok`, `nak` and `read` together are at most 8 templates for one command.
- `input`, `brightness`, `volume` and `mute` have exactly one `{v}` in `send`. The other commands have none.
- Every value the command can send must fit its `{v}` encoding: every input code, the top of `scale`, both mute values.

### Values and scales

- `brightness` and `volume` take a level from 0 to 100. `scale` maps it onto the panel's own range, rounding half up. The default is `[0, 100]`. A scale is `[lo, hi]` with `0 <= lo < hi <= 65535`. A query reading a number outside `[lo, hi]` fails to match unless `map` names it.
- `mute` takes 1 (muted) or 0. `values` gives the wire numbers: `{"on": 1, "off": 0}`. It must hold exactly `on` and `off`, different from each other. Without `values`, muted is 1 and unmuted is 0. A `muteQuery` that reads a number matching neither fails to match unless `map` names it.
- `input` takes a code from `inputs`. The command line and library take the name.

### Maps

`map` turns a captured number into a state. Keys are numbers in plain decimal. The states are a closed list, so a profile cannot put free text into a report:

| Command | States |
| --- | --- |
| `powerQuery` | `on`, `off`, `turning_on` |
| `brightnessQuery` | `auto` |
| `volumeQuery` | `unavailable` |
| `muteQuery` | `on`, `off`, `unavailable` |

`inputQuery` takes no `map`. It uses `inputsRead` first, then the code's name in `inputs`, then `unknown`. A `powerQuery` number with no `map` entry reads as `unknown`.

`turning_on` means the panel is starting up. The caller should wait and ask again.

### Matching a reply

A reply must match one template exactly, with the set ID and checksum right, in this order: the command's `read`, the command's `ok`, the command's `nak`, then the profile's `nak`. Anything else is a bad reply. A refusal is retried like a timeout (see Timing).

## Ignore templates

Some panels send unsolicited frames, such as a notice that the power state changed, between a request and its answer. `ignore` lists templates for those frames.

When a frame matches one of the command's own templates it is the answer, whatever `ignore` says. When it matches none of them and matches an `ignore` template, it is skipped and the read goes on for the real answer. At most 4 frames are skipped in one exchange. The next one counts as the reply, and fails to match if it is not one.

An ignore template takes no `{v}`. It is also refused if some byte string could match both it and one of the profile's own reply templates, so a quick wrong answer from the panel is never swallowed as unsolicited. Checking that is exact for this template language, and bounded in work (`MaxOverlapSteps`, 16777216 steps). A profile whose check would need more is refused as too complex.

## Timing

All four fields are required.

| Field | Range | Meaning |
| --- | --- | --- |
| `replyMs` | 100 to 5000 | How long to wait for a reply, in milliseconds. |
| `tries` | 1 to 5 | How many times a command is sent. |
| `gapMs` | 0 to 10000 | The wait between tries, in milliseconds. |
| `settleS` | 10 to 600 | How long a panel may take to switch on or off, in seconds. The panel test waits this long for power to change. |

A command is sent again only after a refusal or a timeout. A reply that matches nothing (a bad reply) ends the command at once, without another try. When every try fails, the last error is reported. Some panels answer "not ready" for a few seconds after a power or input change. A longer `gapMs` and more `tries` cover that.

## Window-only profiles

A profile with `"control": "none"` drives no panel. It exists to record where a picture sits on a screen the library does not control. It has no transport, session, commands or other panel settings. Only `schema`, `id`, `name`, `source`, `control` and `window` may be set, and `verified` must be false. The engine refuses to open one.

`window` (allowed with or without `control`) is `{x, y, w, h, rotation}` in pixels. `x` and `y` are 0 to 16384, `w` and `h` are 16 to 16384, and `rotation` is 0, 90, 180 or 270. The engine ignores it.

## Worked example: Samsung MDC

Samsung's MDC protocol frames look like `AA cmd id len data checksum`. This is the shape of the built-in `samsung-mdc` profile, cut down to power and input. The full file is [profile/builtin/samsung-mdc.json](profile/builtin/samsung-mdc.json).

```json
{
  "schema": 1,
  "id": "samsung-mdc",
  "name": "Samsung MDC",
  "verified": true,
  "source": "Samsung Multiple Display Control Protocol v2.0",
  "transport": {
    "serial": { "bauds": [9600, 19200, 38400, 115200], "dataBits": 8, "parity": "none", "stopBits": 1 },
    "lan": { "port": 1515 }
  },
  "session": "none",
  "setId": { "min": 0, "max": 253, "wire": { "0": 255 }, "enc": "u8" },
  "checksum": { "type": "sum8", "from": 1, "to": -1 },
  "reply": { "end": { "kind": "lengthByte", "at": 3, "plus": 5 }, "maxBytes": 256 },
  "inputs": { "hdmi1": 33, "hdmi2": 35 },
  "inputsRead": { "34": "hdmi1", "36": "hdmi2" },
  "commands": {
    "powerOn": {
      "send": "AA 11 {id} 01 01 {chk}",
      "ok": ["AA FF {id} 03 'A' 11 .. {chk}"],
      "nak": ["AA FF {id} 03 'N' 11 .. {chk}"]
    },
    "powerOff": {
      "send": "AA 11 {id} 01 00 {chk}",
      "ok": ["AA FF {id} 03 'A' 11 .. {chk}"],
      "nak": ["AA FF {id} 03 'N' 11 .. {chk}"]
    },
    "powerQuery": {
      "send": "AA 11 {id} 00 {chk}",
      "read": "AA FF {id} 03 'A' 11 {v:u8} {chk}",
      "nak": ["AA FF {id} 03 'N' 11 .. {chk}"],
      "map": { "0": "off", "1": "on", "2": "turning_on" }
    },
    "input": {
      "send": "AA 14 {id} 01 {v:u8} {chk}",
      "ok": ["AA FF {id} 03 'A' 14 .. {chk}"],
      "nak": ["AA FF {id} 03 'N' 14 .. {chk}"]
    },
    "brightness": {
      "send": "AA 58 {id} 01 {v:u8} {chk}",
      "ok": ["AA FF {id} 03 'A' 58 .. {chk}"],
      "scale": [0, 100]
    }
  },
  "timing": { "replyMs": 1000, "tries": 3, "gapMs": 2000, "settleS": 90 }
}
```

Reading it:

- Transport. The panel speaks serial at four speeds (8 data bits, no parity, 1 stop bit) and TCP on port 1515.
- Set ID. People choose 0 to 253. ID 0 goes out as 255 (`wire`). Everything else goes out as is, as one byte (`u8`).
- Checksum. `sum8` over offset 1 up to the byte before `{chk}`. The leading `AA` is not summed.
- Reply end. The length byte sits at offset 3 and holds the data length. Five more bytes (header, command, id, length, checksum) make the whole reply, so `plus` is 5.
- `powerOn` sends `AA 11 <id> 01 01 <chk>`: command 0x11, one data byte, the value 1. The panel answers `AA FF <id> 03 'A' 11 <anything> <chk>`: `'A'` means acknowledged and the command echoed. `..` skips the one byte that is the new power state. A refusal is the same with `'N'`.
- `powerQuery` has no value to send and a `read` with one `{v:u8}` capture. `map` turns 0, 1 and 2 into `off`, `on` and `turning_on`. Any other number reads as `unknown`.
- `input` puts the input's code (33 for `hdmi1`) in `{v:u8}`. `inputsRead` adds codes the panel may report that you cannot set (34 reads as `hdmi1`).
- `brightness` takes 0 to 100 and `scale` of `[0, 100]` passes it straight through.
- `timing` sends up to 3 times, 2 seconds apart, waits up to 1 second for each reply, and allows 90 seconds for a power change.

To try a profile of your own, check it first:

```
mestra-panels test --profile my-panel.json --serial /dev/ttyUSB0
```

and read the bytes it prints for each command.
