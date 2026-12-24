package book

import (
	"context"
	"errors"
	"fmt"
	"os"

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
// Not noticed: both files lost, or both directories set back together, as by a
// rollback of a pool that holds the two. A decision is in no stream, so losing one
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
	log, err := barrier.OpenLog(ctx, b.streams, b.letGoName(), b.log.Stream())
	if err != nil {
		return fmt.Errorf("snapshot book: records let go: %w", err)
	}
	for _, e := range log.Entries() {
		if e.Kind != letGoKind || len(e.Body) == 0 || len(e.Body)%len(record.Hash{}) != 0 {
			return errors.Join(fmt.Errorf("snapshot book: records let go: unknown entry %d", e.Ref.Sequence), log.Close())
		}
		b.noteLetGo(e.Body)
	}
	b.letGoLog = log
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

// missingLocked returns how many records that were let go the book lacks.
func (b *Book) missingLocked() int {
	if len(b.letGo) == 0 {
		return 0
	}
	held := map[record.Hash]bool{}
	for _, ref := range b.at {
		held[ref.SHA256] = true
	}
	n := 0
	for h := range b.letGo {
		if !held[h] {
			n++
		}
	}
	return n
}

// scanLetGo begins a scan of the streams in backend.
func (b *Book) scanLetGo(ctx context.Context, backend segment.Backend) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.streams = backend
	return b.openLetGoLocked(ctx, false)
}
