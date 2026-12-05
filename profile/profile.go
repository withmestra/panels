// SPDX-License-Identifier: Apache-2.0

// Package profile is the data-only description of a display panel's
// control protocol. A program that accepts profiles from its users parses and
// validates them here (Parse); the library then drives the panel from the result.
//
// A profile is data, never code. It names a transport, frame templates with
// value slots, a checksum type, reply templates with bounded captures, value
// maps and timings. Checksums, encodings and sessions are closed Go enums that
// a profile picks by name. There is no expression language, regex, script,
// shell or file path anywhere in it, and every size, count and timing is
// bounded below.
package profile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"unicode"
	"unicode/utf8"
)

// Bounds. These are SECURITY LIMITS, not product caps: they bound what an
// profile written by someone else can make a program store, parse, build and
// match. They are fixed limits, not tuned per deployment.
const (
	// MaxProfileBytes caps a profile's JSON as its author wrote it, as a database that normalises JSON might store
	// it (with spaces added) and as Go's encoder writes it (<, > and & as \u00XX).
	MaxProfileBytes = 32 << 10
	// MaxWireProfileBytes caps a profile's JSON wherever it is decoded after its author's bytes were checked (a
	// stored copy, a message from another program). It is derived so that no profile under MaxProfileBytes can
	// exceed it in any form: an encoder writes at most 6 bytes for one byte it read (\u00XX), plus the members a
	// re-encoding adds that the author left out.
	MaxWireProfileBytes = 6*MaxProfileBytes + 4<<10
	MaxInputs           = 32  // input names per profile
	MaxTemplateTokens   = 96  // tokens per template
	MaxFrameBytes       = 256 // an encoded frame; the same as the reply bound
	MaxReplyBytes       = 256 // reply.maxBytes must be 1..MaxReplyBytes
	MaxMatchers         = 8   // ok, nak and read templates per command, and profile-level nak templates
	MaxCaptures         = 1   // {v} captures per reply template
	MaxMapEntries       = 64  // entries per map, values, inputsRead or setId.wire
	// MaxIgnore bounds the profile's ignore templates; MaxIgnoredFrames bounds how many unsolicited frames one
	// exchange skips before the next one counts as the reply (and fails to match).
	MaxIgnore        = 4
	MaxIgnoredFrames = 4

	MinReplyMs, MaxReplyMs = 100, 5000
	MinTries, MaxTries     = 1, 5
	MinGapMs, MaxGapMs     = 0, 10000
	MinSettleS, MaxSettleS = 10, 600

	MaxNameRunes   = 80
	MaxSourceRunes = 200 // the document the bytes came from

	maxTerminatorBytes = 4
	maxBauds           = 8
)

// panelPorts are the network control ports panel makers document: the only TCP ports a profile may name or a
// panel is dialled on, besides the ports the caller approves. Everything else,
// file shares, remote desktop, web admin, databases, container and PLC APIs, is refused by not being here.
// A new port goes in only with the maker's document named beside it.
var panelPorts = []int{
	1515,  // Samsung MDC over TCP: Samsung "MDC Protocol" (the samsung-mdc built-in)
	9761,  // LG signage RS-232C over LAN: LG "External Control" manual (the lg built-in)
	7142,  // Sharp NEC: "External Control, M series M751/M861/M981" Rev.1.1, section 3 (the nec built-in)
	5000,  // Philips: "SICP V1.99" section 2.2 (the philips-sicp built-in)
	20060, // Sony BRAVIA Professional: Simple IP Control (the sony built-in)
	1024,  // Panasonic: "LAN Protocol" section 1, NTCONTROL default port (the panasonic-lan built-in)
	4352,  // PJLink: "PJLink Specifications Version 1.04" section 3 (the pjlink built-in)
}

// PanelPorts returns the network control ports panel makers document (a copy; the list itself cannot be changed).
// They are the only TCP ports a profile may name, besides the ports the caller approves.
func PanelPorts() []int { return slices.Clone(panelPorts) }

// MaxExtraPorts is how many extra ports the caller may approve.
const MaxExtraPorts = 16

// PortAllowed reports whether a panel may be reached on TCP port: one of PanelPorts(), or one of extra (the ports
// the caller approves).
func PortAllowed(port int, extra []int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	return slices.Contains(panelPorts, port) || slices.Contains(extra, port)
}

// ValidExtraPorts checks the caller's approved extra ports as they arrive: at most
// MaxExtraPorts, each 1..65535.
func ValidExtraPorts(extra []int) error {
	if len(extra) > MaxExtraPorts {
		return fmt.Errorf("%w: panelPorts: more than %d", ErrBadProfile, MaxExtraPorts)
	}
	for _, p := range extra {
		if p < 1 || p > 65535 {
			return fmt.Errorf("%w: panelPorts: %d is not a port", ErrBadProfile, p)
		}
	}
	return nil
}

// Serial line settings a profile may pick from.
var serialBauds = map[int]bool{1200: true, 2400: true, 4800: true, 9600: true, 19200: true, 38400: true, 57600: true, 115200: true}

// Checksum types, a closed enum. A new type is a Go change with a golden test.
const (
	ChecksumNone = "none"
	ChecksumSum8 = "sum8" // sum mod 256
	ChecksumXor8 = "xor8"
)

// Session types, a closed enum.
const (
	SessionNone   = "none"
	SessionPJLink = "pjlink" // read "PJLINK 0" before the first command; "PJLINK 1 …" is auth_required
	// SessionNTControl is Panasonic's LAN control "Protocol 2" (Panasonic "LAN Control Protocol" §3): read
	// "NTCONTROL 0" before the first command; "NTCONTROL 1 …" (protected mode) is auth_required.
	SessionNTControl = "ntcontrol"
)

