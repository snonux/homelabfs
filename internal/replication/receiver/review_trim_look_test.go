package receiver

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// A second review of hb5-floor-trim (REVIEW-hb5-trim-look.md), 5645d25c.

// A node with trims off, on a disk that answers yes only to what a trim waits for. Other nodes send
// it ordinary frames, their checkpoints and, as a node with trims on does, a release. Nothing of
// its own may go below what it keeps: nothing here gives room back.
//
// Shows what is left: the release itself is taken, one small frame for each stream that another
// node trims. The frames behind it wait, so it is one for a stream and no more.
func TestLookNothingActsWithTrimsOff(t *testing.T) {
	const streams = 40
	l := newLab(t, segment.OriginLimits{})
	l.mustKeep(l.sim, false)
	var all []*foreign
	for n := range streams {
		f := newForeign(t, origins[n%len(origins)])
		f.stream.Journal = record.UUID{0x41, byte(n >> 8), byte(n), 1}
		all = append(all, f)
		l.ingest(f.next())
	}
	l.advance(time.Hour)
	l.flush() // the first checkpoint of each stream, with room
	started := l.own.Next()
	var ordinary, special, awaited, notAwaited int
	l.rcv.cfg.Room = func(_ int, frame CopyFrame) bool {
		if frame == Ordinary {
			ordinary++
			return false
		}
		special++
		return true
	}
	l.rcv.cfg.OwnRoom = func(a bool) bool {
		if a {
			awaited++
		} else {
			notAwaited++
		}
		return a
	}
	// A copy takes frames in order. One stream in two begins with the release, the others with
	// checkpoints in front of it.
	var checkpoints, releases, behind int
	for n, f := range all {
		var frames [][]byte
		if n%2 == 1 {
			frames = append(frames, f.nextCheckpoint(), f.nextCheckpoint())
		}
		frames = append(frames, f.release(), f.nextCheckpoint(), f.next())
		for i, frame := range frames {
			if l.ingest(frame).Action != Appended {
				break
			}
			switch at := i - len(frames) + 3; {
			case at < 0:
				checkpoints++
			case at == 0:
				releases++
			default:
				behind++
			}
		}
	}
	for range 5 {
		l.advance(time.Hour)
		l.flush()
	}
	own := l.own.Next() - started
	t.Logf("with trims off: %d copied checkpoints, %d copied releases, %d frames behind a release, %d own frames; asked %d ordinary, %d for a trim, own %d awaited and %d not",
		checkpoints, releases, behind, own, ordinary, special, awaited, notAwaited)
	if checkpoints != 0 || behind != 0 {
		t.Errorf("%d checkpoints and %d frames behind a release went below what is kept", checkpoints, behind)
	}
	if own != 0 || awaited != 0 {
		t.Errorf("%d own frames, %d questions as awaited, with trims off", own, awaited)
	}
	if releases != 0 && releases != streams/2 {
		t.Errorf("%d of %d releases", releases, streams/2)
	}
	if releases == 0 {
		t.Error("closed: a release waits too with trims off; turn this test round")
	}
}
