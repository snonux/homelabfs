package admit

import (
	"testing"

	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func TestSuffixSyncsExistingParents(t *testing.T) {
	const dir = "suffix/volume/stage"
	vfstest.CheckParents(t, dir, func(d vfstest.Disk) error {
		return mkdirAll(t.Context(), d, dir)
	})
}
