package normalnode

// Origin streams of a node's earlier lifetimes (task gb5). Every daemon
// lifetime writes a fresh journal, so what an earlier one wrote and did not
// deliver lies in directories that only a listing finds.

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// maxEarlierJournals bounds how many nonempty earlier journals are held open.
// Each keeps its verified view in memory, and every delivery pass scans it.
const maxEarlierJournals = 64

// errTooManyJournals reports earlier journals beyond maxEarlierJournals.
var errTooManyJournals = errors.New("normalnode: more earlier journals than are held open")

// EarlierStreams lists node's origin streams of a's volumes on journal,
// except the current lifetime's journal, in a stable order. A name that is
// not a journal UUID refuses (fail closed); a volume without a directory
// has none. A listed stream is a name only, no evidence of its frames.
func EarlierStreams(ctx context.Context, journal segment.Backend, a record.NormalAuthority, node, current fsapi.UUID) ([]record.OriginStream, error) {
	var out []record.OriginStream
	for _, v := range a.Volumes {
		probe := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: node}
		dir := path.Dir(segment.OriginDirectory(probe)) // the journals of node's stream
		names, err := journalNames(ctx, journal, dir)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			id, err := fsapi.ParseUUID(name)
			if err != nil || !id.Valid() || id.String() != name {
				return nil, fmt.Errorf("normalnode: %s/%s is not a journal stream", dir, name)
			}
			if id == current {
				continue
			}
			s := probe
			s.Journal = id
			out = append(out, s)
		}
	}
	slices.SortFunc(out, compareStreams)
	return out, nil
}

// compareStreams orders streams of one history.
func compareStreams(x, y record.OriginStream) int {
	return cmp.Or(bytes.Compare(x.Volume[:], y.Volume[:]), bytes.Compare(x.Origin[:], y.Origin[:]), bytes.Compare(x.Journal[:], y.Journal[:]))
}

// journalNames returns the entry names of dir, none when it does not exist.
// Every entry must be a directory (no-follow metadata): a symlink or a
// plain file under a journal name refuses, so nothing later follows one.
func journalNames(ctx context.Context, journal segment.Backend, dir string) (_ []string, retErr error) {
	d, err := journal.OpenDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	var names []string
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			if !e.Info.Mode.IsDir() {
				return nil, fmt.Errorf("normalnode: %s/%s is not a journal directory", dir, e.Name)
			}
			names = append(names, e.Name)
		}
		if errors.Is(err, io.EOF) {
			return names, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// Earlier opens the nonempty journals that node's earlier lifetimes wrote
// under a. Only an open journal is handed out: the open verifies every frame
// and syncs the open instance and both directories, so a crash takes back
// nothing that a caller acts on. A journal that does not open is named in the
// error next to the ones that did; the caller may deliver those, but must
// release nothing, since it does not know all of the node's streams. A journal
// torn by a crash stays refused until the restart driver releases its tail.
func (s *SharedJournals) Earlier(ctx context.Context, a record.NormalAuthority, node, current record.UUID) ([]*SharedJournal, error) {
	streams, err := EarlierStreams(ctx, s.backend, a, node, current)
	if err != nil {
		return nil, err
	}
	var out []*SharedJournal
	var bad []error
	for _, stream := range streams {
		j, err := s.Journal(ctx, stream)
		switch {
		case err != nil:
			bad = append(bad, fmt.Errorf("earlier journal %s: %w", stream.Journal, err))
		case j.Next() == 1:
			s.forget(stream) // a lifetime that wrote nothing
		case len(out) == maxEarlierJournals:
			s.forget(stream)
			return out, errors.Join(append(bad, fmt.Errorf("%w: %d", errTooManyJournals, maxEarlierJournals))...)
		default:
			out = append(out, j)
		}
	}
	return out, errors.Join(bad...)
}

// forget drops a source that Earlier opened and handed to nobody.
func (s *SharedJournals) forget(stream record.OriginStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.open, stream)
}
