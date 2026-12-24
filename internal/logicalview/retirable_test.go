package logicalview_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Task 9d5, slice 6c5d: what a retirement through a cut is about.
func TestRetirable(t *testing.T) {
	f := newViewFixture(t)
	g := f.stage(t, 50, []byte("next"))
	e := f.selectStage(t, g)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	claims, files, ok := f.view.Retirable(e.Selected)
	if !ok || len(claims) != 1 || claims[0].Stage.Claim != g.Claim || claims[0].Evidence == nil || len(files) != 1 {
		t.Fatal(ok, claims, files)
	}
	other := e.Selected
	other.Certificate.SHA256[0] ^= 1
	if _, _, ok := f.view.Retirable(other); ok {
		t.Fatal("another cut at the same slot")
	}
	for _, durable := range []bool{false, true} {
		if err := f.view.MarkBacking(t.Context(), e.Selected, durable, []byte("replacement")); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.view.Retire(t.Context(), e.Selected, []fsapi.UUID{g.Claim}, []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	if claims, _, ok := f.view.Retirable(e.Selected); !ok || len(claims) != 0 {
		t.Fatal("after the retirement:", ok, claims)
	}
	if err := f.view.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := f.view.Retirable(e.Selected); ok {
		t.Fatal("a closed view")
	}
}
