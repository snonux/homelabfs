package daemoncli

// A cold start behind a power cut in the middle of a write (task ad5, T15; docs/spec/Takeover/13-building-the-messages.md, "An end that
// was never written"): real daemons, a real etcd, and the beginning of a frame at the end of an own journal.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// ownJournals are the directories of the own journals of node m that have a frame, the one with the youngest frame last.
func (l *coldLab) ownJournals(m int) (dirs []string) {
	l.t.Helper()
	young := map[string]int64{}
	root := filepath.Join(l.configs[m].ControlDir, "normal-journal", "origin-v3")
	if err := filepath.WalkDir(root, func(name string, d os.DirEntry, err error) error {
		if err != nil || filepath.Ext(name) != ".hfsn" || !strings.Contains(name, l.configs[m].NodeID) {
			return err
		}
		info, err := d.Info()
		if err == nil {
			young[filepath.Dir(name)] = max(young[filepath.Dir(name)], info.ModTime().UnixNano())
		}
		return err
	}); err != nil || len(young) == 0 {
		l.t.Fatal(young, err)
	}
	for dir := range young {
		dirs = append(dirs, dir)
	}
	slices.SortFunc(dirs, func(x, y string) int { return int(min(1, max(-1, young[x]-young[y]))) })
	return dirs
}

// lastFrame is the last file with a frame in dir, and its number.
func (l *coldLab) lastFrame(dir string) (name string, n uint64) {
	l.t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil {
		l.t.Fatal(err)
	}
	for _, f := range files {
		if at, ok := segment.FrameNumber(f.Name()); ok && at > n {
			name, n = filepath.Join(dir, f.Name()), at
		}
	}
	return name, n
}

// cutsNext puts the first bytes of a frame behind the last one of the youngest own journal of node m, all but a part of them: size 0 is
// none, and a negative size counts from the end. The daemon of the lab ended cleanly, and a guest that lost its power leaves no note of its ends.
func (l *coldLab) cutsNext(m, size int) (dir string, cut uint64) {
	l.t.Helper()
	var name string
	var n uint64
	for _, d := range l.ownJournals(m) { // the youngest is the last one; one with its first frame alone was prepared at I3, and nobody writes there
		if last, at := l.lastFrame(d); at > 1 {
			dir, name, n = d, last, at
		}
	}
	raw := l.nextFrame(name)
	if size < 0 {
		size += len(raw)
	}
	l.powerWent(m)
	if err := os.WriteFile(filepath.Join(dir, segment.FrameName(n+1)), raw[:size], 0o600); err != nil {
		l.t.Fatal(err)
	}
	return dir, n + 1
}

func (l *coldLab) powerWent(m int) {
	l.t.Helper()
	if err := os.Remove(filepath.Join(l.configs[m].ControlDir, endsFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		l.t.Fatal(err)
	}
}

// nextFrame is the frame of the file name again, as the one behind it.
func (l *coldLab) nextFrame(name string) []byte {
	l.t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		l.t.Fatal(err)
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		l.t.Fatal(err)
	}
	r.Sequence++
	if raw, err = record.EncodeNormal(r); err != nil {
		l.t.Fatal(err)
	}
	return raw
}

// isCheckpoint is whether the file has a receiver checkpoint.
func (l *coldLab) isCheckpoint(name string) bool {
	l.t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		l.t.Fatal(err)
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		l.t.Fatal(err)
	}
	_, is := r.Payload.(record.NormalFrontier)
	return is
}

// finishes gives the command at m and takes the attempt to its end.
func (l *coldLab) finishes(m int, more ...string) (attempt string) {
	l.t.Helper()
	l.leads(m)
	attempt = l.cold(m, more...)
	if c := l.goesThroughIt(attempt); c.State != "FINISHED" || c.Attempt != attempt {
		l.t.Fatalf("%+v", c)
	}
	return attempt
}

// The power went in a write of C, of B, or of both, at some byte of the frame. The volume comes back with every write that a client was
// told of, whoever leads.
func TestAColdStartBehindACutWrite(t *testing.T) {
	for _, x := range []struct {
		name  string
		cuts  map[int]int
		leads int
	}{
		{"b0", map[int]int{1: 0}, 2},
		{"c100", map[int]int{2: 100}, 1},
		{"bc", map[int]int{1: -1, 2: -1}, 2},
	} {
		t.Run(x.name, func(t *testing.T) {
			l := newColdLab(t)
			l.allDown()
			for m, size := range x.cuts {
				l.cutsNext(m, size)
			}
			l.rises(1, 41)
			l.rises(2, 42)
			l.settled(1, 2)
			l.finishes(x.leads)
			l.servesAgain()
		})
	}
}

