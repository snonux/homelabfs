package nativesuite

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// OnDisk is one stream as it lies on a node's disk: how many frames, and one
// SHA-256 over all their bytes in order. Err says why it could not be read.
type OnDisk struct {
	Origin  int    `json:"origin"`
	Journal string `json:"journal"`
	Frames  uint64 `json:"frames"`
	SHA256  string `json:"sha256"`
	Err     string `json:"err,omitempty"`
}

// digest hashes frames with their lengths, so that two cuts of the same bytes
// differ.
type digest struct {
	h hash.Hash
	n uint64
}

func newDigest() *digest { return &digest{h: sha256.New()} }

func (d *digest) add(frame []byte) {
	_, _ = fmt.Fprintf(d.h, "%d:", len(frame))
	_, _ = d.h.Write(frame)
	d.n++
}

func (d *digest) sum() string { return hex.EncodeToString(d.h.Sum(nil)) }

// Seed writes a journal of frames valid frames, as an earlier lifetime of this
// node would have left it. The daemon must not run. They are synthetic frames of
// the loopback tests' form, not client writes, and nothing calls them
// acknowledged data.
func (g Guest) Seed(ctx context.Context, part string, number int, frames uint64) (Seed, error) {
	if err := g.gone("daemon"); err != nil {
		return Seed{}, fmt.Errorf("seed: %w", err)
	}
	if err := os.Mkdir(g.journals(part), 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return Seed{}, err
	}
	disk, err := vfs.NewOS(ctx, g.journals(part))
	if err != nil {
		return Seed{}, err
	}
	defer func() { _ = disk.Close() }()
	stream := g.Stream(g.Self, derived("journal", part, g.Self, number))
	j, err := normalnode.NewSharedJournals(disk, segment.OriginLimits{}).Journal(ctx, stream)
	if err != nil {
		return Seed{}, err
	}
	if j.Next() != 1 {
		return Seed{}, fmt.Errorf("seed: journal %d of this part is not new", number)
	}
	d := newDigest()
	for n := uint64(1); n <= frames; n++ {
		raw, err := seedFrame(stream, n)
		if err != nil {
			return Seed{}, err
		}
		if _, err := j.Append(ctx, raw); err != nil {
			return Seed{}, fmt.Errorf("seed: frame %d: %w", n, err)
		}
		d.add(raw)
	}
	s := Seed{Node: g.Self, Journal: stream.Journal.String(), Frames: frames, SHA256: d.sum()}
	return s, appendLine(filepath.Join(g.partDir(part), "seeds.jsonl"), s)
}

func seedFrame(stream record.OriginStream, n uint64) ([]byte, error) {
	r := record.NormalRecord{Stream: stream, Sequence: n, Operation: derived("operation", stream.Journal, n),
		Creator: record.Launch{Node: stream.Origin, Incarnation: derived("incarnation", stream.Journal)},
		Payload: record.OriginOpen{Segment: derived("segment", stream.Journal), MaximumBytes: 1024}}
	if n > 1 {
		r.Payload = record.OriginSeal{Segment: derived("segment", stream.Journal), First: n - 1, Last: n - 1, Bytes: 1,
			SHA256: sha256.Sum256(fmt.Append(nil, stream.Journal, n))}
	}
	return record.EncodeNormal(r)
}

// Inspect lists every stream on this node's disk, its own and its copies of the
// other nodes', read-only, into frames.json. The daemon must have ended. A stream
// in the wrong one of the two trees is an entry with an error and without its
// journal, so that nobody takes it for the copy. Bytes behind the last whole frame
// are not looked for: the journal itself drops such a tail when it opens.
func (g Guest) Inspect(ctx context.Context, part string) ([]OnDisk, error) {
	if err := g.gone("daemon"); err != nil {
		return nil, fmt.Errorf("inspect: %w", err)
	}
	disk, err := vfs.NewOS(ctx, g.journals(part))
	if err != nil {
		return nil, err
	}
	defer func() { _ = disk.Close() }()
	held := []OnDisk{}
	for origin := range Nodes {
		var tree, wrong segment.Backend = copies{disk}, disk
		if origin == g.Self {
			tree, wrong = wrong, tree
		}
		list := func(from segment.Backend) ([]record.OriginStream, error) {
			return segment.OriginStreams(ctx, from, g.uuid(g.Cluster), g.uuid(g.Volume), g.uuid(g.Nodes[origin].ID))
		}
		streams, err := list(tree)
		if err != nil {
			return nil, err
		}
		for _, s := range streams {
			held = append(held, onDisk(ctx, tree, origin, s))
		}
		if streams, err = list(wrong); err != nil {
			return nil, err
		}
		for _, s := range streams {
			held = append(held, OnDisk{Origin: origin, Err: fmt.Sprintf("journal %s lies in the wrong tree", s.Journal)})
		}
	}
	return held, writeJSON(filepath.Join(g.partDir(part), "frames.json"), held)
}

func onDisk(ctx context.Context, tree segment.Backend, origin int, s record.OriginStream) OnDisk {
	d := newDigest()
	err := segment.ScanOriginSource(ctx, tree, s, segment.OriginLimits{}, func(_ record.NormalRef, frame []byte) error {
		d.add(frame)
		return nil
	})
	h := OnDisk{Origin: origin, Journal: s.Journal.String(), Frames: d.n, SHA256: d.sum()}
	if err != nil {
		h.Err = err.Error()
	}
	return h
}

// copies reads the tree in which a node keeps the streams of others. It has the
// form of the node's own tree, under another name (replicaBackend in
// internal/replication/receiver). A scan opens and reads; everything else would
// change the evidence and is refused.
type copies struct{ segment.Backend }

var errReadOnly = errors.New("inspect: the copies are only read")

func (copies) path(name string) string {
	if rest, ok := strings.CutPrefix(name, "origin-v3"); ok && (rest == "" || rest[0] == '/') {
		return "replica-v3" + rest
	}
	return name
}

func (c copies) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0 {
		return nil, errReadOnly
	}
	return c.Backend.Open(ctx, c.path(name), flag, perm)
}

func (c copies) Stat(ctx context.Context, name string) (vfs.Info, error) {
	return c.Backend.Stat(ctx, c.path(name))
}

func (c copies) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	return c.Backend.OpenDir(ctx, c.path(name))
}

func (copies) Rename(context.Context, string, string) error     { return errReadOnly }
func (copies) Unlink(context.Context, string) error             { return errReadOnly }
func (copies) Mkdir(context.Context, string, fs.FileMode) error { return errReadOnly }
func (copies) SyncDir(context.Context, string) error            { return errReadOnly }
