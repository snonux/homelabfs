package segment

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// BenchmarkSyncAfter measures J0 (task gc5: it runs at every start) over
// every segment of a journal of the default maximum size, 1 GiB, in segments
// of the default 16 MiB and at the limit of 1024 segments. "clean" is a
// normal start: every frame was synced when it was written. "last-dirty" is
// a start after a kill: the last frame is not synced. "all-dirty" cannot
// follow from this writer; it is the bound the disk sets. "read" is one
// sequential read of the same files, which every start does at least once.
// J0 reads no frame, so the files hold filler. Run it with -benchtime=5x: it
// writes 1 GiB per case.
func BenchmarkSyncAfter(b *testing.B) {
	const total = 1 << 30
	for _, segments := range []int{64, 1024} {
		b.Run(fmt.Sprintf("segments-%d", segments), func(b *testing.B) {
			ctx := context.Background()
			root := b.TempDir()
			backend, err := vfs.NewOS(ctx, root)
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = backend.Close() }()
			s := testStream(1)
			dir := filepath.Join(root, s.Directory())
			if err = os.MkdirAll(dir, 0o700); err != nil {
				b.Fatal(err)
			}
			filler := bytes.Repeat([]byte{7}, total/segments)
			var names []string
			for i := range uint64(segments) {
				name := closedName(i*100+1, i*100+100)
				if i == uint64(segments)-1 {
					name = fmt.Sprintf("%020d-open.hfj", i*100+1)
				}
				names = append(names, filepath.Join(dir, name))
			}
			write := func(names []string, data []byte) {
				for _, name := range names {
					if err := os.WriteFile(name, data, 0o600); err != nil {
						b.Fatal(err)
					}
				}
			}
			run := func() {
				if n, err := SyncAfter(ctx, backend, s, defaultLimits(Limits{}), 0); err != nil || n != segments {
					b.Fatalf("%d segments, %v", n, err)
				}
			}
			write(names, filler)
			run()
			for _, c := range []struct {
				name  string
				dirty []string
				data  []byte
			}{{"clean", nil, nil}, {"last-dirty", names[segments-1:], filler[:4096]}, {"all-dirty", names, filler}} {
				b.Run(c.name, func(b *testing.B) {
					for range b.N {
						b.StopTimer()
						write(c.dirty, c.data)
						b.StartTimer()
						run()
					}
				})
			}
			b.Run("read", func(b *testing.B) {
				for range b.N {
					for _, name := range names {
						f, err := os.Open(name)
						if err != nil {
							b.Fatal(err)
						}
						if _, err = io.Copy(io.Discard, struct{ io.Reader }{f}); err != nil {
							b.Fatal(err)
						}
						_ = f.Close()
					}
				}
			})
		})
	}
}
