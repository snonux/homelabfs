package normalnode

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	mixed "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// reviewLaterAsk sends an ordinary write of role (C, or A itself) under the operation key.
// Of the command only what the operation needs is given.
func (w *powerWorld) reviewLaterAsk(role int, key string, c fsapi.Command) record.UUID {
	w.t.Helper()
	q, p := w.net.b.claim(role, key)
	c.Mount = p.Command.Mount
	if c.Parent.Home = p.Command.Parent.Home; c.Name != "" {
		c.Parent = p.Command.Parent
	} else {
		c.Parent = fsapi.ObjectID{}
	}
	p.Command = c
	object := p.Allocation
	if c.Object.Valid() {
		object, p.Allocation = c.Object, fsapi.ObjectID{}
	}
	intent, err := intentOf(c, object, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	q.Document.Internal.Intent = intent
	w.net.mu.Lock()
	w.net.plans[q.Operation] = p
	w.net.mu.Unlock()
	if role == roleA {
		w.a.handsOver.Store(true)
		if o, err := w.nodes[roleA].r.Origin(); err == nil {
			_, _ = o.Submit(w.t.Context(), q)
		}
	} else if err := w.net.send(roleC, roleA, q); err != nil {
		w.t.Logf("C's request: %v", err)
	}
	w.net.settle()
	return q.Operation
}

func (w *powerWorld) reviewLaterObject(name string) fsapi.ObjectID {
	return fsapi.ObjectID{Home: w.authority.Volumes[0].Volume, Allocation: sim.UUID(w.seed, "alloc/"+name)}
}

func reviewLaterMode(object fsapi.ObjectID, mode uint16) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Setattr, Object: object, Attributes: fsapi.Attributes{Mode: &mode}}
}

func reviewLaterCreate(name string) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Create, Name: name, Mode: 0o644, Flags: clientFlags}
}

func (w *powerWorld) reviewLaterShown() []storage.Snapshot {
	w.t.Helper()
	view := w.closure().view
	state, err := view.CheckpointState(w.t.Context(), *view.Frontiers().Visible)
	if err != nil {
		w.t.Fatal(err)
	}
	return state.Versions[0].Images
}

