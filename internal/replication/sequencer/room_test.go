package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// fullSource refuses every frame before it writes while full is set.
type fullSource struct {
	memorySource
	full bool
}

func (s *fullSource) Admits([]byte) error {
	if s.full {
		return segment.ErrNoRoom
	}
	return nil
}

func (s *fullSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	if err := s.Admits(frame); err != nil {
		return record.NormalRef{}, err
	}
	return s.memorySource.Append(ctx, frame)
}

// A refusal before any write is no uncertain sync: the position stays free and
// the stream stays open for either role (review ib5, B1 part 2).
func TestStreamAllocatorKeepsStreamAfterRefusal(t *testing.T) {
	f := newFixture(t)
	source := &fullSource{full: true}
	a := newAllocator(t, f, source)
	ref, raw := frameAt(t, f, f.stream(launchA.Node), 1)
	if err := a.Install(t.Context(), ref, raw); !errors.Is(err, segment.ErrNoRoom) || errors.Is(err, sequencer.ErrStreamGated) {
		t.Fatalf("install: %v", err)
	}
	if err := a.Admits(raw); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatalf("admits: %v", err)
	}
	if _, err := a.Place(t.Context(), func(uint64) ([]byte, error) { return raw, nil }); !errors.Is(err, segment.ErrNoRoom) || a.Next() != 1 {
		t.Fatalf("place: %v, next %d", err, a.Next())
	}
	source.full = false
	if err := a.Install(t.Context(), ref, raw); err != nil || a.Next() != 2 {
		t.Fatalf("after room was freed: %v, next %d", err, a.Next())
	}
}

// A full stream keeps a request queued: no grant exists, nothing is staged or
// poisoned, and a later Step grants it. An open grant's certificate that is
// refused leaves the slot granted.
func TestMachineWaitsForRoom(t *testing.T) {
	f := newFixture(t)
	source := &fullSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	op := f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	for range 2 {
		if e := f.step(sequencer.Waiting); e.Operation != op || e.Grant != (record.NormalRef{}) {
			t.Fatalf("%+v", e)
		}
	}
	if len(source.frames) != 0 || len(f.net.sent) != 0 {
		t.Fatal("a refused grant was written or sent")
	}
	source.full = false
	// Another frame of A takes the position the grant was encoded at.
	other, raw := f.encode(f.stream(launchA.Node), launchA, 1, uid(99), record.OriginOpen{Segment: uid(98), MaximumBytes: 1 << 20})
	if err := f.shared.Install(t.Context(), other, raw); err != nil {
		t.Fatal(err)
	}
	if e := f.step(sequencer.Granted); e.Grant.Sequence != 2 {
		t.Fatalf("%+v", e)
	}
	f.origin(launchO1).complete(true)
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 1})
	f.step(sequencer.Granted)
	o := f.origin(launchO2)
	o.stage()
	c := o.choose(true)
	var kept record.NormalRef
	f.flaky.fail = func(ref record.NormalRef) bool { kept = ref; return false }
	source.full = true
	if err := f.machine.Choose(t.Context(), c); !errors.Is(err, segment.ErrNoRoom) || errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("certificate without room: %v", err)
	}
	source.full = false
	if _, ok := f.frames.Frame(kept); ok || kept.Kind != record.NormalSelectionKind {
		t.Fatalf("refused %+v is still kept", kept)
	}
	if err := f.machine.Choose(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if err := f.machine.Protect(t.Context(), o.protect()); err != nil {
		t.Fatal(err)
	}
}

// A torn append is no full stream: Admits names the gate, also when there is no
// room, and the Machine stops with it instead of waiting for a trim that can
// never help (review ib5 round 2, N1).
func TestTornStreamIsNotFull(t *testing.T) {
	for _, full := range []bool{false, true} {
		f := newFixture(t)
		source := &tornSource{fullSource: fullSource{full: full}}
		f.shared = newAllocator(t, f, source)
		f.rebuildMachine(f.shared)
		ref, raw := f.encode(f.stream(launchA.Node), launchA, 1, uid(99), record.OriginOpen{Segment: uid(98), MaximumBytes: 1 << 20})
		if err := f.shared.Install(t.Context(), ref, raw); !errors.Is(err, sequencer.ErrStreamGated) {
			t.Fatalf("install: %v", err)
		}
		if err := f.shared.Admits(raw); !errors.Is(err, sequencer.ErrStreamGated) || errors.Is(err, segment.ErrNoRoom) {
			t.Fatalf("full %v: admits: %v", full, err)
		}
		f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
		if e, err := f.machine.Step(t.Context()); !errors.Is(err, sequencer.ErrPoisoned) || !strings.Contains(err.Error(), "uncertain sync at position 1") {
			t.Fatalf("full %v: %+v %v", full, e, err)
		}
	}
}

