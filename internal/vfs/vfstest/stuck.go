package vfstest

import (
	"context"
	"io/fs"
	"strings"
	"sync/atomic"
	"syscall"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Disk is what a volume's root offers.
type Disk interface {
	vfs.FS
	vfs.Discovery
}

// Stuck is a disk that fills up and then stops answering. Once Full is set, a
// journal write leaves half its bytes and fails with EDQUOT. The first truncate
// after that cuts and fails too, as on a full ZFS dataset. Every later one does
// not return until Release is closed, and only then truncates.
type Stuck struct {
	Disk
	Full    atomic.Bool
	Release chan struct{}
	cuts    atomic.Int32
}

func (s *Stuck) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := s.Disk.Open(ctx, name, flag, mode)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return &stuckFile{f, s}, nil
}

type stuckFile struct {
	vfs.File
	s *Stuck
}

func (f *stuckFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if !f.s.Full.Load() {
		return f.File.WriteAt(ctx, p, off)
	}
	_, _ = f.File.WriteAt(ctx, p[:len(p)/2], off)
	return 0, syscall.EDQUOT
}

func (f *stuckFile) Truncate(ctx context.Context, size int64) error {
	if !f.s.Full.Load() {
		return f.File.Truncate(ctx, size)
	}
	if f.s.cuts.Add(1) == 1 {
		_ = f.File.Truncate(ctx, size)
		return syscall.EDQUOT
	}
	<-f.s.Release
	return f.File.Truncate(ctx, size)
}
