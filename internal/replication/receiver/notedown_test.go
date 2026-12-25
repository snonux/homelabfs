package receiver

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// namesBelow lists every name below dir, a directory with "/" behind it.
func namesBelow(t *testing.T, b segment.Backend, dir string) (out string) {
	t.Helper()
	names, err := listNames(t.Context(), b, dir)
	if err != nil {
		if strings.Contains(err.Error(), "not a directory") {
			return ""
		}
		t.Fatal(err)
	}
	for _, name := range names {
		out += dir + "/" + name + "\n" + namesBelow(t, b, dir+"/"+name)
	}
	return out
}

// REVIEW-cl5.md, M1 (docs/spec/Checkpoints-W3-daemon-retention.md, "A disk that noted a loss
// proves, or is no witness"): the power goes at every step of a daemon's noting, the first one
// of a disk and one after an earlier, whole noting. A frame of another node's journal names an
// own journal that was on the disk before the loss. The scan of the repair must never take
// that journal for one begun after the loss, unless the noting changed nothing at all yet,
// which is a loss that nobody noted. The next start finishes what was cut off.
func TestNotedOwnPowerCuts(t *testing.T) {
	for name, second := range map[string]bool{"the first noting": false, "a noting after a whole one": true} {
		t.Run(name, func(t *testing.T) {
			var (
				f      *foreign
				r      *Receiver
				before string
				last   byte
			)
			unchanged, changed := 0, 0
			scan := func(t *testing.T, c *vfstest.Cut) tornwitness.Result {
				t.Helper()
				res, err := tornwitness.Scan(t.Context(), c, tornwitness.Question{Stream: f.stream, Sequence: uint64(len(f.frames) + 1)}, nil)
				if err != nil {
					t.Fatalf("the disk cannot be read after the cut: %v\n%s", err, namesBelow(t, c, lostRoot))
				}
				return res
			}
			launch := func(t *testing.T, c *vfstest.Cut, n byte) {
				t.Helper()
				earlier := []byte{}
				for m := n - 1; m >= 61; m-- {
					earlier = append(earlier, m)
				}
				var err error
				if r, err = starts(t, c, n, earlier...); err != nil {
					t.Fatal(err)
				}
				last = n
			}
			// naming gives the copy a frame that says that f's node has the first frame of this node's present journal.
			naming := func(t *testing.T) {
				t.Helper()
				own := ownStream()
				own.Journal = id(last)
				if len(f.frames) == 0 {
					f.next()
				}
				n := uint64(len(f.frames) + 1)
				f.frames = append(f.frames, f.encode(record.NormalRecord{Stream: f.stream, Sequence: n, Operation: id(byte(80 + n)), Creator: launchOf(f.stream.Origin),
					Payload: record.NormalFrontier{Stream: own, Received: 1, Durable: 1}}))
				for _, frame := range f.frames[len(f.frames)-int(min(n, 2)):] {
					if _, err := r.Ingest(t.Context(), id(30), frame); err != nil {
						t.Fatal(err)
					}
				}
				if err := r.Flush(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
				f = newForeign(t, origins[0])
				launch(t, c, 62)
				if second {
					if err := r.NoteDoubt(t.Context()); err != nil {
						t.Fatal(err)
					}
					launch(t, c, 63)
				}
				naming(t)
				before = namesBelow(t, c, lostRoot)
				if res := scan(t, c); second != (res.Younger != nil) || second != (res.Noted > 0) {
					t.Fatalf("before the loss: %d noted, proof %+v", res.Noted, res.Younger)
				}
			}, func(t *testing.T, c *vfstest.Cut) error {
				return r.NoteDoubt(t.Context())
			}, func(t *testing.T, c *vfstest.Cut) {
				same := namesBelow(t, c, lostRoot) == before
				if res := scan(t, c); res.Younger != nil && !same {
					t.Fatalf("the noting was cut off, and journal %s, which is older than the loss, is taken for a younger one:\n%s", res.Younger.Journal, namesBelow(t, c, lostRoot))
				}
				if same {
					unchanged++
				} else {
					changed++
				}
				launch(t, c, last+1) // the next start finishes the noting, if one was begun
				if res := scan(t, c); res.Younger != nil && !same || !same && res.Noted == 0 {
					t.Fatalf("after the next start: %d noted, proof %+v:\n%s", res.Noted, res.Younger, namesBelow(t, c, lostRoot))
				}
				if _, err := c.Stat(t.Context(), lostRoot+"/noted-own"); !same && err != nil {
					t.Fatalf("the next start did not finish the noting: %v", err)
				}
			})
			if unchanged == 0 || changed < 10 {
				t.Fatalf("%d cuts before the first change and %d after it", unchanged, changed)
			}
		})
	}
}
