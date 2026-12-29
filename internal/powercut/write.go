package powercut

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
)

// Limits of a round's writers. Until the points are armed the ready volumes
// only tick over, and the ready streams wait until the held jobs stand at their
// points, so that a slow job does not make the others run full before the cut.
const (
	idlePause = 20 * time.Millisecond
	// After manyOps commands a ready volume only makes slowPause steps, so that
	// it cannot reach maxOps while a slow disk makes the other jobs ready
	// (TestReadyVolumesDoNotRunOut).
	slowPause    = 500 * time.Millisecond
	manyOps      = 1500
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
	// running is closed when the held jobs stand at their points.
	running chan struct{}
	ended   bool
	// deaf is closed when a line could not be written: nobody reads them any more.
	deaf chan struct{}
	// more and under stand in for the filler and the disk of an undo job in tests.
	more  func() (bool, error)
	under func(storage.Filesystem) storage.Filesystem
	// disk stands in for the disk of every other volume job in tests: it sets Source
	// and Data.
	disk func(j Job, o *nfsdev.GateOptions)
	// served are the daemons that run (daemon.go); they end with the writer.
	served map[*served]bool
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
		case j.Kind == KindDaemon:
			err = initDaemon(ctx, j.Dir)
		case j.Kind == KindStart:
			err = initStart(ctx, r.Number, j)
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
// in ends or out is closed: the recorder is gone, so nothing would count any more. The caller
// must then exit, for jobs that stand at their points never return.
func Write(ctx context.Context, r Round, in io.Reader, out io.Writer) error {
	if err := r.Validate(); err != nil {
		return err
	}
	w := &writer{out: out, confirmed: map[string]int{}, armed: make(chan struct{}), running: make(chan struct{}), deaf: make(chan struct{})}
	w.cond = sync.NewCond(&w.mu)
	// Go ends a program that writes to a closed standard output, and then nobody would end
	// the daemon. Not signal.Ignore: the daemon would inherit that.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	for _, j := range r.Jobs {
		go func() {
			if err := w.job(ctx, j); err != nil {
				w.say("E %s %s", j.Name, strings.ReplaceAll(err.Error(), "\n", "; "))
			}
		}()
	}
	defer w.endDaemons()
	return w.listen(in)
}

// say writes one line to the recorder.
func (w *writer) say(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := fmt.Fprintf(w.out, format+"\n", args...); err != nil && w.deaf != nil {
		once(w.deaf)
	}
}

