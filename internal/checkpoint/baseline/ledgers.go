package baseline

// The ledgers section of version 2 (task 9d5, slice 6c4). Version 1 is the JSON of the
// whole state. There a full ledger alone takes 14 MB; here an ID takes 17 bytes and an
// object 48, and the claims are only named.

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

const (
	idBytes     = 16 + 1
	objectBytes = 3 * 16
	rangeBytes  = 32 + 3*8 + 2*32
)

// encodeRanged is the section, all numbers big-endian: the JSON of what is left of the
// state, the IDs, the objects, each with the operation it was allocated for or zeros, the
// receipt floor and the ranges. A list has its count before it, and the JSON its length.
func (b Baseline) encodeRanged() ([]byte, error) {
	s := b.State
	rest := s
	rest.Claims, rest.Identities, rest.Allocations, rest.Used = nil, nil, nil, nil
	core, err := json.Marshal(rest)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, 4+len(core)+3*4+8+len(s.Identities)*idBytes+len(s.Used)*objectBytes+len(b.Ranges)*rangeBytes)
	out = append(binary.BigEndian.AppendUint32(out, uint32(len(core))), core...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(s.Identities)))
	for i, id := range s.Identities {
		if i > 0 && bytes.Compare(s.Identities[i-1].ID[:], id.ID[:]) >= 0 || !id.ID.Valid() || id.State != claimReserved && id.State != claimRetired {
			return nil, fmt.Errorf("%w: operation %v is out of order or in state %d", ErrInvalid, id.ID, id.State)
		}
		out = append(append(out, id.ID[:]...), id.State)
	}
	if out, err = appendObjects(out, s.Used, s.Allocations); err != nil {
		return nil, err
	}
	out = binary.BigEndian.AppendUint64(out, b.ReceiptFloor)
	out = binary.BigEndian.AppendUint32(out, uint32(len(b.Ranges)))
	for _, r := range b.Ranges {
		out = append(out, r.Authority[:]...)
		for _, n := range []uint64{r.First, r.Last, r.Artifact.Length} {
			out = binary.BigEndian.AppendUint64(out, n)
		}
		out = append(append(out, r.Artifact.SHA256[:]...), r.Artifact.ChunkRoot[:]...)
	}
	return out, nil
}

// appendObjects writes used with the operation of each from allocations; both ascend.
func appendObjects(out []byte, used []fsapi.ObjectID, allocations []logicalview.RecoveryAllocation) ([]byte, error) {
	out = binary.BigEndian.AppendUint32(out, uint32(len(used)))
	for i, o := range used {
		if i > 0 && compareObject(used[i-1], o) >= 0 || !o.Valid() {
			return nil, fmt.Errorf("%w: object %v is out of order", ErrInvalid, o)
		}
		var claim fsapi.UUID
		if len(allocations) > 0 && allocations[0].Object == o {
			claim, allocations = allocations[0].Claim, allocations[1:]
		}
		out = append(append(append(out, o.Home[:]...), o.Allocation[:]...), claim[:]...)
	}
	if len(allocations) > 0 {
		return nil, fmt.Errorf("%w: object %v is allocated and not used, or out of order", ErrInvalid, allocations[0].Object)
	}
	return out, nil
}

func compareObject(a, b fsapi.ObjectID) int {
	return cmp.Or(bytes.Compare(a.Home[:], b.Home[:]), bytes.Compare(a.Allocation[:], b.Allocation[:]))
}

// reader takes fields off data. After the first one that is not there it gives zeros, and
// short says so.
type reader struct {
	data  []byte
	short bool
}

func (r *reader) take(n uint64) []byte {
	if uint64(len(r.data)) < n {
		r.data, r.short = nil, true
		return make([]byte, min(n, 32)) // no field of a fixed size is longer
	}
	out := r.data[:n]
	r.data = r.data[n:]
	return out
}

func (r *reader) id() (u fsapi.UUID)    { copy(u[:], r.take(16)); return u }
func (r *reader) hash() (h record.Hash) { copy(h[:], r.take(32)); return h }
func (r *reader) u32() uint32           { return binary.BigEndian.Uint32(r.take(4)) }
func (r *reader) u64() uint64           { return binary.BigEndian.Uint64(r.take(8)) }

// count is that of a list whose entries take size bytes each: never more than fit, so a
// wrong number costs no memory.
func (r *reader) count(size int) int {
	n := r.u32()
	if uint64(n)*uint64(size) > uint64(len(r.data)) {
		r.data, r.short = nil, true
		return 0
	}
	return int(n)
}

// decodeRanged reads the section into b. Encoding it again must give the same bytes, so
// wrong orders and states, an unknown field and trailing data are refused there.
func (b *Baseline) decodeRanged(data []byte) error {
	r := &reader{data: data}
	core := r.take(uint64(r.u32()))
	if r.short {
		return fmt.Errorf("%w: the ledgers end early", ErrInvalid)
	}
	if err := json.Unmarshal(core, &b.State); err != nil {
		return fmt.Errorf("%w: ledgers: %w", ErrInvalid, err)
	}
	for range r.count(idBytes) {
		b.State.Identities = append(b.State.Identities, logicalview.RecoveryIdentity{ID: r.id(), State: r.take(1)[0]})
	}
	for range r.count(objectBytes) {
		o := logicalview.RecoveryAllocation{Object: fsapi.ObjectID{Home: r.id(), Allocation: r.id()}, Claim: r.id()}
		if b.State.Used = append(b.State.Used, o.Object); o.Claim != (fsapi.UUID{}) {
			b.State.Allocations = append(b.State.Allocations, o)
		}
	}
	b.ReceiptFloor = r.u64()
	for range r.count(rangeBytes) {
		to := Range{Authority: r.hash(), First: r.u64(), Last: r.u64(), Artifact: record.ArtifactRef{Length: r.u64(), SHA256: r.hash(), ChunkSize: record.ClosureChunkSize}}
		to.Artifact.Name, to.Artifact.ChunkRoot = hex.EncodeToString(to.Artifact.SHA256[:]), r.hash()
		b.Ranges = append(b.Ranges, to)
	}
	if r.short {
		return fmt.Errorf("%w: the ledgers end early", ErrInvalid)
	}
	if again, err := b.encodeRanged(); err != nil || !bytes.Equal(again, data) {
		return fmt.Errorf("%w: the ledgers are not canonical", ErrInvalid)
	}
	return nil
}
