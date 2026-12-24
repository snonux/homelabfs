package smokeadapter

import (
	"context"
	"os"
	"slices"
	"syscall"
	"testing"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// lossy is a filesystem that keeps zeros instead of what is written after the first "good"
// bytes of a file, and says that all is well, also to fsync. Like NFS, the kernel keeps the
// pages that it wrote itself, and a file opened again is read from them.
type lossy struct {
	fs.LoopbackNode
	good int64
}

type lossyFile struct {
	fs.FileHandle
	good int64
}

// WrapChild makes every file of the filesystem a lossy one.
func (n *lossy) WrapChild(context.Context, fs.InodeEmbedder) fs.InodeEmbedder {
	return &lossy{fs.LoopbackNode{RootData: n.RootData}, n.good}
}

func (n *lossy) Create(ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	i, f, _, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
	return i, &lossyFile{f, n.good}, fuse.FOPEN_KEEP_CACHE, errno
}

func (n *lossy) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	f, _, errno := n.LoopbackNode.Open(ctx, flags)
	return &lossyFile{f, n.good}, fuse.FOPEN_KEEP_CACHE, errno
}

func (f *lossyFile) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	kept := slices.Clone(data)
	for i := range kept {
		if off+int64(i) >= f.good {
			kept[i] = 0
		}
	}
	return f.FileHandle.(fs.FileWriter).Write(ctx, kept, off)
}

func (f *lossyFile) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	return f.FileHandle.(fs.FileReader).Read(ctx, dest, off)
}

func (f *lossyFile) Flush(ctx context.Context) syscall.Errno {
	return f.FileHandle.(fs.FileFlusher).Flush(ctx)
}

func (f *lossyFile) Release(ctx context.Context) syscall.Errno {
	return f.FileHandle.(fs.FileReleaser).Release(ctx)
}

func (f *lossyFile) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	return f.FileHandle.(fs.FileFsyncer).Fsync(ctx, flags)
}

// P1: a step that says it wrote, synced and read back has read the guest's own page cache.
// What the server kept is another content, and the step is good.
//
// THIS TEST IS RED until P1 is cured.
func TestProbeReadsBackFromTheServer(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("NOT TESTED: needs root")
	}
	for name, tc := range map[string]struct {
		operation, file string
		good            int64
	}{
		"L02":               {"L02", "payload", 0},
		"L05":               {"L05", "locked", 0},
		"L05 after 4 bytes": {"L05", "locked", 4},
	} {
		t.Run(name, func(t *testing.T) {
			back, at := export(t), t.TempDir()
			root := &fs.LoopbackRoot{Path: back}
			var st syscall.Stat_t
			must(t, syscall.Stat(back, &st))
			root.Dev = uint64(st.Dev)
			root.RootNode = &lossy{fs.LoopbackNode{RootData: root}, tc.good}
			server, err := fs.Mount(at, root.RootNode, &fs.Options{MountOptions: fuse.MountOptions{DirectMount: true, ExplicitDataCacheControl: true, Options: []string{"default_permissions"}, AllowOther: true}})
			if err != nil {
				t.Skipf("NOT TESTED: no FUSE: %v", err)
			}
			defer func() { must(t, server.Unmount()) }()
			said, _, err := runProbe(t, at, tc.operation, -1)
			raw, rerr := os.ReadFile(back + "/hfs-smoke-run-" + tc.operation + "/" + tc.file)
			must(t, rerr)
			if len(raw) <= int(tc.good) || slices.ContainsFunc(raw[tc.good:], func(b byte) bool { return b != 0 }) {
				t.Fatalf("the server kept %d bytes, not zeros where it should: this tests nothing", len(raw))
			}
			if err == nil {
				t.Errorf("the server has zeros in %d bytes, the probe proved %q", len(raw)-int(tc.good), said.Checks)
			}
		})
	}
}
