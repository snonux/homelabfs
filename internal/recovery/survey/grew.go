package survey

import (
	"bytes"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// OnlyGrew is whether d is the disk was of the same launch, with the same bytes, but for frames of a recovery that came behind the end of the own
// journals. A report that is on both, and a pair made of both, are the same: what lies behind a report has no part in it, and is no work (Set.cut).
// Two disks that share the bytes of a frame in memory are compared without reading them.
func (d Disk) OnlyGrew(was Disk) bool {
	if len(d.Journals) != len(was.Journals) {
		return false
	}
	for i, j := range d.Journals {
		had := was.Journals[i]
		if j.Stream != had.Stream || len(j.Frames) < len(had.Frames) || !slices.EqualFunc(j.Left, had.Left, func(x, y Left) bool { return x.Ref == y.Ref }) {
			return false
		}
		for n, raw := range had.Frames {
			if !sameBytes(raw, j.Frames[n]) {
				return false
			}
		}
		for _, raw := range j.Frames[len(had.Frames):] {
			if at, err := record.PlaceOf(raw); err != nil || j.Stream.Origin != d.Reporter.Node || !segment.RecoveryKind(at.Kind) {
				return false
			}
		}
	}
	d.Journals, was.Journals = nil, nil
	return reflect.DeepEqual(d, was)
}

func sameBytes(x, y []byte) bool {
	return len(x) == len(y) && (len(x) == 0 || &x[0] == &y[0] || bytes.Equal(x, y))
}
