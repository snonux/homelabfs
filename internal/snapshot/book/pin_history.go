package book

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// This local entry never changes the item count, pair or decisions.
const itemPinDoubt = itemPair + 1

var ErrPinDoubt = errors.New("snapshot book: a forgotten set may still pin frames")

type pinHistory struct {
	fs               vfs.FS
	file             string
	enabled, scanned bool
	marked, pending  bool
}

// A damaged book cannot warn about its own missing tail with an append:
// appending first removes the tail. Persist a separate empty file before
// that repair. Its presence always means doubt, even after a failed append.
func (b *Book) finishBookReplay(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.pins.enabled || b.pins.marked {
		return b.log.FinishReplay(ctx)
	}
	flags := os.O_WRONLY
	if b.log.Dropped() != 0 {
		flags = os.O_WRONLY | os.O_CREATE
	}
	f, err := b.pins.fs.Open(ctx, b.pins.file, flags, 0o600)
	if errors.Is(err, os.ErrNotExist) && b.log.Dropped() == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		return err
	}
	if err := b.pins.fs.SyncDir(ctx, path.Dir(b.pins.file)); err != nil {
		return err
	}
	return b.markPinDoubtLocked(ctx)
}

// ScanWithPinHistory replaces Scan at startup when testing retention.
// Persist signs of loss before adding back records that could hide them.
// Older readers refuse a marked book. Only daemon tests select this scan.
func (b *Book) ScanWithPinHistory(ctx context.Context, backend segment.Backend, skip record.UUID) error {
	b.mu.Lock()
	if b.streams != nil || b.pins.enabled {
		b.mu.Unlock()
		return errors.New("snapshot book: pin history needs the initial scan")
	}
	b.pins.enabled = true
	b.mu.Unlock()
	if err := b.Scan(ctx, backend, skip); err != nil {
		return err
	}
	b.mu.Lock()
	b.pins.scanned = true
	b.mu.Unlock()
	return nil
}

// LocalPinHistoryError reports local evidence of lost records. Even a clean
// scan cannot rule out a lost book and note with no previous stream left,
// or sets known only to another node. It cannot authorize a lease.
func (b *Book) LocalPinHistoryError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.pins.scanned || b.pins.marked || b.pins.pending || len(b.lacks) != 0 || b.want > uint64(len(b.items)) {
		return ErrPinDoubt
	}
	return nil
}

func (b *Book) checkBeforeRecovery(ctx context.Context, streams []record.OriginStream, skip record.UUID) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.pins.enabled {
		return nil
	}
	if len(b.lacks) != 0 || b.want > uint64(len(b.items)) || b.log.Dropped() != 0 || b.noteErr != nil {
		return b.markPinDoubtLocked(ctx)
	}
	if len(b.log.Entries()) == 0 {
		for _, s := range streams {
			if s.Journal != skip {
				return b.markPinDoubtLocked(ctx)
			}
		}
	}
	return nil
}

func (b *Book) recoverRecord(ctx context.Context, ref record.NormalRef, frame []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pins.enabled && b.at[position{ref.Stream, ref.Sequence}] != ref {
		if err := b.markPinDoubtLocked(ctx); err != nil {
			return err
		}
	}
	return b.putLocked(ctx, item{record.SnapshotItemRecord, bytes.Clone(frame)}, 0)
}

func (b *Book) notePartnerLoss(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.markPinDoubtLocked(ctx)
}

func (b *Book) markPinDoubtLocked(ctx context.Context) error {
	if !b.pins.enabled || b.pins.marked {
		return nil
	}
	b.pins.pending = true
	if _, err := b.log.Append(ctx, b.self, uint16(itemPinDoubt), make([]byte, 8)); err != nil {
		return fmt.Errorf("snapshot book: record pin doubt: %w", err)
	}
	b.pins.marked, b.pins.pending = true, false
	return nil
}
