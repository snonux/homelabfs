package keepstore

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The removal of what no recovery and no proof asks for any more
// (docs/spec/Transactions/13-what-goes-behind-a-start.md). Only the first records of a store go. It notes
// durably where it begins from then on, and only then unlinks them: so a power cut leaves the store of before or that
// of behind, and a first record that is gone without the note is still a loss.

// beginning is the file with that note, version 1: the magic and the number of the first record that is left.
const (
	beginning      = "begins.note"
	beginningMagic = "HFSBGIN\x01"
	// comingMagic stands in a store that is to begin at a record from elsewhere, until that one is durable (putSecond).
	comingMagic = "HFSBGIN\x02"
)

// begins is the number of the first record, by the note if there is one. coming: that record may not be there yet.
func (s *files) begins(ctx context.Context) (first int, coming bool, err error) {
	if !s.drops {
		return 1, false, nil
	}
	raw, err := s.read(ctx, beginning, 1<<10)
	if errors.Is(err, os.ErrNotExist) {
		return 1, false, nil
	}
	if errors.Is(err, ErrFull) {
		err = errForm
	}
	if err == nil && len(raw) != len(beginningMagic)+8 {
		err = errForm
	}
	if err == nil {
		magic := string(raw[:len(beginningMagic)])
		if coming = magic == comingMagic; !coming && magic != beginningMagic {
			err = errForm
		}
	}
	if err != nil {
		return 0, false, fmt.Errorf("%w: %s: %w", ErrCorrupt, beginning, err)
	}
	n := binary.BigEndian.Uint64(raw[len(beginningMagic):])
	if n < 2 || n > maxNumber || coming && n != 2 {
		return 0, false, fmt.Errorf("%w: %s says record %d", ErrCorrupt, beginning, n)
	}
	return int(n), coming, nil //nolint:gosec // it was bounded
}

// noteBeginning writes the note.
func (s *files) noteBeginning(ctx context.Context, magic string, first int) error {
	note := binary.BigEndian.AppendUint64([]byte(magic), uint64(first)) //nolint:gosec // positive
	return vfs.PublishFile(ctx, s.b, path.Join(s.dir, temporary), path.Join(s.dir, beginning), note, nil)
}

// putSecond is put for the first record of an empty store, as its second one: so the store knows that others came before. The note
// comes first, or a store that begins at record two would be one with a loss. It says that the record
// is only coming, or a power cut before it would leave a loss too. settle ends both cases.
func (s *files) putSecond(ctx context.Context, records [][]byte) error {
	if s.first != 1 || len(s.names) != 0 || len(s.stale) != 0 || len(records) != 1 {
		return fmt.Errorf("keepstore: a store with records cannot begin at another one: %w", ErrNotNext)
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.noteBeginning(ctx, comingMagic, 2); err != nil {
		s.err = fmt.Errorf("keepstore: %w: %w", ErrUncertain, err)
		return s.err
	}
	s.first = 2
	err := s.put(ctx, records)
	if err == nil {
		err = s.noteBeginning(ctx, beginningMagic, 2)
	}
	if err != nil {
		s.err = fmt.Errorf("keepstore: %w: %w", ErrUncertain, err)
		return s.err
	}
	return nil
}

// settle ends a putSecond that was cut, at the opening: the store begins at the record, or it is empty.
func (s *files) settle(ctx context.Context) error {
	if len(s.names) > 0 {
		return s.noteBeginning(ctx, beginningMagic, s.first)
	}
	s.first = 1
	if err := s.b.Unlink(ctx, path.Join(s.dir, beginning)); err != nil {
		return err
	}
	return s.b.SyncDir(ctx, s.dir)
}

// drop removes the first n records, never all, and what an earlier drop left. Behind an error of the disk the store is
// uncertain, as behind a put.
func (s *files) drop(ctx context.Context, n int) error {
	if n >= len(s.names) {
		n = len(s.names) - 1
	}
	if n <= 0 && len(s.stale) == 0 {
		return nil
	}
	ctx = context.WithoutCancel(ctx) // as a publication: a cut in between would make a sound store uncertain
	fail := func(err error) error {
		s.err = fmt.Errorf("keepstore: %w: %w", ErrUncertain, err)
		return s.err
	}
	if n > 0 {
		if err := s.noteBeginning(ctx, beginningMagic, s.first+n); err != nil {
			return fail(err)
		}
		for _, size := range s.sizes[:n] {
			s.bytes -= size
		}
		s.stale = append(s.stale, s.names[:n]...)
		s.first, s.names, s.sizes = s.first+n, slices.Clone(s.names[n:]), slices.Clone(s.sizes[n:])
	}
	for _, name := range s.stale {
		if err := s.b.Unlink(ctx, path.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail(err)
		}
	}
	if err := s.b.SyncDir(ctx, s.dir); err != nil {
		return fail(err)
	}
	s.stale = nil
	return nil
}

// DropOld removes the starts that nobody asks for any more: those before the one that the last agreed start was proven
// from. Each node noted that one as agreed before it said that it has the last one. So no recovery and no node of a
// later authority begins below it. The last agreed start and the one before it stay, and all behind them.
func (s *Starts) DropOld(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if s.last < 0 {
		return nil
	}
	from := s.last
	if p := s.kept[s.last].predecessor; p != nil {
		if from = s.at(*p); from < 0 {
			from = 0 // it went already, or it never came here
		}
	}
	s.agreed.mu.Lock()
	defer s.agreed.mu.Unlock()
	if s.agreed.err != nil {
		return s.agreed.err
	}
	// The notes go first. One whose start is gone would be a loss.
	notes := 0
	for notes < len(s.noted) && s.at(s.noted[notes]) < from {
		notes++
	}
	if err := s.agreed.drop(ctx, notes); err != nil {
		return err
	}
	s.noted = slices.Clone(s.noted[notes:])
	if err := s.drop(ctx, from); err != nil {
		return err
	}
	if from > 0 {
		s.kept, s.last = slices.Clone(s.kept[from:]), s.last-from
		s.recount()
	}
	return s.unlinkLoose(context.WithoutCancel(ctx))
}

// recount is behind a removal: the parts that no kept start has are loose.
func (s *Starts) recount() {
	named := map[string]bool{}
	parts := int64(0)
	for _, k := range s.kept {
		for name, size := range k.parts {
			if !named[name] {
				named[name] = true
				parts += size
			}
		}
	}
	for name := range s.named {
		if !named[name] {
			s.loose[name] = true
		}
	}
	s.named, s.bytes = named, parts
	for _, size := range s.sizes {
		s.bytes += size
	}
}

// ErrOver refuses the evidence of a takeover whose successor is over, and of which this store removed what it had.
var ErrOver = errors.New("the authority of this takeover is over, and its evidence was removed")

// DropOld removes the evidence of the takeovers before that of successor, whose own has to be here, or nothing goes. The
// caller has to know that nobody proves a start of those authorities any more, and that none of them can come again:
// so it is once every node keeps a start of successor.
func (s *Takeovers) DropOld(ctx context.Context, successor record.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	i := s.of(successor)
	if i < 0 {
		return nil
	}
	n := 0
	for slices.Contains(s.kept[i].predecessors, s.kept[n].successor) { // that of successor itself ends it
		n++
	}
	if err := s.drop(ctx, n); err != nil {
		return err
	}
	s.kept = slices.Clone(s.kept[n:])
	return nil
}
