package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
)

// NormalPartnerKeptKind is a frame that the partner had in its memory alone, in the journal of that partner.
const NormalPartnerKeptKind uint16 = 34

const normalKeptMinor uint16 = 8

// MaxKeptFrame is the largest frame that one can enclose: the fixed parts of a frame of kind 34 take less than 512 bytes.
const MaxKeptFrame = MaxFrame - 512

// PartnerKept is one frame of what the partner of an authority kept in memory of the sequencer's own work, once no step
// under that authority goes on (docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item 3). A set has a record for each
// frame, at Place 1 to Of, and behind them the closing one at Place Of+1, which has no frame. Without all of
// them there is no set. The enclosed frame keeps its creator, and stands in the journal that it names.
type PartnerKept struct {
	Authority Hash
	Set       Hash   // PartnerSet of all frames, in every record of the set
	Of        uint32 // frames of the set, 0 if the partner kept none
	Place     uint32 `wire:"min=1"`
	Frame     []byte `wire:"max=8388096"`
}

// Closes reports whether p is the last record of its set.
func (p PartnerKept) Closes() bool { return p.Place > p.Of }

// PartnerSet names the frames of a set in their order.
func PartnerSet(authority Hash, frames [][]byte) (out Hash) {
	h := sha256.New()
	h.Write([]byte("HOMELABFS-PARTNER-KEPT/1\x00"))
	h.Write(authority[:])
	for _, raw := range frames {
		sum := sha256.Sum256(raw)
		h.Write(sum[:])
	}
	h.Sum(out[:0])
	return out
}

func validatePartnerKept(v PartnerKept) error {
	if uint64(v.Place) > uint64(v.Of)+1 || v.Closes() != (len(v.Frame) == 0) || v.Authority == (Hash{}) || v.Set == (Hash{}) {
		return failure("partner kept place/frame invariant")
	}
	return nil
}

// partnerKeptContext takes only what an origin sends its memory holder: the fragment, the choice or the result of a slot, of
// another node than the one that kept it. The kind is looked at before anything is decoded, so nothing is nested.
func partnerKeptContext(r NormalRecord, p PartnerKept) error {
	if p.Closes() {
		return nil
	}
	if len(p.Frame) < 24 || !bytes.Equal(p.Frame[:8], []byte("HFSNREC\x00")) {
		return failure("partner kept encloses no frame")
	}
	switch binary.BigEndian.Uint16(p.Frame[12:]) {
	case NormalFragmentKind, NormalChoiceKind, NormalResultKind:
	default:
		return failure("partner kept enclosed kind")
	}
	inner, err := DecodeNormal(p.Frame)
	if err != nil {
		return err
	}
	if inner.Creator.Node == r.Creator.Node || inner.Stream.Cluster != r.Stream.Cluster {
		return failure("partner kept a frame of its own node or of another cluster")
	}
	return nil
}
