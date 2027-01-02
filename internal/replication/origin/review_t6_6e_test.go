package origin

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Review of T6 slice 6e (1ab9f6a7). This file uses nothing that the slice added, so that it can
// run on the origin before it as well: the constants below come from there.

// reviewSource is the traced journal with faults: no room for a frame or for a grant.
type reviewSource struct {
	tracedSource
	full, crowded *bool
}

func (s reviewSource) Admits(frame []byte) error {
	_ = s.tracedSource.Admits(frame)
	if *s.full {
		return segment.ErrNoRoom
	}
	return nil
}

func (s reviewSource) ExpectGrants(n int) error {
	_ = s.tracedSource.ExpectGrants(n)
	if *s.crowded {
		return segment.ErrNoRoom
	}
	return nil
}

// reviewShared is the stream of a remote origin that others on its node append to: what a
// daemon has (normalnode's remoteStream).
type reviewShared struct {
	*sequencer.StreamAllocator
	reviewSource
}

func (s reviewShared) Admits(frame []byte) error { return s.reviewSource.Admits(frame) }

type reviewOp struct {
	serial                uint64
	grant                 record.NormalRef
	frame, prepared, chos []byte
	accept                record.NormalRef
	sel                   []byte
	cut                   record.SelectedRef
}

// reviewLife drives an origin at random, with faults, and returns the trace.
func reviewLife(t *testing.T, seed uint64, kind int, edit func(*traced, *Config)) *traced {
	rng := rand.New(rand.NewPCG(seed, 66))
	var full, crowded, fail bool
	r := newTraced(t, kind == 1, func(r *traced, c *Config) {
		src := reviewSource{tracedSource{r}, &full, &crowded}
		if kind != 1 {
			c.Source = src
		}
		if kind == 2 {
			alloc, err := sequencer.NewStreamAllocator(r.origin, 1, src)
			if err != nil {
				t.Fatal(err)
			}
			c.Source, c.Next, c.Shared, c.RemoteShared = nil, 0, reviewShared{alloc, src}, true
		}
		c.Resume = seed%4 != 0
		if edit != nil {
			edit(r, c)
		}
	})
	r.source.fail = func(record.NormalRecord) bool { return fail }
	ops := map[byte]*reviewOp{}
	serial, session := uint64(1), byte(0xc0)
	var open byte // the op whose slot is open
	for range 150 {
		full, crowded, fail, r.peer.fail = rng.IntN(25) == 0, rng.IntN(25) == 0, rng.IntN(600) == 0, nil
		switch rng.IntN(30) {
		case 0:
			r.peer.fail = errors.New("lost")
		case 1:
			r.peer.fail = fmt.Errorf("%w: gone", ErrNotSent)
		}
		op := byte(0xa0 + rng.IntN(8))
		if open != 0 && rng.IntN(3) > 0 {
			op = open
		}
		x := ops[op]
		if x == nil {
			x = &reviewOp{}
			ops[op] = x
		}
		accept := func(phase uint8, target record.NormalRef, through uint64) ([]byte, record.NormalRef) {
			return r.from(op, record.MemoryAcceptance{Grant: x.grant, Slot: r.slot(x.serial), Origin: r.origin, Recipient: r.o.m, Phase: phase, Target: target, DurableThrough: through, Dependencies: []record.NormalRef{target}})
		}
		choice, outcome := r.frameOf(op, record.NormalChoiceKind)
		result, _ := r.frameOf(op, record.NormalResultKind)
		switch what := rng.IntN(24); what {
		case 0, 1, 2:
			st, err := r.o.Submit(ctx, r.request(op))
			r.got("submit", st.State, err)
		case 3:
			q := r.request(op)
			q.Credentials.UID++
			r.got("another claim", nil, second(r.o.Submit(ctx, q)))
		case 4, 5, 6:
			if x.frame == nil && open == 0 {
				x.serial = serial
				x.frame, x.grant = r.grant(op, serial, r.toM)
				open = op
				serial++
			}
			if x.frame != nil {
				r.got("grant", nil, r.o.HandleGrant(ctx, x.frame))
			}
		case 7, 8, 9:
			if x.frame != nil {
				if x.prepared == nil {
					x.prepared, _ = accept(1, x.grant, 0)
				}
				r.got("prepared", nil, r.o.HandleAcceptance(ctx, x.prepared))
			}
		case 10, 11:
			if outcome != 0 {
				if x.chos == nil {
					x.chos, x.accept = accept(2, choice, choice.Sequence)
				}
				r.got("chosen", nil, r.o.HandleAcceptance(ctx, x.chos))
			}
		case 12, 13, 14:
			if x.chos != nil {
				if x.sel == nil {
					var ref record.NormalRef
					x.sel, ref = r.selection(op, x.serial, x.grant, choice, x.accept, outcome)
					x.cut = record.SelectedRef{Slot: r.slot(x.serial), Certificate: ref}
				}
				r.got("selection", nil, r.o.HandleSelection(ctx, x.sel))
			}
		case 15, 16:
			if result.Sequence != 0 && x.sel != nil {
				p := r.published(x.grant, result, x.cut)
				p.Header = r.o.peerHeader()
				r.got("published", nil, r.o.HandlePublished(ctx, p))
				if open == op {
					open, r.previous = 0, &x.cut
				}
			}
		case 17, 18:
			if result.Sequence != 0 {
				last, _ := accept(3, result, result.Sequence)
				r.got("result", nil, r.o.HandleAcceptance(ctx, last))
			}
		case 19:
			r.got("cancel", nil, second(r.o.Cancel(ctx, uid(op))))
			if x.frame == nil && rng.IntN(2) == 0 {
				r.got("withdrawn", nil, r.o.HandleCancelReply(record.NormalControl{Header: r.o.peerHeader(), Payload: record.CancelReply{Operation: uid(op), State: 1}}))
			}
		case 20:
			if x.frame == nil {
				r.o.Refused(record.NormalControl{Header: r.o.peerHeader(), Payload: record.RequestReply{Operation: uid(op), State: 2, Code: uint16(fsapi.NotFound)}})
			}
		case 21: // the order in which more than one goes on is that of a map
			if r.o.open() <= 1 {
				r.o.Away(uid(session))
				r.got("away", nil, r.o.Blocked())
				st, err := r.o.Submit(ctx, r.request(op))
				r.got("submit away", st.State, err)
				r.got("cancel away", nil, second(r.o.Cancel(ctx, uid(op))))
				session++
				if err := r.o.Return(uid(session), r.previous); err != nil {
					r.got("return", nil, err)
				}
				r.got("resume", nil, r.o.Resume(ctx))
			}
		case 22:
			switch rng.IntN(4) {
			case 0:
				if r.o.open() <= 1 {
					n, err := r.o.Drain(ctx)
					r.got("drain", n, err)
				}
			case 1:
				r.o.ForgetAnswered()
			case 2:
				b := uid(byte(0xb1 + rng.IntN(3)))
				st, err := r.o.SubmitBarrier(ctx, b, FileSync)
				r.got("barrier", st.State, err)
				body := r.body(1, 1)
				body.Origin, body.Recipient, body.Sources = r.origin, r.o.m, body.Sources[1:]
				r.got("barrier body", nil, r.o.HandleBarrier(ctx, b, body))
				if st, _ := r.o.BarrierStatus(b); st.Barrier != nil {
					r.got("barrier done", nil, r.o.HandleBarrierDone(ctx, b, st.Barrier, fsapi.OK))
				}
			case 3:
				if rng.IntN(9) == 0 {
					r.o.Revoke(errors.New("released"))
				}
			}
		case 23:
			r.got("unresolved", len(r.o.Unresolved()), r.o.Blocked())
		}
		r.waits(op)
		if y := r.o.ops[uid(op)]; y != nil && y.finished {
			st, err := r.o.Wait(ctx, uid(op))
			r.got("hears", st.State, err)
		}
	}
	for _, f := range r.source.frames {
		r.lines = append(r.lines, fmt.Sprintf("stream %x", short(f)))
	}
	return r
}

