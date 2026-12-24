package segment

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// A cut that ZFS did not log becomes durable with its transaction group. One
// is open for up to vfs.zfs.txg.timeout (5 s by default), and the space the
// cut freed counts only after that group is written. undoLimit is two such
// groups and 5 s for a slow disk; a truncate that still fails then does so for
// another reason, and waiting longer proves nothing.
const (
	undoEvery = time.Second
	undoLimit = 15 * time.Second
)

// undoStop is how long Close waits for the last try. A truncate and a sync
// take that long only on a pool that is suspended or nearly so.
const undoStop = 5 * time.Second

// UndoNoAnswer is the log line of such a stop, with the segment and undoStop.
// docs/Trim-runbook.md quotes it: until the pool answers the lock stays.
const UndoNoAnswer = "undo of a failed write in %s: the file system has not answered for %v; the stop goes on without it"

// ErrNotReady is the refusal of a frame while the start's truncate is owed
// (Ready): nothing was written and the writer is not failed.
var ErrNotReady = errors.New("the open segment's size is not in the log yet")

// errOvertaken ends an undo whose file has changed since: only a second writer
// can do that, and its frames are not this one's to cut.
var errOvertaken = errors.New("another writer changed the file")

// errUnseen ends an undo that never saw how long the failed write left the
// file: what is behind the cut may then be another writer's.
var errUnseen = errors.New("the file is longer, and its size after the failed write is unknown")

// errSize is a file that is not as long as the start verified.
var errSize = errors.New("unexpected size")

// undo takes back a frame write that failed or came up short (task gc5):
// it cuts the open file to where that write began, so that a full pool leaves
// no half frame, which every later start would refuse. It returns the write's
// error either way, joined with its own if the cut failed; the caller makes it
// sticky, and the stream still needs a fresh writer.
//
// The cut is at state.offset: the end of the last complete frame this
// writer wrote to this file, or the end NewWriter verified and synced, or 0
// in a file create has just made. Everything after it came from the one
// write that failed. No receipt was handed out for it, no sync ran since,
// and Append had not returned, so no answer, sync or reader rests on it.
//
// Frames before the cut stay, also those of the same command (a MUTATION
// before its failed COMMIT) and those with a pending receipt: they are
// complete, their receipts were handed out and they may have been read. A
// MUTATION without its COMMIT is not selected. The sync here may make them
// durable, but their receipts fail with the writer, as after any failure.
//
// The size of the file decides, not the truncate's error. On a full ZFS
// dataset ftruncate shortens the file and still returns EDQUOT: the cut may
// use the reserve, the transaction behind it, which also logs the new size,
// may not. Measured on FreeBSD 15.1. Such a cut is not in the intent log, and
// an fsync now would log the half frame's writes without it. So there is no
// sync before a truncate has succeeded; redo repeats it in the background.
//
// What is left: until the cut's transaction group is written (about 5 s), a
// power loss can bring the half frame back, if the group before it holds the
// frame or something synced the file meanwhile: J0 of a start, sync(8) or an
// fsync by another process, or every write under sync=always. If every cut
// fails, the torn tail stays. The next start refuses both, as before gc5.
func (w *Writer) undo(ctx context.Context, cause error) error {
	// A canceled context may be the cause; it must not stop the undo.
	ctx = context.WithoutCancel(ctx)
	failed := func(err error) error {
		return errors.Join(cause, fmt.Errorf("undo of the failed write: %w", err))
	}
	if err := hit(w.opts.Failpoint, "before-undo"); err != nil {
		return failed(err)
	}
	cut := w.cut(ctx)
	if cut != nil {
		if long, err := w.tooLong(ctx); long || err != nil {
			w.redoLater(ctx, cut)
			return failed(errors.Join(cut, err))
		}
	}
	if err := hit(w.opts.Failpoint, "undo-truncated"); err != nil {
		return failed(err)
	}
	if cut != nil {
		w.redoLater(ctx, cut)
		return cause
	}
	if err := w.file.Sync(ctx); err != nil {
		return failed(err)
	}
	if err := hit(w.opts.Failpoint, "undo-synced"); err != nil {
		return failed(err)
	}
	return cause
}

