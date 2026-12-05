// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// An ignore template that could also match one of the profile's own replies is refused: a quick wrong answer
// must not be skipped as a notify and turned into a timeout.
func TestIgnoreRefusedWhenItMatchesAReply(t *testing.T) {
	base, _ := Builtin("sony")
	if err := base.Valid(); err != nil {
		t.Fatal(err)
	}
	wild := strings.Repeat(" ..", 20)
	for name, tmpl := range map[string]string{
		"any frame":                  "'*S'" + strings.Repeat(" ..", 22),
		"the answers to a query":     "'*SA'" + strings.Repeat(" ..", 20) + " '\\n'",
		"a power answer's own shape": "'*SAPOWR'" + strings.Repeat(" ..", 16) + " '\\n'",
		"a digit run for a read":     "'*SAPOWR00000000000000' .. .. '\\n'",
	} {
		p := base
		p.Ignore = []string{tmpl}
		err := p.Valid()
		if !errors.Is(err, ErrBadProfile) || !strings.Contains(err.Error(), "ignore[0]") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Narrow ones stay valid: another prefix, or a shape no reply has.
	for name, tmpl := range map[string]string{
		"sony's own notify":                       "'*SN'" + wild + " '\\n'",
		"a different prefix":                      "'*SX'" + wild + " '\\n'",
		"digits where the read wants a separator": "'*SAPOWR00000000000000' 'xx' '\\n'",
	} {
		p := base
		p.Ignore = []string{tmpl}
		if err := p.Valid(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A dec capture only overlaps digit runs.
	p := base
	p.Ignore = []string{"'*SAPOWR00000000000000' '1' '2' '\\n'"}
	if err := p.Valid(); err == nil {
		t.Error("a two-digit value is a power read, but was accepted as an ignore")
	}
}

func TestEveryBuiltinKeepsItsIgnoreApart(t *testing.T) {
	for _, p := range Builtins() {
		if err := p.validIgnoreApart(); err != nil {
			t.Errorf("%s: %v", p.ID, err)
		}
	}
}

// worstOverlapProfile is a valid ~12 KB profile built to make the ignore check work hardest: a decimal set ID
// (each {id} is 1 to 5 digits, so every position of one template lines up with many of another's), 4 ignore
// templates and 24 distinct ok and nak templates of 90 {id}s each, all sharing their start so no walk ends
// early, and all ending differently so none overlaps.
func worstOverlapProfile(t *testing.T) Profile {
	t.Helper()
	p, _ := Builtin("lg")
	p.ID, p.Ignore, p.NAK = "worst", nil, nil
	p.SetID.Enc = EncDec
	ids := strings.Repeat("{id} ", 90)
	n := 0
	tmpl := func(end string) string { return "'a ' " + ids + "'" + end + "x'" }
	cmds := map[string]Command{}
	for name, c := range p.Commands {
		cmds[name] = c
	}
	for _, name := range []string{"powerOn", "powerOff", "input", "brightness", "volume", "mute"} {
		c := cmds[name]
		c.OK, c.NAK = nil, nil
		for k := 0; k < 2; k++ {
			c.OK = append(c.OK, tmpl(fmt.Sprintf("K%02d", n)))
			c.NAK = append(c.NAK, tmpl(fmt.Sprintf("N%02d", n)))
			n++
		}
		cmds[name] = c
	}
	p.Commands = cmds
	for k := 0; k < MaxIgnore; k++ {
		p.Ignore = append(p.Ignore, tmpl(fmt.Sprintf("I%02d", k)))
	}
	if err := p.ValidShape(); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 12<<10 || len(b) > MaxProfileBytes {
		t.Fatalf("worst case is %d bytes; want about 12 KB", len(b))
	}
	return p
}

// The ignore check of a worst-case profile fits its step budget (counted, never timed), and really walks:
// the steps are well above what a short-cut would take.
func TestOverlapWorstCaseFitsTheBudget(t *testing.T) {
	p := worstOverlapProfile(t)
	steps, err := p.ignoreApart(MaxOverlapSteps)
	if err != nil {
		t.Fatal(err)
	}
	if steps > MaxOverlapSteps/4 {
		t.Errorf("%d steps; want well inside the budget of %d", steps, MaxOverlapSteps)
	}
	if steps < 100_000 {
		t.Errorf("%d steps: the walk did not run the whole templates", steps)
	}
	t.Logf("%d steps of %d", steps, MaxOverlapSteps)
	if _, err := Parse(mustJSON(t, p)); err != nil {
		t.Fatal(err)
	}
}

// Past the budget the check refuses: it fails closed, never accepts unchecked.
func TestOverlapPastTheBudgetIsRefused(t *testing.T) {
	p := worstOverlapProfile(t)
	_, err := p.ignoreApart(10_000)
	if !errors.Is(err, ErrBadProfile) || !strings.Contains(err.Error(), "ignore[0]: too complex") {
		t.Fatalf("got %v", err)
	}
}

// A stored or built-in profile's structural check skips the overlap check; Valid runs it.
func TestValidShapeLeavesOutTheOverlapCheck(t *testing.T) {
	p, _ := Builtin("sony")
	p.Ignore = []string{"'*S'" + strings.Repeat(" ..", 22)}
	if err := p.ValidShape(); err != nil {
		t.Fatalf("ValidShape: %v", err)
	}
	if err := p.Valid(); err == nil {
		t.Fatal("Valid accepted an ignore that matches every reply")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A true overlap that spans many 64-bit words of the walk is still found: carries between words, in the skip
// closure and in the step, never lose a position (which would accept an overlapping ignore, failing open).
func TestOverlapFoundAcrossWords(t *testing.T) {
	p := worstOverlapProfile(t)
	ok0 := p.Commands["powerOn"].OK[0]
	for name, ign := range map[string]string{
		"94 ids against 90, the same ending": "'a ' " + strings.Repeat("{id} ", 94) + "'K00x'",
		"the reply itself":                   ok0,
	} {
		q := p
		q.Ignore = append([]string{ign}, p.Ignore[1:]...)
		err := q.Valid()
		if !errors.Is(err, ErrBadProfile) || !strings.Contains(err.Error(), "ignore[0]: also matches") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The only way through skips optional digits from position 63 to 64 of the reply, across a word boundary.
	q := p
	b62 := strings.Repeat("b", 62)
	cmds := map[string]Command{}
	for k, c := range p.Commands {
		cmds[k] = c
	}
	on := cmds["powerOn"]
	on.OK = append(append([]string(nil), on.OK...), "'"+b62+"' {id} 'x'")
	cmds["powerOn"] = on
	q.Commands = cmds
	q.Ignore = append([]string{"'" + b62 + "5x'"}, p.Ignore[1:]...)
	if err := q.Valid(); err == nil || !strings.Contains(err.Error(), "ignore[0]: also matches") {
		t.Errorf("a skip across a word: %v", err)
	}
	// The same bytes written as two literals still meet; another ending never does.
	q = p
	q.Ignore = append([]string{"'a ' " + strings.Repeat("{id} ", 93) + "'K00' 'x'"}, p.Ignore[1:]...)
	if err := q.Valid(); err == nil || !strings.Contains(err.Error(), "also matches") {
		t.Errorf("split literal: %v", err)
	}
	q.Ignore = append([]string{"'a ' " + strings.Repeat("{id} ", 94) + "'Q00x'"}, p.Ignore[1:]...)
	if err := q.Valid(); err != nil {
		t.Errorf("a different ending: %v", err)
	}
}
