package fsservice

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// The steps of finding D: in an honest publication one home's operation is
// replaced by an empty one for a home that the redo leaves alone. Here every
// subset of the honest operations and an empty one for each member is tried;
// only the honest set passes.
func TestRealVerifierRequiresEachChangedHomeByName(t *testing.T) {
	f, v := openRealTx(t)
	name, wrong, right := "", 0, 0
	v.before = func(c logicalview.Check) {
		honest := map[fsapi.UUID]bool{} // whether the home's operation has an effect
		candidates := append([]storage.Operation(nil), c.Stage.Operations...)
		for _, o := range c.Stage.Operations {
			honest[o.Position.Volume] = len(o.Objects)+len(o.Entries) > 0
		}
		first := c.Stage.Operations[0]
		for _, m := range c.Authority.Volumes {
			position := first.Position
			position.Volume = m.Volume
			candidates = append(candidates, storage.Operation{ID: first.ID, Kind: first.Kind, Object: first.Object, Position: position})
		}
		for set := range 1 << len(candidates) {
			changed, homes, same := c, map[fsapi.UUID]bool{}, true
			changed.Stage.Operations = nil
			for i, o := range candidates {
				if set&(1<<i) == 0 {
					continue
				}
				effect, needed := honest[o.Position.Volume]
				same = same && needed && !homes[o.Position.Volume] && effect == (len(o.Objects)+len(o.Entries) > 0)
				homes[o.Position.Volume] = true
				changed.Stage.Operations = append(changed.Stage.Operations, storage.CopyOperation(o))
			}
			same = same && len(homes) == len(honest)
			err := v.Verifier.Check(context.Background(), changed)
			if same && err != nil || !same && !errors.Is(err, fsapi.Stale) {
				t.Errorf("%s, operations %05b of %d honest: %v", name, set, len(c.Stage.Operations), err)
			}
			if same {
				right++
			} else {
				wrong++
			}
		}
	}
	for n, r := range []struct {
		name    string
		request fsapi.ExecuteRequest
	}{
		{"a rename across volumes", f.move()},
		{"a rename inside a volume", f.request(2, fsapi.Rename, two("t/existing"), two("t/moved"), txconformance.User, nil)},
		{"a link across volumes", f.request(3, fsapi.Link, two("t/moved"), one("d/again"), txconformance.User, nil)},
		{"a rename without effect", f.request(4, fsapi.Rename, one("d/again"), two("t/moved"), txconformance.User, replace)},
	} {
		name = r.name
		if out := wait(t, f.Execute(r.request)); out.State != fsapi.Committed {
			t.Fatalf("request %d: %+v", n+1, out)
		}
	}
	f.idle()
	if right < 4 || wrong < 60 {
		t.Fatalf("%d honest sets, %d others", right, wrong)
	}
}