// Reply end rules.
const (
	EndLengthByte = "lengthByte" // total length = buf[at] + plus
	EndTerminator = "terminator" // ends with bytes
	EndFixed      = "fixed"      // exactly length bytes
	// EndHexLength: total length = the two ASCII hex digits at buf[at], buf[at+1] read as a number, + plus.
	// NEC's header carries the message length so (External Control, M series Rev.1.1, §4.1.1, 6th-7th bytes).
	EndHexLength = "hexLength"
)

// Reply kinds from Match.
const (
	ReplyOK   = "ok"
	ReplyNAK  = "nak"
	ReplyRead = "read"
)

// commandNames are the only command keys a profile may use.
var commandNames = []string{"powerOn", "powerOff", "powerQuery", "input", "inputQuery", "brightness", "brightnessQuery", "volume", "volumeQuery", "mute", "muteQuery"}

// CommandNames returns the only command keys a profile may use, in the order the commands are sent in a test (a copy).
func CommandNames() []string { return slices.Clone(commandNames) }

var requiredCommands = []string{"powerOn", "powerOff", "powerQuery"}

// valueCommands take a value in their send template.
var valueCommands = map[string]bool{"input": true, "brightness": true, "volume": true, "mute": true}

// queryOf names the set command a query reads back.
var queryOf = map[string]string{"powerQuery": "", "inputQuery": "input", "brightnessQuery": "brightness", "volumeQuery": "volume", "muteQuery": "mute"}

