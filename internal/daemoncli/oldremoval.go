package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// rest leaves the disk to the commands for at least as long as the removal had it.
func rest(ctx context.Context, took time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(max(took, 5*time.Millisecond)):
		return nil
	}
}

func noRest(context.Context, time.Duration) error { return nil }

// readJournal reads the whole journal before the start makes anything, for only then it is
// known what an old workspace is still worth. A journal that does not read is a matter of the
// start itself; then nothing goes.
func (o *oldWorkspaces) readJournal(ctx context.Context) error {
	if o == nil || !o.c.RemoveOldWorkspaces {
		return nil
	}
	look, err := readSource(ctx, o.c, o.fc)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		slog.Default().Warn("the workspaces of earlier starts stay: the journal does not read to its end", "volume", o.c.VolumeID, "error", err)
		return nil
	}
	o.journal = &look
	return nil
}

func readSource(ctx context.Context, c Config, fc fsservice.Config) (look fsservice.JournalLook, err error) {
	source, err := vfs.NewOS(ctx, sourcePath(c))
	if err != nil {
		return look, err
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	fc.Source = source
	return fsservice.ReadJournal(ctx, fc)
}

// plan asks what may go. The journal must have its beginning: without it no workspace can be
// rebuilt. What stays is said in the log, and so is what would go without the key.
func (o *oldWorkspaces) plan(ctx context.Context) (p oldspace.Plan, err error) {
	first, err := firstRetained(ctx, sourcePath(o.c), o.fc.Stream, o.fc.Segment.Recovery.Limits)
	if err != nil {
		return p, err
	}
	if first != 1 {
		return p, fmt.Errorf("the journal begins at frame %d", first)
	}
	if p, err = oldspace.List(ctx, o.fs, o.c.VolumeID, o.serves); err != nil {
		return p, err
	}
	for _, k := range p.Kept {
		slog.Default().Info("a workspace of an earlier start stays", "volume", o.c.VolumeID, "workspace", k.Name, "reason", k.Why)
	}
	if o.c.RemoveOldWorkspaces {
		if o.journal == nil {
			return oldspace.Plan{}, errors.New("the journal was not read to its end")
		}
		return p, nil
	}
	for _, w := range p.Free {
		slog.Default().Info("a workspace of an earlier start would go with remove_old_workspaces", "volume", o.c.VolumeID, "workspace", w.ID)
		p.Kept = append(p.Kept, oldspace.Kept{Name: w.ID})
	}
	for _, w := range p.Killed {
		slog.Default().Info("a workspace that did not stop cleanly would go with remove_old_workspaces, as the start has no room", "volume", o.c.VolumeID, "workspace", w.ID)
	}
	return oldspace.Plan{Kept: p.Kept}, nil
}

// sweep removes, beside the commands, all that is free.
func (o *oldWorkspaces) sweep(ctx context.Context, pause oldspace.Pause) error {
	p, err := o.plan(ctx)
	if err != nil {
		return err
	}
	stay, err := o.remove(ctx, p.Free, pause)
	if err != nil {
		return err
	}
	stay += uint64(len(p.Kept) + len(p.Killed))
	o.kept.Store(&stay)
	return nil
}

// remove removes these workspaces, but for each that knows more than the journal, and says how
// many stay. An error means that ctx ended it.
func (o *oldWorkspaces) remove(ctx context.Context, old []oldspace.Workspace, pause oldspace.Pause) (stay uint64, err error) {
	for _, w := range old {
		if err := o.compare(ctx, w); err != nil {
			stay++
			if ctx.Err() != nil {
				return stay, ctx.Err()
			}
			o.sayAhead(w.ID, err)
			continue
		}
		gone, err := oldspace.Remove(ctx, o.fs, o.c.VolumeID, w.ID, pause)
		if ctx.Err() != nil {
			return stay, ctx.Err()
		}
		if err != nil {
			stay++
			slog.Default().Warn("a workspace of an earlier start stays, or a part of it", "volume", o.c.VolumeID, "workspace", w.ID, "error", err)
			continue
		}
		o.removed.Add(1)
		slog.Default().Info("removed a workspace of an earlier start", "volume", o.c.VolumeID, "workspace", w.ID, "marker", w.State, "files", gone.Files, "bytes", gone.Bytes)
	}
	return stay, nil
}

// errAhead says that a workspace knows what the journal does not have.
var errAhead = errors.New("the journal does not have all that this workspace knows")

func (o *oldWorkspaces) sayAhead(id string, err error) {
	if errors.Is(err, errAhead) {
		slog.Default().Error("the journal has lost its end: a workspace of an earlier start knows more, and may have the only copy of acknowledged files. It stays; copy it out of the volume before anything else", "volume", o.c.VolumeID, "workspace", id, "error", err)
		return
	}
	slog.Default().Error("a workspace of an earlier start stays: it cannot be compared with the journal", "volume", o.c.VolumeID, "workspace", id, "error", err)
}

// compare returns nil if the journal has all that the workspace is known to know: the last
// operation that its index has committed, and with it all before, and every object that has a
// directory, committed or not. It does not see a write to an older file that came after the
// last commit of a daemon that was killed. The journal is the one that the start read, and
// every old workspace is older.
func (o *oldWorkspaces) compare(ctx context.Context, w oldspace.Workspace) (err error) {
	if w.State == oldspace.Removing { // compared before its removal began
		return nil
	}
	data, err := o.dataOf(ctx, w.ID)
	if errors.Is(err, fs.ErrNotExist) && w.State == oldspace.Starting {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, data.Close()) }()
	if err := storage.Allocations(ctx, data, func(id fsapi.UUID) error {
		if !o.journal.HasObject(id) {
			return fmt.Errorf("%w: object %s", errAhead, id)
		}
		return nil
	}); err != nil {
		return err
	}
	id, some, err := storage.LastOperation(ctx, data)
	switch {
	case errors.Is(err, storage.ErrNoIndex) && w.State == oldspace.Starting:
		return nil // it was killed while it built the index from the journal, and served nobody
	case err != nil:
		return fmt.Errorf("its index: %w", err)
	case some && !o.journal.HasOperation(id):
		return fmt.Errorf("%w: operation %s", errAhead, id)
	}
	return nil
}

