package book

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of task hb5, Q1.

// stepDisk fails its operation number at. With done the operation takes effect all
// the same, as when only its answer was lost.
type stepDisk struct {
	*vfs.Simulator
	n, at int
	done  bool
}

func (d *stepDisk) step(do func() error) error {
	if d.n++; d.n != d.at {
		return do()
	}
	if d.done {
		_ = do()
	}
	return errors.New("injected")
}

func (d *stepDisk) Stat(ctx context.Context, name string) (info vfs.Info, err error) {
	err = d.step(func() (err error) { info, err = d.Simulator.Stat(ctx, name); return err })
	return info, err
}

func (d *stepDisk) SyncDir(ctx context.Context, name string) error {
	return d.step(func() error { return d.Simulator.SyncDir(ctx, name) })
}

func (d *stepDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (f vfs.File, err error) {
	err = d.step(func() (err error) { f, err = d.Simulator.Open(ctx, name, flag, mode); return err })
	if err != nil {
		return nil, err
	}
	return stepFile{f, d}, nil
}

type stepFile struct {
	vfs.File
	d *stepDisk
}

func (f stepFile) WriteAt(ctx context.Context, p []byte, off int64) (n int, err error) {
	err = f.d.step(func() (err error) { n, err = f.File.WriteAt(ctx, p, off); return err })
	return n, err
}

func (f stepFile) Truncate(ctx context.Context, size int64) error {
	return f.d.step(func() error { return f.File.Truncate(ctx, size) })
}

func (f stepFile) Sync(ctx context.Context) error {
	return f.d.step(func() error { return f.File.Sync(ctx) })
}

// A fault at each step of the note, with and without its effect, then a trim if it is
// allowed, a harm to the book and a power cut. A record that is nowhere is always
// missed. A record that is somewhere never closes the book.
func TestReviewNoteAtEachFault(t *testing.T) {
	trimmed, kept := 0, 0
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Random} {
		for _, done := range []bool{false, true} {
			for _, again := range []bool{false, true} {
				for _, harm := range []string{"none", "gone", "last entry", "older"} {
					for at := 1; at < 14; at++ {
						what := fmt.Sprintf("loss %d, step %d, effect %v, asked again %v, book %s", loss, at, done, again, harm)
						if noteWithFault(t, what, loss, &stepDisk{at: at, done: done}, again, harm) {
							trimmed++
						} else {
							kept++
						}
					}
				}
			}
		}
	}
	if trimmed < 100 || kept < 30 {
		t.Fatalf("%d trimmed, %d kept: this shows little", trimmed, kept)
	}
	t.Logf("%d trimmed, %d kept", trimmed, kept)
}

func noteWithFault(t *testing.T, what string, loss vfs.LossMode, disk *stepDisk, again bool, harm string) (trim bool) {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{Seed: uint64(disk.at), DataLoss: loss, NamespaceLoss: loss})
	if err != nil {
		t.Fatal(err)
	}
	a := &node{t: t, n: 1, sim: sim}
	if err := a.start(); err != nil {
		t.Fatal(err)
	}
	r, _ := join(t, a, newNode(t, 2))
	before := readFile(t, sim, "records.log")
	disk.Simulator, a.book.streams = sim, disk
	first := write(t, r, requested())
	a.book.Durable(t.Context(), []record.NormalRef{first})
	refs := []record.NormalRef{first, write(t, r, abortOf(first))}
	held := a.book.Durable(t.Context(), refs)
	if again {
		if held = a.book.Durable(t.Context(), refs); held != 2 && disk.n >= disk.at {
			t.Fatalf("%s: a sound disk does not get on: %d", what, held)
		}
	}
	if trim = held == len(refs); trim {
		unlinkStream(t, a, a.stream)
	}
	harmBook(t, a, harm, before)
	a.crash()
	switch es, err := a.book.Entries(t.Context()); {
	case trim && harm != "none":
		if !errors.Is(err, ErrMissing) {
			t.Fatalf("%s: records that are gone are not missed: %d, %v", what, len(es), err)
		}
	case err != nil || len(es) != 2:
		t.Fatalf("%s: a node that has its records is closed: %d, %v", what, len(es), err)
	}
	return trim
}