// listen reads the recorder's lines until they end, or until it hears none of ours.
func (w *writer) listen(in io.Reader) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	look := time.NewTicker(gonePoll)
	defer look.Stop()
	for ch, open := lines(ctx, in), true; open; {
		var line string
		select {
		case line, open = <-ch:
		case <-w.deaf:
			open = false
		case <-look.C:
			if !gone(w.out) {
				continue
			}
			open = false
		}
		f := strings.Fields(line)
		w.mu.Lock()
		switch {
		case len(f) == 3 && f[0] == "C":
			n, err := strconv.Atoi(f[2])
			if err == nil && n > w.confirmed[f[1]] {
				w.confirmed[f[1]] = n
			}
		case line == "G":
			once(w.armed)
		case line == "R":
			once(w.running)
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

// once closes ch if it is open.
func once(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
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
	case j.Kind == KindDaemon:
		return w.daemon(ctx, j)
	case j.Kind == KindStart:
		return w.startCase(j)
	case j.Resume:
		return w.start(ctx, j)
	case j.Restart:
		return w.restart(ctx, j)
	case j.Fill:
		return w.fillUp(ctx, j)
	}
	return w.volume(ctx, j)
}

// hold prepares the stop at the job's point. The returned arm makes the next
// hit of the point stop there for ever and report it, with how far y came.
func (w *writer) hold(j Job) (o nfsdev.GateOptions, arm func() error, y *syncs, err error) {
	reg, ctl := failpoint.NewForTesting()
	if y, err = watchSyncs(ctl); err != nil {
		return o, nil, nil, err
	}
	o.Failpoints = reg
	if w.disk != nil {
		w.disk(j, &o)
	}
	switch {
	case j.Point == "":
		return o, func() error { return nil }, y, nil
	case strings.HasPrefix(j.Point, "segment."):
		var on atomic.Bool
		o.SegmentStage = func(stage string) error {
			if "segment."+stage == j.Point && on.Load() {
				w.say("P %s %s", j.Name, j.Point)
				select {}
			}
			return nil
		}
		return o, func() error { on.Store(true); return nil }, y, nil
	}
	enable := func() error {
		a, err := y.enable(failpoint.Name(j.Point), failpoint.Rule{Action: failpoint.Block, Nth: 1})
		if err != nil {
			return err
		}
		go func() {
			<-a.Triggered()
			w.saySynced(j, y)
			w.say("P %s %s", j.Name, j.Point)
		}()
		return nil
	}
	if j.Case != CasePace {
		return o, enable, y, nil
	}
	// The store also cuts and trims by its interval. A pace step waits for
	// all of that, closes the segment and then asks for its own cut, so the
	// first cut and trim after a closed segment are the step's.
	var on atomic.Bool
	o.SegmentStage = func(stage string) error {
		if stage == "before-rename" && on.CompareAndSwap(true, false) {
			return enable()
		}
		return nil
	}
	return o, func() error { on.Store(true); return nil }, y, nil
}

// miss reports a job that failed before its point: N, or T if a start was
// refused for half a frame.
func (w *writer) miss(j Job, err error) {
	kind := "N"
	// The daemon is another process: its refusal is a text.
	if torn := (*segment.TornTail)(nil); errors.As(err, &torn) || j.Kind == KindDaemon && tornText.MatchString(err.Error()) {
		kind = "T"
	}
	w.say("%s %s %s", kind, j.Name, strings.ReplaceAll(err.Error(), "\n", "; "))
}

// passed is why a start went through without standing at its point, in the words
// of the start itself if it did not reuse its store. redone is how many frames it redid: a
// start over a floor commits L0 only if there is one, but one that skipped it is a finding.
func passed(j Job, st fsservice.ReuseStatus, redone uint64) string {
	switch {
	case st.Refused != "":
		return strings.ReplaceAll(st.Refused, "\n", "; ")
	case !st.Reused:
		return "there was no kept store"
	case redone == 0 && (j.Point == string(failpoint.RecoverRedoWrite) || j.Point == string(failpoint.RecoverL0Committed)):
		return nothingToRedo
	case j.Case == CaseTrimmedStart && j.Point == string(failpoint.StoragePayloadWritten):
		return noDataToRedo
	}
	return "reused, but it did not stop"
}

// volume runs the script on a new volume until the cut.
func (w *writer) volume(ctx context.Context, j Job) error {
	o, arm, y, err := w.hold(j)
	if err != nil {
		return err
	}
	c, err := openVolume(ctx, j, o)
	if err != nil {
		return err
	}
	y.opened(c)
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
		began := time.Now()
		if err := c.run(s.Next()); err != nil {
			return fmt.Errorf("command %d: %w", n, err)
		}
		y.done()
		w.say("A %s %d", j.Name, n)
		w.saySynced(j, y)
		if n >= j.MinAcks {
			free := w.armed
			if n > manyOps && j.Point == "" {
				free = w.running
			}
			select {
			case <-free:
			case err := <-failed:
				return err
			case <-time.After(tick(n, time.Since(began))):
			}
		}
	}
	return fmt.Errorf("no cut within %d commands", maxOps)
}

// tick is how long a ready volume waits after command n, which took took. It
// leaves three quarters of its time to the jobs that are not ready yet: on a
// slow disk they share the same few syncs per second.
func tick(n int, took time.Duration) time.Duration {
	if n > manyOps {
		return max(slowPause, 3*took)
	}
	return max(idlePause, 3*took)
}

