package daemoncli

// The marks of the workspaces of nfs-serve without trim, and the removal of those that earlier
// starts left behind (task fl5; docs/spec/Durability/06-old-workspaces.md). internal/oldspace
// says which may go and removes them; this file and oldremoval.go say when:
//
//   - A start marks its new workspace before anything is in it, syncs its index once it can
//     serve from it, makes LAST name it, and marks that it serves. A clean stop marks that too.
//   - A start that fails, and a volume that stops serving for a failure of its own, take the
//     marker of their workspace back: it stays as evidence.
//   - With the key remove_old_workspaces the older ones go: beside the commands those that are
//     free, and before a start that has no room also what did not stop cleanly. The one that
//     LAST names stays then. Without the key the log says what would go.
//
// Nothing here is needed to serve. What fails is said in the log, and the workspaces stay: one
// whose marker cannot be made or changed loses it, and without a marker nothing goes.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// oldSpaceFS is a test's way between the removal and the disk.
var oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }

// freedPeriod and freedWait are how a start without room waits for the space of what was
// removed: ZFS gives it back some seconds later, and under a snapshot never. The removal is in
// freedWait, which leaves 5 s of the 15 that tools/lab/nfs7-serve.sh gives a start.
var (
	freedPeriod = 200 * time.Millisecond
	freedWait   = 10 * time.Second
	// roomNow is the clock of that wait, and a test's way to let it pass without a sleep. The
	// removal itself ends with freedWait of real time.
	roomNow = time.Now
	// roomLimit ends the removal with that time; a test ends it at a step of the removal instead.
	roomLimit = context.WithDeadline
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

	// journal is what the start read in the whole journal before it made anything; nil without
	// the key, and when the journal does not read. Without it nothing goes.
	journal *fsservice.JournalLook

	mu     sync.Mutex
	mine   string // the workspace that this start marked, "" for none or when it is evidence
	served bool   // mine did
	bare   bool   // the disk refused a change of its marker, so it must have none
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

// mark marks the new workspace id. If the disk refuses that, the start goes on without a marker.
func (o *oldWorkspaces) mark(ctx context.Context, id string) error {
	if o == nil {
		return nil
	}
	err := oldspace.Mark(ctx, o.fs, o.c.VolumeID, id)
	o.mu.Lock()
	o.mine = id
	o.mu.Unlock()
	if err != nil {
		return o.withoutMarker(ctx, id, err)
	}
	return nil
}

// withoutMarker takes the marker of id away after the disk refused a change of it: one that says
// too little about a workspace that serves could cost it later, and so could an index that is not durable. No start is refused for that
// (second look at fl5, G1). The error is only that the start was told to stop.
func (o *oldWorkspaces) withoutMarker(ctx context.Context, id string, cause error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	o.mu.Lock()
	o.bare = true
	o.mu.Unlock()
	slog.Default().Warn("the workspace goes on without its marker, which the disk refused: it is never removed, unless a clean stop can mark it", "volume", o.c.VolumeID, "workspace", id, "error", cause)
	err := oldspace.Unmark(ctx, o.fs, id)
	if err == nil {
		return nil
	}
	slog.Default().Error("the marker cannot be taken away either, and says that the workspace never served; trying again", "volume", o.c.VolumeID, "workspace", id, "error", err)
	o.work.Go(func() {
		for {
			select {
			case <-o.ctx.Done(): // close and failed try it once more
				return
			case <-time.After(time.Second):
			}
			if oldspace.Unmark(o.ctx, o.fs, id) == nil {
				slog.Default().Info("the marker is taken away", "volume", o.c.VolumeID, "workspace", id)
				return
			}
		}
	})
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
		// Question 6 of a later removal asks the index what this workspace knows, and the replay
		// has synced nothing else that says it. So LAST and WORKSPACE only follow the index.
		synced := o.syncIndex(ctx, id)
		if synced == nil {
			o.point(ctx, id)
		}
		o.mu.Lock()
		o.served = true
		bare := o.bare
		o.mu.Unlock()
		if bare {
			return nil
		}
		if synced == nil {
			synced = oldspace.Serves(ctx, o.fs, id)
		}
		if synced != nil {
			return o.withoutMarker(ctx, id, synced)
		}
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

// point makes LAST name id, which has proven that it can serve.
func (o *oldWorkspaces) point(ctx context.Context, id string) {
	if err := oldspace.Proven(ctx, o.fs, o.c.VolumeID, id); err != nil {
		slog.Default().Warn("the workspaces of earlier starts stay: LAST cannot name the present one", "volume", o.c.VolumeID, "error", err)
		return
	}
	o.serves = id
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
// cleanly says that the service stopped without any failure, which alone frees a workspace
// that served.
func (o *oldWorkspaces) close(cause error, cleanly bool) error {
	if o == nil {
		return nil
	}
	if cause != nil && (o.begun.Err() == nil || !errors.Is(cause, o.begun.Err())) {
		o.failed()
	}
	o.cancel()
	o.mu.Lock()
	o.closed = true
	id := o.mine
	cleanly = cleanly && cause == nil && id != "" && o.served
	bare := o.bare && id != ""
	o.mu.Unlock()
	o.work.Wait()
	if bare {
		if err := oldspace.Unmark(context.Background(), o.fs, id); err != nil {
			slog.Default().Error("the marker of the workspace says that it never served, and cannot be taken away", "volume", o.c.VolumeID, "workspace", id, "error", err)
			cleanly = false
		}
	}
	if cleanly {
		if err := o.stopped(context.Background(), id, bare); err != nil {
			slog.Default().Warn("the clean stop of the workspace cannot be written down: it stays longer", "volume", o.c.VolumeID, "workspace", id, "error", err)
		}
	}
	return o.root.Close()
}

// stopped writes down that the workspace id is free. Its index is durable first, because the
// start that removes it asks the index what it knows. bare says that it has no marker.
func (o *oldWorkspaces) stopped(ctx context.Context, id string, bare bool) error {
	if err := o.syncIndex(ctx, id); err != nil {
		return err
	}
	if !bare {
		return oldspace.StoppedCleanly(ctx, o.fs, id)
	}
	if err := oldspace.MarkStopped(ctx, o.fs, o.c.VolumeID, id); err != nil {
		return err
	}
	return oldspace.Proven(ctx, o.fs, o.c.VolumeID, id) // LAST could not name it without a marker
}

func (o *oldWorkspaces) syncIndex(ctx context.Context, id string) error {
	data, err := o.dataOf(ctx, id)
	if err != nil {
		return err
	}
	if err := errors.Join(syncIndex(ctx, data), data.Close()); err != nil {
		return fmt.Errorf("sync of its index: %w", err)
	}
	return nil
}

// syncIndex is a seam for tests.
var syncIndex = storage.SyncIndex

func (o *oldWorkspaces) dataOf(ctx context.Context, id string) (*vfs.OS, error) {
	return vfs.NewOS(ctx, filepath.Join(workspacesDir(o.c), id, "data"))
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
