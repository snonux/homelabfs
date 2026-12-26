package normalnode

import (
	"git.buetow.org/homelabfs/internal/fsapi"
	"testing"
)

// A's logical view has a new serving generation even if the volume, root
// and directory revision are unchanged. fsapi.Command binds a cursor to
// the issuing serving generation.
func TestReview9d5CursorFromAnotherServingLifetime(t *testing.T) {
	const seed = 98451
	first := newLedgerWorld(t, seed, 64)
	first.file(roleC, "a")
	first.file(roleC, "b")
	root := first.rootOf(roleC)
	page := first.done(roleC, readdirOf(root, 1))
	if page.Code != fsapi.OK || len(page.Entries) != 1 || page.Entries[0].Name != "a" {
		t.Fatal(page)
	}
	_, gen1, ok := first.nodes[roleA].r.Ledger()
	if !ok {
		t.Fatal("missing first view")
	}
	next := newLedgerWorld(t, seed, 64)
	next.file(roleC, "a")
	next.file(roleC, "b")
	_, gen2, ok := next.nodes[roleA].r.Ledger()
	if !ok || gen1 == gen2 || root != next.rootOf(roleC) {
		t.Fatal("need distinct lifetimes at the same root")
	}
	resume := readdirOf(root, 1)
	resume.After, resume.DirectoryRevision, resume.Generation = page.Entries[0].Name, page.DirectoryRevision, page.Generation
	if got := next.done(roleC, resume); got.Code != fsapi.Stale {
		t.Fatalf("cursor survived a change of serving generation: code %v, names %v, cursor used volume generation %t", got.Code, readdirNames(got.Entries), page.Generation == first.authority.Volumes[0].Generation)
	}
}