// mapStates are the states a query's map may produce, per command. The set is
// closed so a profile can never put free text into a status report.
var mapStates = map[string]map[string]bool{
	"powerQuery":      {"on": true, "off": true, "turning_on": true},
	"brightnessQuery": {"auto": true},
	"volumeQuery":     {"unavailable": true},
	"muteQuery":       {"on": true, "off": true, "unavailable": true},
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// ValidName says whether s has the shape of a profile id or an input name: ^[a-z0-9][a-z0-9-]{0,47}$.
func ValidName(s string) bool { return idPattern.MatchString(s) }

// Errors.
var (
	ErrBadProfile = errors.New("bad panel profile")
	ErrNoCommand  = errors.New("panel profile: no such command")
	ErrBadValue   = errors.New("panel profile: value out of range")
	ErrNoMatch    = errors.New("panel profile: reply matches no template")
)

// Profile is one panel protocol, schema version 1.
type Profile struct {
	Schema    int       `json:"schema"`
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Verified  bool      `json:"verified"`
	Source    string    `json:"source"`
	Transport Transport `json:"transport"`
	Session   string    `json:"session"`
	SetID     SetIDRule `json:"setId"`
	Checksum  Checksum  `json:"checksum"`
	Reply     ReplyRule `json:"reply"`
	NAK       []string  `json:"nak,omitempty"`
	// Ignore are unsolicited frames the panel may send between a request and its answer (Sony's "*SN…"
	// notifies). One that matches none of the command's own templates is skipped, and the read goes on for the
	// real answer within the same read. At most MaxIgnore templates, with no {v}.
	Ignore     []string          `json:"ignore,omitempty"`
	Inputs     map[string]int    `json:"inputs,omitempty"`
	InputsRead map[string]string `json:"inputsRead,omitempty"`
	// InternalMedia are the names of the inputs that play from the panel's own storage, not from a cable.
	// Each is one of Inputs, once. Absent for a panel that has none, or whose inputs are not known.
	InternalMedia []string           `json:"internalMedia,omitempty"`
	Commands      map[string]Command `json:"commands"` // keys from CommandNames() only
	Timing        Timing             `json:"timing"`
	// Control is "" for a profile that drives a panel, or ControlNone for a window-only profile: no transport, no
	// commands, nothing a panel is ever sent (a display whose controller this library does not drive).
	Control string `json:"control,omitempty"`
	// Window is where on a screen's desktop the picture sits, for programs that place content for the screen; nil is
	// full screen. The library only validates it: it is never sent to a panel.
	Window *Window `json:"window,omitempty"`
}

// ControlNone is Profile.Control for a window-only profile.
const ControlNone = "none"

// NoControl reports whether the profile drives no panel.
func (p Profile) NoControl() bool { return p.Control == ControlNone }

// Window is where a screen's picture sits on its desktop, in pixels, and how it is turned.
type Window struct {
	X        int `json:"x"`
	Y        int `json:"y"`
	W        int `json:"w"`
	H        int `json:"h"`
	Rotation int `json:"rotation"`
}

// Window bounds: the same limits as a screen's sides, which the caller keeps equal to these.
const (
	MinWindowSide = 16
	MaxWindowSide = 16384
)

// Validate is whether the window is one a profile may hold (a position, a size and a turn in range).
func (w Window) Validate() error { return w.valid() }

func (w Window) valid() error {
	if w.X < 0 || w.Y < 0 || w.X > MaxWindowSide || w.Y > MaxWindowSide {
		return bad("window", fmt.Sprintf("the position is 0 to %d", MaxWindowSide))
	}
	if w.W < MinWindowSide || w.H < MinWindowSide || w.W > MaxWindowSide || w.H > MaxWindowSide {
		return bad("window", fmt.Sprintf("the size is %d to %d pixels a side", MinWindowSide, MaxWindowSide))
	}
	switch w.Rotation {
	case 0, 90, 180, 270:
		return nil
	}
	return bad("window", "a window turns by 0, 90, 180 or 270 degrees")
}

// validControl checks Control and Window, and for a window-only profile that nothing else is set.
func (p Profile) validControl() error {
	if p.Window != nil {
		if err := p.Window.valid(); err != nil {
			return err
		}
	}
	switch p.Control {
	case "":
		return nil
	case ControlNone:
		q := p
		q.Schema, q.ID, q.Name, q.Source, q.Control, q.Window = 0, "", "", "", "", nil
		if len(q.Commands) == 0 {
			q.Commands = nil
		}
		if len(q.Inputs) == 0 {
			q.Inputs = nil
		}
		if len(q.InputsRead) == 0 {
			q.InputsRead = nil
		}
		if len(q.NAK) == 0 {
			q.NAK = nil
		}
		if len(q.Ignore) == 0 {
			q.Ignore = nil
		}
		if len(q.InternalMedia) == 0 {
			q.InternalMedia = nil
		}
		if !reflect.DeepEqual(q, Profile{}) {
			return bad("control", "a profile with no panel control has no transport, commands or other panel settings")
		}
		return nil
	}
	return bad("control", "must be empty or none")
}

// Transport says how the panel is reached; serial, lan or both.
type Transport struct {
	Serial *Serial `json:"serial,omitempty"`
	LAN    *LAN    `json:"lan,omitempty"`
}

// Serial is the serial line the panel speaks.
type Serial struct {
	Bauds    []int  `json:"bauds"`
	DataBits int    `json:"dataBits"`
	Parity   string `json:"parity"` // none | even | odd
	StopBits int    `json:"stopBits"`
}

// LAN is the panel's TCP control port. ReconnectPerCommand opens a fresh connection for every command (and
// every retry), for panels that close the connection after each answer; off, one connection serves a whole
// check. The session greeting runs on each new connection.
type LAN struct {
	Port                int  `json:"port"`
	ReconnectPerCommand bool `json:"reconnectPerCommand,omitempty"`
}

// SetIDRule is the range of set IDs, how they go on the wire and their encoding: through wire, a remap of some
// IDs, or through offset, added to every ID (NEC sends monitor ID n as 40h+n, "External Control, M series"
// Rev.1.1 §4.1.1). A profile takes one or the other, not both.
type SetIDRule struct {
	Min    int            `json:"min"`
	Max    int            `json:"max"`
	Wire   map[string]int `json:"wire,omitempty"`
	Offset int            `json:"offset,omitempty"`
	Enc    Encoding       `json:"enc"`
}

// Checksum is the checksum type and the bytes it covers: from is an offset
// from the start; to is an offset from the start, or negative to count back
// from the checksum byte (-1 is the byte before it).
type Checksum struct {
	Type string `json:"type"`
	From int    `json:"from,omitempty"`
	To   int    `json:"to,omitempty"`
}

// ReplyRule says where a reply ends and bounds its size.
type ReplyRule struct {
	End      ReplyEnd `json:"end"`
	MaxBytes int      `json:"maxBytes"`
}

// ReplyEnd is one of lengthByte {at, plus}, terminator {bytes} or fixed {length}.
type ReplyEnd struct {
	Kind   string `json:"kind"`
	At     int    `json:"at,omitempty"`
	Plus   int    `json:"plus,omitempty"`
	Bytes  string `json:"bytes,omitempty"` // hex bytes, space-separated, e.g. "0D" or "78"
	Length int    `json:"length,omitempty"`
}

// Command is one command's frame and the replies it accepts.
type Command struct {
	Send   string            `json:"send"`
	OK     []string          `json:"ok,omitempty"`     // set commands: acknowledgements
	NAK    []string          `json:"nak,omitempty"`    // this command's refusals, tried before the profile's
	Read   string            `json:"read,omitempty"`   // query commands: the reply, with one {v} capture
	Map    map[string]string `json:"map,omitempty"`    // query: read value -> special state
	Values map[string]int    `json:"values,omitempty"` // mute: "on" (muted) and "off" -> wire value
	Scale  []int             `json:"scale,omitempty"`  // brightness, volume: [lo, hi] for the 0..100 scale
}

// Timing is the exchange timing.
type Timing struct {
	ReplyMs int `json:"replyMs"`
	Tries   int `json:"tries"`
	GapMs   int `json:"gapMs"`
	SettleS int `json:"settleS"`
}

// Reply is what Match learned. State holds enums only: a special state from a
// map, an input name, or "unknown". Value is a level on the 0..100 scale.
type Reply struct {
	Kind  string
	State string
	Value *int
}

// UnmarshalJSON decodes strictly wherever a profile is decoded, including
// inside another document: MaxWireProfileBytes and unknown fields refused. It does
// not run Valid. A profile written by a user is held to MaxProfileBytes by Parse.
func (p *Profile) UnmarshalJSON(b []byte) error {
	if len(b) > MaxWireProfileBytes {
		return fmt.Errorf("%w: larger than %d bytes", ErrBadProfile, MaxWireProfileBytes)
	}
	type plain Profile
	var q plain
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return fmt.Errorf("%w: %v", ErrBadProfile, err)
	}
	*p = Profile(q)
	return nil
}

// Parse decodes and validates one profile a user supplied: size cap, unknown fields refused, then Valid.
func Parse(b []byte) (Profile, error) {
	p, err := decodeCapped(b)
	if err != nil {
		return Profile{}, err
	}
	if err := p.Valid(); err != nil {
		return Profile{}, err
	}
	return p, nil
}

