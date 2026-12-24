package logicalview_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Task 9d5, slice 6c3: the permanent ledger of a view (Limits.Ledger).

// newLedgerFixture is newViewFixture with a permanent ledger of limit entries. The
// baseline has two objects and no ID.
func newLedgerFixture(t *testing.T, limit int) *viewFixture {
	t.Helper()
	c, root, file := viewConfig(t)
	c.Limits.Ledger = limit
	v, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return &viewFixture{config: c, view: v, root: root, file: file}
}

func (f *viewFixture) uses(t *testing.T, what string, ids, objects int) {
	t.Helper()
	if u := f.view.Ledger(); u.IDs != ids || u.Objects != objects {
		t.Fatalf("%s: %+v, want %d IDs and %d objects", what, u, ids, objects)
	}
}

// With a permanent ledger a plan enters nothing; the staged candidate does. One that
// the view refuses, for whatever reason, leaves no entry.
func TestLedgerRefusedCandidateCostsNothing(t *testing.T) {
	f := newLedgerFixture(t, 32)
	refuse := false
	f.config.Verifier = verifierFunc(func(_ context.Context, c logicalview.Check) error {
		if refuse && c.Phase == logicalview.Candidate {
			return fsapi.NoSpace
		}
		return nil
	})
	view, err := logicalview.New(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.view = view
	object := fsapi.ObjectID{Home: f.file.Home, Allocation: uid(60)}
	for range 40 { // more than the ledger takes
		if err := f.view.PlanIdentity(t.Context(), uid(50), object); err != nil {
			t.Fatal(err)
		}
		large := f.stage(t, 50, make([]byte, 20<<10))
		if _, err := f.view.Stage(t.Context(), large); err == nil {
			t.Fatal("the volume has no limit")
		}
		refuse = true
		_, err := f.view.Stage(t.Context(), f.stage(t, 50, []byte("x")))
		if refuse = false; err == nil {
			t.Fatal("the verifier has no say")
		}
	}
	f.uses(t, "refused", 0, 2)
	requireError(t, f.view.PlanIdentity(t.Context(), uid(51), f.file), fsapi.Stale)
	f.publish(t, 50, "write 50")
	f.uses(t, "published", 1, 2)
	requireError(t, f.view.AskLedger(uid(50)), fsapi.Stale)
	requireError(t, f.view.PlanIdentity(t.Context(), uid(50), fsapi.ObjectID{}), fsapi.Stale)
}

// Without a permanent ledger a plan reserves, Identities is the bound, and nobody
// asks anything before: all as before the slice.
func TestLedgerOffIsAsBefore(t *testing.T) {
	f := newViewFixture(t)
	for n := range byte(32) {
		if err := f.view.PlanIdentity(t.Context(), uid(100+n), fsapi.ObjectID{}); err != nil {
			t.Fatal(n, err)
		}
	}
	f.uses(t, "planned", 32, 2)
	requireError(t, f.view.PlanIdentity(t.Context(), uid(99), fsapi.ObjectID{}), fsapi.NoSpace)
	if err := f.view.AskLedger(uid(100)); err != nil {
		t.Fatal(err)
	}
}

// Either part at its limit refuses every mutation; a known ID stays Stale, and reads go
// on. Declined slots keep their entry and are counted.
func TestLedgerFull(t *testing.T) {
	f := newLedgerFixture(t, 3)
	f.publish(t, 50, "write 50")
	g := f.stage(t, 51, []byte("no"))
	digest, err := f.view.Stage(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	e := evidence(g, digest)
	e.NoEffect = true
	if err := f.view.Select(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	e.Acks = slices.Clone(f.config.Domains)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if u := f.view.Ledger(); u.WithoutEffect != 1 || u.Percent() != 66 {
		t.Fatalf("%+v", u)
	}
	if err := f.view.AskLedger(uid(52)); err != nil {
		t.Fatal(err)
	}
	last := f.stage(t, 52, []byte("last"))
	f.publish(t, 53, "write 53")
	requireError(t, f.view.AskLedger(uid(54)), fsapi.NoSpace)
	requireError(t, f.view.AskLedger(uid(51)), fsapi.Stale)
	requireError(t, f.view.PlanIdentity(t.Context(), uid(54), fsapi.ObjectID{}), fsapi.NoSpace)
	last.Slot.Serial++ // planned before the ledger was full
	_, err = f.view.Stage(t.Context(), last)
	requireError(t, err, fsapi.NoSpace)
	if u := f.view.Ledger(); u.Percent() != 100 || u.IDs != 3 {
		t.Fatalf("%+v", u)
	}
	if got := readFile(t, f.view, f.file); got != "write 53" {
		t.Fatalf("%q", got)
	}

	f = newLedgerFixture(t, 2) // the two objects of the baseline fill the other part
	requireError(t, f.view.AskLedger(uid(50)), fsapi.NoSpace)
}

// Only the want of a claim or a version is ErrFull: a retirement gives those back. A full
// ledger never gets room again, so it comes first.
func TestOnlyAFullViewIsErrFull(t *testing.T) {
	for _, k := range []struct {
		name                     string
		claims, versions, ledger int
		full                     bool
	}{{"claims", 2, 8, 16, true}, {"versions", 8, 3, 16, true}, {"ledger", 8, 8, 2, false}, {"both", 2, 8, 2, false}} {
		c, root, file := viewConfig(t)
		c.Limits.Claims, c.Limits.Versions, c.Limits.Ledger = k.claims, k.versions, k.ledger
		view, err := logicalview.New(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		f := &viewFixture{config: c, view: view, root: root, file: file}
		f.publish(t, 50, "one")
		f.publish(t, 51, "two")
		_, err = f.view.Stage(t.Context(), f.stage(t, 52, []byte("three")))
		if !errors.Is(err, fsapi.NoSpace) || errors.Is(err, logicalview.ErrFull) != k.full {
			t.Errorf("%s: %v", k.name, err)
		}
	}
}

// restoring returns the error of a restore of the state after change, and the view.
func (f *viewFixture) restoring(t *testing.T, change func(*logicalview.RecoveryState)) (*logicalview.Store, error) {
	t.Helper()
	var state logicalview.RecoveryState
	if err := json.Unmarshal(recoveryBytes(t, f.view), &state); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&state)
	}
	var b bytes.Buffer
	if err := json.NewEncoder(&b).Encode(state); err != nil {
		t.Fatal(err)
	}
	return logicalview.Restore(t.Context(), f.config, &b, []byte("recovery"))
}

// A checkpoint carries the claims that the view retired. A restored view knows their
// IDs for good and does not hold the claims again. Without a permanent ledger it
// refuses them, as before.
func TestRestoreRetiredIdentities(t *testing.T) {
	for _, limit := range []int{0, 16} {
		f := newLedgerFixture(t, limit)
		cut := f.publish(t, 50, "write 50")
		f.publish(t, 51, "write 51")
		carried := f.view.Claims()
		for _, durable := range []bool{false, true} {
			if err := f.view.MarkBacking(t.Context(), cut, durable, []byte("replacement")); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.view.Retire(t.Context(), cut, []fsapi.UUID{uid(50)}, []byte("replacement")); err != nil {
			t.Fatal(err)
		}
		f.uses(t, "retired", 2, 2)
		if _, err := f.restoring(t, nil); err != nil { // without the claim
			t.Fatal(err)
		}
		view, err := f.restoring(t, func(s *logicalview.RecoveryState) { s.Claims = carried })
		if limit == 0 {
			requireError(t, err, fsapi.Stale)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		claims := view.Claims()
		if len(claims) != 1 || claims[0].Stage.Claim != uid(51) || view.Ledger() != f.view.Ledger() {
			t.Fatalf("%d claims, %+v", len(claims), view.Ledger())
		}
		requireError(t, view.AskLedger(uid(50)), fsapi.Stale)
		requireError(t, view.AskLedger(uid(51)), fsapi.Stale)
	}
}

// Restore refuses a ledger that is over its limit, contradicts itself or lost a claim.
func TestRestoreRefusesABrokenLedger(t *testing.T) {
	f := newLedgerFixture(t, 4)
	f.publish(t, 50, "write 50")
	object := fsapi.ObjectID{Home: f.file.Home, Allocation: uid(60)}
	for name, change := range map[string]func(*logicalview.RecoveryState){
		"no change":    nil,
		"too many IDs": func(s *logicalview.RecoveryState) { s.Identities = append(s.Identities, ids(61, 62, 63, 64)...) },
		"an ID twice":  func(s *logicalview.RecoveryState) { s.Identities = append(s.Identities, s.Identities[0]) },
		"a zero ID": func(s *logicalview.RecoveryState) {
			s.Identities = append(s.Identities, logicalview.RecoveryIdentity{State: 1})
		},
		"unknown state":   func(s *logicalview.RecoveryState) { s.Identities[0].State = 4 },
		"a claim's ID":    func(s *logicalview.RecoveryState) { s.Identities = ids(61) },
		"a claim is lost": func(s *logicalview.RecoveryState) { s.Claims = nil },
		"only reserved":   func(s *logicalview.RecoveryState) { s.Identities[0].State = 1 },
		"open yet retired": func(s *logicalview.RecoveryState) {
			s.Identities[0].State, s.Claims[0].Evidence = 3, nil
		},
		"an object twice": func(s *logicalview.RecoveryState) { s.Used = append(s.Used, s.Used[0]) },
		"a lost object":   func(s *logicalview.RecoveryState) { s.Used = s.Used[1:] },
		"an unknown operation": func(s *logicalview.RecoveryState) {
			s.Used, s.Allocations = append(s.Used, object), []logicalview.RecoveryAllocation{{Object: object, Claim: uid(99)}}
		},
		"an object with two operations": func(s *logicalview.RecoveryState) {
			one := logicalview.RecoveryAllocation{Object: object, Claim: uid(50)}
			s.Used, s.Allocations = append(s.Used, object), []logicalview.RecoveryAllocation{one, one}
		},
		"an operation for an unknown object": func(s *logicalview.RecoveryState) {
			s.Allocations = []logicalview.RecoveryAllocation{{Object: object, Claim: uid(50)}}
		},
	} {
		if _, err := f.restoring(t, change); (err == nil) != (change == nil) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func ids(all ...byte) (out []logicalview.RecoveryIdentity) {
	for _, n := range all {
		out = append(out, logicalview.RecoveryIdentity{ID: uid(n), State: 3})
	}
	return out
}

// A permanent ledger is in the budget: itself with the copy of a checkpoint, and four
// times that for a recovery, which holds the JSON and what it decodes to as well.
func TestLedgerIsBudgeted(t *testing.T) {
	const limit = 1000
	without, with := newLedgerFixture(t, 0).config.Budget.Usage(), newLedgerFixture(t, limit).config.Budget.Usage()
	normal := with.Pools[admission.Memory].Bytes - without.Pools[admission.Memory].Bytes
	recovery := with.Pools[admission.Recovery].Bytes - without.Pools[admission.Recovery].Bytes
	if normal != limit*162 || recovery != 4*normal {
		t.Fatalf("%d and %d bytes are counted for the ledger", normal, recovery)
	}
}

// The view itself has the last word on the room for new objects, whatever the plan was
// told: with one free place, two new objects in a candidate are one too many.
func TestLedgerStageCountsNewObjects(t *testing.T) {
	f := newLedgerFixture(t, 3)
	g := f.stage(t, 50, []byte("x"))
	for _, n := range []byte{60, 61} {
		change := g.Operations[0].Objects[0]
		change.Before, change.After.Attr.Object.Allocation = 0, uid(n)
		g.Operations[0].Objects = append(g.Operations[0].Objects, change)
		_, err := f.view.Stage(t.Context(), g)
		if full := errors.Is(err, fsapi.NoSpace); full != (n == 61) || err == nil {
			t.Fatalf("with %d new objects: %v", n-59, err)
		}
	}
	f.uses(t, "refused", 0, 2)
}
