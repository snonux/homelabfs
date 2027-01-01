package record

import (
	"crypto/sha256"
	"slices"
)

// SeenActivation is an activation as a node read it in etcd with a quorum (docs/spec/Takeover/19-the-successor.md, "The kept
// activation"; task ad5, T12). A node keeps it on its own disk before it serves, since etcd can be set back to a copy from before.
type SeenActivation struct {
	Attempt   UUID
	Authority Hash // the successor
	Manifest  Hash // ManifestHash
	Revision  uint64
	Sequencer Launch
	Partner   Launch
	// Lineage are the authorities before Authority, the nearest first. In what a node keeps the last one is that of the ordered
	// formation; etcd has the nearest one only. There are at most MaxSeenLineage. A build of before 2027-01-02 reads 64.
	Lineage []Hash `wire:"max=256"`
}

// MaxSeenLineage is how many takeovers a volume can have behind its ordered formation. What else grows with each takeover takes more: the join
// records of 1,024 authorities and 4,096 fences of one authority.
const MaxSeenLineage = 256

// EncodeSeenActivation gives the canonical bytes of a.
func EncodeSeenActivation(a SeenActivation) ([]byte, error) {
	if err := a.check(); err != nil {
		return nil, err
	}
	return marshal(a)
}

// DecodeSeenActivation takes exactly one.
func DecodeSeenActivation(data []byte) (a SeenActivation, err error) {
	if err = unmarshal(data, &a, false); err == nil {
		err = a.check()
	}
	if err != nil {
		return SeenActivation{}, err
	}
	return a, nil
}

// SeenActivationHash names what a node keeps.
func SeenActivationHash(a SeenActivation) (Hash, error) {
	raw, err := EncodeSeenActivation(a)
	return sha256.Sum256(raw), err
}

func (a SeenActivation) check() error {
	switch {
	case !a.Attempt.Valid() || a.Authority == (Hash{}) || a.Manifest == (Hash{}) || a.Revision == 0:
		return failure("SeenActivation: without an attempt, an authority, a manifest or a revision")
	case a.Sequencer.Node == a.Partner.Node || !a.Sequencer.Node.Valid() || !a.Partner.Node.Valid():
		return failure("SeenActivation: no pair")
	case len(a.Lineage) == 0 || slices.Contains(a.Lineage, a.Authority) || slices.Contains(a.Lineage, Hash{}):
		return failure("SeenActivation: a lineage that is none")
	}
	return nil
}
