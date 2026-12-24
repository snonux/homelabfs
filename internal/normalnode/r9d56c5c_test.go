package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review's tests of 9d5 slice 6c5c: the store heals its newest checkpoint.

// r9Overwrite gives the existing file name other bytes behind the store's back.
func (w *claimWorld) r9Overwrite(name, data string) {
	w.t.Helper()
	ctx := w.t.Context()
	f, err := w.disk.Simulator.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	_, err = f.WriteAt(ctx, []byte(data), 0)
	if err := errors.Join(err, f.Truncate(ctx, int64(len(data))), f.Close()); err != nil {
		w.t.Fatal(err)
	}
}

// Random histories in which any files of the newest checkpoint go bad in any way, also with
// the whole bytes of another file, several at once, beside failed steps, new slots,
// uncertain renames and whole retirements of what is proven. Whatever happens, a file has its first bytes
// or the damage that the test made, never a third thing; and once the disk works the next pass proves
// a checkpoint that a reader finds whole.
func TestR9d56c5cRandomDamage(t *testing.T) {
	healed, retired, uncertain := 0, 0, 0
	for seed := range uint64(4) { // the review ran 12, in two minutes with -race
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			w := newClaimWorld(t, 98400+seed, 512)
			rnd := rand.New(rand.NewPCG(seed, 5))
			first, bad := map[string]string{}, map[string]string{}
			look := func(when string) {
				t.Helper()
				for name, data := range diskFiles(t, w.disk) {
					if strings.HasSuffix(name, "/") || strings.HasSuffix(name, "/CURRENT") || strings.Contains(name, "/tmp-") || strings.Contains(name, "/damaged-") {
						continue
					}
					if was, ok := first[name]; !ok {
						first[name] = data
					} else if data != was && data != bad[name] {
						t.Fatalf("%s: %s has bytes that nobody wrote", when, name)
					} else if data == was && bad[name] != "" {
						delete(bad, name)
						healed++
					}
				}
			}
			gone := uint64(0) // up to here the view gave its claims up
			for round := range 14 {
				before := diskFiles(t, w.disk)
				w.more(1 + rnd.IntN(2))
				w.mustPass(w.p)
				look("published")
				last := uint64(len(w.ledger))
				if rnd.IntN(3) == 0 {
					w.retire(gone+1, last)
					gone = last
					retired++
				}
				var names []string
				for name, data := range diskFiles(t, w.disk) {
					_, old := before[name]
					claims := strings.HasPrefix(data, "HFSNCLMS")
					if strings.HasSuffix(name, "/") || strings.Contains(name, "/damaged-") || strings.Contains(name, "/tmp-") {
						continue
					}
					// Nobody can make retired claims again, and older files are not healed.
					if strings.HasSuffix(name, "/CURRENT") || !old && (!claims || gone < last) {
						names = append(names, name)
					}
				}
				slices.Sort(names)
				rnd.Shuffle(len(names), func(i, j int) { names[i], names[j] = names[j], names[i] })
				all := diskFiles(t, w.disk)
				for _, name := range names[:1+rnd.IntN(len(names))] {
					data := all[name]
					at := rnd.IntN(len(data))
					data = []string{data[:at] + string([]byte{data[at] ^ 4}) + data[at+1:], data[:at], data + "more", all[names[rnd.IntN(len(names))]]}[rnd.IntN(4)]
					if data == all[name] {
						continue
					}
					w.r9Overwrite(name, data)
					if !strings.HasSuffix(name, "/CURRENT") {
						bad[name] = data
					}
				}
				w.p.mu.Lock()
				w.p.obs.Proven = [32]byte{} // so that this pass looks, as one that comes back to K will
				w.p.mu.Unlock()
				if rnd.IntN(3) == 0 {
					w.more(1)
				}
				if fails := rnd.IntN(2) * (1 + rnd.IntN(14)); fails > 0 {
					seen := 0
					step := func(string) error {
						if seen++; seen == fails {
							return errInjected
						}
						return nil
					}
					w.disk.step.Store(&step)
					err := w.p.pass(t.Context())
					w.disk.step.Store(nil)
					if errors.Is(err, closurestore.ErrUncertain) {
						uncertain++
					}
					look("a failed step")
				}
				w.mustPass(w.p)
				look("healed")
				w.provenAt(w.p, w.disk, uint64(len(w.ledger)))
				if round%5 == 4 {
					w.holds(w.newest(), w.ledger)
				}
			}
		})
	}
	t.Logf("%d files healed, %d retirements, %d uncertain renames", healed, retired, uncertain)
	if healed == 0 || retired == 0 || uncertain == 0 {
		t.Fatal("the test tests nothing")
	}
}

// oddDisk reads the files whose names contain part in its own way.
type oddDisk struct {
	*gcDisk
	part string
	read func(p []byte, n int, err error) (int, error)
	ends bool // a rename over the file ends it
}