func decodeCapped(b []byte) (Profile, error) {
	if len(b) > MaxProfileBytes {
		return Profile{}, fmt.Errorf("%w: larger than %d bytes", ErrBadProfile, MaxProfileBytes)
	}
	var p Profile
	if err := json.Unmarshal(b, &p); err != nil {
		if errors.Is(err, ErrBadProfile) {
			return Profile{}, err
		}
		return Profile{}, fmt.Errorf("%w: %v", ErrBadProfile, err)
	}
	return p, nil
}

func bad(path, why string) error { return fmt.Errorf("%w: %s: %s", ErrBadProfile, path, why) }

func printable(s string, max int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// decKey reads a canonical decimal map key 0..65535 ("01" and "+1" are refused).
func decKey(k string) (int, bool) {
	n, err := strconv.Atoi(k)
	if err != nil || n < 0 || n > 65535 || strconv.Itoa(n) != k {
		return 0, false
	}
	return n, true
}

func sortedKeys[V any](m map[string]V) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// scaleOf is a set command's [lo, hi], [0, 100] when it has none.
func (c Command) scaleOf() (lo, hi int) {
	if len(c.Scale) == 2 {
		return c.Scale[0], c.Scale[1]
	}
	return 0, 100
}

// muteWire is the wire value for muted (on) or unmuted (off); 1 and 0 without values.
func (c Command) muteWire(muted bool) int {
	key, def := "off", 0
	if muted {
		key, def = "on", 1
	}
	if v, ok := c.Values[key]; ok {
		return v
	}
	return def
}

// Valid checks a profile against schema 1 and every bound, and that no ignore template can match one of its
// replies. It is the check for a profile a user supplies; the error wraps ErrBadProfile and names the field
// path, never the offending text.
func (p Profile) Valid() error {
	if err := p.ValidShape(); err != nil {
		return err
	}
	if p.NoControl() {
		return nil
	}
	return p.validIgnoreApart()
}

// ValidShape is Valid without the ignore-overlap check: schema 1 and every bound, all cheap. It is the check
// for a profile that already passed Valid when it was saved (a stored version, a built-in) wherever it is read,
// sent or run.
func (p Profile) ValidShape() error {
	if p.Schema != 1 {
		return bad("schema", "must be 1")
	}
	if !idPattern.MatchString(p.ID) {
		return bad("id", "must match ^[a-z0-9][a-z0-9-]{0,47}$")
	}
	if p.Name == "" || !printable(p.Name, MaxNameRunes) {
		return bad("name", fmt.Sprintf("must be 1 to %d printable characters", MaxNameRunes))
	}
	if !printable(p.Source, MaxSourceRunes) {
		return bad("source", fmt.Sprintf("must be at most %d printable characters", MaxSourceRunes))
	}
	if err := p.validControl(); err != nil {
		return err
	}
	if p.NoControl() {
		return nil
	}
	if err := p.validTransport(); err != nil {
		return err
	}
	switch p.Session {
	case SessionNone:
	case SessionPJLink, SessionNTControl:
		if p.Transport.LAN == nil || p.Transport.Serial != nil {
			return bad("session", p.Session+" needs a lan transport and no serial")
		}
	default:
		return bad("session", "unknown session type")
	}
	if err := p.validSetID(); err != nil {
		return err
	}
	switch p.Checksum.Type {
	case ChecksumNone:
		if p.Checksum.From != 0 || p.Checksum.To != 0 {
			return bad("checksum", "from and to must be unset with type none")
		}
	case ChecksumSum8, ChecksumXor8:
		if p.Checksum.From < 0 || p.Checksum.From >= MaxFrameBytes || p.Checksum.To <= -MaxFrameBytes || p.Checksum.To >= MaxFrameBytes {
			return bad("checksum", "from or to out of range")
		}
	default:
		return bad("checksum.type", "unknown checksum type")
	}
	if err := p.validReplyRule(); err != nil {
		return err
	}
	if err := p.validTiming(); err != nil {
		return err
	}
	if err := p.validInputs(); err != nil {
		return err
	}
	if err := p.validInternalMedia(); err != nil {
		return err
	}
	if len(p.NAK) > MaxMatchers {
		return bad("nak", fmt.Sprintf("at most %d templates", MaxMatchers))
	}
	for i, t := range p.NAK {
		if err := p.validReplyTemplate(fmt.Sprintf("nak[%d]", i), t, false); err != nil {
			return err
		}
	}
	if len(p.Ignore) > MaxIgnore {
		return bad("ignore", fmt.Sprintf("at most %d templates", MaxIgnore))
	}
	for i, t := range p.Ignore {
		path := fmt.Sprintf("ignore[%d]", i)
		if err := p.validReplyTemplate(path, t, false); err != nil {
			return err
		}
		if toks, _ := tokenise(t); count(toks, tokVal) != 0 {
			return bad(path, "an ignore template takes no {v}")
		}
	}
	return p.validCommands()
}

func (p Profile) validTransport() error {
	t := p.Transport
	if t.Serial == nil && t.LAN == nil {
		return bad("transport", "needs serial, lan or both")
	}
	if s := t.Serial; s != nil {
		if len(s.Bauds) == 0 || len(s.Bauds) > maxBauds {
			return bad("transport.serial.bauds", fmt.Sprintf("needs 1 to %d", maxBauds))
		}
		seen := map[int]bool{}
		for _, b := range s.Bauds {
			if !serialBauds[b] || seen[b] {
				return bad("transport.serial.bauds", "each must be one of 1200, 2400, 4800, 9600, 19200, 38400, 57600 or 115200, once")
			}
			seen[b] = true
		}
		if s.DataBits != 7 && s.DataBits != 8 {
			return bad("transport.serial.dataBits", "must be 7 or 8")
		}
		switch s.Parity {
		case "none", "even", "odd":
		default:
			return bad("transport.serial.parity", "must be none, even or odd")
		}
		if s.StopBits != 1 && s.StopBits != 2 {
			return bad("transport.serial.stopBits", "must be 1 or 2")
		}
	}
	if l := t.LAN; l != nil {
		if l.Port < 1 || l.Port > 65535 {
			return bad("transport.lan.port", "must be 1..65535")
		}
	}
	return nil
}

func (p Profile) validSetID() error {
	s := p.SetID
	max, ok := encMax[s.Enc]
	if !ok {
		return bad("setId.enc", "unknown encoding")
	}
	if s.Min < 0 || s.Min > s.Max || s.Max > max {
		return bad("setId", "min and max must satisfy 0 <= min <= max and fit the encoding")
	}
	if len(s.Wire) > MaxMapEntries {
		return bad("setId.wire", fmt.Sprintf("at most %d entries", MaxMapEntries))
	}
	if s.Offset != 0 {
		if len(s.Wire) != 0 {
			return bad("setId.offset", "takes no setId.wire")
		}
		if s.Min+s.Offset < 0 || s.Max+s.Offset > max {
			return bad("setId.offset", "every set ID plus the offset must fit the encoding")
		}
	}
	for _, k := range sortedKeys(s.Wire) {
		n, ok := decKey(k)
		if !ok || n < s.Min || n > s.Max {
			return bad("setId.wire", "keys must be set IDs in range, in plain decimal")
		}
		if v := s.Wire[k]; v < 0 || v > max {
			return bad("setId.wire", "values must fit the encoding")
		}
	}
	return nil
}

func (p Profile) validReplyRule() error {
	r := p.Reply
	if r.MaxBytes < 1 || r.MaxBytes > MaxReplyBytes {
		return bad("reply.maxBytes", fmt.Sprintf("must be 1..%d", MaxReplyBytes))
	}
	e := r.End
	switch e.Kind {
	case EndLengthByte:
		if e.Bytes != "" || e.Length != 0 {
			return bad("reply.end", "lengthByte takes at and plus only")
		}
		if e.At < 0 || e.At >= r.MaxBytes || e.Plus < 0 || e.Plus > r.MaxBytes {
			return bad("reply.end", "at and plus out of range")
		}
	case EndHexLength:
		if e.Bytes != "" || e.Length != 0 {
			return bad("reply.end", "hexLength takes at and plus only")
		}
		if e.At < 0 || e.At+2 > r.MaxBytes || e.Plus < 0 || e.Plus > r.MaxBytes {
			return bad("reply.end", "at and plus out of range")
		}
	case EndTerminator:
		if e.At != 0 || e.Plus != 0 || e.Length != 0 {
			return bad("reply.end", "terminator takes bytes only")
		}
		if _, ok := terminator(e.Bytes); !ok {
			return bad("reply.end.bytes", fmt.Sprintf("must be 1 to %d hex bytes", maxTerminatorBytes))
		}
	case EndFixed:
		if e.At != 0 || e.Plus != 0 || e.Bytes != "" {
			return bad("reply.end", "fixed takes length only")
		}
		if e.Length < 1 || e.Length > r.MaxBytes {
			return bad("reply.end.length", "must be 1..reply.maxBytes")
		}
	default:
		return bad("reply.end.kind", "unknown reply end")
	}
	return nil
}

// terminator parses the terminator's hex bytes.
func terminator(s string) ([]byte, bool) {
	toks, err := tokenise(s)
	if err != nil || len(toks) > maxTerminatorBytes {
		return nil, false
	}
	var out []byte
	for _, t := range toks {
		if t.kind != tokLit || len(t.lit) != 1 {
			return nil, false
		}
		out = append(out, t.lit[0])
	}
	return out, true
}

func (p Profile) validTiming() error {
	t := p.Timing
	switch {
	case t.ReplyMs < MinReplyMs || t.ReplyMs > MaxReplyMs:
		return bad("timing.replyMs", fmt.Sprintf("must be %d..%d", MinReplyMs, MaxReplyMs))
	case t.Tries < MinTries || t.Tries > MaxTries:
		return bad("timing.tries", fmt.Sprintf("must be %d..%d", MinTries, MaxTries))
	case t.GapMs < MinGapMs || t.GapMs > MaxGapMs:
		return bad("timing.gapMs", fmt.Sprintf("must be %d..%d", MinGapMs, MaxGapMs))
	case t.SettleS < MinSettleS || t.SettleS > MaxSettleS:
		return bad("timing.settleS", fmt.Sprintf("must be %d..%d", MinSettleS, MaxSettleS))
	}
	return nil
}

func (p Profile) validInputs() error {
	if len(p.Inputs) > MaxInputs {
		return bad("inputs", fmt.Sprintf("at most %d", MaxInputs))
	}
	codes := map[int]bool{}
	for _, k := range sortedKeys(p.Inputs) {
		if !idPattern.MatchString(k) {
			return bad("inputs", "names must match ^[a-z0-9][a-z0-9-]{0,47}$")
		}
		v := p.Inputs[k]
		if v < 0 || v > 65535 {
			return bad("inputs", "codes must be 0..65535")
		}
		if codes[v] {
			return bad("inputs", "codes must be unique")
		}
		codes[v] = true
	}
	if len(p.InputsRead) > MaxMapEntries {
		return bad("inputsRead", fmt.Sprintf("at most %d entries", MaxMapEntries))
	}
	for _, k := range sortedKeys(p.InputsRead) {
		if _, ok := decKey(k); !ok {
			return bad("inputsRead", "keys must be codes 0..65535 in plain decimal")
		}
		if _, ok := p.Inputs[p.InputsRead[k]]; !ok {
			return bad("inputsRead", "values must be names in inputs")
		}
	}
	return nil
}

// validInternalMedia: every name is an input the profile defines, once each.
func (p Profile) validInternalMedia() error {
	seen := map[string]bool{}
	for _, n := range p.InternalMedia {
		if _, ok := p.Inputs[n]; !ok {
			return bad("internalMedia", "names must be inputs the profile defines")
		}
		if seen[n] {
			return bad("internalMedia", "names must be unique")
		}
		seen[n] = true
	}
	return nil
}

func (p Profile) validCommands() error {
	known := map[string]bool{}
	for _, n := range commandNames {
		known[n] = true
	}
	for _, k := range sortedKeys(p.Commands) {
		if !known[k] {
			return bad("commands", "unknown command name")
		}
	}
	for _, n := range requiredCommands {
		if _, ok := p.Commands[n]; !ok {
			return bad("commands."+n, "is required")
		}
	}
	for _, n := range commandNames {
		c, ok := p.Commands[n]
		if !ok {
			continue
		}
		if err := p.validCommand(n, c); err != nil {
			return err
		}
	}
	if _, ok := p.Commands["input"]; ok && len(p.Inputs) == 0 {
		return bad("inputs", "the input command needs at least one input")
	}
	return nil
}

func (p Profile) validCommand(name string, c Command) error {
	path := "commands." + name
	_, isQuery := queryOf[name]
	n := len(c.OK) + len(c.NAK)
	if c.Read != "" {
		n++
	}
	if n > MaxMatchers {
		return bad(path, fmt.Sprintf("at most %d ok, nak and read templates", MaxMatchers))
	}
	// Which fields this command may carry.
	switch {
	case isQuery:
		if c.Read == "" {
			return bad(path+".read", "a query needs a read template")
		}
		if len(c.OK) != 0 {
			return bad(path+".ok", "a query takes read, not ok")
		}
	default:
		if len(c.OK) == 0 {
			return bad(path+".ok", "needs at least one template")
		}
		if c.Read != "" {
			return bad(path+".read", "only a query takes read")
		}
	}
	states := mapStates[name]
	if len(c.Map) != 0 && states == nil {
		return bad(path+".map", "not allowed on this command")
	}
	if len(c.Map) > MaxMapEntries {
		return bad(path+".map", fmt.Sprintf("at most %d entries", MaxMapEntries))
	}
	for _, k := range sortedKeys(c.Map) {
		if _, ok := decKey(k); !ok {
			return bad(path+".map", "keys must be values 0..65535 in plain decimal")
		}
		if !states[c.Map[k]] {
			return bad(path+".map", "unknown state")
		}
	}
	if len(c.Values) != 0 {
		if name != "mute" {
			return bad(path+".values", "only mute takes values")
		}
		if len(c.Values) > MaxMapEntries {
			return bad(path+".values", fmt.Sprintf("at most %d entries", MaxMapEntries))
		}
		on, ok1 := c.Values["on"]
		off, ok2 := c.Values["off"]
		if len(c.Values) != 2 || !ok1 || !ok2 || on == off {
			return bad(path+".values", "needs distinct on and off, nothing else")
		}
	}
	if c.Scale != nil {
		if name != "brightness" && name != "volume" {
			return bad(path+".scale", "only brightness and volume take a scale")
		}
		if len(c.Scale) != 2 || c.Scale[0] < 0 || c.Scale[0] >= c.Scale[1] || c.Scale[1] > 65535 {
			return bad(path+".scale", "must be [lo, hi] with 0 <= lo < hi <= 65535")
		}
	}

	// The send template.
	toks, err := tokenise(c.Send)
	if err != nil {
		return bad(path+".send", err.Error())
	}
	if count(toks, tokAny) != 0 {
		return bad(path+".send", "a send template may not hold ..")
	}
	chks := count(toks, tokChk)
	if p.Checksum.Type == ChecksumNone && chks != 0 {
		return bad(path+".send", "{chk} with checksum type none")
	}
	if p.Checksum.Type != ChecksumNone && chks != 1 {
		return bad(path+".send", "needs exactly one {chk}")
	}
	vals := count(toks, tokVal)
	if valueCommands[name] && vals != 1 {
		return bad(path+".send", "needs exactly one {v}")
	}
	if !valueCommands[name] && vals != 0 {
		return bad(path+".send", "this command takes no value")
	}
	if _, hi := width(toks, p.SetID.Enc); hi > MaxFrameBytes {
		return bad(path+".send", fmt.Sprintf("frame longer than %d bytes", MaxFrameBytes))
	}
	if chks == 1 && !p.chkFits(toks) {
		return bad(path+".send", "checksum.to or checksum.from outside the frame")
	}
	if vals == 1 {
		var enc Encoding
		for _, t := range toks {
			if t.kind == tokVal {
				enc = t.enc
			}
		}
		if err := p.valuesFit(name, c, encMax[enc]); err != nil {
			return bad(path+".send", err.Error())
		}
	}

	// The reply templates.
	for i, t := range c.OK {
		if err := p.validReplyTemplate(fmt.Sprintf("%s.ok[%d]", path, i), t, false); err != nil {
			return err
		}
	}
	for i, t := range c.NAK {
		if err := p.validReplyTemplate(fmt.Sprintf("%s.nak[%d]", path, i), t, false); err != nil {
			return err
		}
	}
	if c.Read != "" {
		if err := p.validReplyTemplate(path+".read", c.Read, true); err != nil {
			return err
		}
	}
	return nil
}

// valuesFit checks every value the command can send fits its {v} encoding, so Encode never fails at run time.
func (p Profile) valuesFit(name string, c Command, max int) error {
	switch name {
	case "input":
		for _, v := range p.Inputs {
			if v > max {
				return errors.New("an input code does not fit the {v} encoding")
			}
		}
	case "brightness", "volume":
		if _, hi := c.scaleOf(); hi > max {
			return errors.New("the scale does not fit the {v} encoding")
		}
	case "mute":
		if c.muteWire(true) > max || c.muteWire(false) > max || c.muteWire(true) < 0 || c.muteWire(false) < 0 {
			return errors.New("a mute value does not fit the {v} encoding")
		}
	}
	return nil
}

// chkFits checks checksum.from and checksum.to fall inside the frame before
// {chk}, for the shortest and the longest encoding of the template.
func (p Profile) chkFits(toks []token) bool {
	var minAt, maxAt int
	for _, t := range toks {
		if t.kind == tokChk {
			break
		}
		lo, hi := width([]token{t}, p.SetID.Enc)
		minAt += lo
		maxAt += hi
	}
	_, _, ok1 := chkRange(p.Checksum.From, p.Checksum.To, minAt)
	_, _, ok2 := chkRange(p.Checksum.From, p.Checksum.To, maxAt)
	return ok1 && ok2
}

func (p Profile) validReplyTemplate(path, s string, read bool) error {
	toks, err := tokenise(s)
	if err != nil {
		return bad(path, err.Error())
	}
	caps := count(toks, tokVal)
	if caps > MaxCaptures {
		return bad(path, fmt.Sprintf("at most %d {v} capture", MaxCaptures))
	}
	if read && caps != 1 {
		return bad(path, "a read template needs one {v}")
	}
	chks := count(toks, tokChk)
	if chks > 1 || (p.Checksum.Type == ChecksumNone && chks != 0) {
		return bad(path, "at most one {chk}, and none with checksum type none")
	}
	if chks == 1 && !p.chkFits(toks) {
		return bad(path, "checksum.to or checksum.from outside the reply")
	}
	if lo, _ := width(toks, p.SetID.Enc); lo > p.Reply.MaxBytes {
		return bad(path, "longer than reply.maxBytes")
	}
	return nil
}

// wireID is the set ID as sent, after setId.wire.
func (p Profile) wireID(setID int) (int, error) {
	if setID < p.SetID.Min || setID > p.SetID.Max {
		return 0, ErrBadValue
	}
	if v, ok := p.SetID.Wire[strconv.Itoa(setID)]; ok {
		return v, nil
	}
	return setID + p.SetID.Offset, nil
}

// Has reports whether the profile has a command.
func (p Profile) Has(cmd string) bool {
	_, ok := p.Commands[cmd]
	return ok
}

// Wire is the panel's wire value for a command's value: a level 0..100 scaled onto the panel's range
// (rounding half up) for brightness and volume, 1 (muted) or 0 through values for mute, an input code from
// inputs for input, and 0 for a command that takes no value.
func (p Profile) Wire(cmd string, value int) (int, error) {
	c, ok := p.Commands[cmd]
	if !ok {
		return 0, ErrNoCommand
	}
	switch cmd {
	case "brightness", "volume":
		if value < 0 || value > 100 {
			return 0, ErrBadValue
		}
		lo, hi := c.scaleOf()
		return lo + (value*(hi-lo)*2+100)/200, nil
	case "mute":
		if value != 0 && value != 1 {
			return 0, ErrBadValue
		}
		return c.muteWire(value == 1), nil
	case "input":
		for _, code := range p.Inputs {
			if code == value {
				return value, nil
			}
		}
		return 0, ErrBadValue
	}
	return 0, nil
}

// Encode builds one command's frame. value is a level 0..100
// for brightness and volume (scaled onto the panel's range, rounding half up),
// 1 (muted) or 0 for mute (through values), and an input code from inputs for
// input. It is ignored by a command without a {v}. Encode is the one frame builder.
func (p Profile) Encode(cmd string, setID, value int) ([]byte, error) {
	c, ok := p.Commands[cmd]
	if !ok {
		return nil, ErrNoCommand
	}
	id, err := p.wireID(setID)
	if err != nil {
		return nil, err
	}
	wire, err := p.Wire(cmd, value)
	if err != nil {
		return nil, err
	}
	toks, err := tokenise(c.Send)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadProfile, err)
	}
	b, err := build(toks, p.SetID.Enc, id, wire, p.Checksum)
	if err != nil {
		return nil, ErrBadValue
	}
	return b, nil
}

