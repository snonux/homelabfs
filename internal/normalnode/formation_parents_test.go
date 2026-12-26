package normalnode

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func TestFormationSyncsExistingParents(t *testing.T) {
	for _, present := range []string{"none", "root", "both"} {
		t.Run(present, func(t *testing.T) {
			f := newFormationStore(t.TempDir(), fsapi.UUID{1})
			root := filepath.Dir(f.dir)
			if present != "none" {
				if err := os.Mkdir(root, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if present == "both" {
				if err := os.Mkdir(f.dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			var synced []string
			err := f.mkdirs(func(dir string) error {
				synced = append(synced, dir)
				return syncDirectory(dir)
			})
			if err != nil || !slices.Equal(synced, []string{f.control, root}) {
				t.Fatalf("parents synced %v: %v", synced, err)
			}
			for _, at := range []string{f.control, root} {
				failure := errors.New("failed parent sync")
				err := f.mkdirs(func(dir string) error {
					if dir == at {
						return failure
					}
					return nil
				})
				if !errors.Is(err, failure) {
					t.Fatalf("sync failure at %s: %v", at, err)
				}
			}
		})
	}
}
