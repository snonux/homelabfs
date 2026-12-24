package powercut

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// modelDisk is the disk under one volume job of a correct run: a power cut takes only what
// nobody had synced. It keeps what each payload file held at its last sync and after each
// change since, and how much of each journal file was synced. The index is a file of bbolt
// with syncs of its own; it stays as a kill leaves it.
type modelDisk struct {
	dir  string
	slow time.Duration // of each sync
	// gate is held by the cut: no change is under way then, and none comes after it.
	gate sync.RWMutex
	off  bool
	mu   sync.Mutex
	at   int // changes so far
	// payloads are by their path in the volume; the first content is the synced one.
	payloads map[string][]content
	journal  map[string]int64
}

// content is what a file held after change number at.
type content struct {
	at   int
	data []byte
}

func newModelDisk(j Job, slow time.Duration) *modelDisk {
	return &modelDisk{dir: j.Dir, slow: slow, payloads: map[string][]content{}, journal: map[string]int64{}}
}

// under puts the disk below the volume.
func (d *modelDisk) under(o *nfsdev.GateOptions) {
	o.Source = func(s storage.Filesystem) storage.Filesystem { return modelFS{s, d, "source"} }
	o.Data = func(s storage.Filesystem) storage.Filesystem {
		root, err := filepath.Rel(d.dir, s.(interface{ HostPath() string }).HostPath())
		if err != nil {
			panic(err)
		}
		return modelFS{s, d, root}
	}
}

// modelFS is one root of the volume on the disk; root is its path in the volume.
type modelFS struct {
	storage.Filesystem
	d    *modelDisk
	root string
}

type modelFile struct {
	vfs.File
	d    *modelDisk
	name string // in the volume
}

var errPowerOff = errors.New("the power is off")

// HostPath is where the index lies.
func (s modelFS) HostPath() string { return s.Filesystem.(interface{ HostPath() string }).HostPath() }

// change runs one change unless the power is off.
func (d *modelDisk) change(f func() error) error {
	d.gate.RLock()
	defer d.gate.RUnlock()
	if d.off {
		return errPowerOff
	}
	return f()
}

func (s modelFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (f vfs.File, err error) {
	err = s.d.change(func() error {
		in := filepath.Join(s.root, name)
		s.d.mu.Lock()
		defer s.d.mu.Unlock()
		if err := s.d.first(in); err != nil {
			return err
		}
		if f, err = s.Filesystem.Open(ctx, name, flag, perm); err == nil {
			f = modelFile{f, s.d, in}
			if flag&os.O_TRUNC != 0 {
				err = s.d.changed(in)
			}
		}
		return err
	})
	return f, err
}

func (s modelFS) Rename(ctx context.Context, from, to string) error {
	return s.d.change(func() error { return s.Filesystem.Rename(ctx, from, to) })
}

func (s modelFS) Unlink(ctx context.Context, name string) error {
	return s.d.change(func() error { return s.Filesystem.Unlink(ctx, name) })
}

func (s modelFS) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	return s.d.change(func() error { return s.Filesystem.Mkdir(ctx, name, perm) })
}

func (s modelFS) Rmdir(ctx context.Context, name string) error {
	return s.d.change(func() error { return s.Filesystem.Rmdir(ctx, name) })
}

func (s modelFS) SyncDir(ctx context.Context, name string) error {
	return s.d.change(func() error { return s.Filesystem.SyncDir(ctx, name) })
}

// alter runs a change of the file and keeps what the file holds then.
func (f modelFile) alter(g func() error) error {
	return f.d.change(func() error {
		f.d.mu.Lock()
		defer f.d.mu.Unlock()
		err := g()
		return errors.Join(err, f.d.changed(f.name))
	})
}

func (f modelFile) WriteAt(ctx context.Context, p []byte, off int64) (n int, err error) {
	err = f.alter(func() error { n, err = f.File.WriteAt(ctx, p, off); return err })
	return n, err
}

func (f modelFile) Truncate(ctx context.Context, size int64) error {
	return f.alter(func() error { return f.File.Truncate(ctx, size) })
}

func (f modelFile) Sync(ctx context.Context) error {
	return f.synced(func() error { return f.File.Sync(ctx) })
}

func (f modelFile) DataSync(ctx context.Context) error {
	return f.synced(func() error { return f.File.DataSync(ctx) })
}

