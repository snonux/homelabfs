package normalnode

// The independent review of finding 14's cure and of the free space (task ad5; docs/reviews/REVIEW-ad5-seal-and-room.md).

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// copyDirs are the copies that s has of the journals of node.
func (s *small) copyDirs(of record.OriginStream) (out []string) {
	s.t.Helper()
	up := filepath.Dir(receiver.CopyDirectory(of))
	names, err := namesIn(s.t.Context(), s.disk, up)
	if err != nil {
		s.t.Fatal(err)
	}
	slices.Sort(names)
	for _, n := range names {
		out = append(out, up+"/"+n)
	}
	return out
}

// endsAtSeal takes all behind seal number k out of the copy in dir, and leaves size bytes of that seal, or all with -1.
func (s *small) endsAtSeal(dir string, k uint64, size int) bool {
	s.t.Helper()
	names, err := namesIn(s.t.Context(), s.disk, dir)
	if err != nil {
		s.t.Fatal(err)
	}
	seal := fmt.Sprintf("x%020d.seal", k)
	if !slices.Contains(names, seal) {
		return false
	}
	last := 3 * (k + 1) // three frames to an instance
	for _, n := range names {
		if at, ok := segment.FrameNumber(n); ok && at > last {
			s.gone(dir + "/" + n)
		}
		if at, ok := segment.SealNumber(n); ok && at > k {
			s.gone(dir + "/" + n)
		}
	}
	if size >= 0 {
		s.cutTo(dir+"/"+seal, int64(size))
	}
	return true
}

// Two attempts ran, so each node has copies of the other one's work and of its earlier report. Then a copy ends at each of its seals, as a
// copy does that was cut there, and catches up later. Both origins are sound: no attempt may be held, at once or behind a start. At the review also
// with 0 and 40 bytes of the seal: 64 ends.
func TestReviewSRSealsOfSoundOrigins(t *testing.T) {
	tried, recoveries := 0, 0
	for _, atC := range []bool{true, false} {
		for _, size := range []int{-1, 39} {
			for _, start := range []bool{false, true} {
				for dir, more := 0, true; more; dir++ {
					for k := uint64(0); ; k++ {
						b, c := newSmall(t, vfs.Lose, vfs.Lose), newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
						b.cuts, c.cuts = true, true
						for i := range byte(2) {
							if why, got := denied(t, b, c); got {
								t.Fatal(why)
							}
							for _, n := range []*small{b, c} {
								n.promise.Transition, n.promise.Epoch = id(220+i), n.promise.Epoch+1
							}
						}
						at, of := c, b
						if !atC {
							at, of = b, c
						}
						dirs := at.copyDirs(of.work)
						if more = dir < len(dirs); !more || !at.endsAtSeal(dirs[dir], k, size) {
							break
						}
						if !strings.HasSuffix(receiver.CopyDirectory(of.work), filepath.Base(dirs[dir])) {
							recoveries++
						}
						if tried++; start {
							if _, err := at.launch(nil).openCopies(t.Context()); err != nil {
								t.Fatal(err)
							}
						}
						for i := range byte(2) {
							if why, got := denied(t, b, c); got {
								t.Errorf("at C %v, copy %d, seal %d of %d bytes, start %v, attempt %d: %s", atC, dir, k, size, start, i, why)
							}
							for _, n := range []*small{b, c} {
								n.promise.Transition, n.promise.Epoch = id(230+i), n.promise.Epoch+1
							}
						}
					}
				}
			}
		}
	}
	if t.Logf("%d ends, %d in journals of reports", tried, recoveries); tried < 20 || recoveries < 10 {
		t.Fatal(tried, recoveries)
	}
}

