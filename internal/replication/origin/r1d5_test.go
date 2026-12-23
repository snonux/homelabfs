package origin

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

type counted struct {
	*memorySource
	max int
}

func (c *counted) ExpectGrants(n int) error {
	c.max = n
	return nil
}

// Room and memory over many sessions: denials and finished operations.
func TestR1d5Growth(t *testing.T) {
	w := newWorld(t)
	s := &counted{memorySource: w.source}
	w.o = w.newOrigin(s, 1)
	session := uid(0xc0)
	for i := range 40 {
		op := byte(i + 1)
		if _, err := w.o.Submit(ctx, w.request(op)); err != nil {
			t.Fatal(err)
		}
		w.deny(op, replyBusy, session)
		w.o.Away(session)
		session = uid(byte(0x40 + i))
		if err := w.o.Return(session, nil); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("nothing is out; room kept for %d operations, %d in the table", s.max, len(w.o.ops))
}

// A denial that belongs to another session, sender or header changes nothing;
// the same denial twice neither.
func TestR1d5ForeignDenial(t *testing.T) {
	w := newWorld(t)
	_, _ = w.o.Submit(ctx, w.request(0xad))
	c := w.published(record.NormalRef{}, record.NormalRef{}, record.SelectedRef{})
	c.Payload = record.RequestReply{Operation: uid(0xad), State: replyDenied}
	for _, edit := range []func(*record.ControlHeader){
		func(h *record.ControlHeader) { h.Sender = w.authority.OwnerPartner },
		func(h *record.ControlHeader) { h.Sender.Incarnation[0]++ },
		func(h *record.ControlHeader) { h.Receiver.Incarnation[0]++ },
		func(h *record.ControlHeader) { h.Authority[0]++ },
		func(h *record.ControlHeader) { h.Session = nextSession },
	} {
		d := c
		edit(&d.Header)
		w.o.Refused(d)
		if w.o.ops[uid(0xad)].refused {
			t.Fatal("taken")
		}
	}
	w.o.Refused(c)
	w.o.Refused(c)
	if !w.o.ops[uid(0xad)].refused {
		t.Fatal("not taken")
	}
	w.o.Away(uid(0xc0))
	if err := w.o.Return(nextSession, nil); err != nil {
		t.Fatal(err)
	}
	// The same ID again is the same denied claim: nothing is sent.
	n := w.peer.count()
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil || w.peer.count() != n {
		t.Fatalf("%v, sent %d", err, w.peer.count()-n)
	}
}

// Returns in a row, with a grant, an acceptance and a selection of an earlier
// session replayed after each.
func TestR1d5Replays(t *testing.T) {
	w := newWorld(t)
	var replays []func() error
	session := uid(0xc0)
	for i := range 6 {
		op := byte(0xa0 + i)
		grant, _ := w.staged2(op, uint64(i+1), session, &replays)
		_ = grant
		n := len(w.source.kinds(t))
		w.o.Away(session)
		for _, f := range replays {
			if err := f(); !errors.Is(err, ErrBlocked) {
				t.Fatalf("taken while away: %v", err)
			}
		}
		session = uid(byte(0x10 + i))
		if err := w.o.Return(session, w.cut()); err != nil {
			t.Fatal(err)
		}
		for _, f := range replays {
			_ = f()
		}
		if len(w.source.kinds(t)) != n {
			t.Fatal("a replay wrote a frame")
		}
		if st, _ := w.o.Status(uid(op)); st.State != Replied {
			t.Fatal(st)
		}
	}
}

// staged2 finishes op on session and keeps its messages.
func (w *world) staged2(op byte, serial uint64, session record.UUID, replays *[]func() error) (record.NormalRef, error) {
	w.t.Helper()
	must := func(f func() error) {
		w.t.Helper()
		if err := f(); err != nil {
			w.t.Fatal(err)
		}
		*replays = append(*replays, f)
	}
	if _, err := w.o.Submit(ctx, w.request(op)); err != nil {
		w.t.Fatal(err)
	}
	frame, grant := w.grant(op, serial, nil)
	must(func() error { return w.o.HandleGrant(ctx, frame) })
	prepared, _ := w.accept(op, serial, grant, 1, grant, 0)
	must(func() error { return w.o.HandleAcceptance(ctx, prepared) })
	_, choice := w.source.last(w.t)
	ca, accepted := w.accept(op, serial, grant, 2, choice, choice.Sequence)
	must(func() error { return w.o.HandleAcceptance(ctx, ca) })
	sel, cert := w.selection(op, serial, grant, choice, accepted, 1)
	must(func() error { return w.o.HandleSelection(ctx, sel) })
	_, result := w.source.last(w.t)
	ra, _ := w.accept(op, serial, grant, 3, result, result.Sequence)
	must(func() error { return w.o.HandleAcceptance(ctx, ra) })
	selected := record.SelectedRef{Slot: w.slot(serial), Certificate: cert}
	p := w.published(grant, result, selected)
	p.Header.Session = session
	must(func() error { return w.o.HandlePublished(ctx, p) })
	w.previous = &selected
	return grant, nil
}
