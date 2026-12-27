package zfshold_test

import (
	"bytes"
	"fmt"
	"os"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/snapshot/zfshold"
)

// Durability review of the hold tool (9b5), 2026-12-27: both failed at 052364161.

// R3: the snapshot is replaced between the look at its marks and the hold. The
// hold then sits on a snapshot that nobody checked.
func TestReviewReplacedBeforeTheHold(t *testing.T) {
	b, name := newBench(t), journal+"@"+tag
	done := false
	b.pool.Before = func(args []string) error {
		if args[0] == "hold" && args[2] == name && !done {
			done = true
			b.pool.Forget(name)
			b.pool.Add(name, nil) // by hand, without marks
		}
		return nil
	}
	got, err := b.hold()
	if !done {
		t.Fatal("the hold was not reached")
	}
	if err == nil {
		t.Fatalf("%d acks, one for a snapshot that this tool did not take", len(got))
	}
}

// R4: two runs of the tool at once. "It never replaces a file": of two different
// entries only one may be saved, since an ack for the first may be on its way.
func TestReviewStoreTwoRunsAtOnce(t *testing.T) {
	for i := range 300 {
		d := zfshold.Dir(t.TempDir())
		var errs [2]error
		var wg sync.WaitGroup
		begin := make(chan struct{})
		for n := range errs {
			wg.Go(func() {
				<-begin
				raw := []byte(fmt.Sprintf("run %d", n))
				errs[n] = d.Save(zfshold.Component{Key: key("journal"), Entry: raw, Ack: raw})
			})
		}
		close(begin)
		wg.Wait()
		if errs[0] == nil && errs[1] == nil {
			t.Fatalf("round %d: both runs saved a different entry and gave their ack; one was replaced", i)
		}
		entry, err := os.ReadFile(d.EntryFile(key("journal")))
		if err != nil {
			t.Fatal(err)
		}
		if ack, err := os.ReadFile(d.AckFile(key("journal"))); err == nil && !bytes.Equal(entry, ack) {
			t.Fatalf("round %d: the ack %q is not of the entry %q", i, ack, entry)
		}
	}
}
