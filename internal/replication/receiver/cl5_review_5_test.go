package receiver

// Fifth review of cl5 (REVIEW-cl5.md, part 5): attacks on the cures of N1 to N3. The names with P and a number are
// findings and red, the others are guards.

import (
	"errors"
	"fmt"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"os"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func rcl5eDisk(t *testing.T) *vfstest.Cut {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return &vfstest.Cut{Simulator: sim, Left: -1}
}

func rcl5ePut(t *testing.T, c *vfstest.Cut, name string, raw []byte) {
	t.Helper()
	f, err := c.Simulator.Open(t.Context(), name, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 0 {
		_, err = f.WriteAt(t.Context(), raw, 0)
	}
	if err := errors.Join(err, f.Sync(t.Context()), f.Close(), c.SyncDir(t.Context(), path.Dir(name))); err != nil {
		t.Fatal(err)
	}
}

// Cured by the rule of 2026-12-25 (docs/spec/Checkpoints-W3-noted-disks.md): there is no list any more, and what
// stays when every note is gone is the directory replica-lost-v3 itself, the trace. As the reviewer wrote it:
// P1. The second loss takes every note and leaves the list. The list names journal 62 and its note is gone, which
// is the very sign that N1 keeps. But the scan asks for the list only if there is a note, so the disk looks as if it
// had never lost anything. The start sees it.
func TestRcl5eP1_TheListAloneIsNoSignForTheScan(t *testing.T) {
	c, l := rcl5eDisk(t), &notedLab{}
	l.prepare(t, c, true)
	rcl5dLose(t, c, rcl5dOwn(62))
	if res := l.scan(t, c); res.Noted == 0 {
		t.Fatalf("one note is gone: %+v", res)
	}
	rcl5dLose(t, c, l.f.stream)
	if res := l.scan(t, c); res.Noted == 0 {
		t.Errorf("all notes are gone and the directory is there: %d noted; such a disk counts", res.Noted)
	}
	l.launch(t, c, 64)
	if res := l.scan(t, c); res.Noted == 0 || false || res.counts() {
		t.Errorf("the start did not see it: %+v", res)
	}
}

// notedOwnFile is where the builds of cl5-l1 before 2026-12-25 kept their list of noted journals.
const notedOwnFile = lostRoot + "/noted-own"

// Place 1. The list is missing, or half, and the note of 62 is gone or there; 63 has none. The noting that a start
// makes is cut off everywhere. Half a list refuses the start and changes nothing.
func TestRcl5eTheListIsMissingOrHalf(t *testing.T) {
	t.Parallel()
	for name, gone := range map[string]bool{"and the note of 62 too": true, "alone": false} {
		if !gone && os.Getenv("HFS_CL5_LONG") == "" {
			continue // the package is near the limit of the quick set
		}
		t.Run(name, func(t *testing.T) {
			wrong, places := 0, 0
			l := &notedLab{}
			vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
				l.prepare(t, c, true)
				if gone {
					rcl5dLose(t, c, rcl5dOwn(62))
				}
				// Turned round on 2026-12-25: half a list refused the start. The list of those builds is a stray
				// file now: the start does not look at it and changes nothing, and the scan cannot read the disk.
				rcl5ePut(t, c, notedOwnFile, []byte(`{"format": "homelabfs.journal-noted-own/1", "own": [`))
				before := namesBelow(t, c, lostRoot)
				if _, err := starts(t, c, 64, 63, 62); err != nil || namesBelow(t, c, lostRoot) != before {
					t.Fatalf("a start with half a list: %v", err)
				}
				q := tornwitness.Question{Stream: l.f.stream, Sequence: uint64(len(l.f.frames) + 1)}
				if _, err := tornwitness.Scan(t.Context(), c, q, nil); !errors.Is(err, tornwitness.ErrUnread) {
					t.Fatalf("half a list: %v", err)
				}
				if err := errors.Join(c.Rename(t.Context(), notedOwnFile, "kept"), c.SyncDir(t.Context(), lostRoot), c.SyncDir(t.Context(), "."), c.Unlink(t.Context(), "kept"), c.SyncDir(t.Context(), ".")); err != nil {
					t.Fatal(err)
				}
			}, func(t *testing.T, c *vfstest.Cut) error {
				_, err := rcl5dStart(t, c, 65, []byte{64, 63, 62}, func() {})
				if c.Hit {
					return vfstest.ErrCut
				}
				return err
			}, func(t *testing.T, c *vfstest.Cut) {
				places++
				if l.scan(t, c).counts() {
					wrong++
				}
				l.launch(t, c, 66)
				if res := l.scan(t, c); res.counts() || false || res.Noted == 0 {
					t.Fatalf("after the next start: %+v", res)
				}
			})
			t.Logf("%d places of the cut", places)
			if wrong > 0 {
				t.Errorf("%d of %d places leave a false proof", wrong, places)
			}
		})
	}
}

