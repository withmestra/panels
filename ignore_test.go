// SPDX-License-Identifier: Apache-2.0

package panels_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"withmestra.com/panels"
	"withmestra.com/panels/profile"
)

// Ignore templates: unsolicited frames between a request and its answer. Sony BRAVIA Professional Displays,
// "Simple IP control": a Notify (*SN…) is sent "from the monitor" on an event, and the page's own power-off
// example shows "*SAPOWR…" followed by "*SNPOWR…".

const sonyNotifyPower = "*SNPOWR0000000000000000\n"

func TestSonyNotifyBeforeAnswerIsSkipped(t *testing.T) {
	sp := &stubPort{reply: []byte(sonyNotifyPower + "*SNAMUT0000000000000001\n" + "*SAAMUT0000000000000000\n")}
	d := panels.NewProfileDriver(sp, builtin(t, "sony"), 0, (&recSleeper{}).sleep)
	if err := d.SetMute(context.Background(), true); err != nil || len(sp.wrote) != 1 {
		t.Fatalf("err %v, %d writes", err, len(sp.wrote))
	}
}

func TestSonyNotifyThenSilenceTimesOut(t *testing.T) {
	sp := &stubPort{reply: []byte(sonyNotifyPower)}
	p := builtin(t, "sony")
	err := panels.NewProfileDriver(sp, p, 0, (&recSleeper{}).sleep).SetMute(context.Background(), true)
	if !errors.Is(err, panels.ErrTimeout) || len(sp.wrote) != p.Timing.Tries {
		t.Fatalf("err %v, %d writes", err, len(sp.wrote))
	}
}

// A query answer arriving after a notify is read as the query's answer, not lost.
func TestSonyNotifyBeforeQueryAnswer(t *testing.T) {
	sp := &seqPort{replies: [][]byte{[]byte(sonyNotifyPower + "*SAPOWR0000000000000001\n"), []byte("*SNPOWR0000000000000001\n*SAAMUT0000000000000001\n")}}
	st, err := panels.NewProfileDriver(sp, builtin(t, "sony"), 0, (&recSleeper{}).sleep).Query(context.Background())
	if err != nil || st.Power != "on" || st.Muted == nil || !*st.Muted {
		t.Fatalf("%+v %v", st, err)
	}
}

// At most MaxIgnoredFrames are skipped; the next one counts as the reply and is a bad reply.
func TestIgnoreIsBounded(t *testing.T) {
	reply := strings.Repeat(sonyNotifyPower, profile.MaxIgnoredFrames+1) + "*SAAMUT0000000000000000\n"
	sp := &stubPort{reply: []byte(reply)}
	err := panels.NewProfileDriver(sp, builtin(t, "sony"), 0, (&recSleeper{}).sleep).SetMute(context.Background(), true)
	if !errors.Is(err, panels.ErrBadReply) {
		t.Fatalf("err %v", err)
	}
	sp = &stubPort{reply: []byte(strings.Repeat(sonyNotifyPower, profile.MaxIgnoredFrames) + "*SAAMUT0000000000000000\n")}
	if err := panels.NewProfileDriver(sp, builtin(t, "sony"), 0, (&recSleeper{}).sleep).SetMute(context.Background(), true); err != nil {
		t.Fatalf("%d notifies: %v", profile.MaxIgnoredFrames, err)
	}
}

// An ignore template broad enough to match the real answer never swallows it: the command's own templates
// are tried first. Valid refuses such a template when a profile is accepted; opening a panel checks shape only
// (ValidShape), so this is the second line of defence.
func TestBroadIgnoreKeepsTheAnswer(t *testing.T) {
	p := builtin(t, "sony")
	p.Ignore = []string{"'*S' " + strings.Repeat(".. ", 21) + "'\\n'"}
	if err := p.ValidShape(); err != nil {
		t.Fatal(err)
	}
	for _, reply := range []string{"*SAAMUT0000000000000000\n", "*SAAMUTFFFFFFFFFFFFFFFF\n"} {
		sp := &stubPort{reply: []byte(reply)}
		err := panels.NewProfileDriver(sp, p, 0, (&recSleeper{}).sleep).SetMute(context.Background(), true)
		if reply[7] == '0' && err != nil {
			t.Errorf("answer %q: %v", reply, err)
		}
		if reply[7] == 'F' && !errors.Is(err, panels.ErrNAK) {
			t.Errorf("refusal %q: %v", reply, err)
		}
	}
	if p.Ignorable("mute", 0, []byte("*SAAMUT0000000000000000\n")) || !p.Ignorable("mute", 0, []byte(sonyNotifyPower)) {
		t.Fatal("Ignorable")
	}
}

// A profile without ignore templates still fails a notify as a bad reply, as before.
func TestNoIgnoreNotifyIsBadReply(t *testing.T) {
	p := builtin(t, "sony")
	p.Ignore = nil
	sp := &stubPort{reply: []byte(sonyNotifyPower + "*SAAMUT0000000000000000\n")}
	if err := panels.NewProfileDriver(sp, p, 0, (&recSleeper{}).sleep).SetMute(context.Background(), true); !errors.Is(err, panels.ErrBadReply) {
		t.Fatalf("err %v", err)
	}
}
