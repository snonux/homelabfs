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
	stay, _, err := o.remove(ctx, p.Free, pause)
	if err != nil {
		return err
	}
	stay += uint64(len(p.Kept) + len(p.Killed))
	o.kept.Store(&stay)
	return nil
}

// remove removes these workspaces, but for each that knows more than the journal, and says how
// many stay and how many bytes their files had. An error means that ctx ended it, and is errCut
// if that left a workspace of which a part is gone.
func (o *oldWorkspaces) remove(ctx context.Context, old []oldspace.Workspace, pause oldspace.Pause) (stay, bytes uint64, err error) {
	for _, w := range old {
		begun := w.State == oldspace.Removing
		if err := o.compare(ctx, w); err != nil {
			stay++
			if ctx.Err() != nil {
				return stay, bytes, cutBy(ctx, begun)
			}
			o.sayAhead(w.ID, err)
			continue
		}
		gone, err := oldspace.Remove(ctx, o.fs, o.c.VolumeID, w.ID, pause)
		bytes += gone.Bytes
		if err != nil && ctx.Err() != nil {
			return stay, bytes, cutBy(ctx, begun || gone.Begun)
		}
		if err != nil {
			stay++
			slog.Default().Warn("a workspace of an earlier start stays, or a part of it", "volume", o.c.VolumeID, "workspace", w.ID, "error", err)
			continue
		}
		o.removed.Add(1)
		slog.Default().Info("removed a workspace of an earlier start", "volume", o.c.VolumeID, "workspace", w.ID, "marker", w.State, "files", gone.Files, "bytes", gone.Bytes)
	}
	return stay, bytes, nil
}

// errCut says that a removal had begun and did not end. Its workspace is free for the next start as
// long as it has its marker, which goes last; an empty directory without one stays, or nothing is left.
var errCut = errors.New("a removal that had begun was cut")

// saysCut is true at each place where the time can end a removal that had begun.
const saysCut = "The time ended a removal that had begun. The next start goes on with what still has its marker; an empty directory without one stays."

// cutBy is the error of ctx, which ended a removal that had begun or did not let one begin.
func cutBy(ctx context.Context, begun bool) error {
	if begun {
		return errors.Join(errCut, ctx.Err())
	}
	return ctx.Err()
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
// last commit of a daemon that was killed: up to a minute of writes, of any size. The journal is the one that the start read, and
// every old workspace is older.
//
// A removal that goes on asks again, of what is left: the journal can have lost its end since.
func (o *oldWorkspaces) compare(ctx context.Context, w oldspace.Workspace) (err error) {
	// A start that was killed early has not made all, and of one whose removal began a part is gone.
	begun := w.State == oldspace.Removing
	partial := begun || w.State == oldspace.Starting
	data, err := o.dataOf(ctx, w.ID)
	if errors.Is(err, fs.ErrNotExist) && partial {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		if err = errors.Join(err, data.Close()); err != nil && begun {
			err = fmt.Errorf("its removal had begun, so a part of it is gone already: %w", err)
		}
	}()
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
	case errors.Is(err, storage.ErrNoIndex) && partial:
		return nil // it was killed while it built the index from the journal, or the index went already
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
	need := needOnce(o)
	err := checkStartRoom(ctx, ask, fc, need)
	if o != nil && errors.Is(err, errStartRoom) {
		err = o.makeRoom(ctx, err)
	}
	if c.tightStart && errors.Is(err, errStartRoom) {
		return checkStartRoom(ctx, c, fc, need)
	}
	return err
}

// makeRoom removes what may go before a start that was refused, and waits until the space is
// there. It waits also when nothing went. The space of what the daemon before removed can still
// be on its way, and so can that of a start that was killed while it waited.
//
// First goes what is free. What did not stop cleanly is evidence: it goes only when seven tenths
// of the time are over, in which late space has come, and not at all in this start when the files
// that went have what is missing. Then their space comes later, or a snapshot holds it, and the
// next start, which finds nothing free any more, decides again.
//
// The evidence so has three tenths of the time to go, 3 s. On a slow disk, or on a dataset near
// its quota, that can be too little: the time cuts the removal, the start is refused and says
// so, and the next start, for which a workspace whose removal began is free, goes on with it
// first and with all its time. Each start so removes more, and none waits longer than freedWait.
func (o *oldWorkspaces) makeRoom(ctx context.Context, refused error) error {
	begin := roomNow()
	end := begin.Add(freedWait)
	limited, cancel := roomLimit(ctx, end)
	defer cancel()
	p, err := o.plan(limited)
	if err != nil {
		slog.Default().Warn("workspaces of earlier starts stay, though the start has no room", "volume", o.c.VolumeID, "error", err)
	}
	if o.journal == nil {
		return errors.Join(refused, ctx.Err())
	}
	before, err := freeForStart(ctx, o.c)
	if err != nil {
		return err
	}
	// remove ends early only with the time, or because the daemon is told to stop.
	_, gone, cut := o.remove(limited, p.Free, noRest)
	until := end
	if enough := before+gone >= uint64(o.journal.StartDisk); len(p.Killed) > 0 && !enough {
		until = begin.Add(freedWait * 7 / 10)
	}
	room, err := o.waitRoom(ctx, until)
	if err == nil && !room && until.Before(end) {
		_, _, late := o.remove(limited, p.Killed, noRest)
		cut = errors.Join(cut, late)
		room, err = o.waitRoom(ctx, end)
	}
	if err != nil || room {
		return err
	}
	goesOn := ""
	if errors.Is(cut, errCut) && ctx.Err() == nil {
		goesOn = " " + saysCut
	}
	return fmt.Errorf("%w. With remove_old_workspaces %d workspaces of earlier starts were removed before that, and nothing else, and the start waited %v for space.%s It can still come: start again in a minute. It does not come while a snapshot holds what was removed, or while the workspaces that stay need it, which the log names", refused, o.removed.Load(), roomNow().Sub(begin).Round(time.Second), goesOn)
}

// waitRoom asks until the time is over whether there is room for the start.
func (o *oldWorkspaces) waitRoom(ctx context.Context, until time.Time) (bool, error) {
	for {
		free, err := freeForStart(ctx, o.c)
		if err != nil || free >= uint64(o.journal.StartDisk) {
			return err == nil, err
		}
		if !roomNow().Before(until) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(freedPeriod):
		}
	}
}
