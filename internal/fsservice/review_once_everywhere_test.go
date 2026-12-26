package fsservice

import (
	"context"
	"io/fs"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Second look at 6m5, condition C1: one I/O error at each single look at the journal, in a whole start of
// each kind and in a commit that verifies everything anew. The start is refused and the command fails.

// looks fails at the at-th look at the journal, once.
type looks struct {
	storage.Filesystem
	on    atomic.Bool
	calls atomic.Int64
	at    int64
	who   atomic.Value // the function of the product that met it
}

type looksFile struct {
	vfs.File
	l *looks
}

type looksDir struct {
	vfs.Dir
	l *looks
}

// caller names the functions of the product, from the look at the disk outwards.
func caller() string {
	pcs := make([]uintptr, 24)
	frames, names := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)]), []string{}
	for {
		f, more := frames.Next()
		if strings.Contains(f.Function, "homelabfs") && !strings.HasSuffix(f.File, "_test.go") {
			names = append(names, f.Function[strings.LastIndex(f.Function, "/")+1:])
		}
		if !more || len(names) == 5 {
			return strings.Join(names, " < ")
		}
	}
}

func (l *looks) look() error {
	if l.on.Load() && l.calls.Add(1) == l.at {
		l.who.Store(caller())
		return errInjected
	}
	return nil
}

func (l *looks) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if err := l.look(); err != nil {
		return nil, err
	}
	f, err := l.Filesystem.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return looksFile{f, l}, nil
}

func (l *looks) Stat(ctx context.Context, name string) (vfs.Info, error) {
	if err := l.look(); err != nil {
		return vfs.Info{}, err
	}
	return l.Filesystem.Stat(ctx, name)
}

func (l *looks) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if err := l.look(); err != nil {
		return nil, err
	}
	d, err := l.Filesystem.(vfs.Discovery).OpenDir(ctx, name)
	if err != nil {
		return nil, err
	}
	return looksDir{d, l}, nil
}

func (d looksDir) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	if err := d.l.look(); err != nil {
		return nil, err
	}
	return d.Dir.ReadDir(ctx, n)
}

func (f looksFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.l.look(); err != nil {
		return 0, err
	}
	return f.File.ReadAt(ctx, p, off)
}

// harmless are the looks whose error may be forgotten, all as before 6m5: an I/O error that is taken for "not
// abandoned", after which the segment is read again; what only a line of the log is about; what a trim left and
// the next one takes; and the background check of a service that serves already, which stops it.
func harmless(who string) bool {
	return slices.ContainsFunc([]string{"segment.abandonedOpen <", "segment.(*Writer).logSize <", "segment.TrimClosed <", "segment.CheckVerified <"}, func(f string) bool { return strings.Contains(who, f) })
}

func TestReviewOneErrorAtEachLookOfAStart(t *testing.T) {
	for _, m := range turnModes {
		t.Run(m.name, func(t *testing.T) {
			x := turnedVolume(t, m)
			var served []string
			n := int64(1)
			for ; ; n++ {
				var l *looks
				err := x.next(func(f storage.Filesystem) storage.Filesystem {
					l = &looks{Filesystem: f, at: n}
					l.on.Store(true)
					return l
				})
				if l.calls.Load() < n {
					if err != nil {
						t.Fatal(err)
					}
					break
				}
				if err == nil {
					served = append(served, l.who.Load().(string))
				}
			}
			t.Logf("%d looks, %d served all the same", n-1, len(served))
			if n < 30 {
				t.Fatal("too few")
			}
			for _, who := range served {
				if !harmless(who) {
					t.Errorf("an I/O error is forgotten: %s", who)
				}
			}
		})
	}
}

func TestReviewOneErrorAtEachLookOfACommit(t *testing.T) {
	var served []string
	n := int64(1)
	for ; ; n++ {
		x := &turning{setup(t, "os"), turnModes[0]}
		l := &looks{Filesystem: x.c.Source, at: n}
		x.c.Source = l
		x.start()
		h := x.create(x.c.Storage.Root, "f").Handle
		for i := range 12 {
			x.writeCommit(h, i)
		}
		x.service.stopPrefixCheck()
		tail := &x.service.tail
		tail.mu.Lock()
		tail.cursor.Invalidate()
		tail.mu.Unlock()
		l.on.Store(true)
		r := x.request(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte("after")})
		l.on.Store(false)
		if err := x.service.Close(); err != nil && l.calls.Load() < n {
			t.Fatal(err)
		}
		if l.calls.Load() < n {
			if r.Code != 0 {
				t.Fatal(r.Code)
			}
			break
		}
		if r.Code == 0 {
			served = append(served, l.who.Load().(string))
		}
	}
	t.Logf("%d looks, %d acknowledged all the same", n-1, len(served))
	for _, who := range served {
		if !harmless(who) {
			t.Errorf("an I/O error is forgotten: %s", who)
		}
	}
}
