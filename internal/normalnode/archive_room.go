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
