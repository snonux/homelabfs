package vfs

import (
	"testing"

	"golang.org/x/sys/unix"
)

// The counts are in units of Frsize, and what only root may use is not free.
func TestSpaceIn(t *testing.T) {
	stat := unix.Statfs_t{Bsize: 1 << 20, Frsize: 4096, Blocks: 100, Bfree: 45, Bavail: 40}
	if got, err := spaceIn(&stat); err != nil || got != (Space{Total: 409600, Free: 163840}) {
		t.Errorf("%+v %v", got, err)
	}
	stat.Frsize = 0
	if got, err := spaceIn(&stat); err == nil {
		t.Errorf("without a unit: %+v", got)
	}
}
