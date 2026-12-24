package normalnode

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c1: what the answers table says about a published slot.

// slotTalk is what C and A said about the result of one of C's slots.
type slotTalk struct {
	result    []byte
	durable   record.Durable
	accepted  [][]byte
	published []record.Published
}

func (s slotTalk) ref(t *testing.T) record.NormalRef {
	t.Helper()
	ref, err := record.NormalReference(s.result)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// talks collects them from every envelope so far, by slot.
func (c *clientWorld) talks() map[uint64]*slotTalk {
	c.t.Helper()
	c.net.settle()
	c.net.mu.Lock()
	defer c.net.mu.Unlock()
	all, durables := map[uint64]*slotTalk{}, map[record.NormalRef]record.Durable{}
	of := func(serial uint64) *slotTalk {
		if all[serial] == nil {
			all[serial] = &slotTalk{}
		}
		return all[serial]
	}
	for _, f := range c.net.sent {
		if node := c.nodes[roleC].launch.Node; f.Source != node && f.Destination != node {
			continue
		}
		if m, err := record.DecodeControl(f.Body); err == nil {
			switch p := m.Payload.(type) {
			case record.Durable:
				durables[p.Last] = p
			case record.Published:
				of(p.Visible.Slot.Serial).published = append(of(p.Visible.Slot.Serial).published, p)
			}
			continue
		}
		if f.Kind != transport.Data {
			continue
		}
		r, err := record.DecodeNormal(f.Body)
		if err != nil {
			continue
		}
		switch p := r.Payload.(type) {
		case record.NormalResult:
			of(p.Selected.Slot.Serial).result = f.Body
		case record.MemoryAcceptance:
			if p.Phase == resultPhase {
				of(p.Slot.Serial).accepted = append(of(p.Slot.Serial).accepted, f.Body)
			}
		}
	}
	for _, s := range all {
		if ref, err := record.NormalReference(s.result); err == nil {
			s.durable = durables[ref]
		}
	}
	return all
}

// closureOfA returns A's closure.
func (c *clientWorld) closureOfA() (cl *closure) {
	c.machine(func(a *closure) { cl = a })
	return cl
}

// answersWorld has three slots; the first and the last are C's. A has no frame of them
// in its FrameStore any more, as after a retirement.
func answersWorld(t *testing.T, seed uint64) (*clientWorld, map[uint64]*slotTalk) {
	t.Helper()
	c := newHolderWorld(t, seed)
	c.writes(roleC, "one")
	c.writes(roleB, "two")
	c.writes(roleC, "three")
	first := c.talks()
	cl := c.closureOfA()
	for _, serial := range []uint64{1, 3} {
		s := first[serial]
		if s == nil || len(s.accepted) != 1 || len(s.published) != 1 || s.durable.Last != s.ref(t) {
			t.Fatalf("slot %d: %+v", serial, s)
		}
		accepted, err := record.NormalReference(s.accepted[0])
		if err != nil {
			t.Fatal(err)
		}
		cl.frames.Forget(s.ref(t))
		cl.frames.Forget(accepted)
	}
	return c, first
}

// again sends C's result of a slot once more, on a new session.
func (c *clientWorld) again(s *slotTalk, frame bool) {
	c.t.Helper()
	if frame {
		if err := c.net.carriers[roleC].Data(c.t.Context(), c.nodes[roleA].launch, s.result); err != nil {
			c.t.Fatal(err)
		}
	}
	if err := c.net.send(roleC, roleA, s.durable); err != nil {
		c.t.Fatal(err)
	}
	c.net.settle()
}

// The answers to a repeated result are those of the first time, byte for byte, for any
// published slot, however often, and also if DURABLE comes without the frame. A keeps
// nothing of the repeat, and no slot changes.
func TestAnswersRepeatedResultIsTheSame(t *testing.T) {
	c, first := answersWorld(t, 8800)
	c.away(roleC, c.ac)
	c.net.settle()
	id := c.net.open(roleA, roleC)
	before, cl := c.slots(), c.closureOfA()
	next := cl.serial.Next()
	for n, frame := range []bool{true, true, false} {
		for _, serial := range []uint64{1, 3} {
			c.again(first[serial], frame)
			s := c.talks()[serial]
			if len(s.accepted) != n+2 || len(s.published) != n+2 {
				t.Fatalf("slot %d, repeat %d: %d and %d answers; A: %v", serial, n, len(s.accepted), len(s.published), c.net.carriers[roleA].LastError())
			}
			if !bytes.Equal(s.accepted[n+1], s.accepted[0]) || s.published[n+1] != s.published[0] {
				t.Fatalf("slot %d, repeat %d: another answer than the first", serial, n)
			}
			if _, kept := cl.frames.Frame(first[serial].ref(t)); kept {
				t.Fatalf("slot %d: the repeated frame is kept", serial)
			}
		}
	}
	if !c.nodes[roleA].r.SessionReady(id) || !slices.Equal(before, c.slots()) || cl.serial.Next() != next {
		t.Fatalf("%q, then %q; A's stream %d, then %d", before, c.slots(), next, cl.serial.Next())
	}
	c.writes(roleC, "four")
}

// The table alone knows the answer: A's journal is damaged in every file, and the
// answer is the same. An entry that does not give the exact first bytes sends nothing
// and ends the session.
func TestAnswersAcceptanceUnreadable(t *testing.T) {
	c, first := answersWorld(t, 8810)
	if damage(t, c.disks[roleA].(*vfs.Simulator), "/", nil) == 0 {
		t.Fatal("nothing is damaged")
	}
	c.again(first[1], true)
	if s := c.talks()[1]; len(s.accepted) != 2 || !bytes.Equal(s.accepted[0], s.accepted[1]) {
		t.Fatalf("%d acceptances; A: %v", len(s.accepted), c.net.carriers[roleA].LastError())
	}
	cl := c.closureOfA()
	cl.published.mu.Lock()
	bad := *cl.published.serials[3]
	bad.through++
	cl.published.serials[3], cl.published.results[bad.result.position] = &bad, &bad
	cl.published.mu.Unlock()
	c.again(first[3], true)
	if s := c.talks()[3]; len(s.accepted) != 1 || len(s.published) != 1 {
		t.Fatalf("an invented answer: %d and %d", len(s.accepted), len(s.published))
	}
	if c.nodes[roleA].r.SessionReady(c.ac) {
		t.Fatal("the session goes on")
	}
}

// remade is C's frame with another time, and so other bytes, at sequence.
func remade(t *testing.T, frame []byte, sequence uint64) ([]byte, record.NormalRef) {
	t.Helper()
	r, err := record.DecodeNormal(frame)
	if err != nil {
		t.Fatal(err)
	}
	r.Observed.Seconds++
	r.Sequence = sequence
	out, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(out)
	if err != nil {
		t.Fatal(err)
	}
	return out, ref
}

// Other bytes at the position of a published result, as a frame or in a DURABLE, are a
// conflict. So is a new frame about a published slot at another position. None is kept.
func TestAnswersOtherBytesConflict(t *testing.T) {
	c, first := answersWorld(t, 8820)
	cl, header := c.closureOfA(), c.net.b.header(roleC, roleA)
	at := first[1].ref(t).Sequence
	frame, ref := remade(t, first[1].result, at)
	if err := cl.data(t.Context(), header, ref, frame); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("the frame: %v", err)
	}
	if err := cl.durable(t.Context(), header, record.Durable{Stream: ref.Stream, Through: at, Last: ref}); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("its DURABLE: %v", err)
	}
	later, laterRef := remade(t, first[1].result, at+100)
	if err := cl.data(t.Context(), header, laterRef, later); !errors.Is(err, fsapi.Stale) {
		t.Errorf("a second result: %v", err)
	}
	refs := []record.NormalRef{ref, laterRef}
	c.net.mu.Lock()
	sent := slices.Clone(c.net.sent)
	c.net.mu.Unlock()
	for _, f := range sent { // C's fragments and choices, made again
		old, err := record.NormalReference(f.Body)
		if err != nil || f.Source != c.nodes[roleC].launch.Node || old.Kind == record.NormalResultKind {
			continue
		}
		frame, ref := remade(t, f.Body, old.Sequence+100)
		if err := cl.data(t.Context(), header, ref, frame); !errors.Is(err, fsapi.Stale) {
			t.Errorf("a second frame of kind %d: %v", ref.Kind, err)
		}
		refs = append(refs, ref)
	}
	if len(refs) != 6 {
		t.Errorf("%d frames tried", len(refs))
	}
	for _, ref := range refs {
		if _, kept := cl.frames.Frame(ref); kept {
			t.Errorf("kind %d at %d is kept", ref.Kind, ref.Sequence)
		}
	}
	if s := c.talks()[1]; len(s.accepted) != 1 || len(s.published) != 1 {
		t.Errorf("answered: %d and %d", len(s.accepted), len(s.published))
	}
}

