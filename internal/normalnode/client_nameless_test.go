package normalnode

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Task tg5: the key all_origin_nameless_end and A's checkpoints.

// A checkpoint is of the setting it was made with, also the first one, when no receipt has
// gone yet. With the other setting it does not come back as a view, and nothing is published
// over it: no file changes, and the refusal names the key.
func TestCheckpointOfTheOtherNamelessEnd(t *testing.T) {
	bothEnds(t, func(t *testing.T, edit ...func(*RoleConfig)) {
		w := newClaimWorld(t, 9940, 256, edit...)
		root, on := w.rootOf(roleC), len(edit) > 0
		file := w.file(roleC, "file")
		w.does(roleB, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("data")})
		w.does(roleC, unlinkOf(root, "file"))
		if r := w.done(roleB, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("late")}); (r.Code == fsapi.NotFound) != on {
			t.Fatalf("a write to the nameless file: %v", r.Code)
		}
		w.net.settle()
		w.mustPass(w.p)
		k := w.newest().whole
		if k.NamelessEnd() != on || k.ReceiptFloor != 0 {
			t.Fatalf("the first checkpoint: nameless end %v, floor %d", k.NamelessEnd(), k.ReceiptFloor)
		}
		view, err := w.restore(k)
		if err != nil {
			t.Fatal(err)
		}
		if err := view.Close(); err != nil {
			t.Fatal(err)
		}
		w.file(roleC, "after")
		w.net.settle()
		cfg := &w.nodes[roleA].r.roles.cfg
		cfg.NamelessEnd = !on
		defer func() { cfg.NamelessEnd = on }()
		if _, err := w.restore(k); !errors.Is(err, logicalview.ErrNamelessEnd) {
			t.Errorf("a view with the other setting: %v", err)
		}
		w.restart()
		before := diskFiles(t, w.disk)
		if err := w.p.pass(t.Context()); !errors.Is(err, errNamelessKey) || !strings.Contains(err.Error(), "all_origin_nameless_end") {
			t.Errorf("a pass with the other setting: %v", err)
		}
		state := func() string { return w.nodes[roleA].r.adminLedger().State }
		if want := namelessState(on); state() != want {
			t.Errorf("the status says %q, want %q", state(), want)
		}
		if !maps.Equal(before, diskFiles(t, w.disk)) {
			t.Error("something was written")
		}
		cfg.NamelessEnd = on
		w.mustPass(w.p)
		if state() != "OK" {
			t.Errorf("with the setting of the store the status says %q", state())
		}
	})
}

// namelessState is the status of a node over a store that was made with the key, or without
// it, when the node has the other setting.
func namelessState(made bool) string {
	if made {
		return "MISSING(all_origin_nameless_end)"
	}
	return "REFUSED(all_origin_nameless_end)"
}
