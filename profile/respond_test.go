// SPDX-License-Identifier: Apache-2.0

package profile

import "testing"

// The hexLength end reads NEC's ASCII-hex message length (External Control M series Rev.1.1 §4.1.1): the
// §6.1.2 reply is 7 header bytes, an 18-byte message ('1' '2' = 12h) and BCC, CR: 27 bytes. A BCC of 0Dh does
// not end it early, as a CR terminator would.
func TestHexLengthEnd(t *testing.T) {
	p := Profile{Reply: ReplyRule{End: ReplyEnd{Kind: EndHexLength, At: 5, Plus: 9}, MaxBytes: 64},
		Commands: map[string]Command{"powerQuery": {Read: "01 '00' 'A' 'D12' 02 {v:HEX4} 03 {chk} 0D"}}}
	frame := []byte("\x01" + "00AD12" + "\x02" + "000010000064" + "0032" + "\x03" + "\x0D" + "\r")
	if len(frame) != 27 {
		t.Fatalf("frame is %d bytes", len(frame))
	}
	for i := 1; i < len(frame); i++ {
		if p.Complete(frame[:i]) {
			t.Fatalf("complete after %d bytes", i)
		}
	}
	if !p.Complete(frame) {
		t.Fatal("whole frame not complete")
	}
	if !p.Complete([]byte("\x01" + "00ADZZ")) {
		t.Fatal("a non-hex length waits instead of failing")
	}
}

func TestDecodeRequestReadsAnyValue(t *testing.T) {
	p := fixture(t, "mdc.json")
	frame := []byte{0xAA, 0x58, 0x01, 0x01, 101, 0}
	for _, c := range frame[1:5] {
		frame[5] += c
	}
	cmd, wire, ok := p.DecodeRequest(1, frame)
	if !ok || cmd != "brightness" || wire != 101 {
		t.Fatalf("got %q %d %v", cmd, wire, ok)
	}
	if _, _, ok := p.DecodeRequest(2, frame); ok {
		t.Fatal("another set's request decoded")
	}
	bad := append([]byte(nil), frame...)
	bad[5]++
	if _, _, ok := p.DecodeRequest(1, bad); ok {
		t.Fatal("bad checksum decoded")
	}
	for i := 1; i <= len(frame); i++ {
		if !p.RequestPrefix(1, frame[:i]) {
			t.Fatalf("prefix of %d bytes refused", i)
		}
	}
	if p.RequestPrefix(1, []byte{0xAA, 0x77}) || p.RequestPrefix(1, append(frame, 0)) {
		t.Fatal("non-request taken as a prefix")
	}
	lg := fixture(t, "lg.json")
	if !lg.RequestPrefix(1, []byte("mg 01 6")) || lg.RequestPrefix(1, []byte("mg 01 6z")) {
		t.Fatal("hex value prefix")
	}
}