// B's refusal once had a price (F1): the sequencer b has every record, and yet no
// service opened beside a, whose book was lost, however often it tried. Now b sends what
// it has first, and the first join is enough.
func TestReviewPartnerWithoutItsBookClosesAHealthyOne(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	first := write(t, r, requested())
	settle(t, r)
	if a.book.Durable(t.Context(), []record.NormalRef{first}) != 1 {
		t.Fatal("not durable")
	}
	unlinkStream(t, a, a.stream)
	harmBook(t, a, "gone", nil)
	a.crash()
	if es, err := a.book.Entries(t.Context()); !errors.Is(err, ErrMissing) {
		t.Fatalf("a does not miss its record: %d, %v", len(es), err)
	}

	l := &link{a: b, b: a}
	if records, err := l.join(t.Context()); err != nil || len(records.Entries()) != 1 || records.Entries()[0].Ref != first {
		t.Fatalf("the healthy sequencer stays closed: %v", err)
	}
	a.crash()
	if es, err := a.book.Entries(t.Context()); err != nil || len(es) != 1 || es[0].Ref != first {
		t.Fatalf("a has the record back for good: %d, %v", len(es), err)
	}
}

// What the note did not cover (F3): it is damaged first, while the book is sound, and
// the book is lost later. The start between the two says so and writes it again.
func TestReviewDamagedNoteIsNotRepaired(t *testing.T) {
	for _, harm := range []string{"last entry", "gone"} {
		t.Run(harm, func(t *testing.T) {
			a, b := newNode(t, 1), newNode(t, 2)
			r, _ := join(t, a, b)
			first := write(t, r, requested())
			if a.book.Durable(t.Context(), []record.NormalRef{first}) != 1 {
				t.Fatal("not durable")
			}
			unlinkStream(t, a, a.stream)
			harmNote(t, a, harm)
			a.crash()
			if es, err := a.book.Entries(t.Context()); err != nil || len(es) != 1 {
				t.Fatalf("%d, %v", len(es), err)
			}
			if err := a.book.NoteFault(); err == nil || !strings.Contains(err.Error(), "lacked 1") || !strings.Contains(err.Error(), "noted again") {
				t.Fatalf("not told: %v", err)
			} else if strings.Contains(err.Error(), "incomplete or damaged") != (harm == "last entry") {
				t.Fatalf("the damage is not told: %v", err)
			}
			harmBook(t, a, "gone", nil)
			a.crash()
			if es, err := a.book.Entries(t.Context()); !errors.Is(err, ErrMissing) {
				t.Fatalf("the loss is not noticed: %d, %v", len(es), err)
			}
			if err := a.book.NoteFault(); err != nil {
				t.Fatalf("the note is sound now: %v", err)
			}
		})
	}
}

// harmNote damages the last byte of a's note, or removes the file.
func harmNote(t *testing.T, a *node, harm string) {
	t.Helper()
	name := a.book.letGoName()
	if harm == "gone" {
		if err := errors.Join(a.sim.Unlink(t.Context(), name), a.sim.SyncDir(t.Context(), ".")); err != nil {
			t.Fatal(err)
		}
		return
	}
	f, err := a.sim.Open(t.Context(), name, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(t.Context(), []byte{0xff}, int64(len(readFile(t, a.sim, name))-1)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(t.Context()), f.Close()); err != nil {
		t.Fatal(err)
	}
}

// Whether something was let go is not known while the note cannot be looked for. Then
// no start may go on as if nothing was.
func TestReviewNoteNotLookedForRefusesTheStart(t *testing.T) {
	a, b := newNode(t, 1), newNode(t, 2)
	r, _ := join(t, a, b)
	first := write(t, r, requested())
	if a.book.Durable(t.Context(), []record.NormalRef{first}) != 1 {
		t.Fatal("not durable")
	}
	a.crash()
	a.book.letGo, a.book.letGoLog = map[record.Hash]bool{}, nil
	if err := a.book.scanLetGo(t.Context(), &stepDisk{Simulator: a.sim, at: 1}); err == nil {
		t.Fatal("a start that cannot see the note goes on")
	}
	if err := a.book.scanLetGo(t.Context(), a.sim); err != nil || len(a.book.letGo) != 1 {
		t.Fatalf("%d, %v", len(a.book.letGo), err)
	}
}

// A fetch once looked through all records when a single one was let go (F4).
func BenchmarkReviewFetchAfterLetGo(b *testing.B) {
	for _, n := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprint(n, " records"), func(b *testing.B) {
			book := &Book{at: map[position]record.NormalRef{}, letGo: map[record.Hash]bool{}}
			for i := range n {
				h := record.Hash{byte(i), byte(i >> 8), 1}
				book.at[position{sequence: uint64(i)}] = record.NormalRef{Sequence: uint64(i), SHA256: h}
				book.letGo[h] = true
			}
			for b.Loop() {
				if book.lostLocked() != nil {
					b.Fatal("lost")
				}
			}
		})
	}
}
