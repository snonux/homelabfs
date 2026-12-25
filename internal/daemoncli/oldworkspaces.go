package daemoncli

// The removal of the workspaces that earlier starts left behind, for nfs-serve without trim
// (task fl5; docs/spec/Durability/06-old-workspaces.md). internal/oldspace says which may go
// and removes them; this file says when:
//
//   - A start marks its new workspace before anything is in it, and makes LAST name it once
//     it can serve from it.
//   - Then, beside the commands, the older ones go.
//   - Before a start that has no room for its workspace, what a removal that was cut left, and
//     the unfinished workspaces of starts that were killed. The one that LAST names stays.
//   - A start that fails, and a volume that stops serving for a failure of its own, take the
//     marker of their workspace back: it stays as evidence.
//
// Nothing here is needed to serve. What fails is said in the log, and the workspaces stay.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/vfs"
)

// oldSpaceFS is a test's way between the removal and the disk.
var oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }

// freedPeriod and freedWait are how a start waits for the space of what it removed: ZFS gives
// it back some seconds later, and under a snapshot never.
var (
	freedPeriod = 200 * time.Millisecond
	freedWait   = 20 * time.Second
)

type oldWorkspaces struct {
	c      Config
	fc     fsservice.Config // for the look at the journal
	root   *vfs.OS
	fs     oldspace.FS
	serves string // the workspace that LAST names since this start, "" until then

	begun  context.Context // the start's
	ctx    context.Context // ends with the removal
	cancel context.CancelFunc
	work   sync.WaitGroup // the removal beside the commands, and unmark

	mu     sync.Mutex
	mine   string // the workspace that this start marked, "" for none or when it is evidence
	closed bool

	removed atomic.Uint64
	kept    atomic.Pointer[uint64] // nil until all have been looked at
}

// openOldWorkspaces is nil for all but nfs-serve without trim on a volume whose journal is
// whole and is replicated by nobody: there each start rebuilds from the journal.
func openOldWorkspaces(ctx context.Context, c Config, fc fsservice.Config, s keptStart) (*oldWorkspaces, error) {
	if !fc.DiskReserve || c.layout != nil || c.AllOrigin || s.reuse {
		return nil, nil
	}
	root, err := vfs.NewOS(ctx, workspacesDir(c))
	if err != nil {
		return nil, err
	}
	o := &oldWorkspaces{c: c, fc: fc, root: root, fs: oldSpaceFS(root), begun: ctx}
	o.ctx, o.cancel = context.WithCancel(context.Background())
	return o, nil
}

// mark marks the new workspace id.
func (o *oldWorkspaces) mark(ctx context.Context, id string) error {
	if o == nil {
		return nil
	}
	if err := oldspace.Mark(ctx, o.fs, o.c.VolumeID, id); err != nil {
		return fmt.Errorf("mark the new workspace: %w", err)
	}
	o.mu.Lock()
	o.mine = id
	o.mu.Unlock()
	return nil
}

// watch lets the service say when it has proven the workspace id, and when it fails.
func (o *oldWorkspaces) watch(fc *fsservice.Config, id string) {
	if o == nil {
		return
	}
	ready, blocking := fc.WorkspaceReady, fc.Blocking
	fc.WorkspaceReady = func(ctx context.Context) error {
		if ready != nil { // this one removes REUSE of an earlier start with trim
			if err := ready(ctx); err != nil {
				return err
			}
		}
		if err := oldspace.Proven(ctx, o.fs, o.c.VolumeID, id); err != nil {
			slog.Default().Warn("the workspaces of earlier starts stay: LAST cannot name the present one", "volume", o.c.VolumeID, "error", err)
			return nil
		}
		o.serves = id
		return nil
	}
	fc.Blocking = func(reason string) {
		if blocking != nil {
			blocking(reason)
		}
		// These three say that somebody stops the volume, and nothing of its workspace.
		if !slices.Contains([]string{"service-closed", "watchdog", "nfs-domain-not-closed"}, reason) {
			o.failed()
		}
	}
}

// failed ends the removal and keeps this start's workspace for good. It does not wait for
// the disk.
func (o *oldWorkspaces) failed() {
	if o == nil {
		return
	}
	o.cancel()
	o.mu.Lock()
	defer o.mu.Unlock()
	id := o.mine
	if id == "" || o.closed {
		return
	}
	o.mine = ""
	o.work.Go(func() {
		if err := oldspace.Unmark(context.Background(), o.fs, id); err != nil {
			slog.Default().Error("the workspace of a failure keeps its marker, so a later start may remove it: copy it now", "volume", o.c.VolumeID, "workspace", id, "error", err)
		}
	})
}

