package survey

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// NoCopy are the admitted nodes of a that keep no copy of its volume (docs/design/Fourth-node.md). Nobody asks one of them for a report: the disks of the
// nodes with a copy have all of it that counts (selection.FrontierNoCopy). A closure of several volumes has none here, as no slice
// is built for them: then each node has to report.
func NoCopy(a record.NormalAuthority) []record.UUID {
	if len(a.Volumes) != 1 {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(a.Admitted), func(n record.UUID) bool { return slices.Contains(a.Volumes[0].Replicas, n) })
}

func (a Attempt) noCopy(node record.UUID) bool { return slices.Contains(NoCopy(a.Authority), node) }