// cut shortens the file to its last complete frame. A file that never grew is
// left alone: nothing has to become durable, and on a full pool even a
// truncate to the same size fails.
func (w *Writer) cut(ctx context.Context) error {
	if long, err := w.tooLong(ctx); err == nil && !long {
		return nil
	}
	return w.file.Truncate(ctx, w.state.offset)
}

// tooLong tells whether the open file holds more than its complete frames.
func (w *Writer) tooLong(ctx context.Context) (bool, error) {
	info, err := w.fs.Stat(ctx, w.path)
	return info.Size > w.state.offset, err
}

// redoing is the undo's repetition in the background.
type redoing struct {
	stop, gone, done chan struct{}
	released         chan struct{} // closed when the file is, after gone
	once, leave      sync.Once

	fs   Backend
	file vfs.File
	path string
	size int64 // to cut to
	seen int64 // the file's size when the repetition began, -1 if unknown
	fail func(string) error
	logf func(string, ...any)
}

// redoLater repeats the cut without w.mu: the caller has its error, and
// Usage, End and a stop must not wait for a transaction group. The failed
// writer touches the file no more, and Close ends the repetition.
func (w *Writer) redoLater(ctx context.Context, cause error) {
	r := &redoing{stop: make(chan struct{}), gone: make(chan struct{}), done: make(chan struct{}), released: make(chan struct{}),
		fs: w.fs, file: w.file, path: w.path, size: w.state.offset, seen: -1, fail: w.opts.Failpoint, logf: w.logf}
	if info, err := w.fs.Stat(ctx, w.path); err == nil {
		r.seen = info.Size
	}
	w.redo = r
	w.logf("undo of a failed write in %s: the cut to %d bytes is put off: %v; until it is durable a power loss can bring back half a frame, and every start would refuse it", w.path, r.size, cause)
	go r.run(ctx)
}

// run truncates until it succeeds and then syncs. The truncate that succeeds
// logs the size, so the sync makes the cut durable at once; that is sooner
// than the transaction group if space was freed or the quota raised. A stop
// gets one last try.
func (r *redoing) run(ctx context.Context) {
	defer close(r.done)
	began := time.Now()
	tick := time.NewTicker(undoEvery)
	defer tick.Stop()
	limit := time.NewTimer(undoLimit)
	defer limit.Stop()
	var err error
	for last := false; !last; {
		select {
		case <-tick.C:
		case <-limit.C:
			last = true
		case <-r.stop:
			last = true
		}
		var again bool
		if again, err = r.try(ctx); err == nil {
			r.logf("undo of a failed write in %s: the cut to %d bytes is durable after %v", r.path, r.size, time.Since(began).Round(time.Millisecond))
			_ = hit(r.fail, "undo-synced")
			return
		}
		last = last || !again
	}
	r.logf("undo of a failed write in %s: given up after %v: %v; the file system may still write the cut by itself", r.path, time.Since(began).Round(time.Millisecond), err)
}

// try cuts once and syncs; again tells whether another try makes sense after
// an error. A failed sync is final: a later one that succeeds proves nothing.
// It never truncates without a look at the size, and leaves alone a file whose
// size has changed since the undo began. If that size is unknown, only a file
// that is already right is truncated, which cuts nothing. It also leaves alone
// a file whose writer Close has given up waiting. (A writer that appends
// between this look and the truncate is not seen; NewWriter's precondition
// excludes it.)
func (r *redoing) try(ctx context.Context) (again bool, err error) {
	info, err := r.fs.Stat(ctx, r.path)
	if err != nil {
		return true, err
	}
	switch {
	case r.seen >= 0 && info.Size != r.seen:
		return false, errOvertaken
	case r.seen < 0 && info.Size != r.size:
		return false, errUnseen
	}
	r.seen = info.Size
	select {
	case <-r.gone:
		return false, ErrUndoRunning
	default:
	}
	if err = r.file.Truncate(ctx, r.size); err != nil {
		return true, err
	}
	return false, r.file.Sync(ctx)
}

