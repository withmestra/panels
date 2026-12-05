// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"errors"
	"strings"
)

// The template language, the whole of it:
//
//	AA        one literal byte, two hex digits
//	'text'    literal ASCII (0x20..0x7E); \r and \n are the only escapes
//	..        any one byte, in replies only
//	{id}      the set ID after setId.wire or setId.offset, in setId.enc
//	{v:ENC}   the command's value in encoding ENC (a capture in replies)
//	{chk}     the checksum byte, computed per checksum.type over checksum.from..to
//
// Tokens are separated by spaces. A quoted token may hold spaces. There is no
// expression, regex, repetition or alternation: every token but a "dec" slot has
// a fixed width, and replies are matched token by token with no backtracking.

// Encoding is how a number is written into a frame. The set is closed: a new
// encoding is a Go change with a golden test, never profile data.
type Encoding string

const (
	EncU8    Encoding = "u8"    // one byte
	EncU16BE Encoding = "u16be" // two bytes, big-endian
	EncHex2  Encoding = "hex2"  // two ASCII hex digits, lower case
	EncHEX2  Encoding = "HEX2"  // two ASCII hex digits, upper case
	EncHex4  Encoding = "hex4"  // four ASCII hex digits, lower case
	EncHEX4  Encoding = "HEX4"  // four ASCII hex digits, upper case
	EncDec   Encoding = "dec"   // ASCII decimal, no padding, 1..5 digits
	EncDec2  Encoding = "dec2"  // two ASCII decimal digits, zero-padded
	EncDec3  Encoding = "dec3"  // three ASCII decimal digits, zero-padded
)

// encMax is the largest value each encoding can carry; an unknown encoding is absent.
var encMax = map[Encoding]int{
	EncU8: 0xFF, EncU16BE: 0xFFFF,
	EncHex2: 0xFF, EncHEX2: 0xFF, EncHex4: 0xFFFF, EncHEX4: 0xFFFF,
	EncDec: 65535, EncDec2: 99, EncDec3: 999,
}

// encWidth is the min and max encoded width in bytes.
func encWidth(e Encoding) (lo, hi int) {
	switch e {
	case EncU8:
		return 1, 1
	case EncU16BE, EncHex2, EncHEX2, EncDec2:
		return 2, 2
	case EncHex4, EncHEX4:
		return 4, 4
	case EncDec3:
		return 3, 3
	case EncDec:
		return 1, 5
	}
	return 0, 0
}

var errEncode = errors.New("value does not fit the encoding")

// encode appends v in encoding e.
func encode(dst []byte, e Encoding, v int) ([]byte, error) {
	max, ok := encMax[e]
	if !ok || v < 0 || v > max {
		return dst, errEncode
	}
	const lower, upper = "0123456789abcdef", "0123456789ABCDEF"
	switch e {
	case EncU8:
		return append(dst, byte(v)), nil
	case EncU16BE:
		return append(dst, byte(v>>8), byte(v)), nil
	case EncHex2:
		return append(dst, lower[v>>4&0xF], lower[v&0xF]), nil
	case EncHEX2:
		return append(dst, upper[v>>4&0xF], upper[v&0xF]), nil
	case EncHex4:
		return append(dst, lower[v>>12&0xF], lower[v>>8&0xF], lower[v>>4&0xF], lower[v&0xF]), nil
	case EncHEX4:
		return append(dst, upper[v>>12&0xF], upper[v>>8&0xF], upper[v>>4&0xF], upper[v&0xF]), nil
	case EncDec2:
		return append(dst, byte('0'+v/10), byte('0'+v%10)), nil
	case EncDec3:
		return append(dst, byte('0'+v/100), byte('0'+v/10%10), byte('0'+v%10)), nil
	case EncDec:
		var tmp [5]byte
		i := len(tmp)
		for {
			i--
			tmp[i] = byte('0' + v%10)
			v /= 10
			if v == 0 {
				break
			}
		}
		return append(dst, tmp[i:]...), nil
	}
	return dst, errEncode
}

func hexDigit(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	}
	return 0, false
}

