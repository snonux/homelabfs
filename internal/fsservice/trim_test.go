package fsservice

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestTrimDefaults (S6, B6, B7): Trim is off by default and needs Reuse;
// with Trim on, unset segment and window sizes default to 8 MiB segments
// and a 512 MiB retained journal; explicit values are kept.
func TestTrimDefaults(t *testing.T) {
	f := &fixture{t: t, backend: "os", counter: 40000, base: t.TempDir()}
	setupIn(t, f)
	fixtureConfig := func(string) Config {
		c := f.c
		c.Segment.MaximumBytes, c.Segment.Recovery.Limits.Bytes = 0, 0
		return c
	}
	off := fixtureConfig("sim")
	if off.Storage.Trim {
		t.Fatal("Trim on by default")
	}
	if err := configure(&off); err != nil {
		t.Fatal(err)
	}
	if off.Segment.MaximumBytes != 16<<20 || off.Segment.Recovery.Limits.Bytes != 0 {
		t.Fatalf("Trim off: segment %d, window %d", off.Segment.MaximumBytes, off.Segment.Recovery.Limits.Bytes)
	}
	alone := fixtureConfig("sim")
	alone.Storage.Trim = true
	if err := configure(&alone); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("Trim without Reuse: %v", err)
	}
	on := fixtureConfig("sim")
	on.Storage.Reuse, on.Storage.Trim = true, true
	if err := configure(&on); err != nil {
		t.Fatal(err)
	}
	if on.Segment.MaximumBytes != 8<<20 || on.Segment.Recovery.Limits.Bytes != 512<<20 {
		t.Fatalf("Trim on: segment %d, window %d", on.Segment.MaximumBytes, on.Segment.Recovery.Limits.Bytes)
	}
	set := fixtureConfig("sim")
	set.Storage.Reuse, set.Storage.Trim = true, true
	set.Segment.MaximumBytes, set.Segment.Recovery.Limits.Bytes = 1<<20, 64<<20
	if err := configure(&set); err != nil || set.Segment.MaximumBytes != 1<<20 || set.Segment.Recovery.Limits.Bytes != 64<<20 {
		t.Fatalf("explicit sizes changed: %d %d %v", set.Segment.MaximumBytes, set.Segment.Recovery.Limits.Bytes, err)
	}
}
