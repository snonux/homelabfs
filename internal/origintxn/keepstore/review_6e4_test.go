package keepstore

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path"
	"runtime"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// The note that a record is coming is only ever in a store without records. Beside the first record, which is durable, it is from
// elsewhere. Then the store has to say so, and not that it is empty: the next Keep or removal takes the record away for good.
func TestReview6e4TheComingNoteBesideAFirstRecord(t *testing.T) {
	all := longChain(t)
	d := disk(t, 1, vfs.Lose)
	s := openStarts(t, d, StartLimits{})
	keepAll(t, s, all[0])
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	f := files{b: d, dir: path.Join(startDir, "digests")}
	if err := f.noteBeginning(t.Context(), comingMagic, 2); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := OpenStarts(t.Context(), d, startDir, StartLimits{})
		if errors.Is(err, ErrCorrupt) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := has(t, s, all); !slices.Equal(got, []int{0}) {
			t.Errorf("start 0 is durable, and the store opens without a word and has %v", got)
		}
		_ = s.Close()
	}
}

// Every call of a store fails once at each step while the process lives, and it opens the store again. Nothing is a loss,
// and what was said to be there is there.
func TestReview6e4AFailingDiskWhileAStartIsTaken(t *testing.T) {
	all := longChain(t)
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, a.starts, all[0], all[1], all[2], all[4])
	agree(t, a.starts, all[4])
	a.keeps(t, from(t, 2, all[2]))
	raw := a.give(t, 2)
	for first := 1; first < 60; first += 2 {
		for second := 1; second < 12; second++ {
			d := disk(t, 7, vfs.Random)
			f := &failing{Simulator: d}
			b := newKeeper(t, f)
			f.at, f.ops = first, 0
			err := b.take(t, 2, raw)
			b.close(t)
			f.at, f.ops = second, 0
			if s, err := OpenStarts(t.Context(), f, startDir, StartLimits{}); err == nil {
				_ = s.Close()
			} else if errors.Is(err, ErrCorrupt) {
				t.Fatalf("%d, %d: %v", first, second, err)
			}
			d.Crash()
			f.at = 0
			c := newKeeper(t, f)
			_, ok := c.starts.Agreed()
			if got := has(t, c.starts, all); err == nil && !ok || len(got) > 1 || len(got) == 1 && got[0] != 4 || ok && got == nil {
				t.Fatalf("%d, %d: %v, agreed %v, %v", first, second, got, ok, err)
			}
			if err := c.take(t, 2, raw); err != nil {
				t.Fatalf("%d, %d: %v", first, second, err)
			}
			keepAll(t, c.starts, all[5])
			agree(t, c.starts, all[5])
			dropOld(t, c.starts)
			c.close(t)
		}
	}
}

// Files of different ages, in each order, into a store that is empty or has what the node had. A start counts as agreed only if it
// was, never an earlier one than before, and nothing that was there goes.
func TestReview6e4FilesOfDifferentAges(t *testing.T) {
	all := longChain(t)
	giver := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, giver.starts, all[0], all[1], all[2])
	raw := map[int][]byte{}
	for i := range 3 {
		agree(t, giver.starts, all[i])
		raw[i] = giver.give(t, 1)
	}
	giver.keeps(t, from(t, 2, all[2]))
	began := giver.give(t, 2)
	keepAll(t, giver.starts, all[4], all[5])
	agree(t, giver.starts, all[4])
	raw[4] = giver.give(t, 2)
	agree(t, giver.starts, all[5])
	raw[5] = giver.give(t, 2)
	type step struct {
		of   uint64
		raw  []byte
		at   int
		note bool
	}
	steps := []step{{1, raw[0], 0, true}, {1, raw[1], 1, true}, {1, raw[2], 2, true}, {2, began, 2, false}, {2, raw[4], 4, true}, {2, raw[5], 5, true}}
	seed := uint64(10)
	for had := range 4 { // how many of the first starts it has, with the last one not agreed
		for i, x := range steps {
			for j, y := range steps {
				seed++
				d := disk(t, seed, vfs.Lose)
				b := newKeeper(t, d)
				keepAll(t, b.starts, all[:had]...)
				if had > 1 {
					agree(t, b.starts, all[had-2])
				}
				for _, z := range []step{x, y, x} {
					before := has(t, b.starts, all)
					was, hadOne := b.starts.Agreed()
					err := b.take(t, z.of, z.raw)
					if err != nil && !errors.Is(err, ErrNotNext) && !errors.Is(err, ErrDiffer) {
						t.Fatalf("%d, %d, %d: %v", had, i, j, err)
					}
					b.close(t)
					d.Crash()
					b = newKeeper(t, d)
					now := has(t, b.starts, all)
					is, ok := b.starts.Agreed()
					want := slices.Clone(before)
					if err == nil && !slices.Contains(want, z.at) {
						want = append(want, z.at)
						slices.Sort(want)
					}
					if !slices.Equal(now, want) {
						t.Fatalf("%d, %d, %d: %v behind %v, %v", had, i, j, now, before, err)
					}
					switch {
					case hadOne && !ok, hadOne && (is.Serial < was.Serial && is.Authority == was.Authority):
						t.Fatalf("%d, %d, %d: agreed on %d behind %d", had, i, j, is.Serial, was.Serial)
					case (err != nil || !z.note) && (ok != hadOne || is.Digest != was.Digest):
						t.Fatalf("%d, %d, %d: another start is agreed: %v", had, i, j, err)
					}
				}
				b.close(t)
			}
		}
	}
}