// The power goes at C at one changing call of ten, with half a write, while a second attempt brings it the journals of B. Two later attempts find
// that. At the review one call of five.
func TestReviewSRCutsWithinS2(t *testing.T) {
	seals, hits := 0, 0
	for left := 0; ; left += 10 {
		b, c := newSmall(t, vfs.Keep, vfs.Keep), newSmallOf(t, id(4), vfs.Keep, vfs.Keep)
		b.cuts, c.cuts = true, true
		if why, got := denied(t, b, c); got {
			t.Fatal(why)
		}
		b.nextAttempt()
		c.nextAttempt()
		p := pairOfNodes(t, b.reported, c.reported)
		cut := &vfstest.Cut{Left: left, Part: 1}
		p.nodes[id(4)] = c.launch(func(d *vfs.Simulator) segment.Backend {
			if d == c.control {
				return d
			}
			cut.Simulator = d
			return cut
		})
		if _, err := p.exchange(b.reported, c.reported); !cut.Hit {
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		hits++
		b.crash()
		c.crash()
		for _, dir := range c.copyDirs(b.work) {
			names, _ := namesIn(t.Context(), c.disk, dir)
			slices.Sort(names)
			if n := len(names); n > 0 && strings.HasSuffix(names[n-1], ".seal") {
				var frames uint64
				for _, x := range names {
					if at, ok := segment.FrameNumber(x); ok {
						frames = max(frames, at)
					}
				}
				if at, _ := segment.SealNumber(names[n-1]); frames == 3*(at+1) {
					seals++
				}
			}
		}
		for i := range byte(2) {
			for _, n := range []*small{b, c} {
				n.promise.Transition, n.promise.Epoch = id(220+i), n.promise.Epoch+1
			}
			if why, got := denied(t, b, c); got {
				t.Fatalf("call %d, attempt %d: %s", left, i, why)
			}
		}
	}
	if t.Logf("%d cuts, %d with a copy that ends at a seal", hits, seals); hits < 20 {
		t.Fatal(hits, seals)
	}
}

// Finding 1, turned round: the other node has 200 MiB that this one lacks, and the pair is refused before the close, in a plan and by what the
// controller hears. With that room free it passes.
func TestReviewSRShowsWhatS2BringsWithoutRoom(t *testing.T) {
	const brought = 200 << 20 // less than MaxReportWork, so nobody refuses the pair for it
	for _, stopped := range []bool{false, true} {
		f := planGood(t)
		f.disk.stopped = stopped
		f.disk.other = &record.FactsSpace{Journals: []record.JournalWork{{Stream: record.OriginStream{Journal: planID(70)}, Bytes: brought}}}
		planSpaces(&f, nil)
		if l := spaceLines(f); len(l) != 1 || l[0].Name != takeover.BlockRoom {
			t.Errorf("stopped %v: %+v", stopped, l)
		}
		if at := f.disk.told().Places[0]; takeover.Brought(at.Place, f.disk.told(), f.disk.other) != brought || at.Free != at.Wants {
			t.Errorf("stopped %v: %+v", stopped, at)
		}
		planSpaces(&f, func(a, _, _ *spaceAt) { a.free += brought })
		if l := spaceLines(f); len(l) != 0 {
			t.Errorf("%+v", l)
		}
	}
}

// Finding 2, turned round: a disk gives each frame a file of whole blocks. A frame of some 300 bytes is 1.3 KiB of work and 4 KiB of the
// disk, and the bound has room for the margins as such frames.
func TestReviewSRShowsFramesTakeMoreThanTheirWork(t *testing.T) {
	stream := originStream(newHeldNode(t, nil).auth, id(2), id(61))
	dir, work, disk, counted := t.TempDir(), int64(0), int64(0), uint64(0)
	for n := uint64(1); n <= 200; n++ {
		raw := ownFrame(t, stream, n)
		name := filepath.Join(dir, segment.FrameName(n))
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		counted += record.DiskOf(raw)
		work, disk = work+record.WorkOf(raw), disk+info.Sys().(*syscall.Stat_t).Blocks*512
	}
	t.Logf("%d bytes of work, %d of the disk", work, disk)
	of := func(margin int64) int64 { return margin / work * disk } // whole sets of 200
	at := spaceAt{place: record.PlaceJournals}
	if of(record.ReportWorkMargin) <= record.ReportWorkMargin || uint64(of(record.ReportWorkMargin)) > (planDisk{}).needs(at)-spaceSteps || uint64(of(record.ReportWorkUnderWay)) > (planDisk{stopped: true}).needs(at)-spaceSteps {
		t.Error("the margin is not enough")
	}
	if uint64(disk) > counted {
		t.Errorf("%d bytes are counted for %d of the disk", counted, disk)
	}
}

// What a full file system, a quota below what is used and an endless one say, with the bound that asks.
func TestReviewSROddSpaces(t *testing.T) {
	for _, x := range []struct {
		free uint64
		want bool
	}{{0, true}, {^uint64(0), false}} {
		f := planGood(t)
		planSpaces(&f, func(a, b, c *spaceAt) { a.free, b.free, c.free = x.free, x.free, x.free })
		if l := spaceLines(f); (len(l) == 3) != x.want || !x.want && len(l) != 0 {
			t.Errorf("%d free: %+v", x.free, l)
		}
		for _, l := range spaceLines(f) {
			if l.Name != takeover.BlockRoom || len(l.Reason) > record.MaxFactsText {
				t.Errorf("%+v", l)
			}
		}
	}
}
