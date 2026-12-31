package logicalview_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task ad5, T7: the view of the next authority.

// decides stages and publishes g at A and gives it to the fold.
func (f *viewFixture) decides(t *testing.T, fold *logicalview.Fold, g logicalview.Stage) {
	t.Helper()
	e := f.selectStage(t, g)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if err := fold.Apply(t.Context(), logicalview.Decided{Stage: g, Cut: &e.Selected}); err != nil {
		t.Fatal(err)
	}
}

func newFold(t *testing.T, c logicalview.Config) *logicalview.Fold {
	t.Helper()
	v, err := logicalview.New(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	fold, err := logicalview.NewFold(v)
	if err != nil {
		t.Fatal(err)
	}
	return fold
}

func leaves(t *testing.T, fold *logicalview.Fold) logicalview.Inherited {
	t.Helper()
	in, err := fold.Leave(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	fold.Close()
	return in
}

// next is the configuration of the authority after that of f, on B, with this setting.
func (f *viewFixture) next(namelessEnd bool) logicalview.Config {
	c, a := f.config, f.config.Authority
	a.Sequencer, a.OwnerPartner = record.Launch{Node: uid(21), Incarnation: uid(25)}, record.Launch{Node: uid(22), Incarnation: uid(26)}
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Configuration, a.Volumes[0].Epoch = uid(9), a.Volumes[0].Epoch+1
	a.ManifestSHA256 = record.SettingsManifest(namelessEnd)
	c.Authority, c.Generation, c.Baseline, c.NamelessEnd = a, uid(35), nil, namelessEnd
	return c
}

// The next view has the bytes of every decided slot, begins at slot 1, refuses each ID of the
// old authority, and goes on writing.
func TestSuccessorBeginsWhereTheOldOneEnded(t *testing.T) {
	f := newLedgerFixture(t, 32)
	fold := newFold(t, f.config)
	for id := byte(50); id < 60; id++ { // more slots than a view keeps claims or versions
		g := f.stage(t, id, []byte{id, id})
		f.decides(t, fold, g)
		cut := record.SelectedRef{Slot: g.Slot, Certificate: evidence(g, record.Hash{}).Selected.Certificate}
		f.retire(t, cut, id)
	}
	in := leaves(t, fold)
	c := f.next(false)
	v, err := logicalview.Succeed(t.Context(), c, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &viewFixture{config: c, view: v, root: f.root, file: f.file}
	if got := readFile(t, v, f.file); got != "\x3b\x3bse" {
		t.Fatalf("the file has %q", got)
	}
	b.uses(t, "inherited", 10, 2)
	b.floor(t, "inherited", 10, 0)
	for id := byte(50); id < 60; id++ {
		_, err := v.Stage(t.Context(), b.stage(t, id, []byte("again")))
		requireError(t, err, fsapi.Stale)
	}
	g := b.stage(t, 60, []byte("new"))
	if g.Slot.Serial != 1 || g.Previous != nil {
		t.Fatalf("the first slot is %d after %v", g.Slot.Serial, g.Previous)
	}
	if err := v.Publish(t.Context(), b.selectStage(t, g)); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, v, f.file); got != "newe" {
		t.Fatalf("after a write: %q", got)
	}
}

// Only the authority of a rollback begins with the files of another recovery generation, and it with nothing else.
func TestOnlyARollbackBeginsAnotherGeneration(t *testing.T) {
	f := newLedgerFixture(t, 32)
	fold := newFold(t, f.config)
	f.decides(t, fold, f.stage(t, 50, []byte("one")))
	in := leaves(t, fold)
	set := func(change func(a *record.NormalAuthority, v *record.NormalVolume)) logicalview.Config {
		c := f.next(false)
		c.Authority.Volumes = []record.NormalVolume{c.Authority.Volumes[0]}
		change(&c.Authority, &c.Authority.Volumes[0])
		return c
	}
	another := func(a *record.NormalAuthority, v *record.NormalVolume) {
		a.RecoveryGeneration, v.Generation = record.UUID{91}, record.UUID{91}
	}
	restored := func(a *record.NormalAuthority, v *record.NormalVolume) {
		another(a, v)
		a.ManifestVersion, v.Configuration = 1, record.RestoredConfiguration(v.Volume, v.Generation)
	}
	for name, c := range map[string]logicalview.Config{
		"another generation": set(another),
		"a rollback in the generation of the files": set(func(a *record.NormalAuthority, v *record.NormalVolume) {
			a.ManifestVersion, a.RecoveryGeneration, v.Configuration = 1, v.Generation, record.RestoredConfiguration(v.Volume, v.Generation)
		}),
		"a rollback without a higher epoch": set(func(a *record.NormalAuthority, v *record.NormalVolume) {
			restored(a, v)
			v.Epoch = in.Files.Image.Position.Epoch
		}),
	} {
		if _, err := logicalview.Succeed(t.Context(), c, in, nil); !errors.Is(err, fsapi.Stale) {
			t.Errorf("%s: %v", name, err)
		}
	}
	c := set(restored)
	v, err := logicalview.Succeed(t.Context(), c, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, v, f.file); got != "onee" {
		t.Fatalf("the file has %q", got)
	}
}

// The floor goes up with each slot. With the floor of its start alone, the images would keep
// a receipt for each slot, and a write that A acknowledged would no longer fit here.
func TestFoldRaisesTheFloorWithEachSlot(t *testing.T) {
	f := newLedgerFixture(t, 200)
	f.config.Limits.MaxSnapshotBytes = 4 << 10
	view, err := logicalview.New(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.view = view
	fold := newFold(t, f.config)
	for id := byte(50); id < 150; id++ {
		g := f.stage(t, id, []byte{id})
		f.decides(t, fold, g)
		f.retire(t, record.SelectedRef{Slot: g.Slot, Certificate: evidence(g, record.Hash{}).Selected.Certificate}, id)
		if image := fold.Image(); len(image.Receipts) != 1 {
			t.Fatalf("slot %d: %d receipts", g.Slot.Serial, len(image.Receipts))
		}
	}
	if in := leaves(t, fold); in.Files.Image.ReceiptFloor != 100 || len(in.Files.Image.Receipts) != 0 {
		t.Fatalf("it leaves a floor of %d and %d receipts", in.Files.Image.ReceiptFloor, len(in.Files.Image.Receipts))
	}
}

// A slot that did nothing changes no file, but its ID and its object are used for good.
func TestSlotWithoutEffectKeepsItsIDAndObject(t *testing.T) {
	f := newLedgerFixture(t, 32)
	fold := newFold(t, f.config)
	object := fsapi.ObjectID{Home: f.file.Home, Allocation: uid(70)}
	g := f.staged(t, 50, f.creates(t, 50, object))
	cut := evidence(g, record.Hash{}).Selected
	if err := fold.Apply(t.Context(), logicalview.Decided{Stage: g, Cut: &cut, NoEffect: true}); err != nil {
		t.Fatal(err)
	}
	c := f.next(false)
	v, err := logicalview.Succeed(t.Context(), c, leaves(t, fold), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &viewFixture{config: c, view: v, root: f.root, file: f.file}
	if n := len(b.image(t).Objects); n != 2 {
		t.Fatalf("%d objects", n)
	}
	b.uses(t, "inherited", 1, 3)
	_, err = v.Stage(t.Context(), b.staged(t, 51, b.creates(t, 51, object)))
	requireError(t, err, fsapi.Stale)
	object.Allocation = uid(71)
	if _, err = v.Stage(t.Context(), b.staged(t, 51, b.creates(t, 51, object))); err != nil {
		t.Fatalf("with a new object: %v", err)
	}
}

// creates makes object under "new".
func (f *viewFixture) creates(t *testing.T, id byte, object fsapi.ObjectID) storage.Operation {
	t.Helper()
	op := create(t, storage.Snapshot{Image: f.image(t)}, id, f.root, object, 0)
	op.Objects[1].After.References[0].Name = "new"
	op.Entries[0].Before.Name, op.Entries[0].After.Name = "new", "new"
	return op
}

// Each setting of nameless end with the other one, and with an authority that says nothing.
func TestSuccessorNeedsTheSameNamelessEnd(t *testing.T) {
	for _, on := range []bool{false, true} {
		f := newLedgerFixture(t, 32)
		if on {
			f = newNamelessFixture(t)
		}
		fold := newFold(t, f.config)
		f.decides(t, fold, f.stage(t, 50, []byte("one")))
		in := leaves(t, fold)
		silent, lying := f.next(on), f.next(on)
		silent.Authority.ManifestSHA256 = record.Hash{}
		lying.Authority.ManifestSHA256 = record.SettingsManifest(!on)
		for what, c := range map[string]logicalview.Config{"the other setting": f.next(!on), "an authority without it": silent, "an authority with the other one": lying} {
			_, err := logicalview.Succeed(t.Context(), c, in, nil)
			requireError(t, err, logicalview.ErrNamelessEnd)
			if err == nil || !strings.Contains(err.Error(), "nameless end") {
				t.Fatalf("%v, %s: %v", on, what, err)
			}
		}
		if _, err := logicalview.Succeed(t.Context(), f.next(on), in, nil); err != nil {
			t.Fatalf("%v with itself: %v", on, err)
		}
	}
}

func TestFoldRefusals(t *testing.T) {
	plain := newViewFixture(t)
	_, err := logicalview.NewFold(plain.view)
	requireError(t, err, fsapi.Unsupported) // no permanent ledger
	f := newLedgerFixture(t, 32)
	g := f.stage(t, 50, []byte("one"))
	f.selectStage(t, g)
	_, err = logicalview.NewFold(f.view)
	requireError(t, err, fsapi.Busy) // its last slot is open

	f = newLedgerFixture(t, 32)
	fold := newFold(t, f.config)
	first := f.stage(t, 50, []byte("one"))
	e := f.selectStage(t, first)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	second := f.stage(t, 51, []byte("two"))
	requireError(t, fold.Apply(t.Context(), logicalview.Decided{Stage: second}), fsapi.Stale) // slot 1 is missing
	other := e.Selected
	other.Slot.Serial = 7
	requireError(t, fold.Apply(t.Context(), logicalview.Decided{Stage: first, Cut: &other}), fsapi.Stale)
	if err := fold.Apply(t.Context(), logicalview.Decided{Stage: first}); err != nil {
		t.Fatal(err)
	}
	requireError(t, fold.Apply(t.Context(), logicalview.Decided{Stage: second}), fsapi.Stale) // after one without a certificate
}

// The daemon's verifier is asked about the whole inheritance. One that refuses it keeps the
// view closed, and gives the reservation back.
func TestSuccessorAsksItsVerifier(t *testing.T) {
	f := newLedgerFixture(t, 32)
	fold := newFold(t, f.config)
	f.decides(t, fold, f.stage(t, 50, []byte("one")))
	in, c := leaves(t, fold), f.next(false)
	refuse, asked := true, false
	c.Verifier = verifierFunc(func(_ context.Context, k logicalview.Check) error {
		if k.Phase != logicalview.Recovery {
			return nil
		}
		asked = string(k.Evidence.Proof) == "plan" && len(k.Recovery.Identities) == 1
		if refuse {
			return fsapi.Permission
		}
		return nil
	})
	budget, err := c.Limits.PrivateBudget()
	if err != nil {
		t.Fatal(err)
	}
	c.Budget = budget
	_, err = logicalview.Succeed(t.Context(), c, in, []byte("plan"))
	requireError(t, err, fsapi.Permission)
	refuse = false
	if _, err := logicalview.Succeed(t.Context(), c, in, []byte("plan")); err != nil || !asked {
		t.Fatalf("%v, asked %v", err, asked) // the budget has room for one view only
	}
}
