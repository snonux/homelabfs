package admit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// suffixRoot is the private tree of recovery-only suffix stages. Nothing
// reads it as journal state: installing it is EM16.
const suffixRoot = "recovery-gated-v2"

// maxSuffixFrame bounds one staged frame file.
const maxSuffixFrame = 64 << 20

// SuffixStage is the private staging of the ordered suffix frames a grant
// pins. Frame i is the file <dir>/<i>.frame, published by temporary file,
// sync, rename and directory sync, so a final name holds verified synced
// bytes. Coverage is derived from those files alone.
type SuffixStage struct {
	peer     *Peer
	backend  segment.Backend
	dir      string
	want     [][32]byte
	coverage uint64
}

// SuffixDirectory is the stage directory of one grant's staging identity.
func SuffixDirectory(cluster, staging em.UUID) string {
	return fmt.Sprintf("%s/%x/%x/suffix", suffixRoot, cluster, staging)
}

// frameHash is the exact-frame SHA-256 a RecordRef pins.
func frameHash(r em.RecordRef) [32]byte {
	if r.Encoding == em.EncodingNormal3 {
		return r.Normal.SHA256
	}
	return r.Frame.SHA256
}

// OpenSuffix opens the stage for want, the ordered frames to receive; each
// must be a transfer pin of the grant. It verifies every present file from
// index 0 and stops at the first missing one: that count is the coverage,
// never a remembered or reported maximum. A present file that fails its pin
// is ErrStagingBlocked and is left untouched.
func (p *Peer) OpenSuffix(ctx context.Context, backend segment.Backend, want []em.RecordRef) (*SuffixStage, error) {
	if err := p.staging(); err != nil {
		return nil, err
	}
	s := &SuffixStage{peer: p, backend: backend, dir: SuffixDirectory(p.grant.Cluster, p.grant.Staging)}
	for _, r := range want {
		if !slices.Contains(p.grant.TransferPins, r) {
			return nil, fmt.Errorf("%w: frame is not a transfer pin of the grant", ErrScope)
		}
		s.want = append(s.want, frameHash(r))
	}
	if err := mkdirAll(ctx, backend, s.dir); err != nil {
		return nil, err
	}
	for i := range s.want {
		data, err := readFrame(ctx, backend, s.name(uint64(i)))
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return nil, err
		}
		if sha256.Sum256(data) != s.want[i] {
			return nil, fmt.Errorf("%w: staged frame %d does not match its pin", ErrStagingBlocked, i)
		}
		s.coverage++
	}
	// A previous publish may have renamed the last frame but failed
	// to sync its name. Recheck before reporting any recovered coverage.
	if s.coverage != 0 {
		if err := backend.SyncDir(ctx, s.dir); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *SuffixStage) name(i uint64) string { return fmt.Sprintf("%s/%020d.frame", s.dir, i) }

// Coverage is the number of leading frames that are durable and verified.
// The sender resumes at this index.
func (s *SuffixStage) Coverage() uint64 { return s.coverage }

// Complete reports whether every wanted frame is durable and verified.
func (s *SuffixStage) Complete() bool { return s.coverage == uint64(len(s.want)) }

// Accept stages frame index. Only index == Coverage is written: a higher
// index is ErrGap, a lower one is a no-op if the bytes are the pinned frame.
// Empty or different bytes are ErrMismatch and nothing is written.
func (s *SuffixStage) Accept(ctx context.Context, index uint64, frame []byte) error {
	if err := s.peer.staging(); err != nil {
		return err
	}
	switch {
	case index >= uint64(len(s.want)):
		return fmt.Errorf("%w: frame %d of %d", ErrScope, index, len(s.want))
	case index > s.coverage:
		return fmt.Errorf("%w: frame %d, durable coverage %d", ErrGap, index, s.coverage)
	case len(frame) == 0 || len(frame) > maxSuffixFrame || sha256.Sum256(frame) != s.want[index]:
		return fmt.Errorf("%w: frame %d", ErrMismatch, index)
	case index < s.coverage:
		return nil
	}
	if err := publishFrame(ctx, s.backend, s.dir, s.name(index), frame); err != nil {
		return err
	}
	s.coverage++
	return nil
}

// publishFrame writes data to a temporary file, syncs it, renames it to
// name (absent: index == coverage) and syncs the directory.
func publishFrame(ctx context.Context, b segment.Backend, dir, name string, data []byte) error {
	tmp := name + ".tmp"
	if err := b.Unlink(ctx, tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := b.Open(ctx, tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if n, err := f.WriteAt(ctx, data, 0); err != nil || n != len(data) {
		return errors.Join(io.ErrShortWrite, err, f.Close())
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		return err
	}
	if err := b.Rename(ctx, tmp, name); err != nil {
		return err
	}
	return b.SyncDir(ctx, dir)
}

// readFrame reads one staged frame file in full.
func readFrame(ctx context.Context, b segment.Backend, name string) (_ []byte, retErr error) {
	f, err := b.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, errors.New("admit: staging needs descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if info.Size > maxSuffixFrame {
		return nil, fmt.Errorf("%w: %s too large", ErrStagingBlocked, name)
	}
	data := make([]byte, int(info.Size))
	if n, err := f.ReadAt(ctx, data, 0); err != nil && (!errors.Is(err, io.EOF) || n != len(data)) {
		return nil, err
	}
	return bytes.Clone(data), nil
}

// mkdirAll creates every missing private component of dir and syncs each
// parent, including names left by a previous attempt before its sync.
func mkdirAll(ctx context.Context, b segment.Backend, dir string) error {
	cur := "."
	for _, part := range strings.Split(dir, "/") {
		next := path.Join(cur, part)
		err := b.Mkdir(ctx, next, 0o700)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := b.SyncDir(ctx, cur); err != nil {
			return err
		}
		cur = next
	}
	return nil
}