// Match reads one reply to cmd from the panel with setID. The reply must be
// exactly one of the command's ok or read templates, the command's nak
// templates or the profile's nak templates, set ID and checksum included;
// otherwise ErrNoMatch. A read value is turned into a Reply here:
//   - powerQuery: the map's state, else "unknown";
//   - inputQuery: inputsRead, else the input with that code, else "unknown";
//   - brightnessQuery, volumeQuery: the map's state, else a level inside the
//     set command's scale, read back onto 0..100; anything else is ErrNoMatch;
//   - muteQuery: the map's state, else "on" or "off" by the mute values;
//     anything else is ErrNoMatch.
func (p Profile) Match(cmd string, setID int, reply []byte) (Reply, error) {
	return p.match(cmd, setID, reply, nil)
}

func (p Profile) match(cmd string, setID int, reply []byte, steps *int) (Reply, error) {
	c, ok := p.Commands[cmd]
	if !ok {
		return Reply{}, ErrNoCommand
	}
	id, err := p.wireID(setID)
	if err != nil {
		return Reply{}, err
	}
	try := func(s string) (int, bool, bool) {
		toks, err := tokenise(s)
		if err != nil {
			return 0, false, false
		}
		return match(toks, p.SetID.Enc, id, p.Checksum, reply, steps)
	}
	if c.Read != "" {
		if v, hasV, ok := try(c.Read); ok && hasV {
			return p.interpret(cmd, v)
		}
	}
	for _, t := range c.OK {
		if _, _, ok := try(t); ok {
			return Reply{Kind: ReplyOK}, nil
		}
	}
	for _, t := range c.NAK {
		if _, _, ok := try(t); ok {
			return Reply{Kind: ReplyNAK}, nil
		}
	}
	for _, t := range p.NAK {
		if _, _, ok := try(t); ok {
			return Reply{Kind: ReplyNAK}, nil
		}
	}
	return Reply{}, ErrNoMatch
}

