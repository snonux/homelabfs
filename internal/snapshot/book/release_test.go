package book

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// released ends the set RELEASED on A and B and returns its terminal record.
func released(t *testing.T, r *Records) record.NormalRef {
	t.Helper()
	ref := write(t, r, decodeEnd(t, held(t, r)))
	settle(t, r)
	return ref
}

func floors(ref record.NormalRef) []record.SnapshotFloor {
	return []record.SnapshotFloor{{Stream: ref.Stream, Floor: 1}}
}

func discard(end record.NormalRef, approval byte) record.BackupRelease {
	return record.BackupRelease{Closure: closure, Set: set, Mode: record.ReleaseDiscard, Barrier: end, Released: floors(end), Approval: &record.Hash{approval}}
}

func replace(end record.NormalRef) record.BackupRelease {
	return record.BackupRelease{Closure: closure, Set: set, Mode: record.ReleaseReplace, Barrier: end, SetDigest: &record.Hash{5},
		Inventory: &record.InventoryRef{Sequence: 4, Digest: record.Hash{6}}, Released: floors(end), Installed: floors(end)}
}

func retire(end, previous record.NormalRef) record.BackupRelease {
	v := discard(end, 9)
	v.Mode, v.Previous = record.ReleaseRetire, &previous
	return v
}