// end stops the repetition and waits for its last try, at most undoStop. It
// returns false when a call into the file system has not returned by then: the
// goroutine still uses the file, and closes it when the call returns.
//
// Such a call (a suspended pool, failmode=wait) cannot be interrupted. It ends
// when the pool does resume, and may cut the file only then. So the owner of
// the volume keeps its lock until released is closed (UndoRunning, CloseLock),
// and no new writer exists before. A stop may also wait in the store's last
// commit, as before there was an undo, but not if the store had failed.
func (r *redoing) end() bool {
	if r == nil {
		return true
	}
	r.once.Do(func() { close(r.stop) })
	wait := time.NewTimer(undoStop)
	defer wait.Stop()
	select {
	case <-r.done:
		return true
	case <-wait.C:
	}
	r.leave.Do(func() {
		close(r.gone)
		r.logf(UndoNoAnswer, r.path, undoStop)
		go func() {
			<-r.done
			_ = r.file.Close()
			close(r.released)
		}()
	})
	return false
}

// logSize truncates the recovered open segment to the size it has. That cuts
// nothing. It makes ZFS log the size: the writer before may have cut half a
// frame off a moment ago without a log record (see undo), and this start's
// syncs logged that frame's writes. A power loss would then replay them under
// the frames appended from here on, with the rest of the half frame behind an
// acknowledged one: corruption, not a torn tail. A pool that is still full
// refuses the truncate. That does not refuse the start: reads need nothing of
// it. It is owed, and Ready repeats it before the first frame.
func (w *Writer) logSize(ctx context.Context) {
	w.owe(w.truncateToSize(ctx))
}

// owe notes why the truncate is still owed, nil if it is not, and logs that
// once until the reason changes.
func (w *Writer) owe(err error) {
	before := w.owed
	w.owed = err
	w.refusal.Store(refusalOf(err))
	switch {
	case err != nil && (before == nil || before.Error() != err.Error()):
		w.logf("start: %s cannot be truncated to its own size (%s): %v; writes are refused until it can", w.path, refusalOf(err), err)
	case err == nil && before != nil:
		w.logf("start: %s is truncated to its own size; writes go on", w.path)
	}
}

// Refusal is why the writer takes no frame for now (Ready): DatasetFull,
// SizeMismatch, TruncateFailed, or "" if it takes them. It waits for nothing.
func (w *Writer) Refusal() string {
	reason, _ := w.refusal.Load().(string)
	return reason
}

// The reasons of Refusal. Only the first one ends by itself once there is room.
const (
	DatasetFull    = "dataset-full"
	SizeMismatch   = "size-mismatch"
	TruncateFailed = "truncate-failed"
)

func refusalOf(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, syscall.EDQUOT), errors.Is(err, syscall.ENOSPC):
		return DatasetFull
	case errors.Is(err, errSize):
		return SizeMismatch
	}
	return TruncateFailed
}

func (w *Writer) truncateToSize(ctx context.Context) error {
	info, err := w.fs.Stat(ctx, w.path)
	if err != nil {
		return err
	}
	if info.Size != w.state.offset {
		return fmt.Errorf("%w: %d bytes, verified were %d", errSize, info.Size, w.state.offset)
	}
	return w.file.Truncate(ctx, info.Size)
}

// Ready tells whether the writer may append. It may not, for now, when the
// truncate of its start failed and fails again (logSize). Nothing has been
// written then, the error is not sticky, and the next call tries again.
// Append and Seal ask it themselves; a caller that must not fail after its
// first frame asks before.
func (w *Writer) Ready(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.usable(ctx); err != nil {
		return err
	}
	return w.settle(ctx)
}

// settle repeats the truncate the start owes. The frames that follow it are
// logged after it, so it needs no sync of its own. Only the segment recovered
// open owes one: a new one is another file, which no half frame was cut from.
// Callers hold w.mu.
func (w *Writer) settle(ctx context.Context) error {
	if w.owed == nil {
		return nil
	}
	if w.owe(w.truncateToSize(ctx)); w.owed != nil {
		return fmt.Errorf("%w: %w", ErrNotReady, w.owed)
	}
	return nil
}

func (w *Writer) logf(format string, args ...any) {
	if w.opts.Logf != nil {
		w.opts.Logf("journal: "+format, args...)
	}
}
