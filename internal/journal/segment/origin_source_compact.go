package segment

import (
	"context"
	"errors"
	"io/fs"
)

// CompactAnchors unlinks every anchor below an authoritative RELEASE anchor
// once nothing else is left below it, and returns how many (task ib5). Such an
// anchor explains no file any more: it justified the gap of an earlier
// release, and the authoritative one justifies all of it. The opener accepts
// any set of them, so a crash at any point leaves a stream that opens.
//
// While a lower instance or a remnant is left, all stay. Below a RESYNC anchor
// they stay too: a copy whose install is not published yet derives its
// position before the install from them (receiver, "Receiver base").
//
// The source stays usable whatever happens. Until the unlinks are durable the
// anchors still count against the bound, since a crash can bring them back;
// a later call makes them durable. The caller is the only one to change the
// stream's files, as for a trim.
func (s *OriginSource) CompactAnchors(ctx context.Context) (n int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return 0, s.err
	}
	if len(s.anchors)+s.ghosts <= 1 || len(s.lower) > 0 || s.partial || s.anchors[len(s.anchors)-1].Basis != AnchorRelease {
		return 0, nil
	}
	dir := OriginDirectory(s.stream)
	for len(s.anchors) > 1 && err == nil {
		err = s.backend.Unlink(ctx, dir+"/"+OriginAnchorName(s.anchors[0].Index))
		if errors.Is(err, fs.ErrNotExist) {
			err = nil // an earlier attempt did it and failed all the same
		}
		if err == nil {
			s.anchors = s.anchors[1:]
			s.ghosts++
			n++
		}
	}
	if serr := s.backend.SyncDir(context.WithoutCancel(ctx), dir); serr != nil {
		return n, errors.Join(err, serr)
	}
	s.ghosts = 0
	return n, err
}

// anchorsFull needs s.mu.
func (s *OriginSource) anchorsFull() bool { return len(s.anchors)+s.ghosts >= s.maxAnchors }