// copyAt is the directory of the copy that node m has of the journal in dir, an own one of another node.
func (l *coldLab) copyAt(m int, dir string) string {
	l.t.Helper()
	parts := strings.SplitAfterN(dir, string(filepath.Separator)+"origin-v3"+string(filepath.Separator), 2)
	copied := filepath.Join(l.configs[m].ControlDir, "normal-journal", "replica-v3", parts[1])
	if _, err := os.Stat(copied); err != nil {
		l.t.Fatal(err)
	}
	return copied
}

// The power went at B in two writes at once: in one to its own journal, and in one to its copy of the journal of C. The cut end of the
// copy is set aside, as at each start, and the frame comes again from C.
func TestAColdStartBehindACutCopy(t *testing.T) {
	l := newColdLab(t)
	l.allDown()
	dirs := l.ownJournals(2)
	own := dirs[len(dirs)-1]
	copied := l.copyAt(1, own)
	last, n := l.lastFrame(copied)
	next := filepath.Join(own, segment.FrameName(n+1))
	raw, err := os.ReadFile(next)
	if errors.Is(err, fs.ErrNotExist) { // C went down behind B, and as a rule it wrote some more. Else its power went before it sent this one
		raw = l.nextFrame(last)
		err = os.WriteFile(next, raw, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copied, segment.FrameName(n+1)), raw[:200], 0o600); err != nil {
		t.Fatal(err)
	}
	l.cutsNext(1, 100)
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	l.finishes(2)
	l.servesAgain()
}