// A frame for a slot that A's memory role refuses is not kept.
func TestAnswersRefusedFrameIsNotKept(t *testing.T) {
	c, first := answersWorld(t, 8830)
	cl, header := c.closureOfA(), c.net.b.header(roleC, roleA)
	r, err := record.DecodeNormal(first[1].result)
	if err != nil {
		t.Fatal(err)
	}
	p := r.Payload.(record.NormalResult)
	p.Selected.Slot.Serial = 9 // never granted
	p.Grant.Sequence += 1000
	r.Payload, r.Sequence = p, r.Sequence+100
	frame, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.data(t.Context(), header, ref, frame); err != nil {
		t.Fatal(err)
	}
	if _, kept := cl.frames.Frame(ref); !kept {
		t.Fatal("not kept before its DURABLE")
	}
	if err := cl.durable(t.Context(), header, record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref}); err == nil {
		t.Fatal("accepted")
	}
	if _, kept := cl.frames.Frame(ref); kept {
		t.Fatal("kept after the refusal")
	}
}

// readAt is C's read at A with cut as AtLeast.
func (c *clientWorld) readAt(cut record.SelectedRef) error {
	root, err := c.clients[roleC].Root()
	if err != nil {
		c.t.Fatal(err)
	}
	q := record.ReadRequest{Kind: 2, Read: c.nextSession(), Volume: c.authority.Volumes[0].Volume, View: c.closureOfA().permissionView,
		Object: record.ObjectID(root), AtLeast: &cut}
	_, err = c.nodes[roleA].r.Reads().Serve(c.t.Context(), record.NormalControl{Header: c.net.b.header(roleC, roleA), Payload: q})
	return err
}

