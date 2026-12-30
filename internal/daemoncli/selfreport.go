package daemoncli

// What nfs-status and metrics say of the volume's use and of the host
// (docs/spec/Observability-daemon-wiring.md, "What the daemon says of its use and its host").
// A question reads what is in memory and asks the kernel for this process alone, so it is
// answered while a disk hangs. Two goroutines ask the disk, and its answers have an age.

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/metrics"
	"sync/atomic"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/vfs"
	"golang.org/x/sys/unix"
)

// How often the disk is asked; tests shorten it. A look at the disk space reads the names
// and sizes of the volume's files, so its pause is also lookPause times what the last look
// took: looks take at most a hundredth of the time.
var (
	fsPeriod   = 10 * time.Second
	lookPeriod = time.Minute
)

const lookPause = 100

// daemonStart is when this process began, but for the moment before main.
var daemonStart = time.Now()

type selfReport struct {
	used   func() (uint64, bool) // from memory; false: not known
	bootID string
	fs     atomic.Pointer[aged[vfs.Space]]
	disk   atomic.Pointer[aged[diskUse]]
	cancel context.CancelFunc
	done   chan struct{}
}

// aged is an answer of the disk and when the question began, so the age is never understated.
type aged[T any] struct {
	at    time.Time
	value T
}

type diskUse struct{ data, history uint64 }

type (
	askSpace func(context.Context) (vfs.Space, error)
	askUse   func(context.Context) (diskUse, error)
)

// runSelfReport begins to ask the disk: space for the file system of the journal, and look
// for what the volume takes there.
func runSelfReport(used func() (uint64, bool), space askSpace, look askUse) *selfReport {
	ctx, cancel := context.WithCancel(context.Background())
	r := &selfReport{used: used, bootID: bootID(), cancel: cancel, done: make(chan struct{})}
	go r.askDisk(ctx, space, look)
	return r
}

// startSelfReport is runSelfReport for the open volume of one node.
func startSelfReport(c Config, l *localService) *selfReport {
	return runSelfReport(l.service.UsedBytes, l.roots[0].Space, newDiskLook(c, l).take) // the journal's root
}

// askDisk asks until ctx ends, for the space and for the look apart: a look at a large volume
// takes long. A question that failed leaves the last answer, which ages.
func (r *selfReport) askDisk(ctx context.Context, space askSpace, look askUse) {
	defer close(r.done)
	looked := make(chan struct{})
	go func() {
		defer close(looked)
		repeat(ctx, func() time.Duration {
			begin := time.Now()
			ask(ctx, &r.disk, look)
			return max(lookPeriod, lookPause*time.Since(begin))
		})
	}()
	repeat(ctx, func() time.Duration { ask(ctx, &r.fs, space); return fsPeriod })
	<-looked
}

// repeat calls question, which says how long to wait then, until ctx ends.
func repeat(ctx context.Context, question func() time.Duration) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(question()):
		}
	}
}

func ask[T any](ctx context.Context, to *atomic.Pointer[aged[T]], question func(context.Context) (T, error)) {
	at := time.Now()
	if value, err := question(ctx); err == nil {
		to.Store(&aged[T]{at, value})
	}
}

// close waits a second at the most: a question to a disk that hangs is left behind. It holds
// no lock and changes nothing.
func (r *selfReport) close() {
	if r == nil {
		return
	}
	r.cancel()
	select {
	case <-r.done:
	case <-time.After(time.Second):
	}
}

func (r *selfReport) usage() (u admin.Usage) {
	if r == nil {
		return u
	}
	if used, known := r.used(); known {
		u.UsedBytes = &used
	}
	if d := r.disk.Load(); d != nil {
		u.DiskBytes, u.HistoryDiskBytes, u.DiskAgeSeconds = &d.value.data, &d.value.history, ageOf(d.at)
	}
	return u
}

func (r *selfReport) host() *admin.Host {
	if r == nil {
		return nil
	}
	h := &admin.Host{BootID: r.bootID, UptimeSeconds: *ageOf(daemonStart), MemoryBytes: ownMemory()}
	var use unix.Rusage
	if err := unix.Getrusage(unix.RUSAGE_SELF, &use); err == nil {
		h.MemoryPeakBytes = uint64(use.Maxrss) * 1024 // Linux and FreeBSD both count KiB
	}
	if s := r.fs.Load(); s != nil {
		h.FSTotalBytes, h.FSFreeBytes, h.FSAgeSeconds = &s.value.Total, &s.value.Free, ageOf(s.at)
	}
	return h
}

func ageOf(at time.Time) *uint64 {
	age := uint64(max(0, time.Since(at)) / time.Second)
	return &age
}

// ownMemory is what the runtime has mapped and not given back. It does not stop the program.
func ownMemory() uint64 {
	s := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64() - s[1].Value.Uint64()
}

// diskLook adds up what the volume's directories take on disk. The workspaces of earlier
// starts are not written any more, so they are counted once, and again when some were removed.
type diskLook struct {
	history string   // the journal's directory
	now     []string // counted at each look
	earlier string   // the directory of all workspaces
	current string   // the name of the one in use
	kept    *uint64
	old     *oldWorkspaces
	removed uint64 // of old, when kept was counted
}

func newDiskLook(c Config, l *localService) *diskLook {
	workspace := filepath.Dir(l.paths[2])
	return &diskLook{history: sourcePath(c), now: []string{workspace, l.paths[1]}, earlier: workspacesDir(c), current: filepath.Base(workspace), old: l.old}
}

func (d *diskLook) take(ctx context.Context) (use diskUse, err error) {
	if removed := d.old.removals(); d.kept == nil || removed != d.removed {
		n, err := diskBytes(ctx, d.earlier, filepath.Join(d.earlier, d.current))
		if err != nil {
			return use, err
		}
		d.kept, d.removed = &n, removed
	}
	use.data = *d.kept
	for _, dir := range d.now {
		n, err := diskBytes(ctx, dir, "")
		if err != nil {
			return use, err
		}
		use.data += n
	}
	use.history, err = diskBytes(ctx, d.history, "")
	return use, err
}

// labLook is the look at what a node of a lab mount has on its disk: all of it is in the control
// directory, and the history is the journals in there.
func labLook(c Config) askUse {
	history := filepath.Join(c.ControlDir, "normal-journal")
	return func(ctx context.Context) (use diskUse, err error) {
		if use.data, err = diskBytes(ctx, c.ControlDir, history); err != nil {
			return use, err
		}
		use.history, err = diskBytes(ctx, history, "")
		return use, err
	}
}

// diskBytes adds up the blocks of everything in dir but except. What goes away meanwhile
// counts nothing.
func diskBytes(ctx context.Context, dir, except string) (sum uint64, err error) {
	err = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == except {
			return filepath.SkipDir
		}
		if err == nil {
			var info fs.FileInfo
			if info, err = e.Info(); err == nil {
				if st, ok := info.Sys().(*syscall.Stat_t); ok {
					sum += uint64(st.Blocks) * 512
				}
			}
		}
		if os.IsNotExist(err) && path != dir {
			return nil
		}
		return err
	})
	return sum, err
}
