package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
)

// Review of T6 slice 6f-2 (2145cc81). The right of B is stopped at each time that B takes it in turn. B
// looks at nothing and changes nothing of its roles without the right, but to end them; and no acceptance
// leaves from the refusal on, also not one that was made just before it and waits to be sent.
func TestReviewT66f2BDoesNothingWithoutItsRight(t *testing.T) {
	for at := 1; ; at++ {
		w := newWired(t)
		asked, inside, refused := 0, 0, -1
		c := orderwire.Config{Self: launchB, Authority: w.authority, Partner: w.b,
			Locked: func(_ context.Context, step func() error) error {
				if inside == 0 && refused < 0 {
					t.Errorf("stopped at %d: a step of B's roles without the right", at)
				}
				return step()
			},
			Deliver: func(_ context.Context, m origintxn.Message) error { return w.handle(m) },
			Right: func() (func(), error) {
				if asked++; asked >= at {
					if refused < 0 {
						refused = len(w.log)
					}
					return nil, errors.New("stopped")
				}
				inside++
				return func() { inside-- }, nil
			}}
		var err error
		if w.ends[launchB], err = orderwire.New(c); err != nil {
			t.Fatal(err)
		}
		w.connectAll()
		for _, begin := range []func(){func() { w.setup(launchA) }, func() { w.rename(launchA, 1) }} {
			if w.b.Known().Lost {
				break
			}
			begin()
			for range 40 {
				if _, err := w.advance(); err != nil {
					t.Fatal(err)
				}
			}
		}
		if refused < 0 {
			return
		}
		if slices.Contains(w.log[refused:], fmt.Sprint("phase ", record.NormalAcceptanceKind)) {
			t.Errorf("stopped at %d: an acceptance left without the right: %q", at, w.log[refused:])
		}
	}
}