// close ends the removal and waits for it. cause is why a start failed. One that was only
// told to stop is no failure: its workspace may go like that of a start that was killed.
func (o *oldWorkspaces) close(cause error) error {
	if o == nil {
		return nil
	}
	if cause != nil && (o.begun.Err() == nil || !errors.Is(cause, o.begun.Err())) {
		o.failed()
	}
	o.cancel()
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
	o.work.Wait()
	return o.root.Close()
}

// start removes, beside the commands, what is older than the workspace in use.
func (o *oldWorkspaces) start() {
	if o == nil || o.serves == "" {
		return
	}
	o.work.Go(func() {
		if err := o.sweep(o.ctx, rest); err != nil && o.ctx.Err() == nil {
			slog.Default().Warn("workspaces of earlier starts stay", "volume", o.c.VolumeID, "error", err)
		}
	})
}

// rest leaves the disk to the commands for at least as long as the removal had it.
func rest(ctx context.Context, took time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(max(took, 5*time.Millisecond)):
		return nil
	}
}

// sweep removes all that may go. The journal must be whole: with its beginning dropped no
// workspace can be rebuilt.
func (o *oldWorkspaces) sweep(ctx context.Context, pause oldspace.Pause) error {
	first, err := firstRetained(ctx, sourcePath(o.c), o.fc.Stream, o.fc.Segment.Recovery.Limits)
	if err != nil {
		return err
	}
	if first != 1 {
		return fmt.Errorf("the journal begins at frame %d", first)
	}
	old, kept, err := oldspace.List(ctx, o.fs, o.c.VolumeID, o.serves)
	if err != nil {
		return err
	}
	for _, k := range kept {
		slog.Default().Info("a workspace of an earlier start stays", "volume", o.c.VolumeID, "workspace", k.Name, "reason", k.Why)
	}
	stay := uint64(len(kept))
	for _, id := range old {
		if !o.c.RemoveOldWorkspaces {
			stay++
			slog.Default().Info("a workspace of an earlier start would go with remove_old_workspaces", "volume", o.c.VolumeID, "workspace", id)
			continue
		}
		gone, err := oldspace.Remove(ctx, o.fs, o.c.VolumeID, id, pause)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			stay++
			slog.Default().Warn("a workspace of an earlier start stays, or a part of it", "volume", o.c.VolumeID, "workspace", id, "error", err)
			continue
		}
		o.removed.Add(1)
		slog.Default().Info("removed a workspace of an earlier start", "volume", o.c.VolumeID, "workspace", id, "files", gone.Files, "bytes", gone.Bytes)
	}
	o.kept.Store(&stay)
	return nil
}

// counts is for nfs-status: how many workspaces this daemon removed and how many stay beside
// its own. Both are nil while that is not known.
func (o *oldWorkspaces) counts() (removed, kept *uint64) {
	if o == nil {
		return nil, nil
	}
	if kept = o.kept.Load(); kept == nil {
		return nil, nil
	}
	n := o.removed.Load()
	return &n, kept
}

// removals counts them for whoever added up what the workspaces take.
func (o *oldWorkspaces) removals() uint64 {
	if o == nil {
		return 0
	}
	return o.removed.Load()
}

// startRoom is checkStartRoom, and for want of space removes what may go first. The person's
// flag comes last: it is for a start that has nothing left to remove.
func startRoom(ctx context.Context, c Config, fc fsservice.Config, o *oldWorkspaces) error {
	ask := c
	ask.tightStart = false
	err := checkStartRoom(ctx, ask, fc)
	if o != nil && errors.Is(err, errStartRoom) {
		err = o.makeRoom(ctx, err, func() error { return checkStartRoom(ctx, ask, fc) })
	}
	if c.tightStart && errors.Is(err, errStartRoom) {
		return checkStartRoom(ctx, c, fc)
	}
	return err
}

// makeRoom removes what may go before a start that was refused, and asks again until the
// space is there.
func (o *oldWorkspaces) makeRoom(ctx context.Context, refused error, again func() error) error {
	none := func(context.Context, time.Duration) error { return nil }
	if err := o.sweep(ctx, none); err != nil {
		slog.Default().Warn("workspaces of earlier starts stay, though the start has no room", "volume", o.c.VolumeID, "error", err)
	}
	if o.removed.Load() == 0 {
		return errors.Join(refused, ctx.Err())
	}
	for end := time.Now().Add(freedWait); ; {
		err := again()
		if !errors.Is(err, errStartRoom) {
			return err
		}
		if time.Now().After(end) {
			return fmt.Errorf("%w. Before that, %d workspaces of earlier starts were removed, and nothing else; their space can come back later, and not while a snapshot holds them", err, o.removed.Load())
		}
		if err := rest(ctx, freedPeriod); err != nil {
			return err
		}
	}
}