// A reader that names any cut that A ever published is served.
func TestAnswersOldCutOfAReader(t *testing.T) {
	c, _ := answersWorld(t, 8840)
	cl := c.closureOfA()
	for serial := uint64(1); serial <= 3; serial++ {
		cut, ok := cl.published.PublishedAt(serial)
		if !ok || cut.Slot.Serial != serial || !slices.ContainsFunc(cl.view.Claims(), func(k logicalview.Claim) bool { return k.Evidence.Selected == cut }) {
			t.Fatalf("slot %d: %+v, %v", serial, cut, ok)
		}
		if err := c.readAt(cut); err != nil {
			t.Fatalf("a read at slot %d: %v", serial, err)
		}
	}
	if newest, ok := cl.published.Newest(); !ok || newest.Slot.Serial != 3 {
		t.Fatalf("newest: %+v", newest)
	}
}

// One that names a serial that A never published, or another cut at one, is refused.
func TestAnswersUnknownSerial(t *testing.T) {
	c, _ := answersWorld(t, 8850)
	cut, _ := c.closureOfA().published.Newest()
	unknown, other := cut, cut
	unknown.Slot.Serial = 4
	other.Certificate.SHA256[0] ^= 1
	for name, cut := range map[string]record.SelectedRef{"unknown": unknown, "other": other} {
		if err := c.readAt(cut); !errors.Is(err, fsapi.Invalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A slot whose result A accepted, but whose publication failed behind an open read, is
// not in the table. C's repeat publishes it, and only then the table answers.
func TestAnswersOnlyPublished(t *testing.T) {
	c := newHolderWorld(t, 8860)
	c.writes(roleB, "before")
	cl := c.closureOfA()
	read, err := cl.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.create(roleC, "file")
	if err != nil {
		t.Fatal(err)
	}
	session := c.ac
	c.until("the failed publication", func() bool { return !c.nodes[roleA].r.SessionReady(session) })
	if _, ok := cl.published.PublishedAt(2); ok || cl.published.complete(2) != nil || c.quiescent() {
		t.Fatal("the slot counts as published")
	}
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	c.nodes[roleC].r.CloseSession(session)
	if code := c.code(r); code != fsapi.IO {
		t.Fatalf("C's call: %v", code)
	}
	c.net.settle()
	c.net.open(roleA, roleC)
	c.until("the slot ends", c.quiescent)
	s := c.talks()[2]
	if cl.published.complete(2) == nil || len(s.published) != 1 {
		t.Fatalf("after the repeat: %d PUBLISHED", len(s.published))
	}
	c.again(s, true)
	if s := c.talks()[2]; len(s.published) != 2 || s.published[0] != s.published[1] {
		t.Fatalf("the table: %+v", s.published)
	}
	c.writes(roleC, "after")
}

// failing sends nothing: every PUBLISHED is lost.
type failing struct{ sequencer.Network }

func (failing) Published(context.Context, record.Launch, record.Published) error { return errInjected }

// A lost PUBLISHED is no failure of the slot where the table can send it again, and is
// one where it cannot: without the client path, or with evidence that does not fit.
func TestAnswersLostPublished(t *testing.T) {
	c, first := answersWorld(t, 8870)
	var claim logicalview.Claim
	for _, k := range c.closureOfA().view.Claims() {
		if k.Evidence.Selected == first[1].published[0].Visible {
			claim = k
		}
	}
	accepted, err := record.NormalReference(first[1].accepted[0])
	if err != nil {
		t.Fatal(err)
	}
	other, err := record.NormalReference(first[3].accepted[0])
	if err != nil {
		t.Fatal(err)
	}
	frames := sequencer.NewFrameStore()
	for _, s := range []uint64{1, 3} {
		ref, _ := record.NormalReference(first[s].accepted[0])
		if err := frames.Retain(ref, first[s].accepted[0]); err != nil {
			t.Fatal(err)
		}
	}
	for name, k := range map[string]struct {
		frames sequencer.Frames
		accept record.NormalRef
		lost   bool
	}{"client path": {frames, accepted, false}, "without it": {nil, accepted, true}, "another acceptance": {frames, other, true}} {
		log, err := NewPublishedLog(failing{})
		if err != nil {
			t.Fatal(err)
		}
		log.frames = k.frames
		e := *claim.Evidence
		e.Result, e.Acceptances = first[1].result, []record.NormalRef{k.accept}
		if err := (publishingView{View: &busyView{log: log}, log: log}).Publish(t.Context(), e); err != nil {
			t.Fatal(err)
		}
		if err := log.Published(t.Context(), record.Launch{}, first[1].published[0]); (err != nil) != k.lost {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The table without a world: a cut that failed leaves nothing, and the newest is the
// one before it again.
func TestAnswersForget(t *testing.T) {
	var table answers
	cut := func(serial uint64) record.SelectedRef {
		return record.SelectedRef{Slot: record.OrderedSlot{Serial: serial}, Certificate: record.NormalRef{Sequence: serial}}
	}
	if _, ok := table.Newest(); ok {
		t.Fatal("an empty table has a cut")
	}
	for serial := uint64(1); serial <= 3; serial++ {
		if added, err := table.record(cut(serial)); !added || err != nil {
			t.Fatal(added, err)
		}
	}
	table.forget(cut(4))
	table.forget(cut(3))
	if newest, ok := table.Newest(); !ok || newest != cut(2) {
		t.Fatalf("newest %+v", newest)
	}
	if _, ok := table.PublishedAt(3); ok {
		t.Fatal("slot 3 is still there")
	}
}

// Without the client path the table has the cuts alone, so A answers as before.
func TestAnswersWithoutTheClientPath(t *testing.T) {
	w, n, _ := carried(t, 49, true)
	n.requestFromC(t, "file")
	n.settle()
	a := w.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	if cut, ok := cl.published.Newest(); !ok || cut.Slot.Serial != 1 || cl.published.complete(1) != nil || len(cl.published.results) != 0 {
		t.Fatalf("%+v, %d results", cut, len(cl.published.results))
	}
}
