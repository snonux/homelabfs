package retention

import (
	"context"
	"errors"
	"io"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// ReleaseScan is what a read of an own stream found: its releases of one target stream. A trim needs
// them all, and a read of the whole journal takes long. A caller that holds a lock around Trim, for
// which the writers of that stream wait, scans before it takes the lock. Trim then reads only the
// frames that came since.
//
// The frames of a stream never change, so what the scan saw holds until a trim of the own stream
// unlinks it. Trim leaves out what is below the first frame that is retained by then.
type ReleaseScan struct {
	own    *segment.OriginSource
	target record.OriginStream
	cursor *segment.OriginCursor
	found  []foundRelease
}

// ScanReleases reads own up to its end, for a trim of target. It changes nothing.
func ScanReleases(ctx context.Context, own *segment.OriginSource, target record.OriginStream) (*ReleaseScan, error) {
	cursor, err := own.Cursor(ctx, nil)
	if err != nil {
		return nil, err
	}
	s := &ReleaseScan{own: own, target: target, cursor: cursor}
	return s, s.goOn(ctx)
}

// goOn reads what came since.
func (s *ReleaseScan) goOn(ctx context.Context) error {
	for {
		b, ref, err := s.cursor.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if ref.Kind != record.NormalSourceReleaseKind {
			continue // the cursor decoded it already, and a second time takes as long again
		}
		r, err := record.DecodeNormal(b)
		if err != nil {
			continue
		}
		p, isRel := r.Payload.(record.SourceRelease)
		if !isRel || p.Stream != s.target {
			continue
		}
		s.found = append(s.found, foundRelease{releaseFrame{ref: ref, last: p.Last, through: p.Through, index: p.Index, seal: p.Seal, reused: true}, p.Checkpoint})
	}
}

// releases returns the target stream's releases in Own's retained suffix, oldest first.
func (t *trim) releases(ctx context.Context) ([]foundRelease, error) {
	s, err := t.cfg.Scan, segment.ErrReleased
	if s != nil && s.own == t.cfg.Own && s.target == t.cfg.TargetStream {
		err = s.goOn(ctx)
	}
	if errors.Is(err, segment.ErrReleased) { // no scan of this trim, or one that ends below what is retained now
		s, err = ScanReleases(ctx, t.cfg.Own, t.cfg.TargetStream)
	}
	if err != nil {
		return nil, err
	}
	first, _, err := s.own.BoundsWithin(ctx)
	if err != nil {
		return nil, err
	}
	for len(s.found) > 0 && s.found[0].ref.Sequence < first {
		s.found = s.found[1:]
	}
	return s.found, nil
}