// decode reads one value in encoding e from the start of b. It returns the
// value and the bytes used, or ok false. Hex is read in either case, as the
// panels' own parsers do. It never reads past b.
func decode(b []byte, e Encoding) (v, n int, ok bool) {
	switch e {
	case EncU8:
		if len(b) < 1 {
			return 0, 0, false
		}
		return int(b[0]), 1, true
	case EncU16BE:
		if len(b) < 2 {
			return 0, 0, false
		}
		return int(b[0])<<8 | int(b[1]), 2, true
	case EncHex2, EncHEX2, EncHex4, EncHEX4:
		w, _ := encWidth(e)
		if len(b) < w {
			return 0, 0, false
		}
		for i := 0; i < w; i++ {
			d, ok := hexDigit(b[i])
			if !ok {
				return 0, 0, false
			}
			v = v<<4 | d
		}
		return v, w, true
	case EncDec2, EncDec3:
		w, _ := encWidth(e)
		if len(b) < w {
			return 0, 0, false
		}
		for i := 0; i < w; i++ {
			if b[i] < '0' || b[i] > '9' {
				return 0, 0, false
			}
			v = v*10 + int(b[i]-'0')
		}
		return v, w, true
	case EncDec:
		// Greedy, at most 5 digits: no backtracking.
		for n < len(b) && n < 5 && b[n] >= '0' && b[n] <= '9' {
			v = v*10 + int(b[n]-'0')
			n++
		}
		if n == 0 || v > encMax[EncDec] {
			return 0, 0, false
		}
		return v, n, true
	}
	return 0, 0, false
}

type tokKind int

const (
	tokLit tokKind = iota // literal bytes
	tokAny                // ..
	tokID                 // {id}
	tokVal                // {v:ENC}
	tokChk                // {chk}
)

type token struct {
	kind tokKind
	lit  []byte
	enc  Encoding // tokVal
}

// Tokenise errors. Messages name the problem, never the template text.
var (
	errEmptyTemplate = errors.New("empty template")
	errTooManyTokens = errors.New("too many tokens")
	errBadToken      = errors.New("bad token")
	errBadQuote      = errors.New("bad quoted text")
	errUnknownEnc    = errors.New("unknown encoding")
	errUnknownSlot   = errors.New("unknown slot")
)

