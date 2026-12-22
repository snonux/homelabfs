package logicalview_test

import (
	"bytes"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// publish stages, selects and publishes one write of file.
func (f *viewFixture) publish(t *testing.T, id byte, data string) record.SelectedRef {
	t.Helper()
	e := f.selectStage(t, f.stage(t, id, []byte(data)))
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	return e.Selected
}

// The baseline artifact carries the whole state at the cut: restored from its
// bytes alone, a view has the same cut, contents, claims, reserved identities
// and handles. Encoding twice gives the same bytes.
func TestCheckpointStateRestoresFromBaselineArtifact(t *testing.T) {
	f := newViewFixture(t)
	f.publish(t, 50, "next")
	allocation := fsapi.ObjectID{Home: f.file.Home, Allocation: uid(60)}
	for i := byte(0); i < 6; i++ { // enough that map order would show
		if err := f.view.ReserveIdentity(t.Context(), uid(70+i), fsapi.ObjectID{Home: f.file.Home, Allocation: uid(60 + i)}); err != nil {
			t.Fatal(err)
		}
	}
	o, err := f.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	flags := fsapi.OpenFlags{Access: fsapi.ReadOnly}
	handle, err := o.Open(t.Context(), f.file, flags)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	cut := f.publish(t, 51, "latest")
	encode := func() ([]byte, baseline.Sections) {
		state, err := f.view.CheckpointState(t.Context(), cut)
		if err != nil {
			t.Fatal(err)
		}
		b, err := baseline.New(f.config.Authority, state)
		if err != nil {
			t.Fatal(err)
		}
		raw, sections, err := b.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return raw, sections
	}
	// The state is a copy: changing it leaves the view and later states alone.
	state, err := f.view.CheckpointState(t.Context(), cut)
	if err != nil {
		t.Fatal(err)
	}
	raw, sections := encode()
	for i := range state.Claims {
		state.Claims[i].Evidence.Selected.Slot.Serial++
	}
	for range 8 {
		if again, _ := encode(); !bytes.Equal(raw, again) {
			t.Fatal("the same state gives other bytes")
		}
	}
	a := f.config.Authority
	m := record.ClosureCheckpoint{Cluster: a.Cluster, Closure: a.Closure, Authority: cut.Slot.Authority, Cut: cut,
		Volumes: []record.VolumeCut{{Volume: a.Volumes[0].Volume, Generation: a.Volumes[0].Generation, Cut: cut}}, Catalog: sections.Catalog, Payload: sections.Payload, Ledgers: sections.Ledgers}
	b, err := baseline.Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	// A new lifetime picks a random generation; the open handle needs its own.
	config := f.config
	config.Generation = uid(98)
	restored, err := b.Restore(t.Context(), config, []byte("recovery"))
	if err != nil {
		t.Fatal(err)
	}
	if restored.Generation() != f.config.Generation || config.Generation != uid(98) {
		t.Fatal("generation", restored.Generation())
	}
	if got := readFile(t, restored, f.file); got != "latest" {
		t.Fatal(got)
	}
	if fr := restored.Frontiers(); fr.Visible == nil || *fr.Visible != cut || !reflect.DeepEqual(fr, f.view.Frontiers()) {
		t.Fatalf("frontiers %+v", fr)
	}
	claims := func(v *logicalview.Store) (ids []fsapi.UUID) {
		for _, c := range v.Claims() {
			ids = append(ids, c.Stage.Claim)
		}
		slices.SortFunc(ids, func(a, b fsapi.UUID) int { return bytes.Compare(a[:], b[:]) })
		return ids
	}
	if got := claims(restored); len(got) != 2 || !slices.Equal(got, claims(f.view)) {
		t.Fatalf("claims %v", got)
	}
	requireError(t, restored.ReserveIdentity(t.Context(), uid(99), allocation), fsapi.Stale)
	if object, rights, err := restored.ResolveHandle(f.config.Generation, handle); err != nil || object != f.file || rights != flags {
		t.Fatal("lost handle", object, rights, err)
	}
}

// Only a settled view at exactly the cut has a checkpoint state.
func TestCheckpointStateRefusals(t *testing.T) {
	f := newViewFixture(t)
	first := f.publish(t, 50, "one")
	cut := f.publish(t, 51, "two")
	refused := func(why string, at record.SelectedRef, want error) {
		t.Helper()
		if _, err := f.view.CheckpointState(t.Context(), at); err == nil {
			t.Fatal(why)
		} else {
			requireError(t, err, want)
		}
	}
	refused("an earlier cut", first, fsapi.Stale)
	pin, err := f.view.PinVersion(&first)
	if err != nil {
		t.Fatal(err)
	}
	refused("a pinned version", cut, fsapi.Busy)
	pin.Release()
	if _, err := f.view.CheckpointState(t.Context(), cut); err != nil {
		t.Fatal(err)
	}
	g := f.stage(t, 52, []byte("three"))
	digest, err := f.view.Stage(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	refused("an open candidate", cut, fsapi.Busy)
	e := evidence(g, digest)
	if err := f.view.Select(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	refused("selected, not published", cut, fsapi.Busy)
	refused("selected, not published", e.Selected, fsapi.Busy)
}