// startRoom is checkStartRoom, and for want of space removes what may go first. The person's
// flag comes last: it is for a start that has nothing left to remove.
func startRoom(ctx context.Context, c Config, fc fsservice.Config, o *oldWorkspaces) error {
	if err := o.readJournal(ctx); err != nil {
		return err
	}
	ask := c
	ask.tightStart = false
	err := checkStartRoom(ctx, ask, fc)
	if o != nil && errors.Is(err, errStartRoom) {
		err = o.makeRoom(ctx, err)
	}
	if c.tightStart && errors.Is(err, errStartRoom) {
		return checkStartRoom(ctx, c, fc)
	}
	return err
}

// makeRoom removes what may go before a start that was refused, and waits until the space is
// there: first what is free, and only when that did not help in a fifth of the time what did not
// stop cleanly. It waits also when nothing went. The space of what the daemon before removed
// can still be on its way, and so can that of a start that was killed while it waited.
func (o *oldWorkspaces) makeRoom(ctx context.Context, refused error) error {
	begin := time.Now()
	limited, cancel := context.WithDeadline(ctx, begin.Add(freedWait))
	defer cancel()
	p, err := o.plan(limited)
	if err != nil {
		slog.Default().Warn("workspaces of earlier starts stay, though the start has no room", "volume", o.c.VolumeID, "error", err)
	}
	if o.journal == nil {
		return errors.Join(refused, ctx.Err())
	}
	until := begin.Add(freedWait)
	if len(p.Killed) > 0 {
		until = begin.Add(freedWait / 5)
	}
	room := false
	for _, old := range [][]oldspace.Workspace{p.Free, p.Killed} {
		// It ends early only with the time, or because the daemon is told to stop.
		_, _ = o.remove(limited, old, noRest)
		if room, err = o.waitRoom(ctx, until); err != nil || room {
			return err
		}
		until = begin.Add(freedWait)
	}
	return fmt.Errorf("%w. With remove_old_workspaces %d workspaces of earlier starts were removed before that, and nothing else, and the start waited %v for space. It can still come: start again in a minute. It does not come while a snapshot holds what was removed, or while the workspaces that stay need it, which the log names", refused, o.removed.Load(), time.Since(begin).Round(time.Second))
}

// waitRoom asks until the time is over whether there is room for the start.
func (o *oldWorkspaces) waitRoom(ctx context.Context, until time.Time) (bool, error) {
	for {
		free, err := freeForStart(ctx, o.c)
		if err != nil || free >= uint64(o.journal.StartDisk) {
			return err == nil, err
		}
		if !time.Now().Before(until) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(freedPeriod):
		}
	}
}
