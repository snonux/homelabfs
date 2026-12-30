package segment

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// OriginStreams lists every stream one origin ever wrote for a volume on this
// backend, whatever its generation, configuration, epoch and journal. An entry
// that is not a stream directory's is ErrCorrupt.
func OriginStreams(ctx context.Context, backend Backend, cluster, volume, origin record.UUID) ([]record.OriginStream, error) {
	root := fmt.Sprintf("origin-v3/%s/%s", cluster, volume)
	var out []record.OriginStream
	err := eachUUID(ctx, backend, root, func(generation record.UUID, dir string) error {
		return eachUUID(ctx, backend, dir, func(configuration record.UUID, dir string) error {
			epochs, err := readNames(ctx, backend, dir)
			for _, name := range epochs {
				var epoch uint64
				if _, err := fmt.Sscanf(name, "e%d", &epoch); err != nil || name != fmt.Sprintf("e%020d", epoch) {
					return fmt.Errorf("origin streams: foreign name %q in %s: %w", name, dir, ErrCorrupt)
				}
				err := eachUUID(ctx, backend, path.Join(dir, name, origin.String()), func(journal record.UUID, _ string) error {
					out = append(out, record.OriginStream{Cluster: cluster, Volume: volume, Generation: generation, Configuration: configuration, Epoch: epoch, Origin: origin, Journal: journal})
					return nil
				})
				if err != nil {
					return err
				}
			}
			return err
		})
	})
	return out, err
}

// eachUUID calls fn for every entry of dir, whose names must be UUIDs. A
// missing dir has none.
func eachUUID(ctx context.Context, backend Backend, dir string, fn func(record.UUID, string) error) error {
	names, err := readNames(ctx, backend, dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		id, err := fsapi.ParseUUID(name)
		if err != nil || id.String() != name {
			return fmt.Errorf("origin streams: foreign name %q in %s: %w", name, dir, ErrCorrupt)
		}
		if err := fn(id, path.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func readNames(ctx context.Context, backend Backend, name string) (names []string, err error) {
	dir, err := backend.OpenDir(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	for {
		entries, err := dir.ReadDir(ctx, 256)
		for _, e := range entries {
			names = append(names, e.Name)
		}
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// ScanOriginSource verifies a stream that no writer has open, read-only, and
// calls visit with every retained frame in order. A torn final frame was never
// acknowledged: it is left in place and not visited. A stream whose retained
// frames were all released has none to visit. What visit gets may not be
// durable yet: the last append may have failed its sync.
func ScanOriginSource(ctx context.Context, backend Backend, stream record.OriginStream, limit OriginLimits, visit func(record.NormalRef, []byte) error) error {
	s, err := newOriginSource(backend, stream, limit)
	if err != nil {
		return err
	}
	in, err := s.inspect(ctx, 0)
	if errors.Is(err, ErrAnchoredInspection) {
		return nil
	}
	if err != nil {
		return err
	}
	for n := s.first; n <= in.VerifiedThrough; n++ {
		frame, err := s.readFile(ctx, originName(n), 200, record.MaxFrame)
		if err != nil {
			return err
		}
		ref, err := record.NormalReference(frame)
		if err != nil {
			return err
		}
		if ref.Stream != stream || ref.Sequence != n {
			return fmt.Errorf("origin scan identity: %w", ErrCorrupt)
		}
		if err := visit(ref, frame); err != nil {
			return err
		}
	}
	return nil
}
