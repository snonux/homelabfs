package transition

// Attack of the review of the cures (task ad5; docs/reviews/REVIEW-ad5-t18.md, "Part: the cures").

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The facts of a node read the attempt logs through a Store of their own (normalnode, takeoverStart.begun), beside the one of
// the controller of this node, which has another lock. While attempts begin here, the second one never says that a log is
// damaged: that would end an attempt of the other node, and tell a person to move a log away that is whole.
func TestReviewAd5CuresASecondStoreReadsBesideTheFirst(t *testing.T) {
	var roots [2]*vfs.OS // the daemon opens its control root twice, so neither waits for the other
	dir := t.TempDir()
	for i := range roots {
		var err error
		if roots[i], err = vfs.NewOS(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = roots[i].Close() }()
	}
	cluster, old := fill[record.UUID](1), fill[record.Hash](0x61)
	writer, err := NewStore(roots[0], cluster)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := NewStore(roots[1], cluster)
	if err != nil {
		t.Fatal(err)
	}
	over := make(chan error, 1)
	go func() {
		var last []record.UUID
		for i, until := 1, time.Now().Add(4*time.Second); i < 12 && time.Now().Before(until); i++ {
			h := testHeader(TriggerSequencer)
			h.Members, h.Predecessors, h.Supersedes = []record.UUID{volA}, []record.Hash{old}, last
			at := record.UUID{1, byte(i >> 8), byte(i)}
			l, err := writer.Create(t.Context(), at, launch1, h, launch2)
			for n := 0; n < 90 && err == nil; n++ { // more records in the same log
				err = l.commit(t.Context(), Record{Type: TypeHold, Step: 17, Hold: Waiting, Reason: "x"})
			}
			if err != nil {
				over <- err
				return
			}
			last = []record.UUID{at}
		}
		over <- nil
	}()
	looks, passed := 0, map[string]int{}
	for {
		select {
		case err := <-over:
			t.Logf("%d looks, %v", looks, passed)
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
		looks++
		_, err := reader.Launches(t.Context(), volA, old)
		if damage := new(DamagedLog); errors.As(err, &damage) {
			t.Fatalf("look %d: %v", looks, err)
		} else if err != nil {
			passed[err.Error()]++
		}
	}
}

// between runs more once, before a later page of the names of one directory.
type between struct {
	*vfs.OS
	more func()
}

type pages struct {
	vfs.Dir
	b *between
	n int
}

func (b *between) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	d, err := b.OS.OpenDir(ctx, name)
	return &pages{d, b, 0}, err
}

func (p *pages) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	if p.n++; p.n == 4 && p.b.more != nil {
		p.b.more()
		p.b.more = nil
	}
	return p.Dir.ReadDir(ctx, n)
}

// The same with more than one page of names, which is an attempt that has waited often: the writer appends two records between
// two pages. A file system gives the names in an order of its own, so the later one can be seen without the earlier one. Then a
// second look sees both. (The daemon has one Store only, so this is for another process.)
func TestReviewAd5CuresAWholeLogIsNotCalledDamaged(t *testing.T) {
	dir := t.TempDir()
	open := func() *vfs.OS {
		root, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })
		return root
	}
	writer, err := NewStore(open(), fill[record.UUID](1))
	if err != nil {
		t.Fatal(err)
	}
	h := testHeader(TriggerSequencer)
	h.Members = []record.UUID{volA}
	l, err := writer.Create(t.Context(), testAttempt, launch1, h, launch2)
	if err != nil {
		t.Fatal(err)
	}
	add := func() {
		if err := l.commit(t.Context(), Record{Type: TypeHold, Step: 17, Hold: Waiting, Reason: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	for len(l.records) < 300 {
		add()
	}
	wrong, seen := 0, 0
	for range 100 {
		b := &between{open(), func() { add(); add() }}
		reader, err := NewStore(b, fill[record.UUID](1))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reader.scan(t.Context(), reader.attemptDir(testAttempt)); err != nil {
			seen++ // what one look alone says
		}
		b.more = func() { add(); add() }
		_, err = reader.Launches(t.Context(), volA, h.Predecessors[0])
		if damage := new(DamagedLog); errors.As(err, &damage) {
			if wrong++; wrong == 1 {
				t.Log(err)
			}
		}
	}
	if _, err := writer.Launches(t.Context(), volA, h.Predecessors[0]); err != nil {
		t.Fatalf("the log is not whole: %v", err)
	}
	if wrong > 0 {
		t.Fatalf("%d of 100 looks call a whole log damaged", wrong)
	}
	if t.Logf("%d of 100 single looks do", seen); seen == 0 {
		t.Skip("this file system gives the names in another order") // tmpfs does; ext4 does not
	}
}
