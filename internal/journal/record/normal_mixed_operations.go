package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
)

// The operations that a start names are every write and transaction that ever took effect, so their
// table is no part of the checkpoint's frame (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md,
// item 12). The frame has its size and hash. In memory a start has the table in
// MixedChain.Identities: after a decode it is missing, and WithMixedOperations puts it back.

// MaxMixedOperations bounds the table. A full ledger of a view has as many.
const MaxMixedOperations = 1 << 20

// MixedOperations names the table: how many operations it has, and the SHA-256 of
// EncodeMixedOperations.
type MixedOperations struct {
	Count  uint64
	SHA256 Hash
}

const (
	mixedOperationsMagic = "HFSOPER\x01"
	mixedOperationSize   = 48
)

// EncodeMixedOperations is the table as it is stored: the magic, the number of operations in eight
// bytes, and for each its operation and the node and incarnation of its origin, in ascending order
// of those bytes and none twice.
func EncodeMixedOperations(ids []MixedIdentity) ([]byte, error) {
	if len(ids) > MaxMixedOperations {
		return nil, failure("mixed checkpoint has too many operations")
	}
	out := make([]byte, 0, len(mixedOperationsMagic)+8+len(ids)*mixedOperationSize)
	out = binary.BigEndian.AppendUint64(append(out, mixedOperationsMagic...), uint64(len(ids)))
	for i, x := range ids {
		if x.Operation == (UUID{}) || x.Origin.Node == (UUID{}) || x.Origin.Incarnation == (UUID{}) {
			return nil, failure("mixed checkpoint operation without a name or an origin")
		}
		at := len(out)
		out = append(append(append(out, x.Operation[:]...), x.Origin.Node[:]...), x.Origin.Incarnation[:]...)
		if i > 0 && bytes.Compare(out[at-mixedOperationSize:at], out[at:]) >= 0 {
			return nil, failure("mixed checkpoint operations are not in their order")
		}
	}
	return out, nil
}

// OperationsOf is the name of the table of ids.
func OperationsOf(ids []MixedIdentity) (MixedOperations, error) {
	raw, err := EncodeMixedOperations(ids)
	if err != nil {
		return MixedOperations{}, err
	}
	return MixedOperations{Count: uint64(len(ids)), SHA256: sha256.Sum256(raw)}, nil
}

// WithMixedOperations is the start m with the table that it names. Any other bytes are refused.
func WithMixedOperations(m MixedClosureCheckpoint, table []byte) (MixedClosureCheckpoint, error) {
	if m.Mixed.Start == nil || len(m.Mixed.Identities) > 0 {
		return MixedClosureCheckpoint{}, failure("mixed checkpoint has no table of operations, or has it already")
	}
	n, head := m.Mixed.Start.Operations.Count, len(mixedOperationsMagic)+8
	if n > MaxMixedOperations || uint64(len(table)) != uint64(head)+n*mixedOperationSize || sha256.Sum256(table) != m.Mixed.Start.Operations.SHA256 {
		return MixedClosureCheckpoint{}, failure("mixed checkpoint operations are not those that it names")
	}
	ids := make([]MixedIdentity, n)
	for i := range ids {
		x := table[head+i*mixedOperationSize:]
		copy(ids[i].Operation[:], x)
		copy(ids[i].Origin.Node[:], x[16:])
		copy(ids[i].Origin.Incarnation[:], x[32:])
	}
	m.Mixed.Identities = ids
	return m, m.Mixed.tableOf()
}

// HasOperations reports whether the operations of the start are there, and not only their name.
func (m MixedChain) HasOperations() bool {
	return m.Start != nil && uint64(len(m.Identities)) == m.Start.Operations.Count
}

// tableOf holds the operations of a start, if they are there, against their name.
func (m MixedChain) tableOf() error {
	if m.Start == nil {
		return nil
	}
	if m.Start.Operations.Count > MaxMixedOperations {
		return failure("mixed checkpoint has too many operations")
	}
	if len(m.Identities) == 0 && m.Start.Operations.Count > 0 {
		return nil
	}
	name, err := OperationsOf(m.Identities)
	if err != nil {
		return err
	}
	if name != m.Start.Operations {
		return failure("mixed checkpoint operations are not those that it names")
	}
	return nil
}
