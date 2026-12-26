package handoff

import (
	"testing"

	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func TestHandoffSyncsExistingParents(t *testing.T) {
	const dir = "placement-v1/cluster/attempts/attempt/evidence"
	vfstest.CheckParents(t, dir, func(d vfstest.Disk) error {
		s := Store{backend: d}
		return s.ensureDir(t.Context(), dir)
	})
}
