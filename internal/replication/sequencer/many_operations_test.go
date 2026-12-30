package sequencer_test

import (
	"encoding/binary"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// longLived is the start s as if the history below it had n more operations.
func longLived(t *testing.T, s *origintxn.Start, n int) *origintxn.Start {
	t.Helper()
	c := s.Checkpoint
	first := *c.Mixed.Start
	c.Mixed.Start = &first
	ids := slices.Clone(c.Mixed.Identities)
	for i := range n {
		x := record.MixedIdentity{Origin: ids[0].Origin}
		x.Operation[0] = 0xee
		binary.BigEndian.PutUint64(x.Operation[8:], uint64(i+1)) //nolint:gosec // small
		ids = append(ids, x)
	}
	slices.SortFunc(ids, func(a, b record.MixedIdentity) int { return slices.Compare(a.Operation[:], b.Operation[:]) })
	var err error
	if first.Operations, err = record.OperationsOf(ids); err != nil {
		t.Fatal(err)
	}
	c.Mixed.Identities = ids
	d, err := record.MixedClosureCheckpointDigest(c)
	if err != nil {
		t.Fatal(err)
	}
	return &origintxn.Start{Checkpoint: storedStart(t, c), Digest: d}
}

// A volume that has had more operations than a list in a frame may have goes on: the next start
// in the same authority, a recovery from it, and the start at the end of that one, name them all.
// A frame without its table is no start.
func TestAStartBehindMoreThan4096Operations(t *testing.T) {
	const old = 5000
	takeoverWorld(t, func(w *crashWorld, in, whole origintxn.RecoverInput) {
		if len(in.Journals) != len(whole.Journals) {
			return
		}
		running := runningEvidence(t, in, 1)
		p, first := w.middle(in, 1)
		start := longLived(t, first, old)
		names := func(s *origintxn.Start, least int) {
			t.Helper()
			n := len(s.Checkpoint.Mixed.Identities)
			if !s.Checkpoint.Mixed.HasOperations() || n < least || !slices.ContainsFunc(s.Checkpoint.Mixed.Identities, func(x record.MixedIdentity) bool { return x.Operation[0] == 0xee }) {
				t.Fatalf("%d operations, want %d or more", n, least)
			}
		}
		names(start, old)
		var next *origintxn.Start
		for k := p.Cut.Slot.Serial + 1; ; k++ {
			q, ok := review6bAt(t, running, k)
			if !ok {
				break
			}
			if s, _, err := w.nextStart(review6bView(t, running), running, q, start); err == nil {
				next = s
			}
		}
		if next == nil {
			t.Fatal("no next start")
		}
		names(next, len(start.Checkpoint.Mixed.Identities)+1)

		from := w.trimmedTo(in, 1, next)
		got, err := origintxn.Recover(from)
		if err != nil {
			t.Fatal(err)
		}
		facts, err := got.StartFacts(record.SelectedRef{Slot: record.OrderedSlot{Serial: 1}}, startImages)
		if err != nil || len(facts.Identities) < len(next.Checkpoint.Mixed.Identities) || uint64(len(facts.Identities)) != facts.Start.Operations.Count {
			t.Fatalf("the end behind it: %d operations, %v", len(facts.Identities), err)
		}

		bare := *next
		bare.Checkpoint.Mixed.Identities = nil
		from.Start = &bare
		if _, err := origintxn.Recover(from); !errors.Is(err, origintxn.ErrWaiting) {
			t.Errorf("a recovery from a start without its table: %v", err)
		}
		if _, _, err := w.nextStart(review6bView(t, running), running, p, &bare); err == nil {
			t.Error("a checkpoint behind a start without its table")
		}
	})
}