// Ignorable reports whether a whole frame read while waiting for cmd's answer is an unsolicited message to
// skip: it matches none of the templates Match tries for cmd, and it matches one of the profile's ignore
// templates. A frame the command could take as its answer is never skipped.
func (p Profile) Ignorable(cmd string, setID int, frame []byte) bool {
	if len(p.Ignore) == 0 {
		return false
	}
	if _, err := p.Match(cmd, setID, frame); !errors.Is(err, ErrNoMatch) {
		return false
	}
	id, err := p.wireID(setID)
	if err != nil {
		return false
	}
	for _, s := range p.Ignore {
		toks, err := tokenise(s)
		if err != nil {
			continue
		}
		if _, _, ok := match(toks, p.SetID.Enc, id, p.Checksum, frame, nil); ok {
			return true
		}
	}
	return false
}

func (p Profile) interpret(cmd string, raw int) (Reply, error) {
	c := p.Commands[cmd]
	r := Reply{Kind: ReplyRead}
	key := strconv.Itoa(raw)
	if s, ok := c.Map[key]; ok {
		r.State = s
		return r, nil
	}
	switch cmd {
	case "powerQuery":
		r.State = "unknown"
	case "inputQuery":
		r.State = "unknown"
		if name, ok := p.InputsRead[key]; ok {
			r.State = name
			break
		}
		for _, name := range sortedKeys(p.Inputs) {
			if p.Inputs[name] == raw {
				r.State = name
				break
			}
		}
	case "brightnessQuery", "volumeQuery":
		lo, hi := p.Commands[queryOf[cmd]].scaleOf()
		if raw < lo || raw > hi {
			return Reply{}, ErrNoMatch
		}
		v := ((raw-lo)*200 + (hi - lo)) / (2 * (hi - lo))
		r.Value = &v
	case "muteQuery":
		m := p.Commands["mute"]
		switch raw {
		case m.muteWire(true):
			r.State = "on"
		case m.muteWire(false):
			r.State = "off"
		default:
			return Reply{}, ErrNoMatch
		}
	default:
		return Reply{}, ErrNoMatch
	}
	return r, nil
}

