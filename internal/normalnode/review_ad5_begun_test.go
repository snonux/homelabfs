package normalnode

// The independent review of the cure of finding 11 (task ad5, T15; docs/reviews/REVIEW-ad5-t15.md, "The cure of 11").

import (
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// asides counts what the starts of s put aside of its copies of stream.
func (s *small) asides(stream record.OriginStream) int {
	s.t.Helper()
	names, err := namesIn(s.t.Context(), s.disk, strings.Replace(segment.TornEvidenceDirectory(stream), "origin-v3", "replica-v3", 1))
	if err != nil {
		s.t.Fatal(err)
	}
	return len(names)
}

// Both disks are sound, and the power goes at C at one sync of three while a second attempt brings it the journals of B, with the reports of the
// first attempt in them. A third attempt finds what that left, in its place or set aside, and no node is held for it.
func TestReviewT15BegunByAPowerCutInS2(t *testing.T) {
	for name, m := range map[string][2]vfs.LossMode{"names first": {vfs.Lose, vfs.Keep}, "tear": {vfs.Tear, vfs.Keep}} {
		t.Run(name, func(t *testing.T) {
			at, aside, damaged := 1, 0, 0
			for ; ; at += 3 { // each of the 155 passed at the review
				b, c := newSmall(t, m[0], m[1]), newSmallOf(t, id(4), m[0], m[1])
				b.cuts, c.cuts = true, true
				p := pairOfNodes(t, b.reported, c.reported)
				first := p.nodes[id(2)].own() // the journal of the first report of B
				if _, err := p.exchange(b.reported, c.reported); err != nil {
					t.Fatal(err)
				}
				b.crash()
				b.nextAttempt()
				c.nextAttempt()
				p = pairOfNodes(t, b.reported, c.reported)
				gone := &power{at: at}
				p.nodes[id(4)] = c.launch(func(d *vfs.Simulator) segment.Backend {
					if d == c.control {
						return d
					}
					gone.Simulator = d
					return gone
				})
				_, err := p.exchange(b.reported, c.reported)
				if !gone.gone {
					if err != nil {
						t.Fatal(err)
					}
					break
				}
				c.crash()
				for k := range byte(2) {
					for _, n := range []*small{b, c} {
						n.promise.Transition, n.promise.Epoch = id(220+k), n.promise.Epoch+1
					}
					p = pairOfNodes(t, b.reported, c.reported)
					sets, err := p.exchange(b.reported, c.reported)
					if err != nil && m[0] == vfs.Tear && !strings.Contains(err.Error(), "conflict") {
						damaged++ // zeros within a file, for a person, as before
						break
					}
					if err != nil || sets[0].Unknown() || sets[1].Unknown() {
						t.Fatalf("sync %d: %v", at, err)
					}
					p.givesUpA(b.auth)
					if _, err := p.agrees(b.reported, c.reported); err != nil {
						t.Fatalf("sync %d: %v", at, err)
					}
				}
				aside += min(1, c.asides(b.work)+c.asides(first))
			}
			t.Logf("up to sync %d: %d with an end aside, %d damaged", at-1, aside, damaged)
			if at < 20 || aside == 0 || damaged > at/9 {
				t.Fatalf("up to sync %d: %d with an end aside, %d damaged", at-1, aside, damaged)
			}
		})
	}
}

// Each beginning of each frame that a first attempt wrote at B, in a copy at C and beside it: B has the frame, and nobody is held.
func TestReviewT15BegunOfEachFrameOfAReport(t *testing.T) {
	for _, aside := range []bool{false, true} {
		for _, size := range []int{0, 13, 14, 60} {
			for n, last := uint64(1), uint64(1); n <= last; n++ {
				b, c := newSmall(t, vfs.Lose, vfs.Lose), newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
				b.cuts, c.cuts = true, true
				p := pairOfNodes(t, b.reported, c.reported)
				r := p.nodes[id(2)]
				if _, err := p.exchange(b.reported, c.reported); err != nil {
					t.Fatal(err)
				}
				src, _, err := segment.LookAtOriginSource(t.Context(), b.disk, r.own(), b.limits)
				if err != nil {
					t.Fatal(err)
				}
				var frames [][]byte
				if _, err = src.EachBack(t.Context(), func(raw []byte, _ record.NormalRef) (bool, error) {
					frames = append([][]byte{raw}, frames...)
					return true, nil
				}); err != nil || len(frames) < 3 {
					t.Fatal(len(frames), err)
				}
				last = min(uint64(len(frames)), 3) // the first instance: no seal is needed
				dir := receiver.CopyDirectory(r.own())
				for k := uint64(1); k < n; k++ {
					c.put(dir+"/"+segment.FrameName(k), frames[k-1])
				}
				c.put(dir+"/"+segment.FrameName(n), frames[n-1][:size])
				b.nextAttempt()
				c.nextAttempt()
				if aside {
					if _, err := c.launch(nil).openCopies(t.Context()); err != nil || c.asides(r.own()) != 1 {
						t.Fatal(c.asides(r.own()), err)
					}
				}
				if why, got := denied(t, b, c); got {
					t.Errorf("frame %d, %d bytes, aside %v: %s", n, size, aside, why)
				}
			}
		}
	}
}

// Behind the report nothing without a kind is asked in its own journal, nor what a recovery wrote. A frame of work there is still a word.
func TestReviewT15BegunBehindTheReport(t *testing.T) {
	for _, x := range []struct {
		size int
		want bool
	}{{0, false}, {13, false}, {14, true}, {60, true}} {
		b, c := newSmall(t, vfs.Lose, vfs.Lose), newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
		p := pairOfNodes(t, b.reported, c.reported)
		r := p.nodes[id(2)]
		c.put(receiver.CopyDirectory(r.own())+"/"+segment.FrameName(1), ownFrame(t, r.own(), 1)[:x.size])
		_, err := p.exchange(b.reported, c.reported)
		if got := err != nil; got != x.want {
			t.Errorf("%d bytes: %v", x.size, err)
		}
	}
}

// A copy gets a seal only once the frame behind it came (rollIfFull), so a seal at its end, cut or whole, is a word of that frame as well
// (finding 14, cured). Short ones do not say which frame that is: the copy says it.
func TestReviewT15BegunASealDenies(t *testing.T) {
	const seal = "/x00000000000000000000.seal"
	for _, x := range []struct {
		bytes int // of the seal, -1 is all
		aside bool
	}{{0, false}, {30, false}, {79, false}, {0, true}, {30, true}, {39, true}, {40, true}, {79, true}, {-1, false}} {
		t.Run(fmt.Sprintf("%d bytes, aside %v", x.bytes, x.aside), func(t *testing.T) {
			b, c := newSmall(t, vfs.Lose, vfs.Lose), newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
			b.cuts, c.cuts = true, true
			raw, err := readWholeFile(t, b.disk, segment.OriginDirectory(b.work)+seal)
			if err != nil {
				t.Fatal(err)
			}
			b.gone(b.at(b.work, 4)) // B lost what it had synced, the file and its name
			c.copies(b.work, 3)
			if x.bytes >= 0 {
				raw = raw[:x.bytes]
			}
			c.put(receiver.CopyDirectory(b.work)+seal, raw)
			if x.aside {
				if _, err := c.launch(nil).openCopies(t.Context()); err != nil || c.asides(b.work) != 1 {
					t.Fatal(c.asides(b.work), err)
				}
			}
			why, got := denied(t, b, c)
			if !got || !strings.Contains(why, "or the seal before it") || !strings.Contains(why, "frame 4") {
				t.Errorf("denied: %v (%s)", got, why)
			}
		})
	}
}

// All that B has is a cut first frame, so its report has no frontier and names the journal only among its cut ends (Set.Cuts). An empty
// file in the copy says all the same that B had the frame (finding 15, cured).
func TestReviewT15BegunAFirstFrameDenies(t *testing.T) {
	for _, x := range []struct {
		size int
		want bool
	}{{0, true}, {13, true}, {60, true}} {
		t.Run(fmt.Sprint(x.size), func(t *testing.T) {
			b, c := newSmall(t, vfs.Lose, vfs.Lose), newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
			b.cuts, c.cuts = true, true
			for n := uint64(1); n <= 4; n++ {
				b.gone(b.at(b.work, n))
			}
			b.gone(segment.OriginDirectory(b.work) + "/x00000000000000000000.seal")
			b.put(b.at(b.work, 1), ownFrame(t, b.work, 1)[:20])
			c.put(receiver.CopyDirectory(b.work)+"/"+segment.FrameName(1), ownFrame(t, b.work, 1)[:x.size])
			if why, got := denied(t, b, c); got != x.want {
				t.Errorf("denied: %v (%s)", got, why)
			}
		})
	}
}

func readWholeFile(t *testing.T, disk *vfs.Simulator, name string) ([]byte, error) {
	t.Helper()
	f, err := disk.Open(t.Context(), name, 0, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	i, err := disk.Stat(t.Context(), name)
	if err != nil {
		return nil, err
	}
	raw := make([]byte, i.Size)
	_, err = f.ReadAt(t.Context(), raw, 0)
	return raw, err
}
