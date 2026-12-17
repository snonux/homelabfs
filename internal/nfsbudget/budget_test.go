package nfsbudget

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
)

func base() fsservice.Config {
	return fsservice.Config{Validation: &fsservice.ValidationProfile{Disposable: true, Name: "test"}}
}

// The reviewed values are pinned: changing one must change this test.
func TestReviewedBoundsArePinned(t *testing.T) {
	if DefaultLogicalBytes != 64<<20 || MinLogicalBytes != 4<<20 || MaxLogicalBytes != 128<<20 || IOBytes != 64<<10 || JournalFactor != 4 || SegmentBytes != 1<<20 || ReplayFrames != 131072 || MemoryCeiling != 768<<20 || ProgressBytes != 256<<20 {
		t.Fatal("reviewed NFS budget bound changed without review")
	}
	if Default().LogicalBytes != 64<<20 {
		t.Fatal("default budget is not 64 MiB")
	}
	for _, b := range []Budget{{MinLogicalBytes}, Default(), {MaxLogicalBytes}} {
		if m := b.ReplayMemoryBytes(); m > MemoryCeiling {
			t.Fatalf("budget %d needs %d bytes of replay memory", b.LogicalBytes, m)
		}
	}
}

func TestApplySetsMatchingLimits(t *testing.T) {
	c := base()
	if err := Default().Apply(&c); err != nil {
		t.Fatal(err)
	}
	if c.Limits.LogicalBytes != 64<<20 || c.Limits.IOBytes != 64<<10 {
		t.Fatalf("service limits %+v", c.Limits)
	}
	if c.Segment.MaximumBytes != 1<<20 || c.Segment.Recovery.Limits.Bytes != 256<<20 || c.Segment.Recovery.Limits.Segments != 256 {
		t.Fatalf("journal limits %+v %+v", c.Segment.MaximumBytes, c.Segment.Recovery.Limits)
	}
	if c.Apply.MaxBytes != 256<<20 || c.Apply.MaxFrames != 131072 || c.Apply.MaxProgressBytes != 256<<20 {
		t.Fatalf("replay limits %+v", c.Apply)
	}
	if c.Storage.Limits.Operations != 16384 || c.Storage.Limits.FileBytes != 16<<20 {
		t.Fatalf("storage limits %+v", c.Storage.Limits)
	}
	// Queue, handles, lookups, reservations and locks keep the service defaults.
	if c.Limits.Queue != 0 || c.Limits.Handles != 0 {
		t.Fatalf("unrelated limits touched: %+v", c.Limits)
	}
}

func TestNewRefusesOutsideTheBound(t *testing.T) {
	for _, n := range []int64{0, -1, 1, 4<<20 - 1, 2 << 20, 64<<20 + 1, 128<<20 + 1<<20, 1 << 30, 1 << 40} {
		if _, err := New(n); !errors.Is(err, ErrBudget) {
			t.Errorf("budget %d accepted: %v", n, err)
		}
	}
	for _, n := range []int64{4 << 20, 5 << 20, 64 << 20, 128 << 20} {
		b, err := New(n)
		if err != nil {
			t.Errorf("budget %d refused: %v", n, err)
			continue
		}
		c := base()
		if err := b.Apply(&c); err != nil {
			t.Errorf("budget %d does not apply: %v", n, err)
		}
	}
	c := base()
	if err := (Budget{LogicalBytes: 1 << 30}).Apply(&c); !errors.Is(err, ErrBudget) || c.Limits.LogicalBytes != 0 {
		t.Fatalf("unvalidated 1 GiB budget applied: %v", err)
	}
}

func TestApplyRefusesConflictingCallerLimits(t *testing.T) {
	for name, mutate := range map[string]func(*fsservice.Config){
		"logical":        func(c *fsservice.Config) { c.Limits.LogicalBytes = 4 << 20 },
		"io":             func(c *fsservice.Config) { c.Limits.IOBytes = 1 << 20 },
		"segment":        func(c *fsservice.Config) { c.Segment.MaximumBytes = 16 << 20 },
		"journal":        func(c *fsservice.Config) { c.Segment.Recovery.Limits.Bytes = 1 << 30 },
		"replay bytes":   func(c *fsservice.Config) { c.Apply.MaxBytes = 64 << 20 },
		"replay frames":  func(c *fsservice.Config) { c.Apply.MaxFrames = 4096 },
		"file bytes":     func(c *fsservice.Config) { c.Storage.Limits.FileBytes = 1 << 30 },
		"not disposable": func(c *fsservice.Config) { c.Validation = nil },
		"controlled":     func(c *fsservice.Config) { c.RequireControlledViews = true },
	} {
		c := base()
		mutate(&c)
		if err := Default().Apply(&c); !errors.Is(err, ErrBudget) {
			t.Errorf("%s: conflicting configuration accepted: %v", name, err)
		}
	}
}

// Check refuses a configuration where the limits drift apart after Apply.
func TestCheckRefusesMismatchedLimits(t *testing.T) {
	for name, mutate := range map[string]func(*fsservice.Config){
		"default replay bytes":  func(c *fsservice.Config) { c.Apply.MaxBytes = 64 << 20 },
		"unset replay bytes":    func(c *fsservice.Config) { c.Apply.MaxBytes = 0 },
		"default replay frames": func(c *fsservice.Config) { c.Apply.MaxFrames = 4096 },
		"small journal":         func(c *fsservice.Config) { c.Segment.Recovery.Limits.Bytes = 64 << 20 },
		"few segments":          func(c *fsservice.Config) { c.Segment.Recovery.Limits.Segments = 64 },
		"unset journal":         func(c *fsservice.Config) { c.Segment.Recovery.Limits.Bytes, c.Segment.Recovery.Limits.Segments = 0, 0 },
		"logical above bound":   func(c *fsservice.Config) { c.Limits.LogicalBytes = 1 << 30 },
		"logical below bound":   func(c *fsservice.Config) { c.Limits.LogicalBytes = 1 << 20 },
		"memory above ceiling":  func(c *fsservice.Config) { c.Apply.MaxBytes = 1 << 30 },
		"storage operations":    func(c *fsservice.Config) { c.Storage.Limits.Operations = 1 << 20 },
		"io bytes":              func(c *fsservice.Config) { c.Limits.IOBytes = 1 << 20 },
		"progress bytes":        func(c *fsservice.Config) { c.Apply.MaxProgressBytes = 1 << 30 },
	} {
		c := base()
		if err := Default().Apply(&c); err != nil {
			t.Fatal(err)
		}
		mutate(&c)
		if err := Check(c); !errors.Is(err, ErrBudget) {
			t.Errorf("%s: mismatched configuration accepted", name)
		}
	}
}