// replyTemplates lists every reply template the profile holds.
func (p Profile) replyTemplates() []string {
	out := append(append([]string(nil), p.NAK...), p.Ignore...)
	for _, n := range commandNames {
		c, ok := p.Commands[n]
		if !ok {
			continue
		}
		out = append(out, c.OK...)
		out = append(out, c.NAK...)
		if c.Read != "" {
			out = append(out, c.Read)
		}
	}
	return out
}

// Complete is the reply.end rule: it reports whether buf holds a whole reply.
// A first byte that cannot start any of the profile's reply templates is
// complete at once, so junk fails as a bad reply rather than waiting out the
// timeout.
func (p Profile) Complete(buf []byte) bool {
	if len(buf) == 0 {
		return false
	}
	if len(buf) == 1 && !p.canStart(buf[0]) {
		return true
	}
	e := p.Reply.End
	switch e.Kind {
	case EndLengthByte:
		return len(buf) > e.At && len(buf) >= int(buf[e.At])+e.Plus
	case EndTerminator:
		term, ok := terminator(e.Bytes)
		return ok && bytes.HasSuffix(buf, term)
	case EndFixed:
		return len(buf) >= e.Length
	case EndHexLength:
		if len(buf) < e.At+2 {
			return false
		}
		hi, ok1 := hexDigit(buf[e.At])
		lo, ok2 := hexDigit(buf[e.At+1])
		if !ok1 || !ok2 {
			return true // not a length: junk, fail now rather than wait
		}
		return len(buf) >= (hi<<4|lo)+e.Plus
	}
	return true // an invalid rule never waits
}

// canStart reports whether b can be the first byte of some reply template.
// Any template that starts with a non-literal token can start with any byte.
func (p Profile) canStart(b byte) bool {
	for _, s := range p.replyTemplates() {
		toks, err := tokenise(s)
		if err != nil {
			continue
		}
		if toks[0].kind != tokLit || toks[0].lit[0] == b {
			return true
		}
	}
	return false
}
