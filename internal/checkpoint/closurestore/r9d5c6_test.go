package closurestore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9d5-6c5b-6: every node reads this store now, without a key and without its lock.

// killedAt runs do and ends it at its step k as a kill does: nothing after it runs, no file is
// tidied up. It returns false when do has no such step.
func (w *witness) killedAt(k int, do func()) (killed bool) {
	seen := 0
	w.step = func(string) error {
		if seen++; seen == k+1 {
			panic(errInjected)
		}
		return nil
	}
	defer func() {
		w.step = nil
		if r := recover(); r != nil {
			if r != any(errInjected) {
				panic(r)
			}
			killed = true
		}
	}()
	do()
	return false
}

// A first start is killed at any step from the first directory to the first published
// checkpoint, with or without a power loss after it. What it leaves is never damage for
// ReadCurrent: nothing is published, or the whole first checkpoint is.
func TestR9d5C6FirstStartKilled(t *testing.T) {
	for _, crash := range []bool{false, true} {
		for _, names := range []vfs.LossMode{vfs.Lose, vfs.Keep} {
			for _, data := range []vfs.LossMode{vfs.Lose, vfs.Tear} {
				t.Run(fmt.Sprintf("crash%v-names%d-data%d", crash, names, data), func(t *testing.T) {
					nothing, whole := 0, 0
					for k := 0; ; k++ {
						f := &fixture{t: t, w: newWitness(t, vfs.Config{DataLoss: data, NamespaceLoss: names, Seed: 1})}
						dir := ""
						for c := range strings.SplitSeq(segment.OriginDirectory(testStream), "/") {
							parent := "."
							if dir != "" {
								parent, c = dir, dir+"/"+c
							}
							if err := errors.Join(f.w.Mkdir(t.Context(), c, 0o700), f.w.SyncDir(t.Context(), parent)); err != nil {
								t.Fatal(err)
							}
							dir = c
						}
						f.openSource()
						f.append(4)
						killed := f.w.killedAt(k, func() {
							f.open()
							if err := f.checkpoint(t.Context()); err != nil {
								t.Error(err)
							}
						})
						if crash {
							f.w.Crash()
						}
						m, raw, err := ReadCurrent(t.Context(), f.w, id(1), id(9))
						if err != nil {
							t.Fatalf("killed at step %d: %v", k, err)
						}
						if raw == nil {
							nothing++
						} else if whole++; m.Sources[0].Through != 4 {
							t.Fatalf("step %d: %+v", k, m.Sources)
						}
						if !killed {
							break
						}
					}
					if nothing < 15 || whole == 0 {
						t.Fatalf("%d times nothing, %d times whole", nothing, whole)
					}
				})
			}
		}
	}
}

// meanwhile runs once, after a reader found no CURRENT and before it lists the directory.
type meanwhile struct {
	*witness
	do func()
}

func (m *meanwhile) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if do := m.do; do != nil {
		m.do = nil
		do()
	}
	return m.witness.OpenDir(ctx, name)
}

// The producer makes the store while ReadCurrent looks: there was no CURRENT, and then the
// listing finds CURRENT itself. A sound store must not be called damaged.
func TestR9d5C6StoreIsMadeMeanwhile(t *testing.T) {
	for _, published := range []bool{false, true} {
		t.Run(fmt.Sprintf("published %v", published), func(t *testing.T) {
			f := newFixture(t, vfs.Config{}, 4)
			closure := id(9)
			if !published {
				closure = id(8)
			} else if err := f.w.Unlink(t.Context(), f.s.dir+"/"+pointerName); err != nil {
				t.Fatal(err)
			}
			m := &meanwhile{witness: f.w, do: func() {
				if !published {
					s, err := Open(t.Context(), f.w, id(1), closure)
					if err != nil {
						t.Fatal(err)
					}
					if err := s.Close(); err != nil {
						t.Fatal(err)
					}
					return
				}
				f.open()
				if err := f.checkpoint(t.Context()); err != nil {
					t.Fatal(err)
				}
			}}
			if _, _, err := ReadCurrent(t.Context(), m, id(1), closure); err != nil {
				t.Errorf("a store that was made meanwhile: %v", err)
			}
			if _, _, err := ReadCurrent(t.Context(), m, id(1), closure); err != nil {
				t.Fatalf("the next look: %v", err)
			}
		})
	}
}

