// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"embed"
	"fmt"
	"sort"
)

// The first built-in profiles are the Samsung MDC and LG drivers, ported byte for byte from the hand-written
// drivers they replaced. The ids are the old driver enum, so every stored config keeps working.
//
// samsung-mdc: framing AA cmd id len data chk, checksum = (cmd+id+len+sum(data)) & FF with the header left
// out, in both directions; ACK AA FF id 03 'A' cmd val, NAK 'N' cmd err. Source: Samsung "Multiple Display
// Control Protocol" Ver 2.0 (SEC-VD-DSW External Control-0008, 2007-04-17) p.5-6, p.24-26, and the
// python-samsung-mdc transcription of MDC spec v15.0 (2020-11-06). Power 0x11 (0 off, 1 on, 2 reboot), input
// 0x14 (the get-only HDMI-PC codes 0x22 and 0x24 are read as hdmi1 and hdmi2), volume 0x12, mute 0x13 (0xFF
// unavailable). Brightness is the backlight, manual lamp 0x58; a reply of 0xFF means auto lamp. Set ID 0
// goes on the wire as 0xFF. Unconfirmed: no QM/QB-era Samsung PDF was fetched; TCP port 1515 is from
// secondary sources only.
//
// lg: send "cmd1 cmd2 SP id SP data CR", reply "{cmd2} {id} OK{data}x" or NG; set ID as two hex digits, "ff"
// as data reads status. Source: LG 60UL3E installation manual (ManualsLib 1658744 pp.28-32; 3373625
// pp.21-23) and LG 43UH5F manual p.103. ka power; xb input hdmi1 90, hdmi2 91, displayport c0, dvi 70 (the
// table is model dependent). hdmi3 and hdmi4 are left out: no LG document with their codes was at hand to
// cite, and a custom profile can add them. Brightness is the backlight, mg 00-64 hex, not picture
// brightness kh. ke mute is inverted: 00 = muted, 01 = unmuted. During media playback the set answers NG to
// everything except ka and mc, so NG is treated like any NAK (retried). Unconfirmed: LG's own LAN document;
// TCP port 9761 is from secondary sources only; set ID 00 means all sets and is never used.
//
// The rest come from the makers' public protocol documents. A command a document did not pin down is
// left out, not guessed.
//
// pjlink: PJLink Specifications Version 1.04 (JBMIA, 2013-12-10). TCP 4352 (§3); "PJLINK 0" greeting, "PJLINK
// 1 <seed>" is auth_required (§5). "%1POWR 1/0/?" (§4.1-4.2): 0 off, 1 on, 2 cooling (read as off), 3 warm-up
// (turning_on); §4.2's hex row misprints 2 and 3 as 31/30, the character row is followed. Mute is audio mute
// AVMT 21/20 (§4.5); AVMT=11/30 read as unmuted, 21/31 as muted (§4.6). ERR1-ERR4 are refusals (§2.3-2.4).
// Left out: INPT (class 1 names DIGITAL 1-9 but not which connector each is, so no input maps reliably to
// hdmi1, displayport and so on), no level commands in class 1.
//
// nec: Sharp NEC "External Control, M series M751/M861/M981" Rev.1.1. 9600 8N1, TCP 7142 (§3). SOH '0' dest
// '0' type len(2 hex) STX … ETX BCC CR (§4.1); BCC = XOR from the byte after SOH to ETX (§4.3); a reply's
// length comes from its header (reply end hexLength), since BCC can be 0Dh. Monitor ID n is 40h+n (§4.1.1);
// IDs 1-100 by setId.offset 64 (the §4.1.1 table: 1 is 41h 'A', 100 is A4h). Power CTL-C203-D6 (0001 on,
// 0004 off), CTL-01D6 (1 on, 2 standby, 4 off). Input VCP-00-60 (0Fh DisplayPort1, 11h HDMI1, 12h HDMI2), backlight VCP-00-10 0-64h, volume
// VCP-00-62 0-64h (§8). NULL message 'BE' (§5.5.3) and result 01 are refusals. Power and input answer NULL
// for 15 s and 10 s after (§3.1.1, §5.5.3): gapMs 8000 × 3 tries. Left out: audio mute (no opcode in the
// document).
//
// philips-sicp: Philips SICP V1.99 (TPV, 2017-05-20; copy hosted by bitfocus on GitHub, a weaker source than
// the maker's site). MsgSize Control(ID) Group Data… Checksum, XOR of all bytes (§2.2.1); TCP 5000 (§2.2);
// ACK 00 06, NACK 00 15, NAV 00 18 (§2.4.1); the reply's group byte varies (00 or 01 in the examples) and is
// not checked. Power 18h/19h, 01 off, 02 on (§4.1). Input set ACh, write-only, from §4.4.1.1's "Source command
// examples" (09 id 00 AC src 09 01 00 chk: HDMI1 0D, HDMI2 06, HDMI3 0F, DVI-D 0E, DisplayPort 1 0A; the table
// asks DATA[2] to equal DATA[1], but every example sends 09, and the examples are what is built). Left out:
// input read (unreliable: the §4.4.1.3 example's DATA[1] is FDh), volume (the 0-100 and
// 0-60 rows and one- or two-byte forms differ by platform), brightness (picture brightness inside the
// seven-field video block, not the backlight), mute (no command).
//
// sony: Sony BRAVIA Professional Displays, Simple IP control (pro-bravia.sony.net). TCP 20060, fixed 24-byte
// "*S" type FourCC 16-char parameter LF. POWR and AMUT, success 0…0, error F…F. INPT set for HDMI 1-4 (0000000 1 0000 XXXX), "Not Found" N…N
// a refusal, write-only. Notify frames ("*SN", sent by the monitor on an event, after the answer in the page's
// own power-off example) are ignore templates. The serial protocol was not used: its control answers are 3
// bytes and its query answers carry a size, which no one end rule reads. Left out: input read (none covers
// non-HDMI inputs, and a read that matches nothing fails the whole check), volume (no range on the page).
//
// panasonic: Panasonic RS232C command list TH-55LFV9 (2022-04-01), checked against TH-xxCQ1 (2022-04-01).
// 9600 8N1, basic format STX command[:param] ETX (single display; no serial ID). PON/POF, QPW:0/1, AMT:0/1,
// QAM; ER401 is the refusal. In ECO mode "Low power standby" PON is not answered: set ECO mode Normal. Input
// IMS:HM1 and IMS:HM2 (answer IMS; the list's "Changing input HDMI1" example), write-only. Left out: other
// inputs (DP1, DV1… need other letters than one numeric slot carries), the QMI input read (it can answer
// inputs the template cannot read, failing the whole check), volume and backlight (ranges differ by model: 0-60/0-100, 0-100/0-50).
//
// panasonic-lan: Panasonic "LAN Control Protocol", Protocol 2 (§3.2, §4.3), and the SQE2/CQE2 LAN command
// sample (May 2023). TCP 1024 (the default, §1); "NTCONTROL 0" greeting, "NTCONTROL 1 <random>" (protected
// mode) is auth_required. "00" command CR; a control answer echoes the command without its parameter, a query
// answer is 00 value CR; ERR1-ERR5 and ER401 are refusals. The display must be set to LAN control Protocol 2
// with no administrator password. Some series drop the connection after each answer, and for the rest "it is
// fine to connect each time you want to send a command" (FAQ Q-4), so transport.lan.reconnectPerCommand is on.
// Commands as panasonic.
//
// All are marked verified: each source ends with the model it was tested on and the date. A new built-in is
// marked verified only with a hardware test result (see CONTRIBUTING.md).

