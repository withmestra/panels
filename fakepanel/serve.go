// SPDX-License-Identifier: Apache-2.0

package fakepanel

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"

	"withmestra.com/panels/profile"
)

// Serve plays a panel that speaks the built-in profile model (see CanPlay) on the TCP address listen, until ctx is done. It
// writes one line to log for the address it listens on and one for every frame it receives, with its answer and
// the panel's state. setID is the panel's set ID and on says whether it starts powered on. A control tool that
// refuses its own gateway and its own address needs listen to be neither.
func Serve(ctx context.Context, model string, listen string, setID int, on bool, log io.Writer) error {
	p, ok := profile.Builtin(model)
	if !ok {
		return fmt.Errorf("fakepanel: no built-in profile %q", model)
	}
	return ServeProfile(ctx, p, listen, setID, on, log)
}

// ServeProfile is Serve for any profile, such as one read from a user's file: it plays a panel that speaks p on the TCP
// address listen until ctx is done. p must pass CanPlayProfile.
func ServeProfile(ctx context.Context, prof profile.Profile, listen string, setID int, on bool, log io.Writer) error {
	if !CanPlayProfile(prof) {
		return fmt.Errorf("fakepanel: cannot play %q", prof.ID)
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	if log == nil {
		log = io.Discard
	}
	log = &lockedWriter{w: log}
	p := &Panel{Model: prof.ID, Profile: prof, SetID: setID, Power: on, Input: "hdmi1"}
	p.OnFrame = func(in, out []byte) {
		power, input, brightness, volume, muted := p.State()
		fmt.Fprintf(log, "in % X  out % X  power=%v input=%s brightness=%d volume=%d muted=%v\n", in, out, power, input, brightness, volume, muted)
	}
	fmt.Fprintf(log, "fakepanel: %s set %d on %s\n", prof.ID, setID, ln.Addr())
	return p.ServeLAN(ctx, ln)
}

// lockedWriter serialises writes: frames from several connections log at once.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}