func payload(t *testing.T, v record.BackupRelease) []byte {
	t.Helper()
	b, err := record.EncodeSnapshotPayload(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func releaseDecision(t *testing.T, epoch uint64, v record.BackupRelease) item {
	t.Helper()
	b, err := record.EncodeSnapshotReleaseDecision(record.SnapshotReleaseDecision{Epoch: epoch, Release: v})
	if err != nil {
		t.Fatal(err)
	}
	return item{record.SnapshotItemReleaseDecision, b}
}

// B decides a release only while its authority is open; a lost answer leaves
// the decision at B, and the same payload is confirmed again after B closed.
func TestReleaseDecisionNeedsAnOpenAuthority(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, l := join(t, a, b)
	body := payload(t, discard(released(t, r), 1))
	b.closed = errClosed
	if err := r.DecideRelease(t.Context(), body); err == nil || decided(a, placeRelease) || decided(b, placeRelease) {
		t.Fatalf("a closed authority: %v", err)
	}
	b.closed = nil
	l.lose = func(record.SnapshotAsk) bool { return true }
	if err := r.DecideRelease(t.Context(), body); !errors.Is(err, errLost) || decided(a, placeRelease) || !decided(b, placeRelease) {
		t.Fatalf("lost answer: %v", err)
	}
	b.closed, l.lose = errClosed, nil
	if err := r.DecideRelease(t.Context(), body); err != nil || !bytes.Equal(r.DecidedRelease(set, false), body) || r.DecidedRelease(set, true) != nil {
		t.Fatalf("asked again after B closed: %v", err)
	}
	a.crash()
	b.crash()
	if !decided(a, placeRelease) || !decided(b, placeRelease) {
		t.Fatal("the decision was not durable on both")
	}
	// Whoever is A next knows it, with either node as its partner.
	for _, partner := range []*node{a, b} {
		next, _ := join(t, newNode(t, 3), partner)
		if !bytes.Equal(next.DecidedRelease(set, false), body) {
			t.Fatal("a successor does not know the decision")
		}
	}
}

// B refuses what contradicts the set: no two different releases of one place
// can both be decided, before or after its record.
func TestReleaseDecisionChecksTheSet(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	end := released(t, r)
	refused := func(name string, v record.BackupRelease) {
		t.Helper()
		before := len(b.book.items)
		if err := r.DecideRelease(t.Context(), payload(t, v)); err == nil || len(b.book.items) != before {
			t.Fatalf("%s was decided", name)
		}
	}
	foreign := end
	foreign.SHA256[0] ^= 1
	refused("an unknown terminal record", discard(foreign, 1))
	refused("the release of a CUT", discard(*decodeEnd(t, r.entries[len(r.entries)-1].Body).Previous, 1))
	foreign.Kind = record.NormalBackupReleaseKind
	refused("RETIRE of an unknown REPLACE", retire(end, foreign))
	if err := r.DecideRelease(t.Context(), []byte("x")); err == nil {
		t.Fatal("garbage was decided")
	}
	hash := r.hash
	r.hash = record.Hash{9}
	refused("a release of another authority", replace(end))
	r.hash = hash
	if err := r.DecideRelease(t.Context(), payload(t, replace(end))); err != nil {
		t.Fatal(err)
	}
	refused("DISCARD over a decided REPLACE", discard(end, 1))
	other := replace(end)
	other.Inventory = &record.InventoryRef{Sequence: 5, Digest: record.Hash{6}}
	refused("another REPLACE", other)
	ref := write(t, r, replace(end))
	refused("RETIRE of a REPLACE that B does not hold", retire(end, ref))
	settle(t, r)
	if err := r.DecideRelease(t.Context(), payload(t, retire(end, ref))); err != nil {
		t.Fatal(err)
	}
	second := retire(end, ref)
	second.Approval = &record.Hash{8}
	refused("a second RETIRE", second)
}

// N4 of review 1: a place that has a record takes no decision, although the
// node knows none for it.
func TestReleaseRecordFillsItsPlace(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	end := released(t, r)
	ref := write(t, r, replace(end))
	settle(t, r)
	for _, v := range []record.BackupRelease{discard(end, 1), replace(end)} {
		if err := r.DecideRelease(t.Context(), payload(t, v)); err == nil || decided(b, placeRelease) {
			t.Fatalf("mode %d over the record of a REPLACE", v.Mode)
		}
	}
	write(t, r, retire(end, ref))
	settle(t, r)
	if err := r.DecideRelease(t.Context(), payload(t, retire(end, ref))); err == nil || decided(b, placeRetire) {
		t.Fatal("RETIRE over the record of one")
	}
}

// REPLACE needs a set that ended RELEASED; DISCARD does not.
func TestReplaceNeedsAReleasedSet(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	ref := write(t, r, decodeEnd(t, aborted(t, held(t, r))))
	settle(t, r)
	if err := r.DecideRelease(t.Context(), payload(t, replace(ref))); err == nil {
		t.Fatal("B decided the REPLACE of an aborted set")
	}
	if err := r.DecideRelease(t.Context(), payload(t, discard(ref, 1))); err != nil {
		t.Fatal(err)
	}
}

// The decision of the highest epoch counts for each place by itself, and one
// epoch has one per place.
func TestLaterReleaseDecisionCounts(t *testing.T) {
	for _, order := range [][]uint64{{7, 8, 9}, {9, 8, 7}} {
		a := newNode(t, 1)
		r, _ := join(t, a, newNode(t, 2))
		end := released(t, r)
		first := map[uint64]record.BackupRelease{7: discard(end, 1), 8: replace(end), 9: discard(end, 2)}
		for _, epoch := range order {
			if err := a.book.put(t.Context(), releaseDecision(t, epoch, first[epoch]), 0); err != nil {
				t.Fatal(err)
			}
		}
		previous := end
		previous.Kind = record.NormalBackupReleaseKind
		if err := a.book.put(t.Context(), releaseDecision(t, 7, retire(end, previous)), 0); err != nil {
			t.Fatalf("the other place in the same epoch: %v", err)
		}
		if err := a.book.put(t.Context(), releaseDecision(t, 8, discard(end, 3)), 0); err == nil {
			t.Fatal("two decisions for one place in one epoch")
		}
		foreign := discard(end, 1)
		foreign.Barrier.Stream.Volume = id(9)
		if err := a.book.put(t.Context(), releaseDecision(t, 10, foreign), 0); err == nil {
			t.Fatal("a decision of another volume")
		}
		a.crash()
		next := &Records{book: a.book}
		if !bytes.Equal(next.DecidedRelease(set, false), payload(t, first[9])) || !bytes.Equal(next.DecidedRelease(set, true), payload(t, retire(end, previous))) || next.Decided(set) != nil {
			t.Fatalf("order %v", order)
		}
	}
}

// A failed write of its book leaves the decision unrecorded on that node: on B
// nothing is decided, on A the release goes no further.
func TestReleaseDecisionOverAFailedBook(t *testing.T) {
	for _, onA := range []bool{true, false} {
		a, b := newNode(t, 1), newNode(t, 2)
		r, _ := join(t, a, b)
		body := payload(t, discard(released(t, r), 1))
		bad := b
		if onA {
			bad = a
		}
		log := bad.book.log
		broken, err := barrier.OpenLog(t.Context(), bad.sim, "elsewhere.log", record.OriginStream{Origin: id(9)}) // refuses this creator
		if err != nil {
			t.Fatal(err)
		}
		bad.book.log = broken
		if err := r.DecideRelease(t.Context(), body); err == nil || decided(a, placeRelease) || decided(b, placeRelease) != onA {
			t.Fatalf("over the failed book of A %v: %v", onA, err)
		}
		bad.book.log = log
		if err := r.DecideRelease(t.Context(), body); err != nil || !decided(a, placeRelease) || !decided(b, placeRelease) {
			t.Fatalf("again: %v", err)
		}
	}
}

// After an uncertain write no release is asked for.
func TestReleaseDecisionAfterAnUncertainWrite(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, l := join(t, a, b)
	end := released(t, r)
	l.noPlace = true
	if _, err := try(t, r, discard(end, 1)); err == nil {
		t.Fatal("an uncertain write succeeded")
	}
	l.noPlace = false
	if err := r.DecideRelease(t.Context(), payload(t, discard(end, 1))); !errors.Is(err, barrier.ErrUncertain) || decided(b, placeRelease) {
		t.Fatalf("asked after an uncertain write: %v", err)
	}
}
