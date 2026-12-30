package normalnode

// The seal of a node's report, beside the promise in the control directory (step S1, task ad5, T8). It is synced
// before the first frame of the report goes into the journal. So a launch that asks again writes the same bytes, and
// a later one can tell the beginning of a report frame, which a cut left at the end of a journal, from work that is
// lost: the first says nothing of the journal, the second makes all of the disk UNKNOWN.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	sealDirectory = "takeover-report-v1"
	sealSuffix    = ".seal"
	// maxSealed is the most that the seals of one attempt have together: each launch of the node makes one at most.
	maxSealed = maxHistory
)

// sealRoot is the control directory.
type sealRoot interface {
	vfs.FS
	vfs.Discovery
}

// reportSeals are the seals of one attempt at this node.
type reportSeals struct {
	root    sealRoot
	attempt record.UUID
}

func (s reportSeals) dir() string { return sealDirectory + "/" + s.attempt.String() }

// keep makes the seal of launch durable.
func (s reportSeals) keep(ctx context.Context, launch record.UUID, set survey.Set) error {
	var raw []byte
	for _, f := range set.Frames {
		raw = append(binary.BigEndian.AppendUint32(raw, uint32(len(f))), f...)
	}
	if len(raw) > maxSealed {
		return fmt.Errorf("%w: %d bytes in all", survey.ErrTooLarge, len(raw))
	}
	for _, d := range []struct{ parent, name string }{{".", sealDirectory}, {sealDirectory, s.dir()}} {
		if err := s.root.Mkdir(ctx, d.name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := s.root.SyncDir(ctx, d.parent); err != nil {
			return err
		}
	}
	name := s.dir() + "/" + launch.String()
	return vfs.PublishFile(ctx, s.root, name+".tmp", name+sealSuffix, raw, nil)
}

// all are the frames of each seal of the attempt, by the launch that made it.
func (s reportSeals) all(ctx context.Context) (map[record.UUID][][]byte, error) {
	names, err := namesIn(ctx, s.root, s.dir())
	if err != nil {
		return nil, err
	}
	out, left := map[record.UUID][][]byte{}, int64(maxSealed)
	for _, name := range names {
		text, ok := strings.CutSuffix(name, sealSuffix)
		if !ok {
			continue // a temporary name: it was never a seal
		}
		id, err := fsapi.ParseUUID(text)
		if err != nil {
			return nil, fmt.Errorf("normalnode: %s/%s is no seal of a report", s.dir(), name)
		}
		raw, err := s.read(ctx, s.dir()+"/"+name, left)
		if err != nil {
			return nil, err
		}
		left -= int64(len(raw))
		if out[id], err = splitSeal(raw); err != nil {
			return nil, fmt.Errorf("%s/%s: %w", s.dir(), name, err)
		}
	}
	return out, nil
}

// namesIn are the names in dir, none if it is not there.
func namesIn(ctx context.Context, disk interface {
	OpenDir(context.Context, string) (vfs.Dir, error)
}, dir string) (out []string, retErr error) {
	d, err := disk.OpenDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			out = append(out, e.Name)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func (s reportSeals) read(ctx context.Context, name string, most int64) (_ []byte, retErr error) {
	info, err := s.root.Stat(ctx, name)
	if err != nil {
		return nil, err
	}
	if !info.Mode.IsRegular() || info.Size > most {
		return nil, fmt.Errorf("normalnode: %s is no seal of a report, or there are too many: %w", name, survey.ErrTooLarge)
	}
	f, err := s.root.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	raw := make([]byte, info.Size)
	if n, err := f.ReadAt(ctx, raw, 0); n != len(raw) {
		return nil, errors.Join(err, io.ErrUnexpectedEOF)
	}
	return raw, nil
}

var errSealDamaged = errors.New("normalnode: the seal of a report is damaged")

func splitSeal(raw []byte) (frames [][]byte, err error) {
	for r := bytes.NewBuffer(raw); r.Len() > 0; {
		head := r.Next(4)
		if len(head) < 4 {
			return nil, errSealDamaged
		}
		n := int(binary.BigEndian.Uint32(head))
		if n == 0 || n > r.Len() {
			return nil, errSealDamaged
		}
		frames = append(frames, r.Next(n))
	}
	return frames, nil
}
