package powercut

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// End is the last journal file of a volume as it lay on the disk: its size and
// where its last whole frame ends. Both are read from the file.
type End struct {
	File  string `json:"file"`
	Size  int64  `json:"size"`
	Frame int64  `json:"frame"`
}

// Whole reports that no part of a frame follows the last whole one.
func (e End) Whole() bool { return e.Size == e.Frame }

// WriteFailure is a journal write that failed, as the writer began to undo it. A
// number that is missing was not measured; it is never 0.
type WriteFailure struct {
	File          string `json:"file"`
	SizeAtFailure *int64 `json:"size_at_failure"`
	// FrameAt is where the last whole frame before the failed one ends.
	FrameAt *int64 `json:"frame_at"`
	// Stages are the stages of the undo that were reached. That one is missing
	// does not mean that nothing was cut: ZFS at its quota shortens a file and
	// returns an error all the same. The file decides (End).
	Stages     []string `json:"undo_stages"`
	WriteError string   `json:"write_error"`
	UndoError  string   `json:"undo_error"`
	// StartError is the error of the truncate that the start before this write made
	// (to the journal's own size). Such a volume serves reads and refuses every write.
	StartError string `json:"start_error"`
	// Unmeasured is why the numbers are missing, if that is known.
	Unmeasured string `json:"unmeasured"`
}

// place says whether a part of the failed frame had reached the file, and whether
// that is known: only two measured numbers prove it.
func (f WriteFailure) place() (inside, known bool) {
	if f.SizeAtFailure == nil || f.FrameAt == nil || *f.FrameAt < 0 || *f.SizeAtFailure < *f.FrameAt {
		return false, false
	}
	return *f.SizeAtFailure > *f.FrameAt, true
}

// String is the failure in a verdict.
func (f WriteFailure) String() string {
	text := "nobody measured where the write failed"
	switch inside, known := f.place(); {
	case inside:
		text = fmt.Sprintf("the write failed inside a frame, %d bytes after its begin at %d", *f.SizeAtFailure-*f.FrameAt, *f.FrameAt)
	case known:
		text = fmt.Sprintf("the write failed between two frames, at %d", *f.FrameAt)
	case f.Unmeasured != "":
		text += " (" + f.Unmeasured + ")"
	}
	if f.UndoError != "" {
		text += "; its undo returned: " + f.UndoError
	}
	if f.StartError != "" {
		text += "; the start before it returned: " + f.StartError
	}
	return text
}

// journalFiles lists the journal files of a volume, the oldest first.
func journalFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(filepath.Join(dir, "source"), func(p string, _ fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".hfj") {
			files = append(files, p)
		}
		return err
	})
	// A name begins with the number of the file's first frame.
	slices.SortFunc(files, func(a, b string) int { return cmp.Compare(filepath.Base(a), filepath.Base(b)) })
	return files, err
}

// journalSize is the size of the last journal file.
func journalSize(dir string) (int64, error) {
	files, err := journalFiles(dir)
	if err != nil || len(files) == 0 {
		return 0, errors.Join(err, errors.New("powercut: no size of the journal"))
	}
	info, err := os.Stat(files[len(files)-1])
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// wholeFrames calls each for every whole frame from the start of a journal file and
// returns where the last one ends.
func wholeFrames(raw []byte, each func(record.Record)) int64 {
	const header = 144
	at := 0
	for len(raw)-at >= header {
		size := int(binary.BigEndian.Uint32(raw[at+20:]))
		if size < header || size > len(raw)-at {
			break
		}
		r, err := record.Decode(raw[at : at+size])
		if err != nil {
			break
		}
		if each != nil {
			each(r)
		}
		at += size
	}
	return int64(at)
}

// journalEnd measures the last journal file of a volume.
func journalEnd(dir string) (*End, error) {
	files, err := journalFiles(dir)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("powercut: the volume has no journal file")
	}
	last := files[len(files)-1]
	raw, err := os.ReadFile(last)
	if err != nil {
		return nil, err
	}
	return &End{File: filepath.Base(last), Size: int64(len(raw)), Frame: wholeFrames(raw, nil)}, nil
}

// watch looks at the journal writer of one open volume and keeps what it sees of
// the write that fails. The service answers a client with a number only, so the
// text of the errors has to be taken from the files themselves.
type watch struct {
	dir string
	// under lies below the watch: a test's disk that runs full.
	under func(storage.Filesystem) storage.Filesystem

	mu      sync.Mutex
	undoing bool
	seen    WriteFailure
}

func (w *watch) options() nfsdev.GateOptions {
	return nfsdev.GateOptions{SegmentStage: func(stage string) error { w.stage(stage); return nil }, Source: w.source}
}

func (w *watch) failure() WriteFailure {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := w.seen
	f.Stages = slices.Clone(f.Stages)
	return f
}

// stage measures the file when the undo begins: nothing has been cut yet.
func (w *watch) stage(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if name == "before-undo" {
		w.undoing = true
		if end, err := journalEnd(w.dir); err != nil {
			w.seen.Unmeasured = err.Error()
		} else {
			w.seen.File, w.seen.SizeAtFailure, w.seen.FrameAt = end.File, &end.Size, &end.Frame
		}
	}
	if w.undoing {
		w.seen.Stages = append(w.seen.Stages, name)
	}
}

// failed keeps the first error of the write, of its undo and of the start's truncate. A
// truncate outside an undo is that of a start, which cuts nothing; a full disk refuses it.
func (w *watch) failed(op string, err error) {
	if err == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	to := &w.seen.WriteError
	switch {
	case w.undoing:
		to = &w.seen.UndoError
	case op == "truncate":
		to = &w.seen.StartError
	}
	if *to == "" {
		*to = op + ": " + err.Error()
	}
}

func (w *watch) source(s storage.Filesystem) storage.Filesystem {
	if w.under != nil {
		s = w.under(s)
	}
	return watchedFS{s, w}
}

type watchedFS struct {
	storage.Filesystem
	w *watch
}

func (s watchedFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return watchedFile{f, s.w}, nil
}

type watchedFile struct {
	vfs.File
	w *watch
}

func (f watchedFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(ctx, p, off)
	if err == nil && n < len(p) {
		f.w.failed("write", io.ErrShortWrite)
	}
	f.w.failed("write", err)
	return n, err
}

func (f watchedFile) Truncate(ctx context.Context, size int64) error {
	err := f.File.Truncate(ctx, size)
	f.w.failed("truncate", err)
	return err
}

func (f watchedFile) Sync(ctx context.Context) error {
	err := f.File.Sync(ctx)
	f.w.failed("sync", err)
	return err
}
