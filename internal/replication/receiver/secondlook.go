package receiver

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"syscall"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The second look at a copy that did not open (docs/spec/Checkpoints-W3-noted-disks.md, "What is
// no damage"; REVIEW-cl5-7.md, S2 and S5; REVIEW-cl5-8.md, U1 to U5). A trace is for good, so
// it is made only for what a power cut cannot leave. The look reads and writes nothing.
//
// No damage: an error that is not the disk's; a copy that reads whole now, unless the first
// look found bytes that were not what was written; and an end that nobody confirmed, behind
// frames that are all there, whole, and the ones that this node confirmed. That end is the
// beginning of a frame or of a seal (one cut write), or a last frame file of any content,
// which is what a power cut within a write leaves on a file system that keeps the length and
// not the bytes. It does not matter why the open did not take such an end away: it repairs
// none (EarlierUnknown, a departed origin), there was no room, or a read of the closure
// checkpoint failed.
//
// Damage: everything else. A cut end behind a loss stays one (TestCl5ACutEndAndALossBeforeItIsStillMarked).

// spared reports that damage, the error of an open of c, is no damage of the disk.
func (r *Receiver) spared(ctx context.Context, c *copyState, damage error) bool {
	if ctx.Err() != nil || errors.Is(damage, segment.ErrLimit) {
		return true
	}
	end, again := segment.FindOwnCutEnd(ctx, r.copies, c.stream, r.cfg.CopyLimits)
	switch {
	case ctx.Err() != nil || segment.NotTheDisk(again):
		return true
	case again == nil && end == nil:
		return !errors.Is(damage, segment.ErrCorrupt)
	case again == nil:
		return r.fitsBefore(ctx, c, end.Name, end.Sequence)
	}
	var io syscall.Errno
	if errors.As(again, &io) {
		return false // the disk does not give the bytes, twice
	}
	last, n, err := r.lastFrame(ctx, c.stream)
	return err == nil && n > 0 && r.fitsBefore(ctx, c, last, n)
}

// lastFrame names the frame file with the highest number in the copy of s, 0 if there is none.
func (r *Receiver) lastFrame(ctx context.Context, s record.OriginStream) (name string, n uint64, err error) {
	names, err := listNames(ctx, r.copies, segment.OriginDirectory(s))
	for _, file := range names {
		if number, ok := segment.FrameNumber(file); ok && number > n {
			name, n = file, number
		}
	}
	return name, n, err
}

// fitsBefore reports that the copy of c without its last file end, which is or begins frame n
// or the seal before it, is whole, and that every word of this node about it names a frame
// before n that is there. A closure store that cannot be asked, twice, is such a word of n.
func (r *Receiver) fitsBefore(ctx context.Context, c *copyState, end string, n uint64) bool {
	have, first := map[uint64]record.NormalRef{}, uint64(0)
	hidden := without{r.copies, segment.OriginDirectory(c.stream), end}
	err := segment.ScanOriginSource(ctx, hidden, c.stream, r.cfg.CopyLimits, func(ref record.NormalRef, _ []byte) error {
		if have[ref.Sequence] = ref; first == 0 {
			first = ref.Sequence
		}
		return nil
	})
	if err != nil {
		return segment.NotTheDisk(err) || ctx.Err() != nil
	}
	if len(have) > 0 && have[n-1].Sequence != n-1 {
		return false // the frames end before the last file: a gap
	}
	words := c.words()
	if r.cfg.Covered != nil && (!c.coveredAsked || c.coveredErr != nil) { // ask (again): one failed read is nothing
		covered, err := r.cfg.Covered(ctx, c.stream)
		if err != nil {
			return ctx.Err() != nil
		}
		if c.closure = nil; covered != nil {
			c.closure = []record.NormalRef{*covered}
		}
	}
	for _, word := range slices.Concat(words, c.closure) {
		if got, ok := have[word.Sequence]; word.Sequence >= n || ok && got != word || !ok && (first == 0 || word.Sequence >= first) {
			return false
		}
	}
	return true
}

// without is a disk on which one file of one directory is not there.
type without struct {
	segment.Backend
	dir, name string
}

func (w without) is(name string) bool { return name == w.dir+"/"+w.name }

func (w without) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if w.is(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return w.Backend.Open(ctx, name, flag, mode)
}

func (w without) Stat(ctx context.Context, name string) (vfs.Info, error) {
	if w.is(name) {
		return vfs.Info{}, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
	}
	return w.Backend.Stat(ctx, name)
}

func (w without) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	d, err := w.Backend.OpenDir(ctx, name)
	if err != nil || name != w.dir {
		return d, err
	}
	return withoutDir{d, w.name}, nil
}

type withoutDir struct {
	vfs.Dir
	name string
}

func (d withoutDir) ReadDir(ctx context.Context, n int) ([]vfs.Entry, error) {
	entries, err := d.Dir.ReadDir(ctx, n)
	return slices.DeleteFunc(entries, func(e vfs.Entry) bool { return e.Name == d.name }), err
}
