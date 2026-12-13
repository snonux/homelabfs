package retain

import (
	"bytes"
	"fmt"
	"slices"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// DiskLoss is the outcome of a survivor disk loss for one closure.
// Candidates are the verified independent recovery sets covering every
// closure volume; restoring one still needs an explicit recovery or loss
// plan, and writes after its cut had one copy and are lost. Without a
// candidate the closure is Unavailable.
type DiskLoss struct {
	Unavailable bool
	Reason      string
	Candidates  []Verified
}

// AfterDiskLoss returns the verified independent cuts that cover closure k
// completely. A same-disk archive, a partial cut or another closure's set
// never counts: no fictitious redundancy.
func AfterDiskLoss(k em.ClosureKey, verified []Verified) DiskLoss {
	var out DiskLoss
	for _, v := range verified {
		if v.Independent && v.Closure == k.Closure && coversAll(v, k.Volumes) {
			out.Candidates = append(out.Candidates, v)
		}
	}
	slices.SortFunc(out.Candidates, func(a, b Verified) int { return bytes.Compare(a.Archive.SHA256[:], b.Archive.SHA256[:]) })
	if len(out.Candidates) == 0 {
		out.Unavailable = true
		out.Reason = fmt.Sprintf("no verified independent recovery set covers closure %x; an explicit recovery or loss plan is required", k.Closure)
	}
	return out
}

func coversAll(v Verified, vols []em.UUID) bool {
	for _, vol := range vols {
		if !v.Volumes[vol] {
			return false
		}
	}
	return true
}