// The catch-up proves, notes and removes while a person takes the same or an older file, and somebody gives on.
func TestReview6e4TakeBesideTheCatchUp(t *testing.T) {
	all := longChain(t)
	giver := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, giver.starts, all[0], all[1], all[2])
	agree(t, giver.starts, all[2])
	giver.keeps(t, from(t, 2, all[2]))
	began := giver.give(t, 2)
	keepAll(t, giver.starts, all[4])
	agree(t, giver.starts, all[4])
	later := giver.give(t, 2)
	for n := range uint64(25) {
		d := disk(t, 50+n, vfs.Lose)
		b := newKeeper(t, d)
		var group sync.WaitGroup
		for _, raw := range [][]byte{began, later, began} {
			group.Go(func() {
				if err := b.take(t, 2, raw); err != nil && !errors.Is(err, ErrNotNext) {
					t.Error(err)
				}
			})
		}
		group.Go(func() {
			for range 20 {
				_ = b.starts.Agree(t.Context(), all[2].Digest)
				_ = b.starts.Keep(t.Context(), all[4].Start, all[4].images)
				if err := b.starts.DropOld(t.Context()); err != nil {
					t.Error(err)
				}
				_ = Give(t.Context(), &bytes.Buffer{}, hashOf(t, authority(2)), b.takeovers, b.starts)
			}
		})
		group.Wait()
		b.close(t)
		d.Crash()
		b = newKeeper(t, d)
		if got := has(t, b.starts, all); len(got) == 0 {
			t.Fatal("nothing is there")
		}
		b.close(t)
	}
}

// Many small files: they have room by their bytes, and each needs some hundred bytes of memory more. The limit of the store has to
// bound that too, since the sum is looked at last.
func TestReview6e4ManySmallFiles(t *testing.T) {
	const n, limit = 1 << 18, 8 << 20
	raw := []byte(handoverMagic)
	raw = binary.BigEndian.AppendUint64(raw, 0)
	raw = binary.BigEndian.AppendUint64(raw, n)
	for i := range uint32(n) {
		raw = binary.BigEndian.AppendUint64(raw, 3)
		raw = append(raw, byte(i), byte(i>>8), byte(i>>16))
	}
	d := disk(t, 1, vfs.Lose)
	b := keeper{openStarts(t, d, StartLimits{Limits: Limits{Bytes: limit}}), openTakeovers(t, d, Limits{})}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := b.take(t, 1, append(raw, make([]byte, 32)...))
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("taken")
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 8*limit {
		t.Errorf("%d KiB of bytes for a store of %d KiB took %d KiB of memory: %v", len(raw)>>10, limit>>10, got>>10, err)
	}
}

// Evidence that has other witnesses, with a sum that fits: a store with the right one refuses it before anything is written.
func TestReview6e4OtherWitnesses(t *testing.T) {
	all := longChain(t)
	a := newKeeper(t, disk(t, 1, vfs.Lose))
	keepAll(t, a.starts, all[:3]...)
	other := from(t, 2, all[2])
	other.Witnesses = slices.Clone(other.Witnesses)
	other.Witnesses[0].Disk.Selected++
	a.keeps(t, other)
	raw := a.give(t, 2)
	b := newKeeper(t, disk(t, 2, vfs.Lose))
	b.keeps(t, from(t, 2, all[2]))
	if err := b.take(t, 2, raw); !errors.Is(err, ErrDiffer) {
		t.Fatal(err)
	}
	if got := has(t, b.starts, all); got != nil {
		t.Fatal(got)
	}
}
