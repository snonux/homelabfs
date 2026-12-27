package keepstore

import (
	"crypto/sha256"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
)

// Join is what several stores of one closure have together, each record once: what Load
// returned of each. Every store that ever got records belongs here. One that is left out can
// have the place of a recovery that was cut before it reached the others; the next recovery
// can then read another history and keep another place.
//
// Of two places for one authority origintxn.Recover takes the lower one, without a word, and
// drops the COMMITs behind it. A recovery that was handed a place keeps no other, so two of
// them show that a store was left out once, and nothing here says which history was served:
// ErrDiffer.
func Join(stores ...[]origintxn.Equivalent) ([]origintxn.Equivalent, error) {
	var out []origintxn.Equivalent
	seen, ends := map[[sha256.Size]byte]bool{}, map[record.Hash]uint64{}
	for _, records := range stores {
		for _, e := range records {
			raw, err := encode(e)
			if err != nil {
				return nil, fmt.Errorf("keepstore: %w", err)
			}
			if sum := sha256.Sum256(raw); seen[sum] {
				continue
			} else {
				seen[sum] = true
			}
			if e.EndsAt != nil {
				if at, ok := ends[e.Authority]; ok && at != *e.EndsAt {
					return nil, fmt.Errorf("keepstore: authority %x ends at %d and at %d: %w", e.Authority[:4], at, *e.EndsAt, ErrDiffer)
				}
				ends[e.Authority] = *e.EndsAt
			}
			out = append(out, e)
		}
	}
	return out, nil
}
