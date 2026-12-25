package segment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A cut last frame in a copy that lost frames (task 9d5, slice 6c5b, condition 4 of
// docs/design/Core-client-release.md, "Before 6e"). The copy confirmed that frame or a later
// one once, so what is cut off may be all that is left of a confirmed frame. It stays where it
// is until the origin has sent the very frame again.

var (
	// ErrCutConfirmed refuses to set a cut end aside because a confirmed frame lies at or
	// behind it, and for no other reason. For a cut frame OpenHeldCopy is the way on.
	ErrCutConfirmed = errors.New("a confirmed frame is cut off or missing")
	// ErrOtherFrame says that the bytes of a held frame are not the beginning of the frame
	// that came for its place. Nothing was changed.
	ErrOtherFrame = errors.New("the cut frame is not the beginning of this one")
)

// OpenHeldCopy opens a copy that OpenCutCopy refused with ErrCutConfirmed, up to its last
// whole frame, and leaves the cut frame behind it in place. The result reads and compares
// frames; it refuses each new one, since the cut frame has the next place. ReleaseHeldFrame
// ends that. A cut seal is refused: there is no frame that the origin could send for it.
func OpenHeldCopy(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits) (*OriginSource, record.TornTail, error) {
	seen, err := InspectOriginSource(ctx, backend, stream, limits)
	if err != nil {
		return nil, record.TornTail{}, err
	}
	if seen.Torn == nil {
		return nil, record.TornTail{}, fmt.Errorf("%w: no last frame of it is cut off", ErrTornRefused)
	}
	hidden := withoutFile{Backend: backend, dir: OriginDirectory(stream), name: originName(seen.Torn.Sequence)}
	s, err := OpenRollingOriginSource(ctx, hidden, stream, limits)
	return s, *seen.Torn, err
}

// ReleaseHeldFrame sets the cut frame torn aside, as OpenCutCopy does, because its origin sent
// frame, the whole one. It opens the copy anew, which takes frame next. The caller has checked
// that frame is the confirmed one if it knows that. A kill before the caller has appended it
// leaves a copy that ends before torn, with the bytes of torn among the evidence.
func ReleaseHeldFrame(ctx context.Context, backend Backend, limits OriginLimits, torn record.TornTail, frame []byte) (*OriginSource, *CutEnd, error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return nil, nil, err
	}
	if ref.Stream != torn.Stream || ref.Sequence != torn.Sequence {
		return nil, nil, fmt.Errorf("%w: it is another frame's", ErrOtherFrame)
	}
	s, err := ReleaseOriginTornTail(ctx, backend, torn.Stream, TornRelease{Limits: limits, Sealed: torn, Repeated: true,
		Authorize: func(ctx context.Context, torn record.TornTail) error {
			s, err := newOriginSource(backend, torn.Stream, limits)
			if err != nil {
				return err
			}
			data, err := s.readFile(ctx, originName(torn.Sequence), 0, record.MaxFrame)
			if err == nil && !bytes.HasPrefix(frame, data) {
				err = ErrOtherFrame
			}
			return err
		}})
	if err != nil {
		return nil, nil, err
	}
	return s, &CutEnd{TornTail: torn, Path: TornEvidencePath(torn)}, nil
}

// withoutFile is a backend in which the file name in dir is not there. Nothing can be made in
// its place either.
type withoutFile struct {
	Backend
	dir, name string
}

func (w withoutFile) absent(op, path string) error {
	if path == w.dir+"/"+w.name {
		return &fs.PathError{Op: op, Path: path, Err: fs.ErrNotExist}
	}
	return nil
}

func (w withoutFile) Open(ctx context.Context, path string, flag int, perm fs.FileMode) (vfs.File, error) {
	if err := w.absent("open", path); err != nil {
		if flag&os.O_CREATE != 0 {
			err = fmt.Errorf("%w: a cut frame has this place", ErrTornRefused)
		}
		return nil, err
	}
	return w.Backend.Open(ctx, path, flag, perm)
}

func (w withoutFile) Stat(ctx context.Context, path string) (vfs.Info, error) {
	if err := w.absent("stat", path); err != nil {
		return vfs.Info{}, err
	}
	return w.Backend.Stat(ctx, path)
}

func (w withoutFile) OpenDir(ctx context.Context, path string) (vfs.Dir, error) {
	d, err := w.Backend.OpenDir(ctx, path)
	if err != nil || path != w.dir {
		return d, err
	}
	return dirWithout{d, w.name}, nil
}

type dirWithout struct {
	vfs.Dir
	name string
}

// ReadDir reads on while a page has nothing but the hidden name: an empty page is an end.
func (d dirWithout) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	for {
		entries, err := d.Dir.ReadDir(ctx, n)
		kept := make([]vfs.Entry, 0, len(entries))
		for _, e := range entries {
			if e.Name != d.name {
				kept = append(kept, e)
			}
		}
		if err != nil || len(kept) > 0 || len(entries) == 0 {
			return kept, err
		}
	}
}