func (d *oddDisk) Rename(ctx context.Context, from, to string) error {
	err := d.gcDisk.Rename(ctx, from, to)
	if err == nil && d.ends && d.part != "" && strings.HasSuffix(to, "/"+d.part) {
		d.part = ""
	}
	return err
}

type oddFile struct {
	vfs.File
	d *oddDisk
}

func (d *oddDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.gcDisk.Open(ctx, name, flag, mode)
	if err != nil || flag != os.O_RDONLY || d.part == "" || !strings.Contains(name, d.part) || strings.Contains(name, "/damaged-") {
		return f, err
	}
	return oddFile{f, d}, nil
}

func (f oddFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f oddFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(ctx, p, off)
	return f.d.read(p, n, err)
}

// fullOver fills the view over disk, publishes at its last slot, and returns the name of the
// file what of that checkpoint, which nobody has proven yet.
func (w *claimWorld) fullOver(disk *oddDisk, what string) string {
	w.t.Helper()
	stopProducer(w.t, w.p)
	w.p = w.producerAt(roleA, disk, 1)
	file := w.file(roleC, "file")
	w.ledger = w.claims()
	if _, code := w.r9Writes(file, 100); code != fsapi.Unavailable {
		w.t.Fatal(code)
	}
	w.mustPass(w.p)
	w.p.mu.Lock()
	w.p.obs.Proven, w.p.obs.ProvenCut = [32]byte{}, 0
	w.p.mu.Unlock()
	name := w.fileOf(what, nil)
	return name[strings.LastIndex(name, "/")+1:]
}

// ZFS does not hand out bytes that fail its checksum: the read ends with EIO, each time. That
// is what a bad block is on the lab's disks. The third pass that gets it writes the file again
// (decided with 6c5c2; before, a full view stayed full). Any other error is never healed.
func TestR9d56c5cReadErrorIsHealedInTheThirdPass(t *testing.T) {
	for i, what := range []string{"claims", "baseline"} {
		t.Run(what, func(t *testing.T) {
			w := newClaimWorld(t, 98420+uint64(i), 256)
			fault := errors.New("input/output error") // by its text alone it is not one
			disk := &oddDisk{gcDisk: w.disk, read: func([]byte, int, error) (int, error) { return 0, fault }}
			name := w.fullOver(disk, what)
			disk.part = name
			before := diskFiles(t, w.disk)
			whole := before[w.fileOf(what, nil)]
			for range 5 {
				if err := w.p.pass(t.Context()); !errors.Is(err, errNotProven) || !errors.Is(err, fault) {
					t.Fatal(err)
				}
			}
			fault = syscall.EIO
			for range 2 {
				if err := w.p.pass(t.Context()); !errors.Is(err, errNotProven) || !errors.Is(err, fault) {
					t.Fatal(err)
				}
			}
			if !maps.Equal(before, diskFiles(t, w.disk)) {
				t.Fatal("something was written before the third pass")
			}
			disk.ends = true // the bad block goes with the old file
			w.mustPass(w.p)
			w.provenAt(w.p, w.disk, uint64(len(w.ledger)))
			after, kept := diskFiles(t, w.disk), 0
			for file, data := range after {
				if strings.Contains(file, "/damaged-") && strings.Contains(file, name) {
					kept++
					delete(after, file)
					if data != whole {
						t.Fatal("the kept file is another one")
					}
				}
			}
			if kept != 1 || !maps.Equal(before, after) {
				t.Fatalf("%d files kept, or others changed", kept)
			}
		})
	}
}

// A path to the disk that gives other bytes at every read: each pass would keep another copy
// of the same whole file. Four are kept (decided with 6c5c2).
func TestR9d56c5cCopiesWithoutEnd(t *testing.T) {
	w := newClaimWorld(t, 98430, 256)
	rnd := rand.New(rand.NewPCG(1, 2))
	disk := &oddDisk{gcDisk: w.disk, read: func(p []byte, n int, err error) (int, error) {
		if n > 0 {
			p[rnd.IntN(n)] ^= byte(1 + rnd.IntN(255))
		}
		return n, err
	}}
	disk.part = w.fullOver(disk, "claims")
	copies := func() (n, bytes int) {
		for name, data := range diskFiles(t, w.disk) {
			if strings.Contains(name, "/damaged-") {
				n, bytes = n+1, bytes+len(data)
			}
		}
		return n, bytes
	}
	for pass := range 20 {
		w.p.wrote = false
		if err := w.p.pass(t.Context()); !errors.Is(err, errNotProven) {
			t.Fatal(err)
		}
		if w.p.wrote {
			t.Fatal("the pass counts as one that wrote: its pause doubles now, change the test")
		}
		if n, bytes := copies(); pass%10 == 9 {
			t.Logf("after %d passes: %d copies, %d bytes", pass+1, n, bytes)
		}
	}
	if n, _ := copies(); n != 4 {
		t.Fatalf("%d copies", n)
	}
	disk.part = ""
	w.mustPass(w.p)
	w.provenAt(w.p, w.disk, uint64(len(w.ledger)))
}