// synced covers what the file held when the sync began.
func (f modelFile) synced(g func() error) error {
	return f.d.change(func() error {
		f.d.mu.Lock()
		began := f.d.at
		size := f.d.size(f.name)
		f.d.mu.Unlock()
		time.Sleep(f.d.slow)
		if err := g(); err != nil {
			return err
		}
		f.d.mu.Lock()
		defer f.d.mu.Unlock()
		if strings.HasSuffix(f.name, ".hfj") {
			f.d.journal[f.name] = max(f.d.journal[f.name], size)
		}
		all := f.d.payloads[f.name]
		for len(all) > 1 && all[1].at <= began {
			all = all[1:]
		}
		if len(all) > 0 {
			f.d.payloads[f.name] = all
		}
		return nil
	})
}

func (d *modelDisk) size(name string) int64 {
	info, err := os.Stat(filepath.Join(d.dir, name))
	if err != nil {
		return 0
	}
	return info.Size()
}

// first takes what a file held when it was opened for the first time for synced: this
// start found it on the disk, or the store syncs it when it makes it.
func (d *modelDisk) first(name string) error {
	if strings.HasSuffix(name, ".hfj") {
		if _, ok := d.journal[name]; !ok {
			d.journal[name] = d.size(name)
		}
		return nil
	}
	if filepath.Base(name) != "payload" || d.payloads[name] != nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(d.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	d.payloads[name] = []content{{d.at, raw}}
	return err
}

func (d *modelDisk) changed(name string) error {
	if d.payloads[name] == nil {
		return nil
	}
	d.at++
	raw, err := os.ReadFile(filepath.Join(d.dir, name))
	d.payloads[name] = append(d.payloads[name], content{d.at, raw})
	return err
}

// The ways in which a disk loses what was not synced.
const (
	loseAll    = iota // it takes everything
	losePrefix        // the changes were written out in their order up to one of them, as by ZFS
	loseBlocks        // each block was written out at a moment of its own, whole; not as ZFS
	loseWays
)

// cut takes the power: nothing changes any more, and the volume holds what was synced and
// some of what was not.
func (d *modelDisk) cut() {
	d.gate.Lock()
	d.off = true
	d.gate.Unlock()
}

// image puts what the disk still had after the cut in the place of the volume. The writer
// keeps the old files, so nothing that it still does reaches the image. It says how much of
// what was not synced is gone.
func (d *modelDisk) image(rng *rand.Rand) (string, error) {
	to := d.dir + ".image"
	var err error
	for range 5 {
		// The start of a volume makes and names files of its own (REUSE).
		if err = os.CopyFS(to, os.DirFS(d.dir)); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err := os.RemoveAll(to); err != nil {
			return "", err
		}
	}
	if err == nil {
		err = private(to)
	}
	if err != nil {
		return "", err
	}
	way, until := rng.IntN(loseWays), rng.IntN(d.at+1)
	for _, name := range sorted(d.payloads) {
		all := d.payloads[name]
		p := filepath.Join(to, name)
		if _, err := os.Stat(p); err != nil || len(all) == 1 {
			continue
		}
		if err := os.WriteFile(p, remains(rng, way, until, all), 0o600); err != nil {
			return "", err
		}
	}
	for _, name := range sorted(d.journal) {
		p := filepath.Join(to, name)
		if info, err := os.Stat(p); err != nil || info.Size() <= d.journal[name] || rng.IntN(2) == 0 {
			continue
		}
		if err := os.Truncate(p, d.journal[name]); err != nil {
			return "", err
		}
	}
	how := fmt.Sprintf("way %d, until change %d of %d", way, until, d.at)
	return how, errors.Join(os.Rename(d.dir, d.dir+".was"), os.Rename(to, d.dir), os.RemoveAll(d.dir+".was"))
}

func sorted[V any](m map[string]V) (keys []string) {
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// remains is what the disk has of a file.
func remains(rng *rand.Rand, way, until int, all []content) []byte {
	switch way {
	case loseAll:
		return all[0].data
	case losePrefix:
		i := 0
		for i+1 < len(all) && all[i+1].at <= until {
			i++
		}
		return all[i].data
	}
	// Each block is as the memory had held it, and so is the length: no moment had a file
	// that is shorter by its last zeros, and the block that the end cuts is of that moment.
	end := all[rng.IntN(len(all))].data
	out := make([]byte, len(end))
	last := int64(len(end) / storage.BlockSize)
	for n := range last {
		copy(out[n*storage.BlockSize:], blockOf(all[rng.IntN(len(all))].data, n))
	}
	copy(out[last*storage.BlockSize:], end[last*storage.BlockSize:])
	return out
}
