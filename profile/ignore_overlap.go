// SPDX-License-Identifier: Apache-2.0

package profile

import "fmt"

// An ignore template names frames the engine skips while it waits for an answer. A template that could also
// match one of the profile's own replies is refused, so that a panel's quick wrong answer (a read whose value is
// out of range, say) is never swallowed as unsolicited and turned into a timeout. The test is exact for the
// template language: two templates overlap when some byte string matches both.
//
// The check runs where a profile is accepted from a user (Parse, and a copy), never where a stored or built-in
// profile is read: ValidShape is what those paths run, and Valid is ValidShape plus this check.

// MaxOverlapSteps bounds the work of the ignore check for one profile. SECURITY LIMIT: a profile whose check
// would need more is refused as too complex, so the check fails closed and never runs long. A step is about one 64-bit word of work. TestOverlapWorstCaseFitsTheBudget measures a 12 KB
// worst case well inside it.
const MaxOverlapSteps = 1 << 24

// byteSet is a set of byte values.
type byteSet [4]uint64

func (s *byteSet) add(b byte)          { s[b>>6] |= 1 << (b & 63) }
func (s byteSet) meets(t byteSet) bool { return s[0]&t[0]|s[1]&t[1]|s[2]&t[2]|s[3]&t[3] != 0 }

func setOf(f func(b byte) bool) byteSet {
	var s byteSet
	for i := 0; i < 256; i++ {
		if f(byte(i)) {
			s.add(byte(i))
		}
	}
	return s
}

var (
	anyByte    = setOf(func(byte) bool { return true })
	digitBytes = setOf(func(b byte) bool { return b >= '0' && b <= '9' })
	hexBytes   = setOf(func(b byte) bool { _, ok := hexDigit(b); return ok })
)

// slot is one byte position of a template: the bytes it accepts, and whether it may be left out (the 2nd to 5th
// digit of a "dec" value).
type slot struct {
	accepts  byteSet
	optional bool
}

// slotsOf flattens a template's tokens into byte slots.
func slotsOf(toks []token, idEnc Encoding) []slot {
	var out []slot
	enc := func(e Encoding) {
		lo, hi := encWidth(e)
		s := anyByte
		switch e {
		case EncHex2, EncHEX2, EncHex4, EncHEX4:
			s = hexBytes
		case EncDec, EncDec2, EncDec3:
			s = digitBytes
		}
		for i := 0; i < hi; i++ {
			out = append(out, slot{accepts: s, optional: i >= lo})
		}
	}
	for _, t := range toks {
		switch t.kind {
		case tokLit:
			for _, c := range t.lit {
				var s byteSet
				s.add(c)
				out = append(out, slot{accepts: s})
			}
		case tokAny, tokChk:
			out = append(out, slot{accepts: anyByte})
		case tokID:
			enc(idEnc)
		case tokVal:
			enc(t.enc)
		}
	}
	return out
}

// column is one reply template made ready for the walk: its slots, its optional slots as a row of bits, and for
// each set of bytes asked about so far, the row of its slots that accept one of them.
type column struct {
	slots []slot
	words int
	opt   []uint64
	meet  map[byteSet][]uint64
}

// overlapper checks templates pairwise. It remembers every template's slots, every reply's column and every
// pair's answer, and counts its steps against a budget.
type overlapper struct {
	idEnc         Encoding
	steps, budget int
	slots         map[string][]slot
	cols          map[string]*column
	pairs         map[[2]string]bool
}

func newOverlapper(idEnc Encoding, budget int) *overlapper {
	return &overlapper{idEnc: idEnc, budget: budget, slots: map[string][]slot{}, cols: map[string]*column{}, pairs: map[[2]string]bool{}}
}

func (o *overlapper) slotsFor(t string, toks []token) []slot {
	s, ok := o.slots[t]
	if !ok {
		s = slotsOf(toks, o.idEnc)
		o.slots[t] = s
		o.steps += len(s)
	}
	return s
}