// Place 2. The doubt could not be noted, and the noting that the new copy repeats is cut off, or fails, at each step.
func TestRcl5eTheRepeatedNotingIsCut(t *testing.T) {
	t.Parallel()
	l, other := &notedLab{}, (*foreign)(nil)
	places, frames := 0, 0
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		l.prepare(t, c, true)
		l.launch(t, c, 64)
		c.Left = 0
		if err := l.r.NoteDoubt(t.Context()); err == nil {
			t.Fatal("the noting did not fail")
		}
		c.Left, c.Hit = -1, false
		other = newForeign(t, origins[1])
	}, func(t *testing.T, c *vfstest.Cut) error {
		_, err := l.r.Ingest(t.Context(), id(30), other.next())
		if err = errors.Join(err, l.r.Flush(t.Context())); err == nil && c.Hit {
			return vfstest.ErrCut
		}
		return err
	}, func(t *testing.T, c *vfstest.Cut) {
		places++
		changed := notesBelow(t, c) != l.before
		names, err := listNames(t.Context(), c, replicaDirectory(other.stream))
		if err != nil {
			t.Fatal(err)
		}
		if frame := strings.Contains(strings.Join(names, " "), ".hfsn"); frame {
			frames++
			if notes(t, c, rcl5dOwn(63)) != 1 {
				t.Fatal("the new copy has a frame and 63 has no note")
			}
		}
		if res := l.scan(t, c); res.counts() && changed {
			t.Fatalf("the disk counts:\n%s", notesBelow(t, c))
		}
	})
	t.Logf("%d places, %d with a frame of the new copy", places, frames)
}

// P2. Something in the way of one note, for good: a file where the directory of a note belongs. In a doubt no copy of
// any journal takes a frame then, new ones too, in this launch and every later one. That is the safe side. The text
// has to say what a person can do.
func TestRcl5eP2_ANoteThatCannotBeWritten(t *testing.T) {
	c, l := rcl5eDisk(t), &notedLab{f: newForeign(t, origins[0])}
	l.launch(t, c, 62)
	l.f.next()
	l.send(t)
	in := lostRoot + "/" + streamSuffix(l.f.stream)
	mkdirs(t, c, path.Dir(in))
	rcl5ePut(t, c, in, nil)
	said := map[string]error{"the doubt": l.r.NoteDoubt(t.Context())}
	_, said["a new copy"] = l.r.Ingest(t.Context(), id(30), newForeign(t, origins[1]).next())
	_, said["the open copy"] = l.r.Ingest(t.Context(), id(30), l.f.next())
	// Turned round on 2026-12-25: the next start failed too. A start notes nothing any more; the scan of the repair
	// refuses that disk by the file's name.
	if _, err := starts(t, c, 63, 62); err != nil {
		t.Errorf("the next start: %v", err)
	}
	if _, err := tornwitness.Scan(t.Context(), c, tornwitness.Question{Stream: l.f.stream, Sequence: 3}, nil); !errors.Is(err, tornwitness.ErrUnread) || !strings.Contains(err.Error(), in) {
		t.Errorf("the scan: %v", err)
	}
	for name, err := range said {
		t.Logf("%s: %v", name, err)
		if err == nil {
			t.Errorf("%s: no error", name)
		} else if !strings.Contains(err.Error(), "What to do") {
			t.Errorf("%s: the text does not say what to do", name)
		}
	}
}

// P3. A copy of a journal that has no frame yet is confirmed up to 0 (Need), and that frontier names the journal. So
// 63 can be named before it has a file. If the disk loses something in the same launch and the round is opened anew, the noting
// passes 63 over, since it has no file, and then 63, older than the loss, proves.
func TestRcl5eP3_AJournalNamedBeforeItsFirstFrame(t *testing.T) {
	c, l := rcl5eDisk(t), &notedLab{f: newForeign(t, origins[0])}
	l.launch(t, c, 62)
	l.f.next()
	l.send(t)
	if err := l.r.NoteDoubt(t.Context()); err != nil {
		t.Fatal(err)
	}
	named := rcl5dOwn(63)
	l.f.frames = append(l.f.frames, l.f.encode(record.NormalRecord{Stream: l.f.stream, Sequence: 2, Operation: id(82), Creator: launchOf(l.f.stream.Origin), Payload: record.NormalFrontier{Stream: named}}))
	var err error
	if l.r, err = rcl5dStart(t, c, 63, []byte{62}, func() {}); err != nil {
		t.Fatal(err)
	}
	if names, err := listNames(t.Context(), c, segment.OriginDirectory(named)); err != nil || len(names) != 0 {
		t.Fatalf("63 has a file already: %v %v", names, err)
	}
	// Here the disk loses the copy with frame 2. The same launch opens a round, in doubt, and gets the copy again.
	if l.r, err = rcl5dStart(t, c, 63, []byte{62}, func() {}); err != nil {
		t.Fatal(err)
	}
	if err := l.r.NoteDoubt(t.Context()); err != nil {
		t.Fatal(err)
	}
	l.last = 63
	l.send(t)
	res := l.scan(t, c)
	if res.counts() {
		t.Errorf("after a noted doubt the disk counts, with a frame that has the frontier 0 of 63: %+v", res)
	}
}

