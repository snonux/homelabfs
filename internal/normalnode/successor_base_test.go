package normalnode

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// A base gives back the view that it was made of, with every answer. Cut off, changed at any place, of another successor, or with other
// files under a right sum it is refused, and none is no error.
func TestABaseIsTheWholeViewOrNothing(t *testing.T) {
	x := newInheriting(t, 975)
	var file bytes.Buffer
	if err := x.k.view.WriteBase(&file, x.k.hash); err != nil {
		t.Fatal(err)
	}
	raw := file.Bytes()
	v, err := nextview.ReadBase(raw, x.k.hash)
	if err != nil {
		t.Fatal(err)
	}
	through, cut := x.k.view.Through()
	if gotThrough, gotCut := v.Through(); v.Digest() != x.k.view.Digest() || gotThrough != through || !reflect.DeepEqual(gotCut, cut) {
		t.Fatalf("another view: %d, %+v", gotThrough, gotCut)
	}
	answers := 0
	for _, g := range x.k.view.Inherited().Identities {
		want, ok, err := x.k.view.Answer(t.Context(), record.UUID(g.ID))
		got, also, err2 := v.Answer(t.Context(), record.UUID(g.ID))
		if err != nil || err2 != nil || ok != also || !reflect.DeepEqual(got.Value.Objects, want.Value.Objects) || got.Grant != want.Grant || got.NoEffect != want.NoEffect {
			t.Errorf("%v: %+v, %v and %+v, %v", g.ID, want, err, got, err2)
		}
		if ok {
			answers++
		}
	}
	if answers == 0 {
		t.Error("the history has no answer to compare")
	}
	var again bytes.Buffer
	if err := v.WriteBase(&again, x.k.hash); err != nil || !bytes.Equal(again.Bytes(), raw) {
		t.Errorf("written again it is another one: %v", err)
	}

	refused := func(what string, raw []byte, of record.Hash) {
		t.Helper()
		if _, err := nextview.ReadBase(raw, of); !errors.Is(err, nextview.ErrBase) {
			t.Errorf("%s: %v", what, err)
		}
	}
	refused("of another successor", raw, record.Hash{1})
	refused("empty", nil, x.k.hash)
	for i := range 40 {
		at := i * (len(raw) - 1) / 39
		refused("cut off", raw[:at], x.k.hash)
		other := slices.Clone(raw)
		other[at]++
		refused("changed", other, x.k.hash)
		if at < len(raw)-sha256.Size { // whoever makes the sum anew still has the digest against them, or no whole record
			sum := sha256.Sum256(other[:len(other)-sha256.Size])
			copy(other[len(other)-sha256.Size:], sum[:])
			if v, err := nextview.ReadBase(other, x.k.hash); err == nil && v.Digest() != x.k.view.Digest() {
				t.Errorf("byte %d changes the view, and nobody sees it", at)
			}
		}
	}

	files, err := NewSuccessorFiles(filepath.Join(t.TempDir(), "authority"), id(1))
	if err != nil {
		t.Fatal(err)
	}
	if v, err := files.base(x.k.hash); v != nil || err != nil {
		t.Errorf("no file: %v, %v", v, err)
	}
	put := func(raw []byte) {
		if err := os.WriteFile(files.BasePath(x.k.hash), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(raw)
	if v, err := files.base(x.k.hash); err != nil || v.Digest() != x.k.view.Digest() {
		t.Errorf("the file: %v", err)
	}
	put(raw[1:])
	if _, err := files.base(x.k.hash); !errors.Is(err, ErrBaseFile) {
		t.Errorf("a damaged file: %v", err)
	}
}

// The promise that an authority came of refuses no checkpoint of it. One about that authority does, and so does one at a node that
// does not know what the authority began with.
func TestAPromiseBeforeTheAuthorityRefusesNoCheckpoint(t *testing.T) {
	p := newPartnerWorld(t)
	n := &Node{promises: p.promises, repl: &Replication{roles: &roleState{}}}
	next := p.authority
	next.Volumes = slices.Clone(next.Volumes)
	next.Volumes[0].Epoch++
	refused := func(what string, a record.NormalAuthority, want error) {
		t.Helper()
		if ref, err := n.unpromised(t.Context(), a); ref != nil || !errors.Is(err, want) {
			t.Errorf("%s: %v, %v", what, ref, err)
		}
	}
	p.promise(t.Context())
	refused("nothing is known of a takeover", next, errPromised)
	n.repl.roles.inherited.Store(&succession{hash: ptHash(t, next)})
	refused("the successor", next, nil)
	refused("the authority before", p.authority, errPromised)
	n.repl.roles.inherited.Store(&succession{hash: ptHash(t, p.authority)})
	refused("the promise closes this very one", p.authority, errPromised)
}
