package book

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// released ends the set RELEASED on A and B and returns its terminal record.
func released(t *testing.T, r *Records) record.NormalRef {
	t.Helper()
	v, err := decodePermit(held(t, r))
	if err != nil {
		t.Fatal(err)
	}
	ref := write(t, r, v)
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

// B permits a release only while its authority is open; a lost answer leaves
// the permit at B, and the same payload is confirmed again after B closed.
func TestReleasePermitNeedsAnOpenAuthority(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, l := join(t, a, b)
	body := payload(t, discard(released(t, r), 1))
	known := func(n *node) int { return len(n.book.releasePermits[set]) }
	b.closed = errClosed
	if err := r.PermitRelease(t.Context(), body); err == nil || known(a)+known(b) != 0 {
		t.Fatalf("a closed authority: %v", err)
	}
	b.closed = nil
	l.lose = func(record.SnapshotAsk) bool { return true }
	if err := r.PermitRelease(t.Context(), body); !errors.Is(err, errLost) || known(a) != 0 || known(b) != 1 {
		t.Fatalf("lost answer: %v", err)
	}
	b.closed, l.lose = errClosed, nil
	if err := r.PermitRelease(t.Context(), body); err != nil || len(r.PermittedReleases(set)) != 1 {
		t.Fatalf("asked again after B closed: %v", err)
	}
	a.crash()
	b.crash()
	if known(a) != 1 || known(b) != 1 {
		t.Fatal("the permit was not durable on both")
	}
	// Whoever is A next knows it, with either node as its partner.
	for _, partner := range []*node{a, b} {
		next, _ := join(t, newNode(t, 3), partner)
		if len(next.PermittedReleases(set)) != 1 {
			t.Fatal("a successor does not know the permit")
		}
	}
}

// B refuses what contradicts the set: no two different releases of one mode or
// order can both be permitted.
func TestReleasePermitChecksTheSet(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	end := released(t, r)
	refused := func(name string, v record.BackupRelease) {
		t.Helper()
		before := len(b.book.items)
		if err := r.PermitRelease(t.Context(), payload(t, v)); err == nil || len(b.book.items) != before {
			t.Fatalf("%s was permitted", name)
		}
	}
	foreign := end
	foreign.SHA256[0] ^= 1
	refused("an unknown terminal record", discard(foreign, 1))
	foreign.Kind = record.NormalBackupReleaseKind
	refused("RETIRE of an unknown REPLACE", retire(end, foreign))
	if err := r.PermitRelease(t.Context(), []byte("x")); err == nil {
		t.Fatal("garbage was permitted")
	}
	if err := r.PermitRelease(t.Context(), payload(t, replace(end))); err != nil {
		t.Fatal(err)
	}
	refused("DISCARD over a permitted REPLACE", discard(end, 1))
	other := replace(end)
	other.Inventory.Sequence++
	refused("another REPLACE", other)
	ref := write(t, r, replace(end))
	refused("RETIRE of a REPLACE B does not hold", retire(end, ref))
	settle(t, r)
	if err := r.PermitRelease(t.Context(), payload(t, retire(end, ref))); err != nil {
		t.Fatal(err)
	}
	second := retire(end, ref)
	second.Approval = &record.Hash{8}
	refused("a second RETIRE", second)
}

// REPLACE needs a set that ended RELEASED; DISCARD does not.
func TestReplacePermitNeedsAReleasedSet(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	v, _ := decodePermit(held(t, r))
	end := requested()
	end.Phase, end.Previous, end.Reason = record.SnapshotAborted, v.Previous, 4
	ref := write(t, r, end)
	settle(t, r)
	if err := r.PermitRelease(t.Context(), payload(t, replace(ref))); err == nil {
		t.Fatal("B permitted the REPLACE of an aborted set")
	}
	if err := r.PermitRelease(t.Context(), payload(t, discard(ref, 1))); err != nil {
		t.Fatal(err)
	}
}

// Two permits that differ, one on each node after B was away for an install,
// still join: the barrier decides what they mean.
func TestTwoReleasePermitsJoin(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	end := released(t, r)
	open := func(fn func() error) error { return fn() }
	if err := errors.Join(a.book.permitRelease(t.Context(), payload(t, discard(end, 1)), open), b.book.permitRelease(t.Context(), payload(t, discard(end, 2)), open)); err != nil {
		t.Fatal(err)
	}
	a.crash()
	next, _ := join(t, a, b)
	if n := len(next.PermittedReleases(set)); n != 2 {
		t.Fatalf("%d permits", n)
	}
}

// After an uncertain write no release is asked for.
func TestReleasePermitAfterAnUncertainWrite(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, l := join(t, a, b)
	end := released(t, r)
	l.noPlace = true
	if _, err := try(t, r, discard(end, 1)); err == nil {
		t.Fatal("an uncertain write succeeded")
	}
	l.noPlace = false
	if err := r.PermitRelease(t.Context(), payload(t, discard(end, 1))); err == nil || len(b.book.releasePermits[set]) != 0 {
		t.Fatalf("asked after an uncertain write: %v", err)
	}
}
