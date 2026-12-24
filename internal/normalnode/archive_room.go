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
	"git.buetow.org/homelabfs/internal/vfs"
)

// The free space that an archive leaves: a tenth of the file system, at least 4 GiB.
const (
	archiveFreeShare = 10
	archiveFreeLeast = 4 << 30
)

// ErrArchiveFull says that a checkpoint would leave less free space than the archive must.
var ErrArchiveFull = errors.New("normalnode: the archive is full")

// SpaceSource asks the file system that holds the journals and the archive for its space.
type SpaceSource func(context.Context) (vfs.Space, error)

func archiveLimit(s vfs.Space) uint64 { return max(s.Total/archiveFreeShare, archiveFreeLeast) }

// archiveRoom refuses to archive need more bytes when less than the limit would stay free. It
// also refuses when the free space is unknown.
func archiveRoom(ctx context.Context, ask SpaceSource, need uint64) error {
	s, err := ask(ctx)
	if err != nil {
		return fmt.Errorf("normalnode: no archive, since the free space is unknown: %w", err)
	}
	if limit := archiveLimit(s); s.Free < limit || s.Free-limit < need {
		return fmt.Errorf("%w: %d bytes of %d are free, %d are to be archived and %d must stay free", ErrArchiveFull, s.Free, s.Total, need, limit)
	}
	return nil
}

// askRoom is archiveRoom for this producer, and the admin socket hears of a refusal.
func (p *checkpointer) askRoom(ctx context.Context, need uint64) error {
	err := archiveRoom(ctx, p.o.Space, need)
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
	full := archiveRoom(ctx, e.p.o.Space, need)
	if need > 0 && errors.Is(full, ErrArchiveFull) {
		for _, s := range e.streams() {
			if err := e.store.FindArchived(ctx, s.Stream, s.Source); err != nil {
				return fmt.Errorf("normalnode: archive of origin %s: %w", s.Stream.Origin, err)
			}
		}
		if need, err = e.toArchive(); err != nil {
			return err
		}
		full = archiveRoom(ctx, e.p.o.Space, need)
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
func adminArchiveRoom(ctx context.Context, ask SpaceSource, now time.Time) *admin.ArchiveRoom {
	out := &admin.ArchiveRoom{State: "UNKNOWN", Asked: now.UTC().Format(time.RFC3339)}
	s, err := ask(ctx)
	if err != nil {
		out.Error = cutText(err.Error())
		return out
	}
	out.Free, out.Total, out.Limit, out.State = s.Free, s.Total, archiveLimit(s), "OK"
	if s.Free < out.Limit {
		out.State = "FULL"
	}
	return out
}
