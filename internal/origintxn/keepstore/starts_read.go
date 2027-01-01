package keepstore

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// ReadStart reads the start digest from a directory of Starts that nobody uses, as one in a received snapshot. It makes, locks and syncs
// nothing. Each byte is held against the name of its file and all of them against digest, which has to come from elsewhere. So nothing else
// in the directory matters, and ok is false if the start is not there. If it is not and something is damaged, the error says that.
func ReadStart(ctx context.Context, b Backend, dir string, digest record.Hash, limits StartLimits) (start *origintxn.Start, images []storage.Snapshot, ok bool, retErr error) {
	if limits.Bytes == 0 {
		limits.Bytes = 1 << 30
	}
	s := &Starts{images: limits.Images, files: files{b: b, dir: path.Join(dir, "digests"), limits: limits.Limits}}
	s.parts = files{b: b, dir: path.Join(dir, "parts"), limits: limits.Limits}
	d, err := b.OpenDir(ctx, s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("keepstore: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	var damaged error
	for {
		entries, err := d.ReadDir(ctx, 256)
		for _, e := range entries {
			if _, ok := numberOf(e.Name); !ok {
				continue
			}
			n, err := s.noteIn(ctx, e.Name)
			if err != nil {
				if damaged = cmp.Or(damaged, fmt.Errorf("keepstore: %w", err)); ctx.Err() != nil {
					return nil, nil, false, damaged
				}
				continue
			}
			if n.digest != digest {
				continue
			}
			part := func(name string) ([]byte, error) { return s.part(ctx, name) }
			frame, err := part(hashName(n.frame))
			if err == nil {
				start, images, err = s.assemble(&n.digest, frame, part)
			}
			if err != nil {
				return nil, nil, false, fmt.Errorf("keepstore: start %x: %w", digest[:4], err)
			}
			return start, images, true, nil
		}
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			return nil, nil, false, damaged
		}
		if err != nil {
			return nil, nil, false, fmt.Errorf("keepstore: %w", err)
		}
	}
}

// Suffix ends the name of a record that is kept, and PartSuffix that of the frame of a start among its parts.
const (
	Suffix     = suffix
	PartSuffix = hashSuffix
)

// Holds is whether raw are the bytes that the name of a record or of a part says.
func Holds(name string, raw []byte) bool {
	if _, kept := strings.CutSuffix(name, suffix); kept {
		sum := sha256.Sum256(raw)
		return len(name) > digits && hex.EncodeToString(sum[:]) == digestOf(name)
	}
	return nameOf(name, raw) == name
}

// CheckpointOf takes the record of a start, and gives the name of the part with its frame.
func CheckpointOf(raw []byte) (string, error) {
	n, err := decodeStartNote(raw)
	return hashName(n.frame), err
}

func (s *Starts) noteIn(ctx context.Context, name string) (startNote, error) {
	raw, err := s.one(ctx, name, s.limits.Bytes)
	if err != nil {
		return startNote{}, err
	}
	n, err := decodeStartNote(raw)
	if err != nil {
		return n, fmt.Errorf("%w: %s: %w", ErrCorrupt, name, err)
	}
	return n, nil
}
