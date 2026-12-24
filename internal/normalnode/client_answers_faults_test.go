package normalnode

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Task 9d5, slice 6c1, the cures of its review: what is not in the answers table.

// evidenceAt is the evidence of the claim that A published at serial.
func (c *clientWorld) evidenceAt(serial uint64) logicalview.Evidence {
	c.t.Helper()
	for _, k := range c.closureOfA().view.Claims() {
		if k.Stage.Slot.Serial == serial {
			return *k.Evidence
		}
	}
	c.t.Fatalf("no claim at %d", serial)
	return logicalview.Evidence{}
}

// reworded is an acceptance that decodes and is about the same result, but has
// something that an entry does not keep: a second dependency.
func reworded(t *testing.T, frame []byte) []byte {
	t.Helper()
	r, err := record.DecodeNormal(frame)
	if err != nil {
		t.Fatal(err)
	}
	p := r.Payload.(record.MemoryAcceptance)
	p.Dependencies = append(p.Dependencies, p.Grant)
	r.Payload = p
	out, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// An entry becomes complete only if it gives A's exact bytes. If it does not, the
// table has no answer, the fault is kept for the log, and the slot counts as published.
func TestAnswersFinishNeedsTheExactBytes(t *testing.T) {
	c, first := answersWorld(t, 8900)
	e, good := c.evidenceAt(1), first[1].accepted[0]
	bad := reworded(t, good)
	result := first[1].ref(t)
	for name, k := range map[string]struct {
		frame []byte
		holds bool
		whole bool
	}{"the frame": {good, true, true}, "other bytes": {bad, true, false}, "no frame": {good, false, false}} {
		log, err := NewPublishedLog(failing{})
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(k.frame)
		if err != nil {
			t.Fatal(err)
		}
		frames := sequencer.NewFrameStore()
		if k.holds {
			if err := frames.Retain(ref, k.frame); err != nil {
				t.Fatal(err)
			}
		}
		log.frames, e.Acceptances = frames, []record.NormalRef{ref}
		if _, err := log.record(e.Selected); err != nil {
			t.Fatal(err)
		}
		log.finished(e)
		a, err := log.resultAt(result)
		if err != nil || (a != nil) != k.whole || (log.complete(1) != nil) != k.whole || (log.unfinished.Load() == nil) != k.whole {
			t.Errorf("%s: %v, %v, fault %v", name, a, err, log.unfinished.Load())
		}
		if _, ok := log.PublishedAt(1); !ok {
			t.Errorf("%s: the cut is gone", name)
		}
	}
}

// The slots of incomplete entries are answered by the memory role with the first
// bytes, the result as well as its DURABLE alone; a choice of theirs is not answered
// with PUBLISHED by mistake. A's status names the first fault.
func TestAnswersFromTheMemoryRole(t *testing.T) {
	c := newHolderWorld(t, 8910)
	c.writes(roleC, "one")
	c.writes(roleB, "two")
	first, cl := c.talks()[1], c.closureOfA()
	if err := c.nodes[roleA].r.AnswersFault(); err != nil {
		t.Fatal(err)
	}
	cl.published.mu.Lock()
	entry := *cl.published.serials[1]
	entry.complete = false
	delete(cl.published.results, entry.result.position)
	cl.published.serials[1] = &entry
	cl.published.mu.Unlock()
	fault := fmt.Errorf("slot 1: %w", errInjected)
	cl.published.unfinished.Store(&fault)
	if err := c.nodes[roleA].r.AnswersFault(); !errors.Is(err, errInjected) || c.nodes[roleB].r.AnswersFault() != nil {
		t.Fatalf("the status: %v", err)
	}
	for n, frame := range []bool{true, false} {
		c.again(first, frame)
		s := c.talks()[1]
		if len(s.accepted) != n+2 || len(s.published) != n+2 || !bytes.Equal(s.accepted[n+1], s.accepted[0]) || s.published[n+1] != s.published[0] {
			t.Fatalf("repeat %d: %d and %d answers; A: %v", n, len(s.accepted), len(s.published), c.net.carriers[roleA].LastError())
		}
	}
	r, err := record.DecodeNormal(first.accepted[0])
	if err != nil {
		t.Fatal(err)
	}
	p := r.Payload.(record.MemoryAcceptance)
	for name, k := range map[string]struct {
		change func(*record.MemoryAcceptance)
		open   bool
	}{"a choice": {func(a *record.MemoryAcceptance) { a.Phase = 2 }, false}, "another slot": {func(a *record.MemoryAcceptance) { a.Slot.Authority[0] ^= 1 }, false},
		"the Machine is not done": {func(*record.MemoryAcceptance) {}, true}} {
		a := p
		k.change(&a)
		if done, err := cl.published.again(t.Context(), c.nodes[roleC].launch, a, k.open); done || err != nil {
			t.Errorf("%s: %v, %v", name, done, err)
		}
	}
	if s := c.talks()[1]; len(s.published) != 3 {
		t.Errorf("%d PUBLISHED", len(s.published))
	}
	c.writes(roleC, "three")
}

// Which errors drop a frame: every refusal of the memory role, but not one that leaves
// it open whether the frame is evidence, and nothing without the client path.
func TestAnswersWhatIsDropped(t *testing.T) {
	_, first := answersWorld(t, 8920)
	frame, ref := first[1].result, first[1].ref(t)
	for _, k := range []struct {
		err     error
		clients bool
		dropped bool
	}{{memory.ErrOrder, true, true}, {memory.ErrRole, true, true}, {memory.ErrAuthority, true, true}, {memory.ErrDependency, true, true},
		{memory.ErrState, true, true}, {memory.ErrInvalid, true, true}, {memory.ErrConflict, true, true}, {memory.ErrCapacity, true, true},
		{memory.ErrTransferred, true, false}, {errInjected, true, false}, {nil, true, false}, {memory.ErrOrder, false, false}} {
		cl := &closure{clients: k.clients, frames: sequencer.NewFrameStore()}
		if err := cl.frames.Retain(ref, frame); err != nil {
			t.Fatal(err)
		}
		err := k.err
		if err != nil {
			err = fmt.Errorf("wrapped: %w", err)
		}
		if got := cl.dropRefused(ref, err); got != err {
			t.Errorf("%v became %v", err, got)
		}
		if _, kept := cl.frames.Frame(ref); kept == k.dropped {
			t.Errorf("%v, clients %v: kept %v", k.err, k.clients, kept)
		}
	}
}

// A fragment that A held before is not dropped when its repeat is refused: it is the
// evidence of its slot.
func TestAnswersHeldFragmentStays(t *testing.T) {
	c := newHolderWorld(t, 8930)
	c.writes(roleC, "one")
	c.writes(roleC, "two")
	cl, header := c.closureOfA(), c.net.b.header(roleC, roleA)
	tried := 0
	for _, f := range c.r9Sent(roleC, roleA) {
		ref, err := record.NormalReference(f.Body)
		if err != nil || ref.Kind != record.NormalFragmentKind {
			continue
		}
		empty, err := memory.New(memory.Config{Self: c.nodes[roleA].launch, Authority: c.authority, Baseline: record.Hash{1}, Limits: memoryLimits, Stream: noStream{}})
		if err != nil {
			t.Fatal(err)
		}
		whole := cl.recipient
		cl.recipient = empty // as after a release: it knows none of the slots
		err = cl.data(t.Context(), header, ref, f.Body)
		cl.recipient = whole
		if err == nil {
			t.Fatal("an empty role accepted the fragment")
		}
		if _, held := cl.frames.Frame(ref); !held {
			t.Fatal("the slot's evidence is gone")
		}
		tried++
	}
	if tried != 2 {
		t.Fatalf("%d fragments", tried)
	}
}

type noStream struct{}

func (noStream) Next(record.OriginStream, record.Launch) (record.OriginStream, uint64, error) {
	return record.OriginStream{}, 0, fsapi.Unavailable
}