// Place 3. Every state of a stranger's journals and of the own ones: in the own tree nothing, an empty directory or a
// frame; a copy or none; each with a note, the directory of one, or none; the list missing, whole or without the
// stranger. After a start, and after a mark, scan and receiver must agree that the noting is whole, and no own journal that
// was there has no note. Before that, a disk that the start leaves as it is must be whole for the scan too.
func TestRcl5eOneRuleForOwn(t *testing.T) {
	t.Parallel()
	states, left := 0, 0
	for _, stranger := range []record.UUID{origins[1], id(77)} { // one of the cluster, one that nobody knows
		for state := range 3 * 2 * 3 * 3 * 4 {
			tree, copied, ownNote, copyNote, list := state%3, state/3%2, state/6%3, state/18%3, state/54
			build := func() (*vfstest.Cut, *notedLab) {
				c, l := rcl5eDisk(t), &notedLab{f: newForeign(t, origins[0])}
				l.launch(t, c, 62)
				l.f.next()
				l.send(t)
				put := func(root string, s record.OriginStream, frame bool) {
					dir := root + "/" + streamSuffix(s)
					mkdirs(t, c, dir)
					if frame {
						x := newForeign(t, s.Origin)
						x.stream = s
						rcl5ePut(t, c, fmt.Sprintf("%s/s%020d.hfsn", dir, 1), x.next())
					}
				}
				own, other := streamOf(stranger), streamOf(stranger)
				own.Journal, other.Journal = id(91), id(92)
				if tree > 0 {
					put(originRoot, own, tree == 2)
				}
				if copied > 0 {
					put(replicaRoot, other, true)
				}
				for s, n := range map[record.OriginStream]int{own: ownNote, other: copyNote} {
					if n > 0 {
						mkdirs(t, c, lostRoot+"/"+streamSuffix(s))
					}
					if n == 2 {
						rcl5ePut(t, c, lostRoot+"/"+streamSuffix(s)+"/"+lossNote, []byte("why\n"))
					}
				}
				if list > 0 { // the list of the builds before 2026-12-25, whatever it names: a stray file now
					mkdirs(t, c, lostRoot)
					rcl5ePut(t, c, notedOwnFile, []byte(strings.Repeat("x", list)))
				}
				return c, l
			}
			what := fmt.Sprintf("stranger %s, own tree %d, copy %d, notes %d and %d, list %d", stranger, tree, copied, ownNote, copyNote, list)
			for _, by := range []string{"start", "mark"} {
				states++
				c, l := build()
				// Turned round on 2026-12-25: scan and receiver agreed on what is own and on a whole noting. Now there
				// is one rule without "own": the disk counts only if nothing lies below replica-lost-v3, a start
				// changes nothing there, and after a mark it never counts.
				before := notesBelow(t, c)
				clean := ownNote == 0 && copyNote == 0 && list == 0
				q := tornwitness.Question{Stream: l.f.stream, Sequence: uint64(len(l.f.frames) + 1)}
				if res, err := tornwitness.Scan(t.Context(), c, q, nil); clean != (err == nil && res.Unproved() == "") {
					t.Errorf("%s: nothing below the tree: %v; the scan says %q, %v", what, clean, res.Unproved(), err)
				}
				if by == "start" {
					l.launch(t, c, 63)
					if notesBelow(t, c) == before {
						left++
					} else {
						t.Errorf("%s: the start changed the notes", what)
					}
				} else if _, err := MarkLost(t.Context(), c, rcl5dOwn(62), "why\n", []byte("x")); err != nil {
					t.Fatal(what, err)
				} else if err := c.Unlink(t.Context(), lostRoot+"/"+streamSuffix(rcl5dOwn(62))+"/"+shortMark); err != nil {
					t.Fatal(err)
				}
				if res, err := tornwitness.Scan(t.Context(), c, q, nil); (clean && by == "start") != (err == nil && res.Unproved() == "") {
					t.Errorf("%s, after the %s: the scan says %q, %v", what, by, res.Unproved(), err)
				}
			}
		}
	}
	t.Logf("%d states, %d left as they were", states, left)
}
