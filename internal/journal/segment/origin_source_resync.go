package segment

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// errResyncInstalled poisons a source whose files a resync install changed;
// the caller reopens it to see the anchored layout.
var errResyncInstalled = errors.New("origin source changed by a resync install; reopen")

// ResyncInstall is E5 install step 2 for one copy (docs/spec/Checkpoints.md
// "E5. Resync transition and chunked, resumable staging"): Through and
// LastHash are the pinned checkpoint's Sources[s].Through and the SHA-256 of
// the frame at Through, Policy the BASELINE_REQUIRED ReplicaPolicy ref that is
// the anchor's basis and Checkpoint the closure checkpoint digest D.
//
// The seal and the anchor are written to OriginSpool as tmp-<TempName()>,
// synced, and renamed into the stream directory without replacing, so a crash never leaves a torn seal or
// anchor in the stream (decided 2026-12-12 under the owner's delegation; the
// owner may override). Failpoint, when set, is called after each durable step
// and may abort the install there (crash tests only).
type ResyncInstall struct {
	Through    uint64
	LastHash   [sha256.Size]byte
	Policy     record.NormalRef
	Checkpoint [sha256.Size]byte
	TempName   func() string
	Failpoint  func(string) error
}

// InstallResync seals the open nonempty last instance (the install-time short
// seal) and then writes a RESYNC anchor with index 1 + max(highest present
// instance index, highest anchor index), or 0 when the copy has neither, and
// first sequence Through+1. It returns false and writes nothing when the
// authoritative anchor already has this basis (crash retry) or when the
// copy's last retained sequence already reaches Through. An install whose
// short seal or anchor the opener would not accept any more is refused with
// ErrLimit before it writes, and the copy stays usable. After it writes
// anything the source refuses further use and must be reopened.
func (s *OriginSource) InstallResync(ctx context.Context, in ResyncInstall) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, s.err
	}
	if in.Through == 0 || in.TempName == nil {
		return false, fmt.Errorf("origin source resync install: incomplete request")
	}
	if n := len(s.anchors); n > 0 {
		top := s.anchors[n-1]
		if top.Basis == AnchorResync && top.Ref == in.Policy && top.Checkpoint == in.Checkpoint {
			return false, nil
		}
	}
	if s.next-1 >= in.Through {
		return false, nil
	}
	short := s.next > s.openFirst
	if len(s.anchors) >= s.maxAnchors || short && s.sealFiles()+1 >= s.instances {
		return false, fmt.Errorf("origin source resync install: %d anchors, %d seals: %w", len(s.anchors), s.sealFiles(), ErrLimit)
	}
	s.err = errResyncInstalled
	if short {
		seal := originSeal{index: s.base + uint64(len(s.sealed)), first: s.openFirst, last: s.next - 1, bytes: uint64(s.openBytes)}
		copy(seal.sha256[:], s.openHash.Sum(nil))
		if err := s.publish(ctx, in, originSealName(int(seal.index)), seal.encode()); err != nil {
			return false, err
		}
		s.sealed = append(s.sealed, seal)
		if err := failpoint(in, "seal"); err != nil {
			return false, err
		}
	}
	anchor, err := EncodeOriginAnchor(OriginAnchor{Index: s.nextAnchorIndex(), First: in.Through + 1, LastHash: in.LastHash, Basis: AnchorResync, Ref: in.Policy, Checkpoint: in.Checkpoint})
	if err != nil {
		return false, err
	}
	a, _ := DecodeOriginAnchor(anchor)
	if err := s.publish(ctx, in, OriginAnchorName(a.Index), anchor); err != nil {
		return false, err
	}
	return true, failpoint(in, "anchor")
}

// nextAnchorIndex is 1 + max(highest present instance index, highest anchor
// index), or 0 when the copy holds neither.
func (s *OriginSource) nextAnchorIndex() uint64 {
	var top uint64
	found := false
	note := func(i uint64) {
		if !found || i > top {
			top, found = i, true
		}
	}
	for _, seal := range s.lower {
		note(seal.index)
	}
	for _, seal := range s.sealed {
		note(seal.index)
	}
	for _, a := range s.anchors {
		note(a.Index)
	}
	if !found {
		return 0
	}
	return top + 1
}

func failpoint(in ResyncInstall, point string) error {
	if in.Failpoint == nil {
		return nil
	}
	return in.Failpoint(point)
}

// publish writes one file of the install through its spool.
func (s *OriginSource) publish(ctx context.Context, in ResyncInstall, name string, data []byte) error {
	return PublishOriginFile(ctx, s.backend, s.stream, name, data, "tmp-"+in.TempName(), in.Failpoint)
}
