package origin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// traced writes down every call that an origin makes to its journal and its peer, with the bytes
// and with whether the origin's lock is held, and what every call to the origin gave back.
type traced struct {
	*world
	lines []string
	each  func(inside bool) // before a line is written, or nil; inside a call to the origin
	last  func()            // before the origin forgets, or nil

	lastDone []record.UUID // what was done then
}

func (r *traced) note(format string, args ...any) {
	if r.each != nil {
		r.each(true)
	}
	lock := "free"
	if r.o == nil || !r.o.mu.TryLock() {
		lock = "held"
	} else {
		r.o.mu.Unlock()
	}
	r.lines = append(r.lines, lock+" "+fmt.Sprintf(format, args...))
}

func (r *traced) got(what string, st any, err error) {
	if r.each != nil {
		r.each(false)
	}
	r.lines = append(r.lines, fmt.Sprintf("-> %s %+v %v", what, st, err))
}

type tracedSource struct{ r *traced }

func (s tracedSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	s.r.note("append %x", short(frame))
	return s.r.source.Append(ctx, frame)
}

func (s tracedSource) Admits(frame []byte) error {
	s.r.note("admits %x", short(frame))
	return nil
}

func (s tracedSource) ExpectGrants(n int) error {
	s.r.note("expect %d", n)
	return nil
}

type tracedPeer struct{ r *traced }

func (p tracedPeer) Data(ctx context.Context, to record.Launch, frame []byte) error {
	// The send of a fragment runs beside its append, so it is written down with it (settled).
	if ref, _ := record.NormalReference(frame); ref.Kind != record.NormalFragmentKind {
		p.r.note("data %s %x", to.Node, short(frame))
	}
	return p.r.peer.Data(ctx, to, frame)
}

func (p tracedPeer) Control(ctx context.Context, to record.Launch, c record.NormalControl) error {
	b, err := record.EncodeControl(c)
	p.r.note("control %s %x %v", to.Node, short(b), err)
	return p.r.peer.Control(ctx, to, c)
}

func (p tracedPeer) Barrier(ctx context.Context, to record.Launch, q BarrierRequest) error {
	p.r.note("barrier %s %+v", to.Node, q)
	return p.r.peer.Barrier(ctx, to, q)
}

// newTraced is an origin beside A, or A's own on the shared stream.
func newTraced(t *testing.T, owner bool, edit func(*traced, *Config)) *traced {
	t.Helper()
	r := &traced{world: newWorld(t)}
	c := Config{Authority: r.authority, Stream: r.origin, Launch: r.launch, Session: uid(0xc0), Next: 1, Source: tracedSource{r}, Peer: tracedPeer{r},
		Now: func() record.Time { return record.Time{Seconds: 1} }, Resume: true}
	if owner {
		r.origin, r.launch = r.aStream, r.authority.Sequencer
		shared, err := sequencer.NewStreamAllocator(r.aStream, 1, tracedSource{r})
		if err != nil {
			t.Fatal(err)
		}
		c.Stream, c.Launch, c.Source, c.Next, c.Shared = r.origin, r.launch, nil, 0, shared
	}
	if edit != nil {
		edit(r, &c)
	}
	r.o = nil
	o, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	r.o = o
	return r
}

