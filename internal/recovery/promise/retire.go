package promise

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Retirement is the durable fact that an installed kind 19 superseded a
// recovery generation (predecessor-generation retirement, Backup-policy.md
// "Stale clients after an older coordination restore", mechanism 1). Loss is
// the SHA-256 of the exact kind-19 frame.
type Retirement struct {
	Cluster, Generation, Successor record.UUID
	Loss                           record.Hash
}

const (
	retiredMagic     = "HFSNPRR\x00"
	retiredName      = "retired.hfsr"
	retiredBodyBytes = 80
)

// retiredState is the node's own generation's retirement. damaged is set when
// the entry exists but does not decode: the generation stays retired.
type retiredState struct {
	r       Retirement
	damaged error
}

func (st *retiredState) refusal() error {
	if st.damaged != nil {
		return fmt.Errorf("%w: damaged retirement entry: %v", ErrRetired, st.damaged)
	}
	return fmt.Errorf("%w: generation %v superseded by %v", ErrRetired, st.r.Generation, st.r.Successor)
}

func generationDir(c, g record.UUID) string {
	return storeRoot + "/" + c.String() + "/" + g.String()
}

func (r Retirement) valid() bool {
	return r.Cluster.Valid() && r.Generation.Valid() && r.Successor.Valid() && r.Successor != r.Generation && r.Loss != (record.Hash{})
}

func encodeRetirementFile(r Retirement) ([]byte, error) {
	if !r.valid() {
		return nil, codecError("invalid retirement")
	}
	body := make([]byte, 0, retiredBodyBytes)
	body = append(append(append(body, r.Cluster[:]...), r.Generation[:]...), r.Successor[:]...)
	return envelope(retiredMagic, append(body, r.Loss[:]...)), nil
}

func decodeRetirementFile(b []byte) (Retirement, error) {
	body, err := open(retiredMagic, b)
	if err != nil {
		return Retirement{}, err
	}
	if len(body) != retiredBodyBytes {
		return Retirement{}, codecError("retirement body")
	}
	var r Retirement
	copy(r.Cluster[:], body)
	copy(r.Generation[:], body[16:])
	copy(r.Successor[:], body[32:])
	copy(r.Loss[:], body[48:])
	if !r.valid() {
		return Retirement{}, codecError("invalid retirement")
	}
	return r, nil
}

// loadGeneration lists one generation directory: its volume directories and
// at most one retirement entry (a leftover temporary of one is ignored). Any
// other entry fails the whole load closed. Only the node's own generation's
// retirement is decoded; no other generation is ever admitted.
func (s *Store) loadGeneration(ctx context.Context, c, g record.UUID) ([]record.UUID, error) {
	dir := generationDir(c, g)
	entries, err := s.list(ctx, dir)
	if err != nil {
		return nil, err
	}
	var dirs []vfs.Entry
	for _, e := range entries {
		switch {
		case e.Name == retiredName+tmpSuffix && e.Info.Mode.IsRegular():
		case e.Name != retiredName:
			dirs = append(dirs, e)
		case !e.Info.Mode.IsRegular():
			return nil, fmt.Errorf("promise store: unexpected entry %s/%s", dir, e.Name)
		case c == s.cfg.Cluster && g == s.cfg.Generation:
			s.retired = s.loadRetirement(ctx, dir)
		}
	}
	return uuidDirs(dir, dirs)
}

// loadRetirement decodes the node's own retirement entry. A damaged entry
// still retires: the entry is only ever renamed into place complete.
func (s *Store) loadRetirement(ctx context.Context, dir string) *retiredState {
	b, err := s.read(ctx, dir+"/"+retiredName)
	if err != nil {
		return &retiredState{damaged: err}
	}
	r, err := decodeRetirementFile(b)
	if err == nil && (r.Cluster != s.cfg.Cluster || r.Generation != s.cfg.Generation) {
		err = codecError("retirement does not match its directory")
	}
	if err != nil {
		return &retiredState{damaged: err}
	}
	return &retiredState{r: r}
}

// Retired returns the node's generation's retirement, if a readable one is
// stored. A damaged entry reports false here but still refuses in Closed.
// It never blocks.
func (s *Store) Retired() (Retirement, bool) {
	v, err := s.view()
	if err != nil || v.retired == nil || v.retired.damaged != nil {
		return Retirement{}, false
	}
	return v.retired.r, true
}

// Retire records that the kind-19 frame loss, which the node is installing,
// supersedes the node's generation: loss must decode as a NormalLossRecovery
// of the node's cluster that names pred, an authority of the node's
// generation, among its predecessors and starts another generation. From the
// durable entry on, Closed and Promise refuse everything of the generation,
// whatever its epoch, in this and every later Store on the root. The caller
// retires before it installs the successor authority and repeats the call
// when it finds the kind 19 again after a crash: the same frame is a no-op,
// another kind 19 for the generation is refused (ErrRetired). Retire proves
// byte shape only; the caller verifies the loss graph
// (record.VerifyNormalLoss) and the approval.
func (s *Store) Retire(ctx context.Context, pred record.NormalAuthority, loss []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	r, err := s.retirement(pred, loss)
	if err != nil {
		return err
	}
	if s.retired != nil {
		if s.retired.damaged == nil && s.retired.r == r {
			return nil
		}
		return s.retired.refusal()
	}
	b, err := encodeRetirementFile(r)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := s.writeFile(ctx, generationDir(r.Cluster, r.Generation), retiredName, b); err != nil {
		return s.fail(err)
	}
	s.retired = &retiredState{r: r}
	s.publish() // the retirement entry and its directory are synced
	return nil
}

// retirement binds a kind-19 frame to pred and the node's lineage.
func (s *Store) retirement(pred record.NormalAuthority, loss []byte) (Retirement, error) {
	if pred.Cluster != s.cfg.Cluster || pred.RecoveryGeneration != s.cfg.Generation {
		return Retirement{}, ErrForeignGeneration
	}
	h, err := record.NormalAuthorityHash(pred)
	if err != nil {
		return Retirement{}, fmt.Errorf("%w: predecessor authority: %v", ErrInvalid, err)
	}
	rec, err := record.DecodeNormal(loss)
	if err != nil {
		return Retirement{}, fmt.Errorf("%w: loss frame: %v", ErrInvalid, err)
	}
	p, ok := rec.Payload.(record.NormalLossRecovery)
	if !ok {
		return Retirement{}, fmt.Errorf("%w: not a kind-19 loss frame", ErrInvalid)
	}
	if rec.Stream.Cluster != s.cfg.Cluster {
		return Retirement{}, ErrForeignGeneration
	}
	if p.NewGeneration == s.cfg.Generation || !slices.Contains(p.Predecessors, h) {
		return Retirement{}, fmt.Errorf("%w: loss frame does not supersede this predecessor", ErrInvalid)
	}
	return Retirement{Cluster: s.cfg.Cluster, Generation: s.cfg.Generation, Successor: p.NewGeneration, Loss: sha256.Sum256(loss)}, nil
}