func (o *overlapper) columnFor(t string, toks []token) *column {
	if c, ok := o.cols[t]; ok {
		return c
	}
	y := o.slotsFor(t, toks)
	c := &column{slots: y, words: len(y)/64 + 1, meet: map[byteSet][]uint64{}}
	c.opt = make([]uint64, c.words)
	for j, s := range y {
		if s.optional {
			c.opt[j>>6] |= 1 << (j & 63)
		}
	}
	o.cols[t] = c
	return c
}

// meetRow is the row of c's slots that accept a byte of s.
func (o *overlapper) meetRow(c *column, s byteSet) []uint64 {
	if r, ok := c.meet[s]; ok {
		return r
	}
	r := make([]uint64, c.words)
	for j, y := range c.slots {
		if y.accepts.meets(s) {
			r[j>>6] |= 1 << (j & 63)
		}
	}
	o.steps += len(c.slots)
	c.meet[s] = r
	return r
}

// overlap reports whether some byte string matches both templates; ok is false when the budget ran out first.
// It walks a's slots in order, carrying as a row of bits the set of b's positions the same bytes can reach: an
// optional slot of either may be skipped, and a slot of a and a slot of b that accept a common byte move on
// together. The bytes match both when b's end is in the row at a's end.
func (o *overlapper) overlap(a, b string, at, bt []token) (overlaps, ok bool) {
	key := [2]string{a, b}
	if r, seen := o.pairs[key]; seen {
		return r, true
	}
	x, c := o.slotsFor(a, at), o.columnFor(b, bt)
	m, w := len(c.slots), c.words
	cur, next := make([]uint64, w), make([]uint64, w)
	cur[0] = 1
	for i := 0; ; i++ {
		// Close the row under b's optional slots: a position on one may move past it.
		for changed := true; changed; {
			changed = false
			var carry uint64
			for k := 0; k < w; k++ {
				v := cur[k] & c.opt[k]
				t := v<<1 | carry
				carry = v >> 63
				if t&^cur[k] != 0 {
					cur[k] |= t
					changed = true
				}
			}
			o.steps += w
		}
		if o.steps > o.budget {
			return false, false
		}
		empty := true
		for _, v := range cur {
			if v != 0 {
				empty = false
				break
			}
		}
		if empty || i == len(x) {
			r := !empty && cur[m>>6]&(1<<(m&63)) != 0
			o.pairs[key] = r
			return r, true
		}
		meet := o.meetRow(c, x[i].accepts)
		var carry uint64
		for k := 0; k < w; k++ {
			v := cur[k] & meet[k]
			next[k] = v<<1 | carry
			carry = v >> 63
			if x[i].optional {
				next[k] |= cur[k]
			}
		}
		o.steps += w
		cur, next = next, cur
	}
}

// validIgnoreApart refuses an ignore template that also matches a reply template of the profile, or one whose
// check would take more than MaxOverlapSteps.
func (p Profile) validIgnoreApart() error {
	_, err := p.ignoreApart(MaxOverlapSteps)
	return err
}

// ignoreApart is validIgnoreApart with its budget; it also says how many steps it took.
func (p Profile) ignoreApart(budget int) (int, error) {
	o := newOverlapper(p.SetID.Enc, budget)
	for i, s := range p.Ignore {
		a, err := tokenise(s)
		if err != nil {
			continue // validReplyTemplate has already refused it
		}
		path := fmt.Sprintf("ignore[%d]", i)
		check := func(where, t string) error {
			b, err := tokenise(t)
			if err != nil {
				return nil
			}
			hit, ok := o.overlap(s, t, a, b)
			if !ok {
				return bad(path, "too complex to check against the replies: use fewer or shorter templates")
			}
			if hit {
				return bad(path, "also matches a reply of "+where+": make it narrower")
			}
			return nil
		}
		for _, t := range p.NAK {
			if err := check("the profile's nak", t); err != nil {
				return o.steps, err
			}
		}
		for _, n := range commandNames {
			c, ok := p.Commands[n]
			if !ok {
				continue
			}
			for _, t := range append(append([]string(nil), c.OK...), c.NAK...) {
				if err := check(n, t); err != nil {
					return o.steps, err
				}
			}
			if c.Read != "" {
				if err := check(n, c.Read); err != nil {
					return o.steps, err
				}
			}
		}
	}
	return o.steps, nil
}