//go:embed builtin/*.json
var builtinFS embed.FS

var builtinFiles = []string{"samsung-mdc", "lg", "nec", "philips-sicp", "sony", "panasonic", "panasonic-lan", "pjlink"}

var builtins = func() map[string]Profile {
	m := map[string]Profile{}
	for _, id := range builtinFiles {
		b, err := builtinFS.ReadFile("builtin/" + id + ".json")
		if err != nil {
			panic(fmt.Sprintf("profile: built-in %s: %v", id, err))
		}
		// The built-ins are checked in full by TestEveryBuiltinKeepsItsIgnoreApart; a program starting up runs the
		// cheap structural check only.
		p, err := decodeCapped(b)
		if err == nil {
			err = p.ValidShape()
		}
		if err != nil {
			panic(fmt.Sprintf("profile: built-in %s: %v", id, err))
		}
		if p.ID != id {
			panic("profile: built-in id mismatch: " + id)
		}
		m[id] = p
	}
	return m
}()

// Builtin returns the built-in profile with this id. The profile is a deep copy: maps, slices and the transport
// pointers are the caller's own, so changing them leaves the next call unchanged.
func Builtin(id string) (Profile, bool) {
	p, ok := builtins[id]
	return p.clone(), ok
}

func cloneMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return nil
	}
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneSlice[T any](s []T) []T {
	if s == nil {
		return nil
	}
	return append([]T(nil), s...)
}

// clone copies every map, slice and pointer a Profile holds.
func (p Profile) clone() Profile {
	if p.Transport.Serial != nil {
		s := *p.Transport.Serial
		s.Bauds = cloneSlice(s.Bauds)
		p.Transport.Serial = &s
	}
	if p.Transport.LAN != nil {
		l := *p.Transport.LAN
		p.Transport.LAN = &l
	}
	p.SetID.Wire = cloneMap(p.SetID.Wire)
	p.NAK = cloneSlice(p.NAK)
	p.Ignore = cloneSlice(p.Ignore)
	p.Inputs = cloneMap(p.Inputs)
	p.InputsRead = cloneMap(p.InputsRead)
	p.InternalMedia = cloneSlice(p.InternalMedia)
	if p.Commands != nil {
		cmds := make(map[string]Command, len(p.Commands))
		for k, c := range p.Commands {
			c.OK = cloneSlice(c.OK)
			c.NAK = cloneSlice(c.NAK)
			c.Map = cloneMap(c.Map)
			c.Values = cloneMap(c.Values)
			c.Scale = cloneSlice(c.Scale)
			cmds[k] = c
		}
		p.Commands = cmds
	}
	return p
}

// Builtins lists every built-in profile, by id.
func Builtins() []Profile {
	out := make([]Profile, 0, len(builtins))
	for _, p := range builtins {
		out = append(out, p.clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
