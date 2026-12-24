package tornwitness

import (
	"context"
	"encoding/hex"
	"errors"
	"path"
	"strings"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// currentStore asks the store in dir, if it is one, for its current checkpoint. The scan
// reads the files that are there; only the store can say that the one that counts is gone.
// A directory without the two IDs in its path is no store, and just read.
func (s *scan) currentStore(ctx context.Context, dir string) error {
	parts := strings.Split(dir, "/")
	if len(parts) != 3 || parts[0] != closurestore.Root {
		return nil
	}
	cluster, err := fsapi.ParseUUID(parts[1])
	closure, err2 := fsapi.ParseUUID(parts[2])
	if err != nil || err2 != nil {
		return nil
	}
	if _, _, err := closurestore.ReadCurrent(ctx, s.root, cluster, closure); err != nil {
		return unread(dir, err)
	}
	return nil
}

// closure takes a file of the closure checkpoints. Archives and claims are read wherever
// they are. A baseline needs the manifest that names it, so it is read with that one; one
// that no manifest names is of a publication that never ended, and counts as data of an
// unknown form, like the pointer, a spool file and a copy of a damaged file.
func (s *scan) closure(ctx context.Context, name string, raw []byte) error {
	base := path.Base(name)
	switch {
	case strings.HasPrefix(base, "tmp-"):
		return s.take(name, func(n *names) error { n.unpublished(raw); return nil })
	case strings.HasPrefix(base, "manifest-"):
		return s.manifest(ctx, name, raw)
	case strings.HasPrefix(base, "artifact-") && closurestore.IsArchive(raw):
		return s.take(name, func(n *names) error {
			stream, in, err := closurestore.ArchiveFrames(raw, func(_ record.NormalRef, frame []byte) error { return n.frame(frame) })
			s.nodes[stream.Origin] = true
			s.archived[stream] = append(s.archived[stream], span{in.First, in.Last})
			return err
		})
	case strings.HasPrefix(base, "artifact-") && baseline.IsClaims(raw):
		return s.take(name, func(n *names) error {
			return baseline.ClaimsOf(raw, func(c logicalview.Claim) error { n.walk(c); return nil })
		})
	case strings.HasPrefix(base, "artifact-") && baseline.IsBaseline(raw):
		named, err := s.namedBaseline(ctx, name)
		if err != nil || named {
			return err
		}
	}
	return s.take(name, func(n *names) error { n.opaque("the file", raw); return nil })
}

// manifest takes a manifest and the baseline that it names.
func (s *scan) manifest(ctx context.Context, name string, raw []byte) error {
	return s.take(name, func(n *names) error {
		m, err := record.DecodeClosureCheckpoint(raw)
		if err != nil {
			return err
		}
		n.walk(m)
		for _, cut := range m.Sources { // over frames that this disk had
			s.covered[cut.Stream] = max(s.covered[cut.Stream], cut.Through)
		}
		file := baselineFile(path.Dir(name), m)
		info, err := s.root.Stat(ctx, file)
		if err != nil {
			return err
		}
		data, err := s.read(ctx, file, info)
		if err != nil {
			return err
		}
		b, err := baseline.Decode(m, data)
		if err != nil {
			return err
		}
		n.walk(b.Cut)
		n.walk(b.State)
		return nil
	})
}

func baselineFile(dir string, m record.ClosureCheckpoint) string {
	return dir + "/artifact-" + hex.EncodeToString(m.Baseline.SHA256[:])
}

// namedBaseline reports whether a manifest beside the artifact name names it.
func (s *scan) namedBaseline(ctx context.Context, name string) (bool, error) {
	dir := path.Dir(name)
	entries, err := readEntries(ctx, s.root, dir)
	if err != nil {
		return false, unread(dir, err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name, "manifest-") {
			continue
		}
		raw, err := s.read(ctx, dir+"/"+e.Name, e.Info)
		if err != nil {
			return false, err
		}
		m, err := record.DecodeClosureCheckpoint(raw)
		if err != nil {
			return false, unread(dir+"/"+e.Name, errors.Join(errors.New("manifest"), err))
		}
		if baselineFile(dir, m) == name {
			return true, nil
		}
	}
	return false, nil
}
