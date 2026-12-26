package book

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// Which records only the book still holds (review of qb5, Q1). Once Durable
// said that the book has a record, a trim may remove it from this node's stream.
// A book file that is then lost, cut at its last entry or replaced by an older
// one opens as a sound book without that record. So Durable first writes the
// record's hash into a second file, beside the streams and not beside the book.
// A later start finds it there and knows what the book must hold (missingLocked).
//
// It names each record and does not only count them. An older book gets back from
// the stream what is still there, and could so reach the count without the one
// that is gone.
//
// A note that is damaged or lost while the book is sound is written again at the next
// start (mendNote).
//
// Not noticed: both files lost before a start could do so, or both directories set back
// together, as by a rollback of a pool that holds the two. A decision is in no stream, so losing one
// with the book file is not noticed either, with or without trims.

// letGoKind marks an entry of the file: frame hashes, one after another.
const letGoKind = 1

// letGoBatch hashes fit in one entry.
const letGoBatch = 1024

func (b *Book) letGoName() string { return "snapshot-let-go-" + b.volume.String() + ".log" }

// openLetGoLocked reads the file. Without create a missing one is left missing:
// nothing was let go.
func (b *Book) openLetGoLocked(ctx context.Context, create bool) error {
	if b.letGoLog != nil {
		return nil
	}
	if b.streams == nil {
		return errors.New("snapshot book: the streams were not scanned")
	}
	if !create {
		if _, err := b.streams.Stat(ctx, b.letGoName()); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return fmt.Errorf("snapshot book: records let go: %w", err)
		}
	}
	log, err := barrier.OpenLogKeepingTail(ctx, b.streams, b.letGoName(), b.log.Stream())
	if err != nil {
		return fmt.Errorf("snapshot book: records let go: %w", err)
	}
	if log.Dropped() != 0 {
		if err := b.markPinDoubtLocked(ctx); err != nil {
			return errors.Join(err, log.Close())
		}
		if err := log.FinishReplay(ctx); err != nil {
			return errors.Join(err, log.Close())
		}
	}
	for _, e := range log.Entries() {
		if e.Kind != letGoKind || len(e.Body) == 0 || len(e.Body)%len(record.Hash{}) != 0 {
			return errors.Join(fmt.Errorf("snapshot book: records let go: unknown entry %d", e.Ref.Sequence), log.Close())
		}
		b.noteLetGo(e.Body)
	}
	b.letGoLog = log
	if n := log.Dropped(); n > 0 {
		b.noteErr = fmt.Errorf("snapshot book: the last entry of the note about records let go (%s) was incomplete or damaged and is dropped, %d bytes", b.letGoName(), n)
	}
	b.lacks = b.lackingLocked()
	return nil
}

func (b *Book) noteLetGo(hashes []byte) {
	for len(hashes) > 0 {
		var h record.Hash
		hashes = hashes[copy(h[:], hashes):]
		b.letGo[h] = true
	}
}

// letGoLocked makes durable that refs, which the book holds, may leave the
// stream. It returns how many of them, from the first on, may.
func (b *Book) letGoLocked(ctx context.Context, refs []record.NormalRef) int {
	for n := 0; n < len(refs); {
		if b.letGo[refs[n].SHA256] {
			n++
			continue
		}
		var hashes []byte
		for _, ref := range refs[n:min(len(refs), n+letGoBatch)] {
			hashes = append(hashes, ref.SHA256[:]...)
		}
		if b.openLetGoLocked(ctx, true) != nil {
			return n
		}
		if _, err := b.letGoLog.Append(context.WithoutCancel(ctx), b.self, letGoKind, hashes); err != nil {
			return n
		}
		b.noteLetGo(hashes)
	}
	return len(refs)
}

// lackingLocked compares every record that was let go with the book. That is done once,
// when the note is read: later the book only grows, and only what it holds is let go.
func (b *Book) lackingLocked() map[record.Hash]bool {
	out := map[record.Hash]bool{}
	if len(b.letGo) == 0 {
		return out
	}
	held := map[record.Hash]bool{}
	for _, ref := range b.at {
		held[ref.SHA256] = true
	}
	for h := range b.letGo {
		if !held[h] {
			out[h] = true
		}
	}
	return out
}

// mendNote notes again every record of this node's earlier lifetimes that the book holds
// and no stream does (streamed: what the scan found in them all). Only the note could
// have let it go, so the note was lost or damaged. Writing is safe whatever the
// reason: the book has the record durably, and the note asks for no more than that.
// If the note write fails the start goes on and Durable lets nothing go until
// it succeeds. An opted-in warning must succeed before the repair begins.
func (b *Book) mendNote(ctx context.Context, streamed map[record.Hash]bool, present record.UUID) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for at, ref := range b.at {
		if at.stream.Origin == b.self.Node && at.stream.Journal != present && !streamed[ref.SHA256] && !b.letGo[ref.SHA256] {
			b.renote = append(b.renote, ref)
		}
	}
	n := len(b.renote)
	if n == 0 {
		return nil
	}
	if err := b.markPinDoubtLocked(ctx); err != nil {
		return err
	}
	slices.SortFunc(b.renote, func(x, y record.NormalRef) int { return slices.Compare(x.SHA256[:], y.SHA256[:]) })
	what := "they are noted again"
	if left := b.renoteLocked(ctx); left > 0 {
		what = fmt.Sprintf("%d could not be noted again, and until they are no trim takes a snapshot record", left)
	}
	b.noteErr = errors.Join(b.noteErr, fmt.Errorf("snapshot book: the note about records let go (%s) lacked %d that only the book holds; %s", b.letGoName(), n, what))
	return nil
}

// renoteLocked writes what mendNote found and returns how many are left.
func (b *Book) renoteLocked(ctx context.Context) int {
	b.renote = b.renote[b.letGoLocked(ctx, b.renote):]
	return len(b.renote)
}

// NoteFault returns what Scan found wrong with the note, also when it is mended.
func (b *Book) NoteFault() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.noteErr
}

// scanLetGo begins a scan of the streams in backend.
func (b *Book) scanLetGo(ctx context.Context, backend segment.Backend) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.streams = backend
	return b.openLetGoLocked(ctx, false)
}
