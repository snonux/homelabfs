package segment

import (
	"context"
	"fmt"
)

// Reopen replaces this source's verified view with a full reopen of its
// directory (task 105). A trim (retention.Trim) unlinks instances behind the
// view and needs a reopen, but the creator, the sender and the trim share one
// OriginSource, and a second one on the same directory is not allowed. Appends
// and new reads wait until it returns; a read already at its file goes on. The reopen verifies every retained byte
// under the source's own limits and must end at exactly the same open
// instance: a trim never changes the tail. Any failure, a canceled context
// included, poisons the source like an uncertain append, so nothing is
// appended over a layout that did not verify. A poisoned source is not healed.
// Cursors taken before a trim may point below the new base: take new ones.
func (s *OriginSource) Reopen(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	fresh, err := OpenRollingOriginSource(ctx, s.backend, s.stream, OriginLimits{Instance: s.limit, Instances: s.instances, Anchors: s.maxAnchors, Roll: s.roll})
	if err == nil && (fresh.next != s.next || fresh.openFirst != s.openFirst || fresh.openBytes != s.openBytes) {
		err = fmt.Errorf("origin source tail changed across a reopen: %w", ErrCorrupt)
	}
	if err != nil {
		s.err = err
		return err
	}
	freed := fresh.sealFiles() < s.sealFiles()
	s.first, s.base = fresh.first, fresh.base
	s.anchors, s.lower, s.sealed = fresh.anchors, fresh.lower, fresh.sealed
	s.partial, s.openHash, s.ghosts = fresh.partial, fresh.openHash, 0 // the open synced the directory
	s.forgetReleased()
	if freed {
		s.renewCheckpointRoom()
	}
	return nil
}

// Remnant reports whether the last open or Reopen found an instance that an
// interrupted trim left partly unlinked. No instance list names it.
func (s *OriginSource) Remnant() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.partial
}
