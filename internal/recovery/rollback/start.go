package rollback

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// Start is the record of a rollback that lies beside the authority file of each node, beside the base. A writes the two frames of it as the first two
// of its stream. With the base it proves that the authority began with these files and no others.
type Start struct {
	Open, Loss   []byte   // OriginOpen and kind 19 (record.NormalLossRecovery), as A has them
	Predecessors [][]byte // the authorities that the rollback ended (record.EncodeNormalAuthority)
}

// ErrStart: these bytes are not a whole start record, or not the one of this authority and these files.
var ErrStart = errors.New("rollback: not the start record of this authority")

const startMagic = "HOMELABFS-ROLLBACK-START/1\n"

// Encode gives the same bytes for the same record.
func (s Start) Encode() ([]byte, error) {
	var raw bytes.Buffer
	raw.WriteString(startMagic)
	if err := gob.NewEncoder(&raw).Encode(s); err != nil {
		return nil, fmt.Errorf("rollback: the start record: %w", err)
	}
	sum := sha256.Sum256(raw.Bytes())
	return append(raw.Bytes(), sum[:]...), nil
}

// DecodeStart reads what Encode wrote.
func DecodeStart(raw []byte) (s Start, err error) {
	body := len(raw) - sha256.Size
	if body < len(startMagic) || string(raw[:len(startMagic)]) != startMagic || sha256.Sum256(raw[:body]) != [sha256.Size]byte(raw[body:]) {
		return s, fmt.Errorf("%w: it is cut off, damaged, or something else", ErrStart)
	}
	if err := gob.NewDecoder(bytes.NewReader(raw[len(startMagic):body])).Decode(&s); err != nil {
		return s, fmt.Errorf("%w: %w", ErrStart, err)
	}
	return s, nil
}

// Seed is the entry in the FenceLineage of a restored authority that names what it begins with: the transition, the view and the approved plan.
func Seed(transition record.UUID, view, plan record.Hash) record.Hash {
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-RESTORED-AUTHORITY/1\x00"))
	_, _ = h.Write(transition[:])
	_, _ = h.Write(view[:])
	_, _ = h.Write(plan[:])
	return record.Hash(h.Sum(nil))
}

// Verify holds the record, the view and the restored authority a to each other. It proves nothing about an approval or a fence.
func (s Start) Verify(a record.NormalAuthority, v *nextview.View) (record.NormalLossRecovery, error) {
	bad := func(format string, args ...any) (record.NormalLossRecovery, error) {
		return record.NormalLossRecovery{}, fmt.Errorf("%w: %w", ErrStart, fmt.Errorf(format, args...))
	}
	if !record.RestoredAuthority(a) || len(a.Volumes) != 1 {
		return bad("%w: the authority is not that of a rollback of one volume", fsapi.Stale)
	}
	predecessors := make([]record.NormalAuthority, 0, len(s.Predecessors))
	hashes := make([]record.Hash, 0, len(s.Predecessors)+1)
	for _, raw := range s.Predecessors {
		p, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			return bad("a predecessor: %w", err)
		}
		h, err := record.NormalAuthorityHash(p)
		if err != nil {
			return bad("a predecessor: %w", err)
		}
		if len(p.Volumes) != 1 || p.Volumes[0].Volume != a.Volumes[0].Volume || p.Cluster != a.Cluster || p.Closure != a.Closure || !record.KeepsSettings(a, p) {
			return bad("%w: predecessor %x is of another volume, or has other settings", fsapi.Stale, h[:6])
		}
		predecessors, hashes = append(predecessors, p), append(hashes, h)
	}
	loss, err := record.VerifyNormalLoss(s.Open, s.Loss, a, predecessors)
	if err != nil {
		return bad("%w", err)
	}
	if want := sorted(hashes); !slices.Equal(want, loss.Predecessors) {
		return bad("%w: it has other predecessors than its loss names", fsapi.Stale)
	}
	old := v.Old()
	if h, err := record.NormalAuthorityHash(old); err != nil || !slices.Contains(hashes, h) {
		return bad("%w: the files are of an authority that the loss does not name", fsapi.Stale)
	}
	through, cut := v.Through()
	if len(loss.Cuts) != 1 || cut == nil || loss.Cuts[0].Volume != a.Volumes[0].Volume || loss.Cuts[0].Selected != *cut || loss.Cuts[0].Selected.Slot.Serial != through {
		return bad("%w: the files end at slot %d, and the loss names another cut", fsapi.Stale, through)
	}
	hashes = append(hashes, Seed(loss.Transition, v.Digest(), loss.Plan))
	if want := sorted(hashes); !slices.Equal(want, a.FenceLineage) {
		return bad("%w: the authority began with other files, or by another plan", fsapi.Stale)
	}
	return loss, nil
}

func sorted(hashes []record.Hash) []record.Hash {
	s := slices.Clone(hashes)
	slices.SortFunc(s, func(x, y record.Hash) int { return bytes.Compare(x[:], y[:]) })
	return slices.Compact(s)
}

// JournalOf is the journal of the launch l on a node that may begin with a snapshot set. The record of the loss is in the stream of the new A, and the
// operator writes it while that A waits, so the name follows from the launch. Else each launch takes a random one.
func JournalOf(l record.Launch) record.UUID {
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-ROLLBACK-JOURNAL/1\x00"))
	_, _ = h.Write(l.Node[:])
	_, _ = h.Write(l.Incarnation[:])
	var id record.UUID
	copy(id[:], h.Sum(nil))
	id[6], id[8] = id[6]&0x0f|0x80, id[8]&0x3f|0x80 // UUID version 8, variant 1
	return id
}
