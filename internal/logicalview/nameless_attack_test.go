package logicalview_test

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Second review of tg5: the view of all_origin_nameless_end.

// An UNLINK that was declined takes nothing: a write to the object goes on after it. While
// one is open nothing else gets a slot, so no write can be in flight across the end.
func TestAttackDeclinedUnlinkTakesNothing(t *testing.T) {
	f := newNamelessFixture(t)
	write := f.stage(t, 51, []byte("more"))
	g := f.staged(t, 50, unlinkBase(t, f.snapshot(t), f.root, f.file))
	digest, err := f.view.Stage(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.view.Stage(t.Context(), write); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("a write beside an open slot: %v", err)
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
	if got := readFile(t, f.view, f.file); got != "base" {
		t.Fatalf("after the declined UNLINK: %q", got)
	}
	f.publish(t, 52, "more")
	if got := readFile(t, f.view, f.file); got != "more" {
		t.Fatalf("%q", got)
	}
}

// A state under the mark that has what cannot be in one, a removed name or an object without
// a name, does not come back as a view. Nor does one of a view without the key that somebody
// marked afterwards.
func TestAttackMarkOnTheWrongFiles(t *testing.T) {
	off := newLedgerFixture(t, 32)
	off.publishes(t, off.staged(t, 50, unlinkBase(t, off.snapshot(t), off.root, off.file)))
	off.config.NamelessEnd = true
	if _, err := off.restoring(t, func(s *logicalview.RecoveryState) { s.NamelessEnd = true }); err == nil {
		t.Error("the files of a view without the key, marked")
	}
	on := newNamelessFixture(t)
	for name, change := range map[string]func(*storage.Image){
		"a removed name": func(i *storage.Image) {
			i.Entries = append(i.Entries, storage.Entry{Parent: on.root, Name: "z", Revision: 2})
		},
		"an object without a name": func(i *storage.Image) { i.Objects[1].Attr.Nlink, i.Objects[1].References, i.Entries = 0, nil, nil },
	} {
		if _, err := on.restoring(t, func(s *logicalview.RecoveryState) { change(&s.Versions[0].Images[0].Image) }); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
