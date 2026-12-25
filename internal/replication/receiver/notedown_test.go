package receiver

import (
	"errors"
	"git.buetow.org/homelabfs/internal/vfs"
	"os"
	"slices"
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

// notesBelow is namesBelow without the directories on the way to a note, which say nothing.
func notesBelow(t *testing.T, b segment.Backend) (out string) {
	for line := range strings.Lines(namesBelow(t, b, lostRoot)) {
		if strings.Count(line, "/") >= 7 || strings.Count(line, "/") == 1 && !strings.HasSuffix(line, "1\n") {
			out += line
		}
	}
	return out
}

// notedLab is a node with a copy of f's journal, at the launch last of its daemon.
type notedLab struct {
	f      *foreign
	r      *Receiver
	before string // notesBelow before the noting that is cut
	last   byte
	sent   int
}

func (l *notedLab) scan(t *testing.T, c *vfstest.Cut) tornwitness.Result {
	t.Helper()
	res, err := tornwitness.Scan(t.Context(), c, tornwitness.Question{Stream: l.f.stream, Sequence: uint64(len(l.f.frames) + 1)}, nil)
	if err != nil {
		t.Fatalf("the disk cannot be read after the cut: %v\n%s", err, namesBelow(t, c, lostRoot))
	}
	return res
}

func (l *notedLab) launch(t *testing.T, c *vfstest.Cut, n byte) {
	t.Helper()
	earlier := []byte{}
	for m := n - 1; m >= 61; m-- {
		earlier = append(earlier, m)
	}
	var err error
	if l.r, err = starts(t, c, n, earlier...); err != nil {
		t.Fatal(err)
	}
	l.last = n
}

func (l *notedLab) send(t *testing.T) {
	t.Helper()
	for ; l.sent < len(l.f.frames); l.sent++ {
		if _, err := l.r.Ingest(t.Context(), id(30), l.f.frames[l.sent]); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.r.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// naming gives the copy a frame that says that f's node has the first frame of this node's present journal.
func (l *notedLab) naming(t *testing.T) {
	t.Helper()
	own := ownStream()
	own.Journal = id(l.last)
	n := uint64(len(l.f.frames) + 1)
	l.f.frames = append(l.f.frames, l.f.encode(record.NormalRecord{Stream: l.f.stream, Sequence: n, Operation: id(byte(80 + n)), Creator: launchOf(l.f.stream.Origin),
		Payload: record.NormalFrontier{Stream: own, Received: 1, Durable: 1}}))
	l.send(t)
}

// prepare: a copy with one frame; if second, a whole noting and a new launch; then the frame that names the present own journal.
func (l *notedLab) prepare(t *testing.T, c *vfstest.Cut, second bool) {
	l.f, l.sent = newForeign(t, origins[0]), 0
	l.launch(t, c, 62)
	l.f.next()
	l.send(t)
	if second {
		if err := l.r.NoteDoubt(t.Context()); err != nil {
			t.Fatal(err)
		}
		l.launch(t, c, 63)
	}
	l.naming(t)
	l.before = notesBelow(t, c)
	if res := l.scan(t, c); second != (res.Younger != nil) || second != (res.Noted > 0) {
		t.Fatalf("before the loss: %d noted, proof %+v", res.Noted, res.Younger)
	}
}

// after looks at the disk that the cut left, and at what the next start makes of it. same: the noting changed nothing yet.
func (l *notedLab) after(t *testing.T, c *vfstest.Cut) (same bool) {
	same = notesBelow(t, c) == l.before
	if res := l.scan(t, c); res.Younger != nil && !same {
		t.Fatalf("the noting was cut off, and journal %s, which is older than the loss, is taken for a younger one:\n%s", res.Younger.Journal, namesBelow(t, c, lostRoot))
	}
	l.launch(t, c, l.last+1) // the next start finishes the noting, if one was begun
	if res := l.scan(t, c); res.Younger != nil && !same || !same && res.Noted == 0 {
		t.Fatalf("after the next start: %d noted, proof %+v:\n%s", res.Noted, res.Younger, namesBelow(t, c, lostRoot))
	}
	if _, err := c.Stat(t.Context(), notedOwnFile); !same && err != nil {
		t.Fatalf("the next start did not finish the noting: %v", err)
	}
	return same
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
			l := &notedLab{}
			unchanged, changed := 0, 0
			vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) { l.prepare(t, c, second) }, func(t *testing.T, c *vfstest.Cut) error {
				return l.r.NoteDoubt(t.Context())
			}, func(t *testing.T, c *vfstest.Cut) {
				if l.after(t, c) {
					unchanged++
				} else {
					changed++
				}
			})
			t.Logf("%d cuts before the first change of the noting, %d after it", unchanged, changed)
			if unchanged == 0 || changed < 10 {
				t.Fatal("the cuts show too little")
			}
		})
	}
}

// notedByAnEarlierBuild is a disk with a copy and a note of it alone, and no list; own is the journal of its launch.
func notedByAnEarlierBuild(t *testing.T) (sim *vfs.Simulator, f *foreign, own record.OriginStream) {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	f = newForeign(t, origins[0])
	r, err := starts(t, sim, 62)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Ingest(t.Context(), id(30), f.next()); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(r.Flush(t.Context()), r.writeLossNote(t.Context(), f.stream, "of an earlier build\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := sim.Stat(t.Context(), notedOwnFile); err == nil {
		t.Fatal("one note wrote the list")
	}
	own = ownStream()
	own.Journal = id(62)
	return sim, f, own
}

// A start finds notes that a build before the list wrote, of the copy alone: it notes the own
// journal too and writes the list. A list that cannot be read refuses the start by name, with
// what to do, and doing it leads out.
func TestOpenFinishesTheNotingOrRefuses(t *testing.T) {
	sim, f, own := notedByAnEarlierBuild(t)
	r, err := starts(t, sim, 63, 62)
	if err != nil {
		t.Fatal(err)
	}
	listed, err := r.readNotedOwn(t.Context())
	if err != nil || len(listed) != 1 || listed[0] != own || notes(t, sim, own) != 1 || notes(t, sim, f.stream) != 1 {
		t.Fatalf("after the start the list names %v: %v", listed, err)
	}
	whole, err := readBounded(t.Context(), sim, notedOwnFile, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	file, err := sim.Open(t.Context(), notedOwnFile, os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt(t.Context(), whole[:len(whole)/2], 0); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := r.NoteDoubt(t.Context()); !errors.Is(err, ErrNotingUnfinished) {
		t.Fatalf("a noting over half a list: %v", err)
	}
	if _, err = starts(t, sim, 64, 63, 62); !errors.Is(err, ErrNotingUnfinished) || !strings.Contains(err.Error(), "move that file out of the journal root") {
		t.Fatalf("a start with half a list: %v", err)
	}
	if err := sim.Rename(t.Context(), notedOwnFile, "kept-noted-own"); err != nil {
		t.Fatal(err)
	}
	if r, err = starts(t, sim, 64, 63, 62); err != nil {
		t.Fatal(err)
	}
	if listed, err := r.readNotedOwn(t.Context()); err != nil || !slices.Contains(listed, own) {
		t.Fatalf("after the file was moved away: %v, %v", listed, err)
	}
}