// life drives r.o through everything that an origin does: writes that end, one that is cancelled
// before its grant and one after it, a denial, repeats, a barrier, a lost session with writes in
// doubt, and the stop of the node. What A would say depends only on what the origin has written.
func (r *traced) life() {
	write := func(op byte, serial uint64) {
		st, err := r.o.Submit(ctx, r.request(op))
		if r.got("submit", st.State, err); err != nil {
			return // a stop came first (right_test.go)
		}
		frame, grant := r.grant(op, serial, r.toM)
		r.got("grant", nil, r.o.HandleGrant(ctx, frame))
		r.got("grant again", nil, r.o.HandleGrant(ctx, frame))
		r.after(op, serial, grant)
	}
	write(0xa1, 1)
	write(0xa2, 2)

	err := second(r.o.Submit(ctx, r.request(0xa3)))
	if r.got("submit", nil, err); err == nil {
		r.got("cancel", nil, second(r.o.Cancel(ctx, uid(0xa3))))
		frame, grant := r.grant(0xa3, 3, r.toM)
		r.got("grant after the cancel", nil, r.o.HandleGrant(ctx, frame))
		r.after(0xa3, 3, grant)
	}

	r.got("submit", nil, second(r.o.Submit(ctx, r.request(0xa4))))
	r.o.Refused(record.NormalControl{Header: r.o.peerHeader(), Payload: record.RequestReply{Operation: uid(0xa4), State: 2, Code: uint16(fsapi.NotFound)}})
	r.waits(0xa4)

	st, err := r.o.SubmitBarrier(ctx, uid(0xb1), FileSync)
	r.got("barrier", st, err)
	body := r.body(1, 1)
	body.Origin, body.Recipient, body.Sources = r.origin, r.o.m, body.Sources[1:]
	r.got("barrier body", nil, r.o.HandleBarrier(ctx, uid(0xb1), body))
	r.got("barrier body again", nil, r.o.HandleBarrier(ctx, uid(0xb1), body))
	if b, _ := r.o.BarrierStatus(uid(0xb1)); b.Barrier != nil {
		r.got("barrier done", nil, r.o.HandleBarrierDone(ctx, uid(0xb1), b.Barrier, fsapi.OK))
	}
	if b, _ := r.o.BarrierStatus(uid(0xb1)); b.State == BarrierDone || b.State == BarrierBlocked {
		b, err := r.o.WaitBarrier(ctx, uid(0xb1))
		r.got("barrier wait", b.State, err)
	}

	err = second(r.o.Submit(ctx, r.request(0xa5))) // stays staged
	if r.got("submit", nil, err); err == nil {
		frame, _ := r.grant(0xa5, 4, r.toM)
		r.got("grant", nil, r.o.HandleGrant(ctx, frame))
	}
	r.o.Away(uid(0xc0))
	r.got("submit away", nil, second(r.o.Submit(ctx, r.request(0xa7))))
	r.got("return", nil, r.o.Return(uid(0xc1), r.previous))
	r.got("resume", nil, r.o.Resume(ctx))
	r.got("submit", nil, second(r.o.Submit(ctx, r.request(0xa6)))) // is never granted
	r.got("cancel", nil, second(r.o.Cancel(ctx, uid(0xa6))))
	reply := record.NormalControl{Header: r.o.peerHeader(), Payload: record.CancelReply{Operation: uid(0xa6), State: 1}}
	r.got("withdrawn", nil, r.o.HandleCancelReply(reply))
	r.waits(0xa6)
	left, err := r.o.Drain(ctx)
	r.got("drain", left, err)
	if r.last != nil {
		r.last()
	}
	r.o.ForgetAnswered()
	r.got("blocked", nil, r.o.Blocked())
	for _, f := range r.source.frames {
		r.lines = append(r.lines, fmt.Sprintf("stream %x", short(f)))
	}
	for _, s := range r.peer.sent {
		if ref, _ := record.NormalReference(s.frame); s.frame != nil && ref.Kind == record.NormalFragmentKind {
			r.lines = append(r.lines, fmt.Sprintf("fragment %s %x", s.to.Node, short(s.frame)))
		}
	}
}

func short(b []byte) []byte {
	h := sha256.Sum256(b)
	return h[:8]
}

func second[T any](_ T, err error) error { return err }

func (r *traced) toM(g *record.NormalGrant) { g.Recipient, g.OriginLaunch = r.o.m, r.launch }

// from is a frame of M: of A, or for A's own origin of B.
func (r *traced) from(op byte, payload any) ([]byte, record.NormalRef) {
	if r.o.m == r.authority.Sequencer {
		return r.aFrame(uid(op), payload)
	}
	b := r.bFrame(uid(op), payload)
	ref, err := record.NormalReference(b)
	if err != nil {
		r.t.Fatal(err)
	}
	return b, ref
}

