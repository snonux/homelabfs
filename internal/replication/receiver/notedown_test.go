package receiver

import (
	"errors"
	"git.buetow.org/homelabfs/internal/vfs"
	"os"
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

// notedLook is what the scan of the repair says of the disk. Noted: it has the trace of a loss,
// and so it is in no repair (docs/spec/Checkpoints-W3-noted-disks.md).
type notedLook struct {
	tornwitness.Result
	Noted int
}

func (l *notedLab) scan(t *testing.T, c *vfstest.Cut) notedLook {
	t.Helper()
	res, err := tornwitness.Scan(t.Context(), c, tornwitness.Question{Stream: l.f.stream, Sequence: uint64(len(l.f.frames) + 1)}, nil)
	if err != nil {
		t.Fatalf("the disk cannot be read after the cut: %v\n%s", err, namesBelow(t, c, lostRoot))
	}
	look := notedLook{Result: res}
	if (res.Trace != "") != (res.Unproved() != "") {
		t.Fatalf("trace %q, and the rule says %q", res.Trace, res.Unproved())
	}
	if res.Trace != "" {
		look.Noted = 1
	}
	return look
}

// counts: the repair would take this disk's word.
func (k notedLook) counts() bool { return k.Unproved() == "" }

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
	if res := l.scan(t, c); second != (res.Noted > 0) || second == res.counts() {
		t.Fatalf("before the loss: %d noted, counts %v", res.Noted, res.counts())
	}
}

// after looks at the disk that the cut left, and at what the next start makes of it. same: the
// noting changed nothing yet. Once it changed anything the disk has the trace, counts for
// nothing, and a start changes nothing of that. A start notes nothing by itself any more.
func (l *notedLab) after(t *testing.T, c *vfstest.Cut) (same bool) {
	same = notesBelow(t, c) == l.before
	was := l.scan(t, c)
	if was.counts() && (!same || l.before != "") {
		t.Fatalf("the noting was cut off after its first change, and the disk counts:\n%s", namesBelow(t, c, lostRoot))
	}
	l.launch(t, c, l.last+1)
	if res := l.scan(t, c); res.counts() != was.counts() {
		t.Fatalf("after the next start the disk counts: %v, before it: %v:\n%s", res.counts(), was.counts(), namesBelow(t, c, lostRoot))
	}
	return same
}

// The power goes at every step of a daemon's noting, the first one of a disk and one after an
// earlier noting (REVIEW-cl5.md, M1; docs/spec/Checkpoints-W3-noted-disks.md). A frame of
// another node's journal names an own journal that was on the disk before the loss: by the
// rule of cl5-l1 before 2026-12-25 that could prove falsely. Now the disk counts only while
// the noting changed nothing at all, which is the loss without a trace that the spec names.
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
	own = ownStream()
	own.Journal = id(62)
	return sim, f, own
}

// Turned round on 2026-12-25: a start finished the noting of an earlier build and wrote the
// list. Now a start writes nothing below replica-lost-v3: the one note is the trace, the disk
// is in no repair, and the own journal gets no note. The list of the builds of cl5-l1 is a
// stray file: the scan cannot read such a disk, the start does not look at it.
func TestOpenFinishesTheNotingOrRefuses(t *testing.T) {
	sim, f, own := notedByAnEarlierBuild(t)
	before := namesBelow(t, sim, lostRoot)
	if _, err := starts(t, sim, 63, 62); err != nil {
		t.Fatal(err)
	}
	if namesBelow(t, sim, lostRoot) != before || notes(t, sim, own) != 0 || notes(t, sim, f.stream) != 1 {
		t.Fatalf("the start changed the notes:\n%s", namesBelow(t, sim, lostRoot))
	}
	q := tornwitness.Question{Stream: f.stream, Sequence: 2}
	if res, err := tornwitness.Scan(t.Context(), sim, q, nil); err != nil || res.Unproved() == "" {
		t.Fatalf("a disk with one note counts: %+v, %v", res, err)
	}
	file, err := sim.Open(t.Context(), lostRoot+"/noted-own", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Close(), sim.SyncDir(t.Context(), lostRoot)); err != nil {
		t.Fatal(err)
	}
	if _, err := starts(t, sim, 64, 63, 62); err != nil {
		t.Fatalf("a start with a stray list: %v", err)
	}
	if _, err := tornwitness.Scan(t.Context(), sim, q, nil); !errors.Is(err, tornwitness.ErrUnread) || !strings.Contains(err.Error(), "noted-own") {
		t.Fatalf("the scan reads a disk with a stray list: %v", err)
	}
}

// REVIEW-cl5-6.md, Q4: the name of the trace is taken by a file. No loss can be noted, and
// the error must not tell anybody to move that file away alone, which would make a disk that
// looks as if it never lost anything: it asks for an empty directory in its place. The scan
// of the repair cannot read such a disk, and says the same.
func TestCl5AFileInThePlaceOfTheTrace(t *testing.T) {
	c, l := rcl5eDisk(t), &notedLab{f: newForeign(t, origins[0])}
	l.launch(t, c, 62)
	l.f.next()
	l.send(t)
	rcl5ePut(t, c, lostRoot, []byte("in the way\n"))
	err := l.r.NoteDoubt(t.Context())
	if err == nil || !strings.Contains(err.Error(), "never only move it away") || !strings.Contains(err.Error(), "make an empty directory") {
		t.Fatalf("the doubt: %v", err)
	}
	if _, err := l.r.Ingest(t.Context(), id(30), l.f.next()); err == nil {
		t.Fatal("the copy takes a frame after a doubt that could not be noted")
	}
	q := tornwitness.Question{Stream: l.f.stream, Sequence: 3}
	if _, err := tornwitness.Scan(t.Context(), c, q, nil); !errors.Is(err, tornwitness.ErrUnread) || !strings.Contains(err.Error(), "make an empty directory "+lostRoot+" in its place") {
		t.Fatalf("the scan: %v", err)
	}
}
