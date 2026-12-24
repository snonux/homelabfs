package storage

import (
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// allocationFixture formats a store on the disk c.
func allocationFixture(t *testing.T, c *vfstest.Cut) *fixture {
	t.Helper()
	model := fixtureFor(t, "simulator")
	journal, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, next: 10, data: c, journal: &vfstest.Cut{Simulator: journal, Left: -1}, config: model.config}
	image := model.image()
	if f.store, err = Format(t.Context(), f.data, f.journal, f.config, image.Objects[0], image.Position); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestAllocationCutAnywhere (7d5): wherever the power goes while a reservation
// is written, the store opens, creates objects, and reserves for the same
// operation again.
func TestAllocationCutAnywhere(t *testing.T) {
	op := uuid(701)
	var f *fixture
	var image Image
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		f = allocationFixture(t, c)
		image = f.image()
	}, func(t *testing.T, _ *vfstest.Cut) error {
		_, err := f.store.Allocate(t.Context(), op)
		return err
	}, func(t *testing.T, _ *vfstest.Cut) {
		opened, err := Open(t.Context(), f.data, f.journal, f.config, image)
		if err != nil {
			t.Fatalf("open after the cut: %v", err)
		}
		if err := opened.Apply(t.Context(), f.create("x", fsapi.Regular, objectID(2))); err != nil {
			t.Fatalf("a creation after the cut: %v", err)
		}
		first, err := opened.Allocate(t.Context(), op)
		if err != nil {
			t.Fatalf("the reservation again: %v", err)
		}
		if again, err := opened.Allocate(t.Context(), op); err != nil || again != first {
			t.Fatalf("the reservation is %v, then %v, %v", first, again, err)
		}
	})
}

// TestUnfinishedAllocationIsNamed (7d5): an unfinished reservation of an older
// version stays refused, because its object ID is unknown; the refusal names
// the file and what to do. A missing one is no reservation.
func TestUnfinishedAllocationIsNamed(t *testing.T) {
	for state, size := range map[string]int64{"empty": 0, "short": 50, "missing": -1} {
		t.Run(state, func(t *testing.T) {
			f := fixtureFor(t, "simulator")
			op := uuid(701)
			if _, err := f.store.Allocate(t.Context(), op); err != nil {
				t.Fatal(err)
			}
			name := "staging/" + op.String() + "/allocation.json"
			if size < 0 {
				if err := f.data.Unlink(t.Context(), name); err != nil {
					t.Fatal(err)
				}
			} else {
				file, err := f.data.Open(t.Context(), name, os.O_WRONLY, 0)
				if err != nil {
					t.Fatal(err)
				}
				if err := file.Truncate(t.Context(), size); err != nil {
					t.Fatal(err)
				}
			}
			err := f.store.Apply(t.Context(), f.create("x", fsapi.Regular, objectID(2)))
			if size < 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "unfinished") {
				t.Fatalf("the refusal does not name the unfinished %s: %v", name, err)
			}
		})
	}
}
