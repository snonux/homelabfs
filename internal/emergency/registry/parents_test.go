package registry

import (
	"testing"

	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func TestRegistrySyncsExistingParents(t *testing.T) {
	vfstest.CheckParents(t, objectsDir, func(d vfstest.Disk) error {
		return NewVFSStore(d).ensureObjectsDir(t.Context())
	})
}
