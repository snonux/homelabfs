package daemoncli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the independent review on what a node of a lab mount says of itself.

// Many ask all three daemons all the time, from the start of the writes until after the stop. For
// the race detector; no client's call fails.
func TestReviewLabReportUnderLoad(t *testing.T) {
	fastDisk(t)
	x := startLabMounts(t)
	end := make(chan struct{})
	var all sync.WaitGroup
	for m := range x.configs {
		name := configName(x.configs[m])
		for range 3 {
			all.Go(func() {
				for {
					select {
					case <-end:
						return
					default:
						for _, command := range []string{"nfs-status", "status"} {
							_ = Run(context.Background(), []string{command, "--config", name}, &bytes.Buffer{}, io.Discard) // fails once it stops
						}
					}
				}
			})
		}
	}
	file := x.create(0, "file")
	var slowest time.Duration
	for n := range 24 {
		begin := time.Now()
		if st := x.write(n%2*2, file, "data "+itoa(n)); st != 0 {
			t.Fatalf("WRITE %d: %d", n, st)
		}
		slowest = max(slowest, time.Since(begin))
	}
	t.Logf("the slowest WRITE took %s", slowest)
	x.stop()
	close(end)
	all.Wait()
}

// A disk that answers with errors only, and no control directory: the report has what the kernel
// says, no numbers of the disk, and ends.
func TestReviewLabReportOfAFailedDisk(t *testing.T) {
	fastDisk(t)
	asked := make(chan struct{}, 1000)
	l := &labNFS{space: func(context.Context) (vfs.Space, error) { asked <- struct{}{}; return vfs.Space{}, os.ErrPermission }}
	r := l.report(Config{ControlDir: filepath.Join(t.TempDir(), "gone"), AllOriginAdmin: true, AllOriginNFSLabMount: true})
	for range 5 {
		<-asked
	}
	if h, u := r.host(), r.usage(); h == nil || h.FSFreeBytes != nil || h.FSTotalBytes != nil || h.FSAgeSeconds != nil || h.MemoryBytes == 0 || u.DiskBytes != nil || u.HistoryDiskBytes != nil || u.DiskAgeSeconds != nil || u.UsedBytes != nil {
		t.Errorf("%+v, %+v", h, u)
	}
	begin := time.Now()
	if r.close(); time.Since(begin) > 900*time.Millisecond {
		t.Errorf("the end took %s", time.Since(begin))
	}
}

// Only a lab mount with the admin socket starts anything.
func TestReviewNoLabReportWithoutTheKeys(t *testing.T) {
	never := func(context.Context) (vfs.Space, error) { t.Error("asked"); return vfs.Space{}, nil }
	for _, c := range []Config{{}, {AllOriginAdmin: true}, {AllOriginNFSLabMount: true}, {AllOriginNFSLab: true, AllOriginAdmin: true}} {
		l := &labNFS{space: never}
		c.ControlDir = t.TempDir()
		if r := l.report(c); r != nil || l.facts.self != nil {
			r.close()
			t.Errorf("%+v", c)
		}
	}
}
