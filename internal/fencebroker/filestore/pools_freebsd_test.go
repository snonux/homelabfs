package filestore

import (
	"os"
	"strings"
	"testing"
)

// The disks of real pools, which a person makes in a throwaway VM on disks named ada or da (docs/spec/Fence-store.md, "A host with one device"):
// HFS_REAL_POOLS="ONE OTHER SAME FILE" are a pool, one on another disk, one on another partition of the first disk, and one on a file.
func TestTheDisksOfRealPools(t *testing.T) {
	pools := strings.Fields(os.Getenv("HFS_REAL_POOLS"))
	if len(pools) != 4 {
		t.Skip("HFS_REAL_POOLS names no four pools")
	}
	i := install{host: SystemHost()}
	on := func(pool string) Mount { return Mount{Type: "zfs", Dataset: pool + "/x"} }
	if err := i.otherPool(t.Context(), on(pools[0]), on(pools[1])); err != nil {
		t.Errorf("two disks: %v", err)
	}
	for _, p := range pools[2:] {
		err := i.otherPool(t.Context(), on(pools[0]), on(p))
		if err == nil {
			t.Errorf("%s counts as another place than %s", p, pools[0])
		}
		t.Log(p, err)
	}
}