// start opens the volume that the round before (or restart) left and stops at the
// point. A start that ends before it is reported, with its error (N, T) or with
// the reason why it went through (B), and left to Verify, which decides about the
// volume.
func (w *writer) start(ctx context.Context, j Job) error {
	<-w.armed
	if first, err := firstFrame(j.Dir); j.Case == CaseTrimmedStart && (err != nil || first <= 1) {
		return fmt.Errorf("the journal of the left volume begins at frame %d: no trim came before its cut (%w)", first, errors.Join(err, errUntrimmed))
	}
	o, arm, y, err := w.hold(j)
	if err != nil {
		return err
	}
	y.said, y.saidThrough = math.MaxInt, math.MaxUint64 // S numbers the commands of a writer; a start has none
	if err := arm(); err != nil {
		return err
	}
	kept := keptWorkspace(j.Dir)
	c, err := openVolume(ctx, j, o)
	if err != nil {
		w.miss(j, err)
		return nil
	}
	why := passed(j, c.v.Service.Reuse(), y.redone.Hits())
	if b := examine(j, kept, why, false); b != nil {
		raw, err := json.Marshal(b)
		if err != nil {
			return err
		}
		w.say("K %s %s", j.Name, raw)
	}
	w.say("B %s %s", j.Name, why)
	return nil
}

// restart writes with Trim off, stops cleanly and starts the volume with the
// job's switches. Every unlinked file stays as an orphan, as if a front end
// still held it: the start then has to reclaim them, and the commit of that
// could trim before the REUSE pointer is written (task dc5).
func (w *writer) restart(ctx context.Context, j Job) error {
	s, err := w.withoutTrim(ctx, j)
	if err != nil || s == nil {
		return err
	}
	if j.Case == CaseFirstTrim {
		return w.firstTrim(ctx, j, s)
	}
	return w.start(ctx, j)
}

// withoutTrim is restart's first half. It returns the script where it stands, or nil if
// the recorder is gone.
func (w *writer) withoutTrim(ctx context.Context, j Job) (*Script, error) {
	first := j
	first.Trim, first.Reuse = false, j.KeptIndex
	c, err := openVolume(ctx, first, nfsdev.GateOptions{})
	if err != nil {
		return nil, err
	}
	c.v.Reclamation.SetReferences(func(fsapi.ObjectID) bool { return true })
	s := j.script()
	for n := 1; n <= j.MinAcks; n++ {
		if !w.admit(j.Name, n) {
			return nil, nil
		}
		if err := c.run(s.Next()); err != nil {
			return nil, fmt.Errorf("command %d: %w", n, err)
		}
		w.say("A %s %d", j.Name, n)
	}
	if err := c.v.Close(); err != nil {
		return nil, fmt.Errorf("stop before the restart: %w", err)
	}
	return s, nil
}

// firstTrim starts the volume with Trim and writes on until its first trim stops at the
// job's point. The point is armed before the start, so no trim comes before it.
func (w *writer) firstTrim(ctx context.Context, j Job, s *Script) error {
	<-w.armed
	o, arm, y, err := w.hold(j)
	if err != nil {
		return err
	}
	if err := arm(); err != nil {
		return err
	}
	c, err := openVolume(ctx, j, o)
	if err != nil {
		w.miss(j, err)
		return nil
	}
	y.opened(c)
	for n := j.MinAcks + 1; n <= maxOps; n++ {
		if !w.admit(j.Name, n) {
			return nil
		}
		if err := c.run(s.Next()); err != nil {
			return fmt.Errorf("command %d: %w", n, err)
		}
		w.say("A %s %d", j.Name, n)
	}
	return fmt.Errorf("no trim within %d commands", maxOps)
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
			<-w.running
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
