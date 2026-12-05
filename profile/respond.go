// SPDX-License-Identifier: Apache-2.0

package profile

import "fmt"

// Respond builds the panel's side of the exchange, for a panel simulator: the reply to cmd from the set with
// setID, built from the command's first template of that kind. kind is ReplyOK (an ok template), ReplyRead
// (the read template) or ReplyNAK (the command's first nak, else the profile's). wire is the panel's value:
// the {v} of the template, and the byte a ".." stands for in an ok reply (in a nak reply ".." is 01). The
// reply Match reads back is the one built here.
func (p Profile) Respond(cmd string, setID int, kind string, wire int) ([]byte, error) {
	c, ok := p.Commands[cmd]
	if !ok {
		return nil, ErrNoCommand
	}
	id, err := p.wireID(setID)
	if err != nil {
		return nil, err
	}
	var tpl string
	any := wire
	switch kind {
	case ReplyOK:
		if len(c.OK) > 0 {
			tpl = c.OK[0]
		}
	case ReplyRead:
		tpl = c.Read
	case ReplyNAK:
		any = 1
		if len(c.NAK) > 0 {
			tpl = c.NAK[0]
		} else if len(p.NAK) > 0 {
			tpl = p.NAK[0]
		}
		wire = 0
	}
	if tpl == "" {
		return nil, ErrNoCommand
	}
	toks, err := tokenise(tpl)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadProfile, err)
	}
	for i, t := range toks {
		if t.kind == tokAny {
			toks[i] = token{kind: tokLit, lit: []byte{byte(any)}}
		}
	}
	b, err := build(toks, p.SetID.Enc, id, wire, p.Checksum)
	if err != nil {
		return nil, ErrBadValue
	}
	return b, nil
}

// DecodeRequest reads a whole host frame, for a panel simulator: the command whose send template it is, set ID
// and checksum included, and the wire value in its {v} (0 for a command without one). Unlike matching the frames
// Encode builds, it also reads a frame whose value is outside what the profile would send, so a simulator can
// refuse that value as a panel does.
func (p Profile) DecodeRequest(setID int, frame []byte) (cmd string, wire int, ok bool) {
	id, err := p.wireID(setID)
	if err != nil {
		return "", 0, false
	}
	for _, n := range commandNames {
		c, has := p.Commands[n]
		if !has {
			continue
		}
		toks, err := tokenise(c.Send)
		if err != nil {
			continue
		}
		if v, _, ok := match(toks, p.SetID.Enc, id, p.Checksum, frame, nil); ok {
			return n, v, true
		}
	}
	return "", 0, false
}

// RequestPrefix reports whether b is the start (or the whole) of some frame the profile's send templates
// describe for setID, with any value in a {v} and any byte for {chk}: a simulator reading a request byte by
// byte keeps reading while it is.
func (p Profile) RequestPrefix(setID int, b []byte) bool {
	id, err := p.wireID(setID)
	if err != nil {
		return false
	}
	for _, n := range commandNames {
		c, has := p.Commands[n]
		if !has {
			continue
		}
		toks, err := tokenise(c.Send)
		if err != nil {
			continue
		}
		if matchPrefix(toks, p.SetID.Enc, id, b) {
			return true
		}
	}
	return false
}