// tokenise splits a template into tokens. It is a quote-aware scanner and
// bounded by MaxTemplateTokens.
func tokenise(s string) ([]token, error) {
	var out []token
	i := 0
	for {
		for i < len(s) && s[i] == ' ' {
			i++
		}
		if i >= len(s) {
			break
		}
		if len(out) >= MaxTemplateTokens {
			return nil, errTooManyTokens
		}
		var t token
		switch c := s[i]; {
		case c == '\'':
			i++
			var lit []byte
			closed := false
			for i < len(s) {
				c := s[i]
				if c == '\'' {
					closed = true
					i++
					break
				}
				if c == '\\' {
					if i+1 >= len(s) {
						return nil, errBadQuote
					}
					switch s[i+1] {
					case 'r':
						lit = append(lit, '\r')
					case 'n':
						lit = append(lit, '\n')
					default:
						return nil, errBadQuote
					}
					i += 2
					continue
				}
				if c < 0x20 || c > 0x7E {
					return nil, errBadQuote
				}
				lit = append(lit, c)
				i++
			}
			if !closed || len(lit) == 0 {
				return nil, errBadQuote
			}
			t = token{kind: tokLit, lit: lit}
		case c == '{':
			j := strings.IndexByte(s[i:], '}')
			if j < 0 {
				return nil, errBadToken
			}
			slot := s[i+1 : i+j]
			i += j + 1
			switch {
			case slot == "id":
				t = token{kind: tokID}
			case slot == "chk":
				t = token{kind: tokChk}
			case strings.HasPrefix(slot, "v:"):
				e := Encoding(slot[2:])
				if _, ok := encMax[e]; !ok {
					return nil, errUnknownEnc
				}
				t = token{kind: tokVal, enc: e}
			default:
				return nil, errUnknownSlot
			}
		default:
			if i+2 > len(s) {
				return nil, errBadToken
			}
			w := s[i : i+2]
			i += 2
			if w == ".." {
				t = token{kind: tokAny}
				break
			}
			hi, ok1 := hexDigit(w[0])
			lo, ok2 := hexDigit(w[1])
			if !ok1 || !ok2 {
				return nil, errBadToken
			}
			t = token{kind: tokLit, lit: []byte{byte(hi<<4 | lo)}}
		}
		if i < len(s) && s[i] != ' ' {
			return nil, errBadToken
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, errEmptyTemplate
	}
	return out, nil
}

// width is the min and max byte width of a token list; idEnc is the set ID's encoding.
func width(toks []token, idEnc Encoding) (lo, hi int) {
	for _, t := range toks {
		var a, b int
		switch t.kind {
		case tokLit:
			a, b = len(t.lit), len(t.lit)
		case tokAny, tokChk:
			a, b = 1, 1
		case tokID:
			a, b = encWidth(idEnc)
		case tokVal:
			a, b = encWidth(t.enc)
		}
		lo += a
		hi += b
	}
	return lo, hi
}

func count(toks []token, k tokKind) int {
	n := 0
	for _, t := range toks {
		if t.kind == k {
			n++
		}
	}
	return n
}

// checksum computes the checksum of b per type. Only called for a known type.
func checksum(typ string, b []byte) byte {
	var c byte
	switch typ {
	case ChecksumSum8:
		for _, x := range b {
			c += x
		}
	case ChecksumXor8:
		for _, x := range b {
			c ^= x
		}
	}
	return c
}

// chkRange resolves checksum.from and checksum.to against the byte offset of
// the checksum. to < 0 counts back from the checksum (-1 is the byte before it).
func chkRange(from, to, chkAt int) (lo, hi int, ok bool) {
	hi = to
	if to < 0 {
		hi = chkAt + to
	}
	if from < 0 || hi < from || hi >= chkAt {
		return 0, 0, false
	}
	return from, hi, true
}

// build encodes toks. id is the wire set ID; v is the wire value (unused without a {v}).
func build(toks []token, idEnc Encoding, id, v int, ck Checksum) ([]byte, error) {
	out := make([]byte, 0, 32)
	chkAt := -1
	var err error
	for _, t := range toks {
		switch t.kind {
		case tokLit:
			out = append(out, t.lit...)
		case tokID:
			out, err = encode(out, idEnc, id)
		case tokVal:
			out, err = encode(out, t.enc, v)
		case tokChk:
			chkAt = len(out)
			out = append(out, 0)
		default:
			return nil, errBadToken
		}
		if err != nil {
			return nil, err
		}
		if len(out) > MaxFrameBytes {
			return nil, errEncode
		}
	}
	if chkAt >= 0 {
		lo, hi, ok := chkRange(ck.From, ck.To, chkAt)
		if !ok {
			return nil, errEncode
		}
		out[chkAt] = checksum(ck.Type, out[lo:hi+1])
	}
	return out, nil
}

// match reports whether b is exactly the template toks, with the set ID id
// (wire value) and checksum ck. It returns the captured {v} value, if any. Each
// token is looked at once (steps counts them) and no position is revisited, so
// the work is bounded by the template's length whatever the reply holds.
func match(toks []token, idEnc Encoding, id int, ck Checksum, b []byte, steps *int) (v int, hasV, ok bool) {
	pos, chkAt := 0, -1
	for _, t := range toks {
		if steps != nil {
			*steps++
		}
		switch t.kind {
		case tokLit:
			if len(b)-pos < len(t.lit) || string(b[pos:pos+len(t.lit)]) != string(t.lit) {
				return 0, false, false
			}
			pos += len(t.lit)
		case tokAny:
			if pos >= len(b) {
				return 0, false, false
			}
			pos++
		case tokChk:
			if pos >= len(b) {
				return 0, false, false
			}
			chkAt = pos
			pos++
		case tokID:
			got, n, ok := decode(b[pos:], idEnc)
			if !ok || got != id {
				return 0, false, false
			}
			pos += n
		case tokVal:
			got, n, ok := decode(b[pos:], t.enc)
			if !ok {
				return 0, false, false
			}
			v, hasV = got, true
			pos += n
		}
	}
	if pos != len(b) {
		return 0, false, false
	}
	if chkAt >= 0 {
		lo, hi, ok := chkRange(ck.From, ck.To, chkAt)
		if !ok || checksum(ck.Type, b[lo:hi+1]) != b[chkAt] {
			return 0, false, false
		}
	}
	return v, hasV, true
}

// matchPrefix reports whether b is a prefix (or the whole) of a frame toks can describe, with the set ID id
// (wire value), any value in a {v} and any byte for {chk}. Like match it looks at each token once.
func matchPrefix(toks []token, idEnc Encoding, id int, b []byte) bool {
	pos := 0
	same := func(want []byte) bool { // want against what is left of b; running out of b is a prefix
		n := len(want)
		if left := len(b) - pos; left < n {
			n = left
		}
		if string(b[pos:pos+n]) != string(want[:n]) {
			return false
		}
		pos += n
		return true
	}
	for _, t := range toks {
		if pos == len(b) {
			return true
		}
		switch t.kind {
		case tokLit:
			if !same(t.lit) {
				return false
			}
		case tokAny, tokChk:
			pos++
		case tokID:
			want, err := encode(nil, idEnc, id)
			if err != nil || !same(want) {
				return false
			}
		case tokVal:
			lo, hi := encWidth(t.enc)
			n := 0
			for n < hi && pos < len(b) && valByte(t.enc, b[pos]) {
				n++
				pos++
			}
			if pos == len(b) {
				return true
			}
			if n < lo {
				return false
			}
		}
	}
	return pos == len(b)
}

// valByte reports whether c can appear in a value in encoding e.
func valByte(e Encoding, c byte) bool {
	switch e {
	case EncU8, EncU16BE:
		return true
	case EncHex2, EncHEX2, EncHex4, EncHEX4:
		_, ok := hexDigit(c)
		return ok
	}
	return c >= '0' && c <= '9'
}
