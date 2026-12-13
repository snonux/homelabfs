package promise

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Retirement is the durable fact that an installed kind 19 superseded an
// authority of the node's generation over one volume (Takeover.md P1d;
// Backup-policy.md "Stale clients after an older coordination restore",
// mechanism 1). Loss is the SHA-256 of the exact kind-19 frame.
type Retirement struct {
	Lineage
	Successor record.UUID
	Loss      record.Hash
}

const (
	retiredMagic     = "HFSNPRR\x00"
	retiredName      = "retired.hfsr"
	retiredBodyBytes = 96
)

func (r *Retirement) refusal() error {
	return fmt.Errorf("%w: volume %v of generation %v superseded by %v", ErrRetired, r.Volume, r.Generation, r.Successor)
}

func (r Retirement) valid() bool {
	return r.Lineage.valid() && r.Successor.Valid() && r.Successor != r.Generation && r.Loss != (record.Hash{})
}

func encodeRetirementFile(r Retirement) ([]byte, error) {
	if !r.valid() {
		return nil, codecError("invalid retirement")
	}
	body := r.append(make([]byte, 0, retiredBodyBytes))
	return envelope(retiredMagic, append(append(body, r.Successor[:]...), r.Loss[:]...)), nil
}

func decodeRetirementFile(b []byte) (Retirement, error) {
	body, err := open(retiredMagic, b)
	if err != nil {
		return Retirement{}, err
	}
	if len(body) != retiredBodyBytes {
		return Retirement{}, codecError("retirement body")
	}
	r := Retirement{Lineage: readLineage(body)}
	copy(r.Successor[:], body[48:])
	copy(r.Loss[:], body[64:])
	if !r.valid() {
		return Retirement{}, codecError("invalid retirement")
	}
	return r, nil
}

// loadRetirement decodes a volume's retirement entry; the caller quarantines
// the volume on any error, which refuses at least as much as the entry.
func (s *Store) loadRetirement(ctx context.Context, l Lineage) (*Retirement, error) {
	b, err := s.read(ctx, lineageDir(l)+"/"+retiredName)
	if err != nil {
		return nil, err
	}
	r, err := decodeRetirementFile(b)
	if err != nil {
		return nil, err
	}
	if r.Lineage != l {
		return nil, codecError("retirement does not match its directory")
	}
	return &r, nil
}

// Retired returns a volume's retirement, if one is stored. It never blocks.
func (s *Store) Retired(l Lineage) (Retirement, bool) {
	v, err := s.view()
	if err != nil || v.volumes[l].retired == nil {
		return Retirement{}, false
	}
	return *v.volumes[l].retired, true
}

// Retire records that the kind-19 frame loss, which the node is installing,
// supersedes pred: loss must decode as a NormalLossRecovery of the node's
// cluster that names pred, an authority of the node's generation, among its
// predecessors and starts another generation. It retires exactly pred's
// volumes: a kind 19 is per closure, and other closures of the same node
// generation keep their authorities and promises. From each durable entry
// on, Closed and Promise refuse everything of the generation over that
// volume, whatever its epoch, in this and every later Store on the root.
//
// The caller retires before it installs the successor authority, once per
// predecessor the kind 19 names, and repeats the call when it finds the kind
// 19 again after a crash: volumes that already hold the same frame are
// skipped. If any volume is quarantined or already retired by another kind
// 19, nothing is written (ErrQuarantined, ErrRetired). Retire proves byte
// shape only; the caller verifies the loss graph (record.VerifyNormalLoss)
// and the approval.
func (s *Store) Retire(ctx context.Context, pred record.NormalAuthority, loss []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return err
	}
	successor, err := s.supersedes(pred, loss)
	if err != nil {
		return err
	}
	var todo []Retirement
	for _, nv := range pred.Volumes {
		r := Retirement{Lineage: Lineage{pred.Cluster, pred.RecoveryGeneration, nv.Volume}, Successor: successor, Loss: sha256.Sum256(loss)}
		switch v := s.volumes[r.Lineage]; {
		case v != nil && v.quarantined != nil:
			return v.quarantined
		case v != nil && v.retired != nil && *v.retired != r:
			return v.retired.refusal()
		case v == nil || v.retired == nil:
			todo = append(todo, r)
		}
	}
	for _, r := range todo {
		b, err := encodeRetirementFile(r)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if err := s.writeEntry(ctx, r.Lineage, retiredName, b); err != nil {
			return s.fail(err)
		}
		s.volume(r.Lineage).retired = &r
		s.publish() // this volume's entry and directory are synced
	}
	return nil
}

// supersedes binds a kind-19 frame to pred and the node's lineage and
// returns the frame's new generation.
func (s *Store) supersedes(pred record.NormalAuthority, loss []byte) (record.UUID, error) {
	if pred.Cluster != s.cfg.Cluster || pred.RecoveryGeneration != s.cfg.Generation {
		return record.UUID{}, ErrForeignGeneration
	}
	h, err := record.NormalAuthorityHash(pred)
	if err != nil || len(pred.Volumes) == 0 {
		return record.UUID{}, fmt.Errorf("%w: predecessor authority", ErrInvalid)
	}
	rec, err := record.DecodeNormal(loss)
	if err != nil {
		return record.UUID{}, fmt.Errorf("%w: loss frame: %v", ErrInvalid, err)
	}
	p, ok := rec.Payload.(record.NormalLossRecovery)
	if !ok {
		return record.UUID{}, fmt.Errorf("%w: not a kind-19 loss frame", ErrInvalid)
	}
	if rec.Stream.Cluster != s.cfg.Cluster {
		return record.UUID{}, ErrForeignGeneration
	}
	if p.NewGeneration == s.cfg.Generation || !slices.Contains(p.Predecessors, h) {
		return record.UUID{}, fmt.Errorf("%w: loss frame does not supersede this predecessor", ErrInvalid)
	}
	return p.NewGeneration, nil
}
