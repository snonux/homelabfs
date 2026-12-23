package powercut

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Limits of a round's writers. Until the points are armed the ready volumes
// only tick over and the ready streams wait, so that a slow job does not make
// the others fill the pool.
const (
	idlePause    = 20 * time.Millisecond
	controlPause = 2 * time.Millisecond
	// maxOps and maxStreamBytes stop a writer when the cut does not come.
	// maxOps keeps the journal below the 256 segments of the budget.
	maxOps         = 5000
	maxStreamBytes = 128 << 20
)

// writer is the side of a round that is cut.
type writer struct {
	mu        sync.Mutex
	cond      *sync.Cond
	out       io.Writer
	confirmed map[string]int
	// armed is closed when the recorder says that every job is ready.
	armed chan struct{}
	ended bool
}

// Init creates the new directories of a round: a volume or a frame directory
// per job. A directory that exists is refused.
func Init(ctx context.Context, r Round) error {
	if err := r.Validate(); err != nil {
		return err
	}
	for _, j := range r.Jobs {
		err := os.MkdirAll(filepath.Dir(j.Dir), 0o700)
		switch {
		case err != nil:
		case j.Resume:
			_, err = os.Stat(j.Dir)
		case j.Kind == KindFrames:
			err = os.Mkdir(j.Dir, 0o700)
		default:
			err = nfsdev.Init(ctx, j.Dir, 0o700)
		}
		if err != nil {
			return fmt.Errorf("powercut: job %s: %w", j.Name, err)
		}
	}
	return nil
}

// Write runs all jobs of a round until the machine is cut. It returns only if
// in ends: the recorder is gone, so nothing would count any more. The caller
// must then exit, for jobs that stand at their points never return.
func Write(ctx context.Context, r Round, in io.Reader, out io.Writer) error {
	if err := r.Validate(); err != nil {
		return err
	}
	w := &writer{out: out, confirmed: map[string]int{}, armed: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	for _, j := range r.Jobs {
		go func() {
			if err := w.job(ctx, j); err != nil {
				w.say("E %s %s", j.Name, strings.ReplaceAll(err.Error(), "\n", "; "))
			}
		}()
	}
	return w.listen(in)
}

// say writes one line to the recorder.
func (w *writer) say(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = fmt.Fprintf(w.out, format+"\n", args...)
}

// listen reads the recorder's lines until they end.
func (w *writer) listen(in io.Reader) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for line := range lines(ctx, in) {
		f := strings.Fields(line)
		w.mu.Lock()
		switch {
		case len(f) == 3 && f[0] == "C":
			n, err := strconv.Atoi(f[2])
			if err == nil && n > w.confirmed[f[1]] {
				w.confirmed[f[1]] = n
			}
		case line == "G":
			select {
			case <-w.armed:
			default:
				close(w.armed)
			}
		}
		w.cond.Broadcast()
		w.mu.Unlock()
	}
	w.mu.Lock()
	w.ended = true
	w.cond.Broadcast()
	w.mu.Unlock()
	return fmt.Errorf("powercut: the recorder is gone")
}

// admit waits until command n may run: at most Window beyond what the
// recorder has logged. False means that the recorder is gone.
func (w *writer) admit(key string, n int) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for !w.ended && n > w.confirmed[key]+Window {
		w.cond.Wait()
	}
	return !w.ended
}

func (w *writer) job(ctx context.Context, j Job) error {
	switch {
	case j.Kind == KindFrames:
		return w.frames(j)
	case j.Resume:
		return w.start(ctx, j)
	}
	return w.volume(ctx, j)
}

// hold prepares the stop at the job's point. The returned arm makes the next
// hit of the point stop there for ever and report it.
func (w *writer) hold(j Job) (o nfsdev.GateOptions, arm func() error) {
	switch {
	case j.Point == "":
		return o, func() error { return nil }
	case strings.HasPrefix(j.Point, "segment."):
		var on atomic.Bool
		o.SegmentStage = func(stage string) error {
			if "segment."+stage == j.Point && on.Load() {
				w.say("P %s %s", j.Name, j.Point)
				select {}
			}
			return nil
		}
		return o, func() error { on.Store(true); return nil }
	}
	reg, ctl := failpoint.NewForTesting()
	o.Failpoints = reg
	return o, func() error {
		a, err := ctl.Enable(failpoint.Name(j.Point), failpoint.Rule{Action: failpoint.Block, Nth: 1})
		if err != nil {
			return err
		}
		go func() {
			<-a.Triggered()
			w.say("P %s %s", j.Name, j.Point)
		}()
		return nil
	}
}

// volume runs the script on a new volume until the cut.
func (w *writer) volume(ctx context.Context, j Job) error {
	o, arm := w.hold(j)
	c, err := openVolume(ctx, j, o)
	if err != nil {
		return err
	}
	failed := make(chan error, 1)
	go func() {
		<-w.armed
		if err := arm(); err != nil {
			failed <- err
		}
	}()
	s := j.script()
	for n := 1; n <= maxOps; n++ {
		if !w.admit(j.Name, n) {
			return nil
		}
		if err := c.run(s.Next()); err != nil {
			return fmt.Errorf("command %d: %w", n, err)
		}
		w.say("A %s %d", j.Name, n)
		if n >= j.MinAcks {
			select {
			case <-w.armed:
			case err := <-failed:
				return err
			case <-time.After(idlePause):
			}
		}
	}
	return fmt.Errorf("no cut within %d commands", maxOps)
}

// start opens the volume that the round before left behind and stops at the
// point. A start that ends before it, in either way, is reported and left to
// Verify, which decides about the volume.
func (w *writer) start(ctx context.Context, j Job) error {
	<-w.armed
	o, arm := w.hold(j)
	if err := arm(); err != nil {
		return err
	}
	_, err := openVolume(ctx, j, o)
	if err != nil {
		w.say("N %s %s", j.Name, strings.ReplaceAll(err.Error(), "\n", "; "))
		return nil
	}
	w.say("N %s", j.Name)
	return nil
}

// frames appends frames to the job's files, one WriteAt and one fsync each,
// as the journal writer does. The control leaves the fsync out.
func (w *writer) frames(j Job) error {
	failed := make(chan error, j.Streams)
	for i, key := range j.Keys() {
		go func() { failed <- w.stream(j, i, key) }()
	}
	return <-failed
}

func (w *writer) stream(j Job, i int, key string) error {
	f, err := os.OpenFile(streamPath(j.Dir, i), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	// The name must survive, or a lost directory entry would look like
	// lost frames.
	if err := syncDir(j.Dir); err != nil {
		return err
	}
	for n := 1; n*j.FrameBytes <= maxStreamBytes; n++ {
		if _, err := f.WriteAt(Frame(j.Seed, i, n, j.FrameBytes), int64(n-1)*int64(j.FrameBytes)); err != nil {
			return err
		}
		if j.NoSync {
			time.Sleep(controlPause)
		} else if err := f.Sync(); err != nil {
			return err
		}
		w.say("A %s %d", key, n)
		if n >= j.MinAcks {
			// The room is for the time of the cut.
			<-w.armed
		}
	}
	// Full: the other streams go on. Judge does not count this one.
	select {}
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
