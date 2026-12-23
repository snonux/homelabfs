package segment

import (
	"context"
	"errors"
	"fmt"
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
// frame or something synced the file meanwhile (J0 of a start does). If every
// cut fails, the torn tail stays. The next start refuses both, as before gc5.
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
			w.redoLater(ctx)
			return failed(errors.Join(cut, err))
		}
	}
	if err := hit(w.opts.Failpoint, "undo-truncated"); err != nil {
		return failed(err)
	}
	if cut != nil {
		w.redoLater(ctx)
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
type redoing struct{ stop, done chan struct{} }

// redoLater repeats the cut without w.mu: the caller has its error, and
// Usage, End, reads and a stop must not wait for a transaction group. The
// failed writer touches the file no more, and Close ends the repetition before
// it returns, so it can never cut what a later writer appended.
func (w *Writer) redoLater(ctx context.Context) {
	w.redo = &redoing{stop: make(chan struct{}), done: make(chan struct{})}
	go w.redo.run(ctx, w.file, w.state.offset, w.opts.Failpoint)
}

// run truncates until it succeeds and then syncs. The truncate that succeeds
// logs the size, so the sync makes the cut durable at once; that is sooner
// than the transaction group if space was freed or the quota raised. A stop
// gets one last try.
func (r *redoing) run(ctx context.Context, f vfs.File, size int64, fail func(string) error) {
	defer close(r.done)
	tick := time.NewTicker(undoEvery)
	defer tick.Stop()
	limit := time.NewTimer(undoLimit)
	defer limit.Stop()
	for last := false; !last; {
		select {
		case <-tick.C:
		case <-limit.C:
			last = true
		case <-r.stop:
			last = true
		}
		if f.Truncate(ctx, size) == nil {
			if f.Sync(ctx) == nil {
				_ = hit(fail, "undo-synced")
			}
			return
		}
	}
}

// end stops the repetition and waits for it: at most one truncate and sync.
func (r *redoing) end() {
	if r != nil {
		close(r.stop)
		<-r.done
	}
}

// logSize truncates the recovered open segment to the size it has. That cuts
// nothing. It makes ZFS log the size: the writer before may have cut half a
// frame off a moment ago without a log record (see undo), and this start's
// syncs logged that frame's writes. A power loss would then replay them under
// the frames appended from here on. A pool that is still full refuses it,
// which must not refuse the start.
func (w *Writer) logSize(ctx context.Context) {
	info, err := w.fs.Stat(ctx, w.path)
	if err == nil && info.Size == w.state.offset {
		_ = w.file.Truncate(ctx, info.Size)
	}
}