// By kind: remote, A's own, remote on a shared stream (the same trace). From the origin before
// the slice (2d9b911f) until 2026-12-27, when a barrier that lost its session stopped keeping
// the origin away (9b5): 7dad1ff1ef127e23, 4f701f4fe78d2f24. With inDoubt counting such a
// barrier again, the lives still give those, so nothing else changed.
// Until 2027-01-01 Resume sent the operations in doubt before the barriers that were lost: 86a0e2ef341b1591 for the remote ones. With
// that order put back the lives still give those. A's own origin has no session to lose, so its trace is the same.
var reviewBefore = [3]string{"9bd39cd1b6fc6407", "b443cbd02a78c2f1", "9bd39cd1b6fc6407"}

func reviewSum(t *testing.T, kind int, edit func(*traced, *Config)) (sum string, words map[string]int) {
	h, words := sha256.New(), map[string]int{}
	for seed := range uint64(30) {
		for _, l := range reviewLife(t, seed, kind, edit).lines {
			_, _ = fmt.Fprintln(h, l)
			for _, w := range []string{"stream full", "uncertain", "not sent", "released", "session with", "already committed", "conflict", "barrier done", "lost", "hears 7"} {
				if strings.Contains(l, w) {
					words[w]++
				}
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), words
}

func TestReviewT66eRandomLivesAreAsBefore(t *testing.T) {
	for kind, want := range reviewBefore {
		if got, words := reviewSum(t, kind, nil); got != want {
			t.Errorf("kind %d: %q, want %q, %v", kind, got, want, words)
		} else {
			t.Log(kind, words)
		}
	}
}