// Ordinary writes of C and of A's own under the first authority, whose power is cut at each
// of its syncs; so a write that is chosen there may never have been published. Then an
// authority that dies at its first sync, with no grant, so that places and indices differ
// from the order of the authorities that did something. The third one makes a symlink,
// changes modes of objects that the first one made, and renames by a transaction. Its view
// must be taken; that view under another authority's receipts must not.
func TestReviewCapturedLaterOrdinaryWritesOverASilentAuthority(t *testing.T) {
	unpublished, handed := 0, 0
	for at := 1; ; at++ {
		w := newPowerWorld(t, 640, vfs.Lose)
		look5cOn(w)
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		w.power[roleA].mu.Lock()
		w.power[roleA].at = w.power[roleA].syncs + at
		w.power[roleA].mu.Unlock()
		w.reviewLaterAsk(roleC, "of-c", reviewLaterCreate("of-c"))
		if !w.dark() {
			w.reviewLaterAsk(roleA, "of-a", reviewLaterCreate("of-a"))
		}
		whole := !w.dark()
		var before []storage.Snapshot
		if whole {
			before = w.reviewLaterShown()
		}
		w.net.lose.set(nil)
		w.cut(true)

		look5cOn(w)
		w.power[roleA].at = 1
		if w.begin() {
			t.Fatal("the second authority lives")
		}
		w.net.lose.set(nil)
		w.cut(true)

		look5cOn(w)
		if !w.begin() {
			t.Fatal("dark")
		}
		told := func(what string, role int, op record.UUID) {
			t.Helper()
			o, err := w.nodes[role].r.Origin()
			if err != nil {
				t.Fatal(err)
			}
			if s, _ := o.Status(op); s.Result == nil || s.Denied != nil || s.NoEffect {
				t.Fatalf("cut %d: %s: %+v", at, what, s)
			}
		}
		told("the symlink", roleC, w.reviewLaterAsk(roleC, "sym", fsapi.Command{Operation: fsapi.SymlinkOp, Name: "sym", Data: []byte("of-c")}))
		if w.shows("of-c") {
			told("A's mode of C's file", roleA, w.reviewLaterAsk(roleA, "mode-c", reviewLaterMode(w.reviewLaterObject("of-c"), 0o600)))
		}
		if w.shows("of-a") {
			told("C's mode of A's file", roleC, w.reviewLaterAsk(roleC, "mode-a", reviewLaterMode(w.reviewLaterObject("of-a"), 0o640)))
		}
		if !w.work(2) {
			t.Fatal("no transaction")
		}
		told("the last file", roleC, w.reviewLaterAsk(roleC, "last", reviewLaterCreate("last")))
		told("its mode", roleA, w.reviewLaterAsk(roleA, "mode-last", reviewLaterMode(w.reviewLaterObject("last"), 0o600)))
		shown := w.reviewLaterShown()
		w.cut(true)

		in := w.mixedInput()
		if len(in.Predecessors) != 3 {
			t.Fatalf("%d authorities", len(in.Predecessors))
		}
		third := in.Predecessors[2]
		r, err := origintxn.Recover(in)
		if err != nil {
			t.Fatalf("cut %d: %v", at, err)
		}
		var planned []int
		for _, e := range r.Effects() {
			planned = append(planned, e.PlannedAt())
			if e.Transaction == nil && e.PlannedAt() == 0 {
				handed++
				if !whole {
					unpublished++
				}
			}
			if e.PlannedAt() == 1 {
				t.Fatal("the silent authority planned something")
			}
		}
		last := in
		last.Journals = nil
		for _, j := range in.Journals {
			j.Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool {
				ref, err := record.NormalReference(raw)
				return err != nil || ref.Stream.Epoch != third.Volumes[0].Epoch
			})
			last.Journals = append(last.Journals, j)
		}
		v := journalView(t, third, last)
		c, err := mixed.CaptureMixed(v, mixed.Meta{Checkpoint: record.UUID{1},
			Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: record.Hash{0xb0}, ChunkSize: record.ClosureChunkSize, ChunkRoot: record.Hash{0xb1}},
			Catalog:  record.Hash{0xc0}, Payload: record.Hash{0xd0}, Ledgers: record.Hash{0xe0}}, r.CheckpointFacts(v.Cut))
		if err != nil {
			t.Fatalf("cut %d: the capture: %v", at, err)
		}
		a := w.nodes[roleA].r.roles
		image, limits, _, err := a.captured(t.Context(), in.Predecessors[0])
		if err != nil {
			t.Fatal(err)
		}
		recovery := fsservice.TransactionRecovery{Evidence: in, Images: []storage.Snapshot{image}, Limits: limits, MaxBytes: a.cfg.Limits.WithDefaults().MaxSnapshotBytes,
			Retain: func(context.Context, []origintxn.Equivalent) error { return nil }}
		want, err := fsservice.RecoverTransactions(t.Context(), recovery)
		if err != nil {
			t.Fatal(err)
		}
		recovery.Evidence.Checkpoint, recovery.Captured = &c, shown
		got, err := fsservice.RecoverTransactions(t.Context(), recovery)
		if err != nil {
			t.Fatalf("cut %d, planned %v: the true view is refused: %v", at, planned, err)
		}
		if !reflect.DeepEqual(got.Images(), want.Images()) {
			t.Fatalf("cut %d: the successor begins from other images", at)
		}
		// The recovered state under a replay's receipts, and the first authority's view, each
		// at the third one's position.
		prepared := slices.Clone(want.Images())
		for _, wrong := range [][]storage.Snapshot{prepared, slices.Clone(before)} {
			if wrong == nil {
				continue
			}
			p, q := &wrong[0].Image.Position, shown[0].Image.Position
			p.Epoch, p.Generation, p.Configuration = q.Epoch, q.Generation, q.Configuration
			recovery.Captured = wrong
			if _, err := fsservice.RecoverTransactions(t.Context(), recovery); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("cut %d: a view that is not the true one: %v", at, err)
			}
		}
		if whole {
			t.Logf("%d cuts, %d writes handed on, %d of them from a cut", at-1, handed, unpublished)
			break
		}
	}
	if unpublished == 0 {
		t.Fatal("no cut leaves a chosen write behind")
	}
}
