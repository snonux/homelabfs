package normalnode

// What a seal in a copy says to a takeover (task ad5, finding 14 of docs/reviews/REVIEW-ad5-t15.md).

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

const firstSeal = "/x00000000000000000000.seal"

// rolling is B whose next frame rolls its journal, and C whose copy has all but that one. The power goes in the calls of roll.
type rolling struct {
	*testing.T
	b, c *small
}

func newRolling(t *testing.T, data, names vfs.LossMode) *rolling {
	w := &rolling{t, newSmall(t, data, names), newSmallOf(t, id(4), data, names)}
	w.b.cuts, w.c.cuts = true, true
	w.b.gone(w.b.at(w.b.work, 4))
	w.b.gone(segment.OriginDirectory(w.b.work) + firstSeal)
	w.c.copies(w.b.work, 3)
	return w
}

// roll has B write frame 4 and send it once the append returned, as the catch-up does. The power goes at the changing call left of B, or at
// that of C, with a part of the write (vfstest.Cut), and at both nodes behind it. hit is false once there is no such call.
func (w *rolling) roll(atC bool, left, part int) (hit bool) {
	w.Helper()
	ofB, ofC := &vfstest.Cut{Simulator: w.b.disk, Left: -1, Part: part}, &vfstest.Cut{Simulator: w.c.disk, Left: -1, Part: part}
	own, err := NewSharedJournals(ofB, w.b.limits).Journal(w.Context(), w.b.work)
	if err != nil {
		w.Fatal(err)
	}
	ingest, err := w.c.launch(func(d *vfs.Simulator) segment.Backend {
		if d == w.c.disk {
			return ofC
		}
		return d
	}).openCopies(w.Context())
	if err != nil {
		w.Fatal(err)
	}
	if atC {
		ofC.Left = left
	} else {
		ofB.Left = left
	}
	frame := ownFrame(w.T, w.b.work, 4)
	if _, err = own.Append(w.Context(), frame); err == nil {
		_, err = ingest(w.Context(), id(2), frame)
	}
	if hit = ofB.Hit || ofC.Hit; hit != errors.Is(err, vfstest.ErrCut) || !hit && err != nil {
		w.Fatal(hit, err)
	}
	w.b.disk.Crash()
	w.c.disk.Crash()
	return hit
}

// knows is whether anything of what C wrote for frame 4 is there: the frame, or the seal before it.
func (w *rolling) knows() bool {
	w.Helper()
	names, err := namesIn(w.Context(), w.c.disk, receiver.CopyDirectory(w.b.work))
	if err != nil {
		w.Fatal(err)
	}
	return slices.Contains(names, segment.FrameName(4)) || slices.Contains(names, firstSeal[1:])
}

// restarts has a start of C set the cut end aside, if there is one.
func (w *rolling) restarts() {
	w.Helper()
	if _, err := w.c.launch(nil).openCopies(w.Context()); err != nil {
		w.Fatal(err)
	}
}

// Both disks are sound, and the power goes at each write around a roll, at B or at C. No attempt is held for it: a seal
// of B that has nothing behind it says nothing, and no copy has one for a frame that B has not.
func TestARollIsNeverHeldForItsSeal(t *testing.T) {
	for _, atC := range []bool{false, true} {
		eachRoll(t, atC, func(w *rolling, n int) {
			if !atC && w.knows() {
				w.Fatal("C has something of a frame whose append did not return")
			}
			if n%2 == 1 {
				w.restarts()
			}
			for range 1 + (n%5)/4 { // a later attempt for some, as it takes longer
				if why, got := denied(w.T, w.b, w.c); got {
					w.Fatal(why)
				}
				w.b.nextAttempt()
				w.c.nextAttempt()
			}
		})
	}
}

// The same rolls, and then the disk of B loses frame 4, which it had synced, alone or with the seal before it. If anything is left at C of
// what it wrote for that frame, the attempt ends in a conflict, and else nobody can know.
func TestALostFrameBehindASealIsDenied(t *testing.T) {
	known, unknown := 0, 0
	eachRoll(t, true, func(w *rolling, n int) {
		knows := w.knows()
		if n%2 == 1 { // else the look finds the end in its place
			w.restarts()
		}
		w.b.gone(w.b.at(w.b.work, 4))
		seal := segment.OriginDirectory(w.b.work) + firstSeal
		switch n / 2 % 3 {
		case 1:
			w.b.cutTo(seal, 30)
		case 2:
			w.b.gone(seal)
		}
		why, got := denied(w.T, w.b, w.c)
		if got != knows || got && !strings.Contains(why, "that disk was set back") {
			w.Fatalf("C knows of it: %v, denied: %v (%s)", knows, got, why)
		}
		if knows {
			known++
		} else {
			unknown++
		}
	})
	if known < 30 || unknown < 3 {
		t.Fatal(known, unknown)
	}
}

// eachRoll cuts at each call, with each part of a write and each loss, all of it twice: n counts, so its lowest bit tells the two apart.
func eachRoll(t *testing.T, atC bool, check func(w *rolling, n int)) {
	n := 0
	for _, loss := range [][2]vfs.LossMode{{vfs.Lose, vfs.Lose}, {vfs.Lose, vfs.Keep}, {vfs.Keep, vfs.Keep}} {
		for part := range 3 {
			left := 0
			for hit := true; hit; left++ {
				t.Run(fmt.Sprintf("%v %v at C %v part %d call %d", loss[0], loss[1], atC, part, left), func(t *testing.T) {
					for range 2 {
						w := newRolling(t, loss[0], loss[1])
						if hit = w.roll(atC, left, part); !hit {
							return
						}
						check(w, n)
						n++
					}
				})
			}
			if left < 8 {
				t.Fatalf("a roll of %d calls", left)
			}
		}
	}
}

// One frame has one word. If it shows its kind elsewhere, the seal before it adds nothing.
func TestTheLastBegunOfEachStream(t *testing.T) {
	x, y := originStream(newHeldNode(t, nil).auth, id(2), id(61)), originStream(newHeldNode(t, nil).auth, id(2), id(62))
	f := func(s record.OriginStream, n uint64, kind uint16) record.BegunFrame {
		return record.BegunFrame{Stream: s, Sequence: n, Kind: kind}
	}
	const work, recovery = record.NormalChoiceKind, record.NormalForwardedReportKind
	for name, c := range map[string]struct{ in, want []record.BegunFrame }{
		"a seal alone":            {[]record.BegunFrame{f(x, 4, 0)}, []record.BegunFrame{f(x, 4, 0)}},
		"before a frame of work":  {[]record.BegunFrame{f(x, 4, 0), f(x, 4, work)}, []record.BegunFrame{f(x, 4, work)}},
		"before one of a report":  {[]record.BegunFrame{f(x, 4, 0), f(x, 4, recovery), f(x, 4, 0)}, nil},
		"of another stream":       {[]record.BegunFrame{f(y, 4, 0), f(x, 4, recovery)}, []record.BegunFrame{f(y, 4, 0)}},
		"behind the last of work": {[]record.BegunFrame{f(x, 4, 0), f(x, 7, 0), f(x, 5, work), f(x, 2, work)}, []record.BegunFrame{f(x, 7, 0), f(x, 5, work)}},
	} {
		if got := lastBegun(c.in); !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