// after says all that A and M say after the grant, as far as the origin's frames let them.
func (r *traced) after(op byte, serial uint64, grant record.NormalRef) {
	accept := func(phase uint8, target record.NormalRef, through uint64) ([]byte, record.NormalRef) {
		return r.from(op, record.MemoryAcceptance{Grant: grant, Slot: r.slot(serial), Origin: r.origin, Recipient: r.o.m, Phase: phase, Target: target, DurableThrough: through, Dependencies: []record.NormalRef{target}})
	}
	prepared, _ := accept(1, grant, 0)
	r.got("prepared", nil, r.o.HandleAcceptance(ctx, prepared))
	r.got("prepared again", nil, r.o.HandleAcceptance(ctx, prepared))
	choice, outcome := r.frameOf(op, record.NormalChoiceKind)
	if outcome != 0 {
		chosen, acceptance := accept(2, choice, choice.Sequence)
		r.got("choice", nil, r.o.HandleAcceptance(ctx, chosen))
		sel, selRef := r.selection(op, serial, grant, choice, acceptance, outcome)
		r.got("selection", nil, r.o.HandleSelection(ctx, sel))
		if result, _ := r.frameOf(op, record.NormalResultKind); result.Sequence != 0 {
			selected := record.SelectedRef{Slot: r.slot(serial), Certificate: selRef}
			published := r.published(grant, result, selected)
			published.Header = r.o.peerHeader()
			r.got("published", nil, r.o.HandlePublished(ctx, published))
			last, _ := accept(3, result, result.Sequence)
			r.got("result", nil, r.o.HandleAcceptance(ctx, last))
			r.previous = &selected
		}
	}
	r.waits(op)
}

// frameOf finds the origin's own frame of an operation, and the choice in it.
func (r *traced) frameOf(op byte, kind uint16) (ref record.NormalRef, outcome uint8) {
	for _, f := range r.source.frames {
		got, err := record.NormalReference(f)
		if err != nil {
			r.t.Fatal(err)
		}
		n, err := record.DecodeNormal(f)
		if err != nil {
			r.t.Fatal(err)
		}
		if got.Kind == kind && n.Operation == uid(op) && got.Creator == r.launch {
			ref = got
			if c, ok := n.Payload.(record.OriginChoice); ok {
				outcome = c.Choice
			}
		}
	}
	return ref, outcome
}

// waits says what a caller hears about op that waits now. Nobody may wait for what never comes,
// so an operation that is still open is not waited for.
func (r *traced) waits(op byte) {
	out, done := r.o.Outcome(uid(op))
	st, _ := r.o.Status(uid(op))
	r.got("outcome", fmt.Sprint(out.Result, out.NoEffect, out.Cut, done, st.State, st.Withdrawn, st.Denied != nil), nil)
	if done || st.Withdrawn || st.Denied != nil {
		st, err := r.o.Wait(ctx, uid(op))
		r.got("wait", st.State, err)
	}
}

func (r *traced) sum() string {
	h := sha256.Sum256([]byte(strings.Join(r.lines, "\n")))
	return hex.EncodeToString(h[:8])
}

// The lives of an origin before it could have a right (201bc680): every byte, call, order, lock
// and answer. They may change only with a change of the protocol itself.
const beforeRights, beforeRightsOwner = "0e495610a1e094f8", "ca52361339df14fa"

func TestAnOriginWithoutARightIsAsBefore(t *testing.T) {
	for owner, want := range map[bool]string{false: beforeRights, true: beforeRightsOwner} {
		r := newTraced(t, owner, nil)
		r.life()
		if got := r.sum(); got != want {
			t.Errorf("owner %v: %s, want %s:\n%s", owner, got, want, strings.Join(r.lines, "\n"))
		}
	}
}
