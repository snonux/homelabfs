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
	if ctx.Err() != nil {
		return true
	}
	end, again := segment.FindOwnCutEnd(ctx, r.copies, c.stream, r.cfg.CopyLimits)
	switch {
	case ctx.Err() != nil || segment.NotTheDisk(again):
		return true
	case again == nil && end == nil:
		// It reads whole now. Bytes that were not what was written stay damage, and so does a copy
		// that ends before a frame which this node confirmed (REVIEW-cl5-9.md, W3).
		return !errors.Is(damage, segment.ErrCorrupt) && r.fitsBefore(ctx, c, "", 0)
	case again == nil:
		return r.fitsBefore(ctx, c, end.Name, end.Sequence)
	}
	var io syscall.Errno
	if errors.As(again, &io) {
		return false // the disk does not give the bytes, twice
	}
	frame, seal, n, err := r.lastFiles(ctx, c.stream)
	if err != nil || n == 0 {
		return false
	}
	// The last file that was written is the seal behind the last frame, or the last frame (W4).
	return seal != "" && r.fitsBefore(ctx, c, seal, n+1) || r.fitsBefore(ctx, c, frame, n)
}

// lastFiles names the frame file with the highest number n in the copy of s and its seal
// file with the highest number; n is 0 without a frame.
func (r *Receiver) lastFiles(ctx context.Context, s record.OriginStream) (frame, seal string, n uint64, err error) {
	names, err := listNames(ctx, r.copies, segment.OriginDirectory(s))
	var sealed uint64
	for _, file := range names {
		if number, ok := segment.FrameNumber(file); ok && number > n {
			frame, n = file, number
		}
		if number, ok := segment.SealNumber(file); ok && (seal == "" || number > sealed) {
			seal, sealed = file, number
		}
	}
	return frame, seal, n, err
}

// fitsBefore reports that the copy of c without its last file end, which is or begins frame n
// or the seal before it, is whole, and that every word of this node about it names a frame
// before n that is there. Without end the whole copy is asked, and n is 0. A closure store
// that cannot be asked, twice, is such a word of n.
func (r *Receiver) fitsBefore(ctx context.Context, c *copyState, end string, n uint64) bool {
	have, first := map[uint64]record.NormalRef{}, uint64(0)
	err := r.scanWithout(ctx, c.stream, end, func(ref record.NormalRef, _ []byte) error {
		if have[ref.Sequence] = ref; first == 0 {
			first = ref.Sequence
		}
		return nil
	})
	if err != nil {
		return segment.NotTheDisk(err) || ctx.Err() != nil
	}
	if n > 0 && len(have) > 0 && have[n-1].Sequence != n-1 {
		return false // the frames end before the last file: a gap
	}
	if !r.askCovered(ctx, c) {
		return ctx.Err() != nil
	}
	for _, word := range slices.Concat(c.words(), c.closure) {
		if got, ok := have[word.Sequence]; n > 0 && word.Sequence >= n || ok && got != word || !ok && (first == 0 || word.Sequence >= first) {
			return false
		}
	}
	return true
}

// scanWithout reads the frames of the copy of s without the file end.
func (r *Receiver) scanWithout(ctx context.Context, s record.OriginStream, end string, visit func(record.NormalRef, []byte) error) error {
	if end == "" {
		return segment.ScanOriginSource(ctx, r.copies, s, r.cfg.CopyLimits, visit)
	}
	return segment.ScanOriginSource(ctx, without{r.copies, segment.OriginDirectory(s), end}, s, r.cfg.CopyLimits, visit)
}

// askCovered makes sure that c.closure is the closure checkpoint's word about c. The store is
// asked if the open did not ask or got an error, and then up to two times: one failed read is
// nothing, whoever asks first (REVIEW-cl5-8.md, U2; REVIEW-cl5-9.md, W2). False: it cannot be asked.
func (r *Receiver) askCovered(ctx context.Context, c *copyState) bool {
	if r.cfg.Covered == nil || c.coveredAsked && c.coveredErr == nil {
		return true
	}
	tries := 1
	if !c.coveredAsked {
		tries = 2
	}
	for range tries {
		covered, err := r.cfg.Covered(ctx, c.stream)
		if err != nil {
			continue
		}
		if c.closure = nil; covered != nil {
			c.closure = []record.NormalRef{*covered}
		}
		c.coveredAsked, c.coveredErr = true, nil
		return true
	}
	return false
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
