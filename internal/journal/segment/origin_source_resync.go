package segment

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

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
// Spool is a private directory outside every stream tree. The seal and the
// anchor are written there as tmp-<TempName()>, synced, and renamed into the
// stream directory without replacing, so a crash never leaves a torn seal or
// anchor in the stream (decided 2026-12-12 under the owner's delegation; the
// owner may override). Failpoint, when set, is called after each durable step
// and may abort the install there (crash tests only).
type ResyncInstall struct {
	Through    uint64
	LastHash   [sha256.Size]byte
	Policy     record.NormalRef
	Checkpoint [sha256.Size]byte
	Spool      string
	TempName   func() string
	Failpoint  func(string) error
}

// InstallResync seals the open nonempty last instance (the install-time short
// seal) and then writes a RESYNC anchor with index 1 + max(highest present
// instance index, highest anchor index), or 0 when the copy has neither, and
// first sequence Through+1. It returns false and writes nothing when the
// authoritative anchor already has this basis (crash retry) or when the
// copy's last retained sequence already reaches Through. After it writes
// anything the source refuses further use and must be reopened.
func (s *OriginSource) InstallResync(ctx context.Context, in ResyncInstall) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return false, s.err
	}
	if in.Through == 0 || in.Spool == "" || in.TempName == nil {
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
	s.err = errResyncInstalled
	if s.next > s.openFirst {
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

// publish writes data to a synced spool tmp file, renames it into the stream
// directory under name (refusing to replace an existing name) and syncs the
// stream directory. An identical existing file is accepted. The refusal is
// Stat then Rename, which holds only because s.mu and the caller's single
// writer for the stream exclude any other creator of the name.
func (s *OriginSource) publish(ctx context.Context, in ResyncInstall, name string, data []byte) error {
	dir := OriginDirectory(s.stream)
	target := dir + "/" + name
	if _, err := s.backend.Stat(ctx, target); err == nil {
		return s.matchExisting(ctx, target, data)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := in.Spool + "/tmp-" + in.TempName()
	if err := writeSynced(ctx, s.backend, tmp, data); err != nil {
		return err
	}
	if err := failpoint(in, "tmp:"+name); err != nil {
		return err
	}
	if err := s.backend.Rename(ctx, tmp, target); err != nil {
		return err
	}
	if err := failpoint(in, "link:"+name); err != nil {
		return err
	}
	// A rename across directories is durable only once both parents are
	// synced; until then a crash may undo it.
	if err := s.backend.SyncDir(ctx, dir); err != nil {
		return err
	}
	return s.backend.SyncDir(ctx, in.Spool)
}

func (s *OriginSource) matchExisting(ctx context.Context, name string, data []byte) (retErr error) {
	f, err := s.backend.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	got := make([]byte, len(data)+1)
	n, err := f.ReadAt(ctx, got, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if string(got[:n]) != string(data) {
		return fmt.Errorf("origin source resync install: %s differs: %w", name, ErrCorrupt)
	}
	return s.backend.SyncDir(ctx, OriginDirectory(s.stream))
}

// writeSynced creates name exclusively, writes data and syncs the file.
func writeSynced(ctx context.Context, b Backend, name string, data []byte) (retErr error) {
	f, err := b.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	n, err := f.WriteAt(ctx, data, 0)
	if err != nil {
		return err
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return f.Sync(ctx)
}
