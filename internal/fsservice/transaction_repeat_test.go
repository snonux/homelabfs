package fsservice

import (
	"maps"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// One object moves more than once, so the second request edits a reference
// whose parent has another home than the object (review finding A).
func TestTransactionMovesOneObjectRepeatedly(t *testing.T) {
	type step struct {
		to      txconformance.VolumePath
		replace bool
	}
	anchor := txconformance.Path(txconformance.AnchorVolume, "a")
	for kind, c := range map[string]struct{ from, occupied txconformance.VolumePath }{
		"file":      {one("d/f"), two("t/existing")},
		"symlink":   {one("d/s"), two("t/existing")},
		"directory": {one("d/sub"), two("t/emptydir")},
	} {
		for name, steps := range map[string][]step{
			"there and back":           {{to: two("t/n")}, {to: c.from}},
			"back under a new name":    {{to: two("t/n")}, {to: one("back")}},
			"replace, then back":       {{to: c.occupied, replace: true}, {to: c.from}},
			"onward to the anchor":     {{to: two("t/n")}, {to: anchor}},
			"there, back and there":    {{to: two("t/n")}, {to: c.from}, {to: two("t/n")}},
			"renamed there, then back": {{to: two("t/n")}, {to: two("t/m")}, {to: c.from}},
		} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				f := openTx(t, nil, nil)
				want := maps.Clone(f.before().Entries)
				at := c.from
				for i, s := range steps {
					var edit func(*fsapi.TransactionSpec)
					if s.replace {
						edit = replace
					}
					if out := wait(t, f.Execute(f.request(uint64(i+1), fsapi.Rename, at, s.to, txconformance.User, edit))); out.State != fsapi.Committed {
						t.Fatalf("step %d: %+v", i+1, out)
					}
					object := want[at]
					delete(want, at)
					// A directory takes its descendants along.
					if inner := txconformance.Path(at.Volume, at.Path+"/x"); want[inner].Valid() {
						want[txconformance.Path(s.to.Volume, s.to.Path+"/x")] = want[inner]
						delete(want, inner)
					}
					want[s.to] = object
					if got := f.before().Entries; !maps.Equal(got, want) {
						t.Fatalf("step %d: entries %v, want %v", i+1, got, want)
					}
					at = s.to
				}
				if err := f.verifyGraph(); err != nil || f.Err() != nil {
					t.Fatal(err, f.Err())
				}
			})
		}
	}
}