// replaced runs do once, after a reader opened CURRENT and before it looks at the open file.
type replaced struct {
	*vfs.OS
	do func()
}

type replacedFile struct {
	vfs.File
	r *replaced
}

func (r *replaced) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := r.OS.Open(ctx, name, flag, mode)
	if err != nil || !strings.HasSuffix(name, "/"+pointerName) {
		return f, err
	}
	return replacedFile{f, r}, nil
}

func (f replacedFile) Stat(ctx context.Context) (vfs.Info, error) {
	if do := f.r.do; do != nil {
		f.r.do = nil
		do()
	}
	return f.File.(vfs.Statter).Stat(ctx)
}

// The producer replaces CURRENT while ReadCurrent has the old one open. On a real disk that
// file has no name any more, so its link count is 0. The store is sound all the time.
func TestR9d5C6PointerIsReplacedMeanwhile(t *testing.T) {
	root, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	s, err := Open(t.Context(), root, id(1), id(9))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := newFixture(t, vfs.Config{}, 1)
	r := &replaced{OS: root, do: func() {
		base, err := s.Put(t.Context(), []byte("baseline"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Publish(t.Context(), f.manifest(base, nil), nil); err != nil {
			t.Fatal(err)
		}
	}}
	if _, _, err := ReadCurrent(t.Context(), r, id(1), id(9)); err != nil {
		t.Errorf("CURRENT was replaced meanwhile: %v", err)
	}
	if _, raw, err := ReadCurrent(t.Context(), r, id(1), id(9)); err != nil || raw == nil {
		t.Fatalf("the next look: %v", err)
	}
}

// A producer publishes on a real disk while others read. Each look finds a whole checkpoint,
// never an older one than the look before. The producer goes on only as the readers do, so
// that each of them has looked beside it, however late the machine lets one begin.
func TestR9d5C6ReadersBesideAProducer(t *testing.T) {
	root, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	if m, raw, err := ReadCurrent(t.Context(), root, id(1), id(9)); err != nil || raw != nil {
		t.Fatalf("a node without a store: %+v %v", m, err)
	}
	s, err := Open(t.Context(), root, id(1), id(9))
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, vfs.Config{}, 1)
	stop, ended := make(chan struct{}), make(chan error, 3)
	looked := make([]atomic.Int64, cap(ended))
	for i := range looked {
		looks := &looked[i]
		go func() {
			last := uint64(0)
			for {
				m, raw, err := ReadCurrent(t.Context(), root, id(1), id(9))
				if err != nil {
					ended <- err
					return
				}
				if raw != nil {
					if m.Sources[0].Through < last {
						ended <- fmt.Errorf("%d after %d", m.Sources[0].Through, last)
						return
					}
					last = m.Sources[0].Through
				}
				looks.Add(1)
				select {
				case <-stop:
					if n := looks.Load(); n < 10 {
						err = fmt.Errorf("only %d looks", n)
					}
					ended <- err
					return
				default:
				}
			}
		}()
	}
	for n := range 60 {
		for end := time.Now().Add(time.Minute); len(ended) == 0 && slices.ContainsFunc([]int{0, 1, 2}, func(i int) bool { return looked[i].Load() < int64(n+5)/6 }); time.Sleep(100 * time.Microsecond) {
			if time.Now().After(end) {
				t.Fatalf("round %d: a reader does not look", n)
			}
		}
		f.append(1)
		base, err := s.Put(t.Context(), fmt.Appendf(nil, "baseline %d", n))
		if err != nil {
			t.Fatal(err)
		}
		m := f.manifest(base, nil)
		if c, ok, err := s.Current(); err != nil {
			t.Fatal(err)
		} else if ok {
			m.Predecessor = &c.Digest
		}
		m.Checkpoint = record.UUID{byte(n), 1, 1, 1, 1, 1, 0x40, 1, 0x80}
		if _, err := s.Publish(t.Context(), m, nil); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	for range cap(ended) {
		if err := <-ended; err != nil {
			t.Error(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}
