//go:build linux

package daemoncli

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// How many frames a slot leaves on a disk. A report counts 1 KiB for each beside its bytes, and diskAhead counts bytes alone. The arithmetic of
// Transactions, part 20, item 4: 2,688 slots behind the agreed start, 128 MiB of bytes there, 96 MiB below, of 256 MiB.
func TestReview9aFramesOfASlot(t *testing.T) {
	l := newTxnLab(t, func(o *serveOptions) { o.trimPause, o.journals = time.Hour, segment.OriginLimits{} })
	x := l.x
	count := func(m int) (frames, bytes int64) {
		_ = filepath.WalkDir(filepath.Join(l.configs[m].ControlDir, "normal-journal"), func(path string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() && strings.HasSuffix(path, ".hfsn") {
				if info, err := e.Info(); err == nil {
					frames, bytes = frames+1, bytes+info.Size()
				}
			}
			return nil
		})
		return frames, bytes
	}
	x.file(1, "one", "x")
	l.moves("one", "two")
	for _, c := range []struct {
		what  string
		n     int
		pause time.Duration
	}{{"as fast as it goes", 200, 0}, {"three a second", 40, 300 * time.Millisecond}} {
		object := x.must(1, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(1), Name: "two"}).Attr.Object
		before, bytes := count(0)
		began := time.Now()
		for n := range c.n {
			l.p.await("write "+itoa(n), func() bool {
				_, err := x.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: object, Data: make([]byte, 1000+n)})
				return err == nil
			})
			time.Sleep(c.pause)
		}
		after, all := count(0)
		per := float64(after-before) / float64(c.n)
		t.Logf("%s: %d writes in %v, %.1f frames and %d bytes a write on A's disk; 2,688 of them count %.0f MiB beside their bytes", c.what, c.n, time.Since(began).Round(time.Millisecond), per, (all-bytes)/int64(c.n), per*2688/1024)
	}
}

// The writes are as large as the view takes. C goes away in the middle of them, and A and B go on until A takes no more. What is on the disks of A and B
// then has to fit a report (record.MaxReportWork), with the pause and the limits of a daemon.
func TestReview9aWhatIsLeftWhenCGoesAway(t *testing.T) {
	l := newTxnLab(t, func(o *serveOptions) { o.trimPause, o.journals = 0, segment.OriginLimits{} })
	x := l.x
	work := func(m int) (mib int64) {
		_ = filepath.WalkDir(filepath.Join(l.configs[m].ControlDir, "normal-journal"), func(path string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() && strings.HasSuffix(path, ".hfsn") {
				if info, err := e.Info(); err == nil {
					mib += info.Size() + 1<<10
				}
			}
			return nil
		})
		return mib >> 20
	}
	x.file(1, "one", "x")
	object := x.must(1, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: x.root(1), Name: "one"}).Attr.Object
	size, most := 60<<10, [2]int64{}
	write := func(wait time.Duration) bool {
		for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			_, err := x.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: object, Data: make([]byte, size)})
			if err == nil {
				return true
			}
			if size > 4<<10 && strings.Contains(err.Error(), "bytes") {
				size -= 2 << 10
			}
			if time.Until(end) < 10*time.Millisecond {
				t.Log(err)
			}
		}
		return false
	}
	began, n := time.Now(), 0
	for ; time.Since(began) < 25*time.Second && write(20*time.Second); n++ {
		if n%50 == 0 {
			most = [2]int64{max(most[0], work(0)), max(most[1], work(1))}
		}
	}
	t.Logf("%d writes of %d bytes with all nodes; %d and %d MiB now, at most %v", n, size, work(0), work(1), most)
	l.stopOne(2)
	n = 0
	for ; time.Since(began) < 85*time.Second && write(6*time.Second); n++ {
		if n%50 == 0 {
			t.Logf("%d without C: %d and %d MiB", n, work(0), work(1))
		}
	}
	t.Logf("%d writes without C, in %v: a report of A's disk has %d MiB, and one of B's %d, of 256", n, time.Since(began).Round(time.Second), work(0), work(1))
	if work(0) > 256 || work(1) > 256 {
		t.Error("no takeover makes a report of that")
	}
}
