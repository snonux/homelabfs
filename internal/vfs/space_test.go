package vfs

import (
	"context"
	"math"
	"testing"

	"golang.org/x/sys/unix"
)

func TestSpaceOf(t *testing.T) {
	for _, c := range []struct {
		size, total uint64
		free        int64
		want        Space
		bad         bool
	}{
		{4096, 100, 40, Space{Total: 409600, Free: 163840}, false},
		{4096, 100, 0, Space{Total: 409600, Free: 0}, false},
		{4096, 100, -3, Space{Total: 409600, Free: 0}, false}, // root's reserve is in use
		{1 << 40, math.MaxUint64, math.MaxInt64, Space{Total: math.MaxUint64, Free: math.MaxUint64}, false},
		{0, 100, 40, Space{}, true},
		{4096, 0, 0, Space{}, true},
	} {
		if got, err := spaceOf(c.size, c.total, c.free); got != c.want || (err != nil) != c.bad {
			t.Errorf("%+v: %+v %v", c, got, err)
		}
	}
}

func TestOSSpace(t *testing.T) {
	dir := t.TempDir()
	s, err := NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var stat unix.Statfs_t
	if err := unix.Statfs(dir, &stat); err != nil {
		t.Fatal(err)
	}
	got, err := s.Space(t.Context())
	if err != nil || got.Total != uint64(stat.Blocks)*blockSize(&stat) || got.Free > got.Total || got.Device == 0 {
		t.Errorf("%+v %v, want a total of %d blocks", got, err, stat.Blocks)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Space(ended); err == nil {
		t.Error("asked after the end")
	}
}
