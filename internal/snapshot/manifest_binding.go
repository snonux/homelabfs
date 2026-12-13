package snapshot

import (
	"encoding/hex"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ManifestBarrier is the manifest's barrier binding: the lowercase hex of
// the encoded kind 24 ref (the set's RELEASED record).
func ManifestBarrier(ref record.NormalRef) (string, error) {
	b, err := encodeRef(ref, []uint16{BarrierKind})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ManifestCuts is the manifest's cuts binding: the sorted lowercase hex of
// each encoded NormalCut, so equality with the CUT record is a byte
// comparison.
func ManifestCuts(cuts []record.NormalCut) ([]string, error) {
	out := make([]string, 0, len(cuts))
	for _, c := range cuts {
		b, err := encodeCut(c)
		if err != nil {
			return nil, err
		}
		out = append(out, hex.EncodeToString(b))
	}
	slices.Sort(out)
	return out, nil
}
