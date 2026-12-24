package normalnode

// The limit of the archive (docs/spec/Checkpoints-W3-daemon-wiring.md, "The archive and its
// limit"). Archive and journals share a file system. The archive stops before it takes the
// room that the journals need, and nothing in it is dropped to make room.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The free space that checkpoints and the archive leave (archiveLimit): a tenth of the file
// system, but never less than four of the largest checkpoints that this node can write, and
// never more than 16 GiB unless four of those are more.
//
// A tenth is room for the journals to grow while somebody sees to the disk. Four checkpoints,
// since a small file system has no tenth worth the name: one, because its own bytes are not
// asked for and may go below the limit; one for the frames of the mutations that a full view
// still took meanwhile; and half of the limit stays for the write floor, which is not built.
// 16 GiB, because past that a larger disk needs no more of it: a tenth of 10 TiB would stop
// checkpoints with 1 TiB free.
const (
	archiveFreeShare       = 10
	archiveFreeCheckpoints = 4
	archiveFreeMost        = 16 << 30
)

// ErrArchiveFull says that a checkpoint would leave less free space than the archive must.
var ErrArchiveFull = errors.New("normalnode: the archive is full")

// SpaceSource asks the file system that holds the journals and the archive for its space.
type SpaceSource func(context.Context) (vfs.Space, error)

// archiveLimit is what must stay free of s on a node whose largest checkpoint takes largest.
func archiveLimit(s vfs.Space, largest uint64) uint64 {
	return max(min(s.Total/archiveFreeShare, archiveFreeMost), archiveFreeCheckpoints*largest)
}

// checkpointBytes is the most that one checkpoint takes on disk under l, without the archive
// of the frames: the files with their catalog; the claims of a full view, as JSON; for each
// entry of the permanent ledger an ID, an object and the name of a claim artifact that has
// only this one slot; and what else the state has, as the view counts it. TestCheckpointBytes
// holds a real one against it.
func checkpointBytes(l logicalview.Limits) uint64 {
	l = l.WithDefaults()
	return uint64(l.MaxSnapshotBytes) + 2*uint64(l.MaxClaimBytes)*uint64(l.Claims+1) + checkpointLedgerBytes*uint64(l.Ledger) +
		1024*uint64(l.Identities) + 256*uint64(l.Handles) + 512*uint64(l.Dependencies)
}

// checkpointLedgerBytes: 17 for an ID, 48 for an object and 120 for a claim artifact's name.
const checkpointLedgerBytes = 17 + 48 + 120

// largestCheckpoint is checkpointBytes of this node's view.
func (r *Replication) largestCheckpoint() uint64 {
	if r.roles == nil {
		return checkpointBytes(logicalview.Limits{})
	}
	return checkpointBytes(r.roles.cfg.Limits)
}

// archiveRoom refuses to archive need more bytes when less than the limit would stay free. It
// also refuses when the free space is unknown.
func archiveRoom(ctx context.Context, ask SpaceSource, largest, need uint64) error {
	s, err := ask(ctx)
	if err != nil {
		return fmt.Errorf("normalnode: no archive, since the free space is unknown: %w", err)
	}
	limit := archiveLimit(s, largest)
	if s.Total <= limit {
		return fmt.Errorf("%w: the file system has %d bytes in all and %d must stay free, so there is no room for any checkpoint: it takes a larger one or, on ZFS, room that others in the pool give back", ErrArchiveFull, s.Total, limit)
	}
	if s.Free < limit || s.Free-limit < need {
		return fmt.Errorf("%w: %d bytes of %d are free, %d are to be archived and %d must stay free", ErrArchiveFull, s.Free, s.Total, need, limit)
	}
	return nil
}

// askRoom is archiveRoom for this producer, and the admin socket hears of a refusal.
func (p *checkpointer) askRoom(ctx context.Context, need uint64) error {
	err := archiveRoom(ctx, p.o.Space, p.r.largestCheckpoint(), need)
	p.noteRoom(ctx, err)
	return err
}

// noteRoom keeps the answer to the last question for room, unless the pass was stopped.
func (p *checkpointer) noteRoom(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	var refused *roomRefusal
	if err != nil {
		_, _, generation, _ := p.r.installedAt()
		refused = &roomRefusal{generation, err}
	}
	p.r.roomRefused.Store(refused)
}

// roomRefusal is a checkpoint that was refused for want of room under one install.
type roomRefusal struct {
	generation uint64
	err        error
}

// roomForAll asks for room for all that e has to archive. Before it refuses it looks for what an
// attempt before a restart left on the disk: that needs no room.
func (e *checkpointEvidence) roomForAll(ctx context.Context) error {
	need, err := e.toArchive()
	if err != nil {
		return err
	}
	full := archiveRoom(ctx, e.p.o.Space, e.p.r.largestCheckpoint(), need)
	if need > 0 && errors.Is(full, ErrArchiveFull) {
		for _, s := range e.streams() {
			if err := e.store.FindArchived(ctx, s.Stream, s.Source); err != nil {
				return fmt.Errorf("normalnode: archive of origin %s: %w", s.Stream.Origin, err)
			}
		}
		if need, err = e.toArchive(); err != nil {
			return err
		}
		full = archiveRoom(ctx, e.p.o.Space, e.p.r.largestCheckpoint(), need)
	}
	e.p.noteRoom(ctx, full)
	return full
}

func (e *checkpointEvidence) toArchive() (need uint64, err error) {
	for _, s := range e.streams() {
		n, err := e.store.ToArchive(s.Stream, s.Source)
		if err != nil {
			return 0, err
		}
		need += n
	}
	return need, nil
}

// adminArchive is asked, the last answer of the disk, with what the producer of this node heard
// since: a capture can need more room than there is above the limit. nil stays nil.
func (r *Replication) adminArchive(asked *admin.ArchiveRoom) *admin.ArchiveRoom {
	refused := r.roomRefused.Load()
	if asked == nil || refused == nil {
		return asked
	}
	if a, _, generation, ok := r.installedAt(); !ok || a.Sequencer != r.local || generation != refused.generation {
		return asked // another authority's captures
	}
	out := *asked
	out.Refused = cutText(refused.err.Error())
	if out.State == "OK" {
		out.State = "UNKNOWN"
		if errors.Is(refused.err, ErrArchiveFull) {
			out.State = "FULL"
		}
	}
	return &out
}

// adminArchiveRoom is what the admin socket says of an answer of ask at now.
func adminArchiveRoom(ctx context.Context, ask SpaceSource, largest uint64, now time.Time) *admin.ArchiveRoom {
	out := &admin.ArchiveRoom{State: "UNKNOWN", Asked: now.UTC().Format(time.RFC3339)}
	s, err := ask(ctx)
	if err != nil {
		out.Error = cutText(err.Error())
		return out
	}
	out.Free, out.Total, out.Limit, out.State = s.Free, s.Total, archiveLimit(s, largest), "OK"
	switch {
	case s.Total <= out.Limit:
		out.State = "TOO_SMALL"
	case s.Free < out.Limit:
		out.State = "FULL"
	}
	return out
}