// tornSource fails every append after it may have written.
type tornSource struct{ fullSource }

func (s *tornSource) Append(context.Context, []byte) (record.NormalRef, error) {
	return record.NormalRef{}, errors.New("torn")
}

// blindSource cannot say beforehand that it is full.
type blindSource struct {
	memorySource
	full bool
}

func (s *blindSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	if s.full {
		return record.NormalRef{}, segment.ErrNoRoom
	}
	return s.memorySource.Append(ctx, frame)
}

// A grant refused by the append itself is encoded again where the stream is
// then, not where it was.
func TestMachineRetriesGrantRefusedByAppend(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) || errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("%v", err)
	}
	source.full = false
	other, raw := f.encode(f.stream(launchA.Node), launchA, 1, uid(99), record.OriginOpen{Segment: uid(98), MaximumBytes: 1 << 20})
	if err := f.shared.Install(t.Context(), other, raw); err != nil {
		t.Fatal(err)
	}
	if e := f.step(sequencer.Granted); e.Grant.Sequence != 2 {
		t.Fatalf("%+v", e)
	}
	f.origin(launchO1).complete(true)
}

// DenyWaiting takes back only a request that waits for room: it gets BUSY, its
// lease is free for the next one, and an outstanding grant stays.
func TestMachineDeniesWaitingRequest(t *testing.T) {
	f := newFixture(t)
	source := &fullSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	if denied, err := f.machine.DenyWaiting(t.Context()); denied || err != nil {
		t.Fatalf("denied a queued request that was not refused room: %v", err)
	}
	f.step(sequencer.Waiting)
	if denied, err := f.machine.DenyWaiting(t.Context()); !denied || err != nil || !f.machine.Quiescent() || len(source.frames) != 0 {
		t.Fatalf("denied %v, %v", denied, err)
	}
	source.full = false
	f.submit(launchO1, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	f.step(sequencer.Granted)
	if denied, err := f.machine.DenyWaiting(t.Context()); denied || err != nil || f.machine.Quiescent() {
		t.Fatalf("denied a grant: %v", err)
	}
	f.origin(launchO1).complete(true)
}

// A request whose candidate is staged is not denied, although its grant was
// refused for want of room: the view still holds it. It is granted later.
func TestMachineDeniesNoStagedRequest(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	if denied, err := f.machine.DenyWaiting(t.Context()); denied || err != nil || f.machine.Quiescent() {
		t.Fatalf("denied a staged request: %v, %v", denied, err)
	}
	source.full = false
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
}

// fullView has no room for a candidate, as a view whose versions are used up.
type fullView struct {
	sequencer.View
	err error
}

func (v *fullView) Stage(ctx context.Context, s logicalview.Stage) (record.Hash, error) {
	if v.err != nil {
		return record.Hash{}, v.err
	}
	return v.View.Stage(ctx, s)
}

// A candidate that the view has no room for is denied without a grant or a
// slot, and the next request goes on. Any other failure to stage keeps the
// request, as before.
func TestMachineDeniesWhatTheViewHasNoRoomFor(t *testing.T) {
	f := newFixture(t)
	view := &fullView{View: f.view, err: fmt.Errorf("versions: %w", fsapi.NoSpace)}
	f.stages = view
	f.rebuildMachine(f.ledger)
	next := f.ledger.Next()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	if e := f.step(sequencer.Denied); !errors.Is(e.Code, fsapi.NoSpace) {
		t.Fatalf("denied with %v", e.Code)
	}
	if r := f.net.last(t, "reply"); r.reply.State != 2 || r.reply.Code != uint16(fsapi.NoSpace) || r.reply.Grant != nil || f.ledger.Next() != next || f.net.count("grant") != 0 || !f.machine.Quiescent() {
		t.Fatalf("reply %+v, next %d, %d grants", r, f.ledger.Next(), f.net.count("grant"))
	}

	view.err = fsapi.IO
	f.submit(launchO1, 2, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: 3})
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, fsapi.IO) || f.machine.Quiescent() {
		t.Fatalf("a failed stage: %v", err)
	}
	view.err = nil
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
}
