package fsservice

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// Transactions on a volume whose files end with their last name (docs/spec/Transactions/22-removed-files.md).

func endsNames(c *logicalview.Config) {
	c.NamelessEnd, c.Limits.Ledger, c.Authority.ManifestSHA256 = true, 256, record.RunsNamelessManifest()
}

// nothingNameless wants each image of the view without an object that has no name and without a trace of a removed name.
func (f *txFixture) nothingNameless() {
	f.t.Helper()
	o, err := f.view.Begin(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	for _, v := range f.fx.Volumes {
		image, err := o.Image(f.t.Context(), v.Volume)
		if err != nil {
			f.t.Fatal(err)
		}
		if !image.NamelessEnd {
			f.t.Fatal("the view lost its mark")
		}
		for _, x := range image.Objects {
			if x.Attr.Nlink == 0 {
				f.t.Fatalf("object %v is there without a name", x.Attr.Object)
			}
		}
		for _, e := range image.Entries {
			if e.Target == nil {
				f.t.Fatalf("the removed name %q left a trace", e.Name)
			}
		}
	}
}

// What the rule was refused for at first (C2 of tg5): the replay of a recovery stands outside of the view. Each rename here
// takes the last name of a file of another volume or lets a name come again, and a successor replays all of them.
func TestTransactionsEndNamelessFilesOverTakeovers(t *testing.T) {
	f := openTx(t, endsNames, nil)
	nodes := []fsapi.UUID{uid(6), uid(8), uid(9)}
	replace := func(s *fsapi.TransactionSpec) { s.Replacement = fsapi.Replace }
	for n, names := range [][2]txconformance.VolumePath{{one("d/f"), two("t/existing")}, {two("t/existing"), one("d/f")}, {one("d/f"), two("t/existing")}, {two("t/existing"), two("z")}} {
		number := uint64(n + 1)
		if out := wait(t, f.Execute(f.request(number, fsapi.Rename, names[0], names[1], txconformance.User, replace))); out.State != fsapi.Committed {
			t.Fatalf("rename %d: %+v", number, out)
		}
		f.nothingNameless()
		if err := f.reopen(nodes[(n+1)%3], nodes[(n+2)%3]); err != nil {
			t.Fatalf("behind rename %d: %v", number, err)
		}
		f.resumed()
		f.nothingNameless()
	}
	if s := f.before(); len(s.Entries) == 0 {
		t.Fatal("no files")
	}
}

// As TestTransactionRandomCrashSchedules.
func TestNamelessTransactionRandomCrashSchedules(t *testing.T) {
	schedules := 24
	if testing.Short() {
		schedules = 8
	}
	for shard := range 4 {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			committed := 0
			for seed := shard; seed < schedules; seed += 4 {
				_, n := randomCrashes(t, uint64(1000+seed), endsNames)
				committed += n
			}
			if committed == 0 {
				t.Fatal("nothing was committed")
			}
		})
	}
}

// A name that came again begins at revision 1 again, so its revision alone does not say that it is the same file. An
// expectation about it needs the one about its directory, whose revision only grows.
func TestNamelessExpectationNeedsTheDirectory(t *testing.T) {
	f := openTx(t, endsNames, nil)
	one1 := uint64(1)
	out := wait(t, f.Execute(f.request(1, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, func(s *fsapi.TransactionSpec) {
		s.Replacement, s.DestinationName = fsapi.Replace, fsapi.ExpectedRevision{Set: true, Value: one1}
	})))
	if out.State != fsapi.Rejected || out.Code != fsapi.UnsupportedOperation {
		t.Fatalf("%+v", out)
	}
	out = wait(t, f.Execute(f.request(2, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, func(s *fsapi.TransactionSpec) {
		s.Replacement, s.DestinationName, s.DestinationParent = fsapi.Replace, fsapi.ExpectedRevision{Set: true, Value: one1}, fsapi.ExpectedRevision{Set: true, Value: one1}
	})))
	if out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
}

// A recovery replays by what the authorities say. Images or authorities that say two things are refused, and so is a
// history that keeps receipts, as it has no table of the operations that made the ended files.
func TestNamelessRecoveryRefusesAMixture(t *testing.T) {
	f := openTx(t, endsNames, nil)
	f.down()
	_, in := f.recovery(uid(8), uid(9))
	if _, err := RecoverTransactions(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*TransactionRecovery){
		"a successor without it": func(in *TransactionRecovery) { in.Evidence.Successor.ManifestSHA256 = record.RunsManifest() },
		"with receipts":          func(in *TransactionRecovery) { in.WithoutReceipts = false },
	} {
		_, in := f.recovery(uid(8), uid(9))
		change(&in)
		if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) && !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	plain := openTx(t, nil, nil)
	plain.down()
	_, in = plain.recovery(uid(8), uid(9))
	marked := make([]storage.Snapshot, len(in.Images))
	for i, s := range in.Images {
		s.Image.NamelessEnd = true
		marked[i] = s
	}
	in.Images = marked
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Errorf("marked images under an authority that does not say so: %v", err)
	}
}
