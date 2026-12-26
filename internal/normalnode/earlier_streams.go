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

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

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
// torn by a crash is only sent (Torn), and stays refused until an operator sets its end aside (the command
// journal-repair-tail).
// Their number has no bound here, since one that is left out would stop every
// trim for good: the closure checkpoint sets it (maxStreams). Each costs its
// verified view in memory, a scan in every delivery pass, and at the start a read
// of what it retains, at most one instance once it was trimmed.
func (s *SharedJournals) Earlier(ctx context.Context, a record.NormalAuthority, node, current record.UUID) ([]*SharedJournal, error) {
	streams, err := EarlierStreams(ctx, s.backend, a, node, current)
	if err != nil {
		return nil, err
	}
	var out []*SharedJournal
	var bad []error
	for _, stream := range streams {
		j, err := s.Journal(ctx, stream)
		var next uint64
		if err == nil {
			next, err = j.NextWithin(ctx)
		}
		if err == nil && next == 1 { // a lifetime that wrote nothing
			if err = s.forget(ctx, stream); err == nil {
				continue
			}
		}
		if err != nil {
			bad = append(bad, fmt.Errorf("earlier journal %s: %w", stream.Journal, err))
			continue
		}
		out = append(out, j)
	}
	return out, errors.Join(bad...)
}

// Torn opens for reading those earlier journals that Earlier could not open because their last
// write was cut off, up to their last whole frame (task 9d5, way 1 of
// docs/design/Core-client-release.md, "How a loss ends"). Those frames were durable, and a copy
// that lost one of them can get it from nobody else. They may be sent, and their checkpoints
// read, and nothing else: the node still does not know all of its streams. The sources are not
// shared, so no role can get one. Any other damage is Earlier's error and not repeated here.
func (s *SharedJournals) Torn(ctx context.Context, a record.NormalAuthority, node, current record.UUID) ([]delivery.Held, error) {
	streams, err := EarlierStreams(ctx, s.backend, a, node, current)
	if err != nil {
		return nil, err
	}
	var out []delivery.Held
	for _, stream := range streams {
		if s.isOpen(stream) {
			continue
		}
		src, end, err := segment.OpenCutOwn(ctx, s.backend, stream, s.limits)
		if err == nil && end != nil && src.Next() > 1 {
			out = append(out, delivery.Held{Stream: stream, Source: src})
		}
	}
	return out, ctx.Err()
}

// Damaged reports an earlier journal of this node that Earlier could not open and that does not
// end in one cut write either: it is damaged within, or cannot be read. A cut end is what a
// kill leaves; this is what only a loss does, and what else the disk lost nobody can say. The
// caller notes a doubt before a copy takes a frame (REVIEW-cl5-6.md, Q1).
func (s *SharedJournals) Damaged(ctx context.Context, a record.NormalAuthority, node, current record.UUID) error {
	streams, err := EarlierStreams(ctx, s.backend, a, node, current)
	for _, stream := range streams {
		if s.isOpen(stream) {
			continue
		}
		// Only an error counts. A journal without a cut end and without an error is whole: an earlier
		// start that wrote no frame, which Earlier closes again (REVIEW-cl5-7.md, S4). A look that fails
		// is repeated once: a read that fails once is no damage, one that fails again is (S2).
		_, damage := segment.FindOwnCutEnd(ctx, s.backend, stream, s.limits)
		if damage != nil && ctx.Err() == nil {
			_, damage = segment.FindOwnCutEnd(ctx, s.backend, stream, s.limits)
		}
		if damage != nil && !segment.NotTheDisk(damage) { // a limit, no file or memory left, no right to read: REVIEW-cl5-8.md, U3 and U4
			err = errors.Join(err, fmt.Errorf("earlier journal %s neither opens nor ends in one cut write: %w", stream.Journal, damage))
		}
	}
	if ctx.Err() != nil {
		return nil // a stop is no doubt about the disk
	}
	return err
}

// isOpen: also one that an uncertain append closed for this lifetime.
func (s *SharedJournals) isOpen(stream record.OriginStream) bool { return s.opened(stream) != nil }

// opened returns the journal of stream if this lifetime opened it, also one that such an
// append closed. Unlike Journal it creates nothing.
func (s *SharedJournals) opened(stream record.OriginStream) *SharedJournal {
	j, _ := s.openedWithin(context.Background(), stream)
	return j
}

// openedWithin is opened for a caller that waits for an open of another journal no longer than ctx.
func (s *SharedJournals) openedWithin(ctx context.Context, stream record.OriginStream) (*SharedJournal, error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	return s.open[stream], nil
}

// forget drops a source that Earlier opened and handed to nobody.
func (s *SharedJournals) forget(ctx context.Context, stream record.OriginStream) error {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return err
	}
	defer s.mu.Unlock()
	delete(s.open, stream)
	return nil
}
