package fsservice

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// Review of the design "The space of an object without a name" (tg5). A view of cross-volume
// transactions may have a permanent ledger too, and it shares the projection with the
// ordinary path. Its recovery does not: that replays the commits outside the view. Whatever
// the view does with nameless objects and removed names, the recovery must do as well.
func TestAttackEndingInATransactionView(t *testing.T) {
	f := openTx(t, func(c *logicalview.Config) { c.Limits.Ledger = 256 }, nil)
	steps := []fsapi.ExecuteRequest{
		f.request(1, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, replace),
		f.request(2, fsapi.Rename, two("t/existing"), one("d/f"), txconformance.User, nil),
		f.request(3, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, nil),
	}
	for n, r := range steps {
		if out := wait(t, f.Execute(r)); out.State != fsapi.Committed {
			t.Fatalf("request %d: %+v", n+1, out)
		}
		f.idle()
	}
	use := func() (objects, entries int) {
		o, err := f.view.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = o.Close() }()
		for _, v := range f.fx.Volumes {
			image, err := o.Image(t.Context(), v.Volume)
			if err != nil {
				t.Fatal(err)
			}
			objects, entries = objects+len(image.Objects), entries+len(image.Entries)
		}
		return objects, entries
	}
	objects, entries := use()
	if err := f.Restart(); err != nil {
		t.Fatalf("the committed history does not come back: %v", err)
	}
	if o, e := use(); o != objects || e != entries {
		t.Fatalf("%d objects and %d names before the restart, %d and %d after it", objects, entries, o, e)
	}
}

// So a view in which nameless objects end takes no transactions: the service is refused by
// name before it does anything.
func TestNoTransactionsWithNamelessEnd(t *testing.T) {
	_, err := newTxHarness(t, txconformance.DefaultFixture(), func(c *logicalview.Config) { c.Limits.Ledger, c.NamelessEnd = 256, true }, nil)
	if !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "nameless end takes no transactions") {
		t.Fatal(err)
	}
}
