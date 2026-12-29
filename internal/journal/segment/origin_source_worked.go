package segment

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrWorkEnded refuses a frame behind EndWork. Nothing was written, and the source goes on.
var ErrWorkEnded = errors.New("this journal was sealed for the report of a takeover and takes no more work")

// EndWork ends the work of a node's own stream for the life of this source (step S1 of a takeover, task ad5,
// T8). A sealed report includes every frame that is there, so none may come after it, whoever writes: not every
// writer has a right that a step stops. An append that runs is waited for, no longer than ctx. Only what a
// recovery itself writes is taken behind it, see RecoveryKind.
func (s *OriginSource) EndWork(ctx context.Context) error {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return err
	}
	defer s.mu.Unlock()
	s.worked = true
	return nil
}

// RecoveryKind reports whether a frame of kind is written by the steps of a takeover alone: the reports and what
// a recovery makes of them. None of them says anything new of the old authority's slots.
func RecoveryKind(kind uint16) bool {
	switch kind {
	case record.NormalCloseKind, record.NormalForwardedReportKind, record.NormalRecoveryKind, record.NormalTransitionManifestKind:
		return true
	}
	return false
}

func (s *OriginSource) afterWork(ref record.NormalRef) error {
	if s.worked && !RecoveryKind(ref.Kind) {
		return fmt.Errorf("frame %d of kind %d: %w", ref.Sequence, ref.Kind, ErrWorkEnded)
	}
	return nil
}

// SyncDirectory makes durable what lies in dir, the directory of a journal that was only looked at. A look also
// shows what a killed writer had not synced, and a report says of each frame that it is durable. No journal is
// opened or changed.
func SyncDirectory(ctx context.Context, backend Backend, dir string) error {
	names, err := readNames(ctx, backend, dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := syncExisting(ctx, backend, dir+"/"+name, nil); err != nil {
			return err
		}
	}
	return backend.SyncDir(ctx, dir)
}
