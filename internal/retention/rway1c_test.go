package retention

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

const daemonIntents = "origin-reclaim-v3/node" // as in the daemon

// Last look at 9d5-lost-way1. An origin trims a journal of 8 frames, of which the others have
// copies that are whole. The power goes at every step of the trim. Its disk must still say that
// it had all 8, or the repair of any torn journal refuses for good.
func TestRway1cATrimmedOriginIsNotShort(t *testing.T) {
	trimmed, unread := 0, 0
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep} {
		for _, names := range []vfs.LossMode{vfs.Lose, vfs.Keep} {
			for part := range 3 {
				for n, hit := 0, true; hit; n++ {
					f := newTrimFixtureNS(t, mode, names)
					if err := errors.Join(f.sim.Rename(f.ctx, "reclaim-v3", "origin-reclaim-v3"), f.sim.SyncDir(f.ctx, ".")); err != nil {
						t.Fatal(err)
					}
					config := func(b segment.Backend) TrimConfig {
						cfg := f.config(b)
						cfg.IntentDir = daemonIntents
						return cfg
					}
					c := &vfstest.Cut{Simulator: f.sim, Left: n, Part: part}
					f.src = f.open(f.sim)
					_, err := Trim(f.ctx, config(c))
					if hit = c.Hit; !hit && err != nil {
						t.Fatal(err)
					}
					f.sim.Crash()
					if !f.exists("s00000000000000000001.hfsn") {
						trimmed++
					}
					for _, when := range []string{"after the cut", "after the next open"} {
						r, err := tornwitness.Scan(f.ctx, f.sim, tornwitness.Question{Stream: trimStream, Sequence: 20}, nil)
						if errors.Is(err, tornwitness.ErrUnread) && when == "after the cut" {
							if strings.Contains(err.Error(), "does not know") {
								t.Fatal(err) // of the fixture, not of the trim
							}
							unread++ // refused until the next start, not for good
							t.Log(err)
						} else if has := r.Journals[tornwitness.StreamText(trimStream)]; err != nil || has < 8 {
							t.Fatalf("mode %v %v, part %d, step %d, %s: the origin has %d frames of 8: %v", mode, names, part, n, when, has, err)
						}
						if when == "after the cut" {
							f.src = f.open(f.sim)
							if _, err := Trim(f.ctx, config(f.sim)); err != nil { // the next lifetime finishes it
								t.Fatal(err)
							}
						}
					}
				}
			}
		}
	}
	if trimmed == 0 {
		t.Fatal("no cut came after a frame was removed")
	}
	t.Logf("%d cuts after a frame was removed, %d disks that cannot be read before the next start", trimmed, unread)
}
