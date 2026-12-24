package segment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// The writing half of the torn tail repair (task 9c5,
// docs/design/Torn-tail-repair.md, "Order of steps"): the evidence, then the cut.

// The steps after which PreserveTail and CutTail call their hook.
const (
	TailEvidenceWritten = "evidence-written" // after the directories, and twice per file: under its temporary and its final name
	TailEvidenceSynced  = "evidence-synced"
	TailTruncated       = "truncated"
)

// ErrCutNotDurable: the file is shorter, but a power loss may bring the tail
// back. Nothing is lost then: the tail is in the evidence, and a start refuses it.
var ErrCutNotDurable = errors.New("the tail is cut, but the cut is not durable")

// EvidencePath is where the tail is kept, in the source root and outside the
// stream directory, where a foreign name would refuse every start. The hash in
// the name keeps a second, shorter tail apart from the first.
func (e TornEnd) EvidencePath(stream Stream) string {
	return fmt.Sprintf("torn-evidence/%s/s%020d.%x.partial", strings.TrimPrefix(stream.Directory(), "segments/"), e.Sequence, e.SHA256)
}

// EvidenceNote is the name of the description beside the tail at path.
func EvidenceNote(path string) string { return strings.TrimSuffix(path, ".partial") + ".json" }

// PreserveTail makes the tail durable at name, and note beside it. It changes
// nothing in the journal. A finished file of an earlier run stays if it holds the
// same bytes; another one is an error, never overwritten.
func (e TornEnd) PreserveTail(ctx context.Context, backend Backend, name string, note []byte, step func(string) error) error {
	if err := privateDirs(ctx, backend, path.Dir(name)); err != nil {
		return err
	}
	if err := hit(step, TailEvidenceWritten); err != nil {
		return err
	}
	// The note comes first: with it alone nobody takes the evidence for complete.
	if err := keepEvidence(ctx, backend, EvidenceNote(name), note, step); err != nil {
		return err
	}
	if err := keepEvidence(ctx, backend, name, e.Bytes, step); err != nil {
		return err
	}
	return hit(step, TailEvidenceSynced)
}

// privateDirs creates dir and its parents, 0700. It syncs each parent also when
// the directory was there: a run that was killed may not have done so.
func privateDirs(ctx context.Context, backend Backend, dir string) error {
	parent := "."
	for _, part := range strings.Split(dir, "/") {
		next := path.Join(parent, part)
		st, err := backend.Stat(ctx, next)
		if errors.Is(err, fs.ErrNotExist) {
			if err = backend.Mkdir(ctx, next, 0o700); err == nil {
				st, err = backend.Stat(ctx, next)
			}
		}
		if err != nil {
			return err
		}
		if st.Mode.Type() != fs.ModeDir || st.Mode.Perm() != 0o700 {
			return fmt.Errorf("%s is not a private directory", next)
		}
		if err = backend.SyncDir(ctx, parent); err != nil {
			return err
		}
		parent = next
	}
	return nil
}

// keepEvidence makes data durable as name and reads it back through another
// descriptor before it gets that name.
func keepEvidence(ctx context.Context, backend Backend, name string, data []byte, step func(string) error) error {
	switch err := sameEvidence(ctx, backend, name, data); {
	case err == nil:
		// Of an earlier run, which may have ended before its last sync.
		if err := syncExisting(ctx, backend, name, nil); err != nil {
			return err
		}
		return backend.SyncDir(ctx, path.Dir(name))
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	temp := name + ".tmp"
	return vfs.PublishFile(ctx, backend, temp, name, data, func(done string) error {
		switch done {
		case vfs.PublishSpooled:
			if err := sameEvidence(ctx, backend, temp, data); err != nil {
				return err
			}
			return hit(step, TailEvidenceWritten)
		case vfs.PublishRenamed:
			return hit(step, TailEvidenceWritten)
		}
		return nil
	})
}

func sameEvidence(ctx context.Context, backend Backend, name string, want []byte) error {
	got, err := readEvidence(ctx, backend, name)
	if errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err != nil {
		return fmt.Errorf("evidence %s: %w", name, err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("evidence %s holds other bytes", name)
	}
	return nil
}

// CutTail truncates the segment to its last whole frame and makes that durable.
// It first compares the tail once more with the evidence at name, so no byte
// goes that is not there. ErrCutNotDurable is the only error after which the
// file may be shorter.
func (e TornEnd) CutTail(ctx context.Context, backend Backend, stream Stream, name string, step func(string) error, logf func(string, ...any)) (retErr error) {
	if err := sameEvidence(ctx, backend, name, e.Bytes); err != nil {
		return err
	}
	if err := e.unchanged(ctx, backend); err != nil {
		return err
	}
	f, err := backend.Open(ctx, e.Name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	err = e.truncate(ctx, backend, f, logf)
	ctx = context.WithoutCancel(ctx) // a stop must not leave the cut half done
	if err != nil {
		if info, serr := backend.Stat(ctx, e.Name); serr == nil && info.Size == e.Size {
			return err
		}
		return fmt.Errorf("%w: %w", ErrCutNotDurable, err)
	}
	if err = hit(step, TailTruncated); err == nil {
		if err = f.Sync(ctx); err == nil {
			err = backend.SyncDir(ctx, stream.Directory())
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCutNotDurable, err)
	}
	return nil
}

func (e TornEnd) unchanged(ctx context.Context, backend Backend) error {
	info, err := backend.Stat(ctx, e.Name)
	if err != nil {
		return err
	}
	if info.Size != e.Size {
		return fmt.Errorf("%s has %d bytes now, not %d", e.Name, info.Size, e.Size)
	}
	now, err := readTail(ctx, backend, e.Tail)
	if err == nil && !bytes.Equal(now, e.Bytes) {
		err = fmt.Errorf("the tail of %s holds other bytes now", e.Name)
	}
	return err
}

// truncate repeats the truncate until one succeeds. On a full ZFS dataset it can
// cut the file and still return EDQUOT; that cut is not in the intent log, and an
// fsync would log the half frame without it (undo.go has the measurements). So
// nobody may sync before a truncate has succeeded. The room that the cut itself
// frees counts after a transaction group or two, for which this waits.
func (e TornEnd) truncate(ctx context.Context, backend Backend, f vfs.File, logf func(string, ...any)) error {
	limit := time.NewTimer(undoLimit)
	defer limit.Stop()
	tick := time.NewTicker(undoEvery)
	defer tick.Stop()
	for told := false; ; {
		err := f.Truncate(ctx, e.Boundary)
		if err == nil || refusalOf(err) != DatasetFull {
			return err
		}
		if !told && logf != nil {
			logf("the dataset is full (%v): the cut cannot be made durable yet; trying again for up to %v", err, undoLimit)
		}
		told = true
		select {
		case <-tick.C:
		case <-limit.C:
			return fmt.Errorf("the dataset stayed full for %v: %w", undoLimit, err)
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		}
		info, serr := backend.Stat(ctx, e.Name)
		if serr != nil {
			return errors.Join(err, serr)
		}
		if info.Size != e.Size && info.Size != e.Boundary {
			return errOvertaken
		}
	}
}