// The same with a copy at B that has the beginning of a frame that C has not. C sends no frame before it is on its disk, so that disk lost
// it, and nobody passes over that.
func TestABeginningInACopyIsAWord(t *testing.T) {
	l := newColdLab(t)
	l.allDown()
	dirs := l.ownJournals(2)
	own := dirs[len(dirs)-1]
	copied := l.copyAt(1, own)
	last, n := l.lastFrame(copied)
	if err := os.WriteFile(filepath.Join(copied, segment.FrameName(n+1)), l.nextFrame(last)[:200], 0o600); err != nil {
		t.Fatal(err)
	}
	for name, has := l.lastFrame(own); has > n; name, has = l.lastFrame(own) {
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	l.powerWent(1)
	l.powerWent(2)
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	l.neverFinishes(2)
}

// C told a client of a write, and its disk lost the end of what it had synced. It looks like a write that was cut, and B has a copy of it:
// no cold start passes over that, and nobody serves.
func TestAnEndThatACopyHasIsNoCut(t *testing.T) {
	l := newColdLab(t)
	dirs := l.ownJournals(2)
	own := dirs[len(dirs)-1]
	var frame uint64
	l.p.ends() // while the clients write, a copy is never whole on a loaded machine
	l.p.await("a copy at B of all that C owes it", func() bool {
		last, has := l.lastFrame(l.copyAt(1, own))
		name, n := l.lastFrame(own)
		for ; n > has && l.isCheckpoint(name); n-- { // nobody is owed those at the end (D7)
			name = filepath.Join(own, segment.FrameName(n-1))
		}
		return last != "" && n <= has
	})
	l.allDown()
	l.powerWent(2)
	_, frame = l.lastFrame(l.copyAt(1, own))
	for name, n := l.lastFrame(own); n >= frame; name, n = l.lastFrame(own) { // the end of its frames that B has
		if n == frame {
			if err := os.Truncate(name, 100); err != nil {
				t.Fatal(err)
			}
			break
		}
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	l.neverFinishes(2)
}

// neverFinishes gives the command at node c until an attempt begins, and wants it to end without a successor.
func (l *coldLab) neverFinishes(c int) {
	t := l.t
	t.Helper()
	l.leads(c)
	var r admin.TakeoverReply
	for range 100 {
		var err error
		if r, _, err = l.give(c, "takeover-start", append(l.named(), "--cold")...); err == nil {
			if c := l.goesThroughIt(r.Attempt); c.State == "FINISHED" {
				t.Fatalf("%+v", c)
			} else {
				t.Logf("%s at %s: %+v", c.State, c.Step, c)
			}
			l.noneServes(1, 2)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("no start: %+v", r.Refused)
	l.noneServes(1, 2)
}

// What a crash in an append cannot leave is damage, as before: the start waits, and a person looks.
func TestAColdStartBehindOtherDamage(t *testing.T) {
	for name, spoil := range map[string]func(dir, last string, n uint64, next []byte) error{
		"bad": func(_, last string, _ uint64, _ []byte) error { // bit rot in the last frame, of its full length
			raw, err := os.ReadFile(last)
			if err == nil {
				raw[len(raw)-1] ^= 1
				err = os.WriteFile(last, raw, 0o600)
			}
			return err
		},
		"zero": func(dir, _ string, n uint64, next []byte) error { // the length came to the disk, and the bytes did not
			clear(next[len(next)/2:])
			return os.WriteFile(filepath.Join(dir, segment.FrameName(n+1)), next, 0o600)
		},
		"two": func(dir, last string, n uint64, next []byte) error { // a cut end behind a frame that is too short
			return errors.Join(os.WriteFile(filepath.Join(dir, segment.FrameName(n+1)), next[:60], 0o600), os.Truncate(last, 60))
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newColdLab(t)
			l.allDown()
			l.powerWent(2)
			dirs := l.ownJournals(2)
			last, n := l.lastFrame(dirs[len(dirs)-1])
			if err := spoil(dirs[len(dirs)-1], last, n, l.nextFrame(last)); err != nil {
				t.Fatal(err)
			}
			l.rises(1, 41)
			if labHolder != "" { // the snapshot book looks its records up in this journal, so the daemon does not even start
				if err := l.staysDown(2, 42); !strings.Contains(err.Error(), "snapshot book") {
					t.Fatal(err)
				}
				l.noneServes(1)
				return
			}
			l.rises(2, 42)
			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
				if r, _, err := l.give(2, "takeover-start", append(l.named(), "--cold")...); err == nil || !strings.Contains(fmt.Sprintf("%+v", r.Refused), "discovery") && time.Until(end) < time.Second {
					t.Fatalf("%v %+v", err, r)
				}
			}
			l.noneServes(1, 2)
		})
	}
}

// Everything goes down once more in the middle of a cold start behind a cut write, and the power cuts one more write of the node that
// writes the reports. The next cold start finishes, with both cut ends.
func TestASecondColdStartBehindACutWrite(t *testing.T) {
	for _, step := range []string{"C4", "S1", "S2", "S5", "I3", "I3+"} {
		t.Run(step, func(t *testing.T) {
			step, own := strings.CutSuffix(step, "+") // also the frame that I3 prepared is cut
			l := newColdLab(t)
			l.allDown()
			l.cutsNext(2, 100)
			dead, opts := new(atomic.Bool), l.opts()
			opts.takeoverSeams.disk = func(r participant.Root) participant.Root {
				return &deadDisk{Root: r, step: step, kind: transition.TypeComplete, behind: true, dead: dead}
			}
			l.rises(1, 41)
			l.risesWith(2, 42, opts)
			l.settled(1, 2)
			l.leads(2)
			first := l.cold(2)
			done := map[int]bool{}
			l.p.await("the end at "+step, func() bool {
				if c := l.controller(2); c.Approval != nil && !done[int(c.Approval.Number)] {
					done[int(c.Approval.Number)] = true
					l.approves(c.Approval, first)
				}
				return dead.Load()
			})
			l.noneServes(1, 2)
			l.goesDown(1)
			l.goesDown(2)
			if own {
				prepared := slices.DeleteFunc(append(l.ownJournals(1), l.ownJournals(2)...), func(dir string) bool { return !strings.Contains(dir, "/e00000000000000000002/") })
				if len(prepared) != 1 { // the node with the lower ID is asked first, and the end comes behind its answer
					t.Fatal("the journals of the new epoch:", prepared)
				}
				name, n := l.lastFrame(prepared[0])
				if err := os.Truncate(name, 50); err != nil || n != 1 {
					t.Fatal(name, err)
				}
			}
			l.cutsNext(2, 50)
			l.cutsNext(1, 0)
			l.rises(1, 51)
			l.rises(2, 52)
			l.joined2(1, 2)
			l.finishes(2, "--supersede", first)
			l.servesAgain()
		})
	}
}

// A volume that C took over is cut in the middle of a write once more, at C and at A: a cold start of a successor.
func TestAColdStartOfASuccessorBehindACutWrite(t *testing.T) {
	l := newColdAgain(t)
	for _, m := range []int{0, 1, 2} {
		l.endsHere(m)
	}
	l.cutsNext(2, 100)
	l.cutsNext(0, 0)
	for _, m := range []int{0, 1, 2} {
		l.rises(m, byte(50+m))
	}
	l.settled2(0, 1, 2)
	l.goesOver(2, "--cold")
	l.has(0)
}
