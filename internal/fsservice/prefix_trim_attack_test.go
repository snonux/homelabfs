package fsservice

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the review of the prefix check beside a trim (REVIEW-prefix-check-trim.md). As in
// commit_tail_trim_test.go the journal changes from inside the check, so nothing waits for luck.

// harmedSource fails or watches single calls of the journal's file system.
type harmedSource struct {
	storage.Filesystem
	unlink  func(name string, do func() error) error
	syncDir func() error
	gone    bool // for the check of the test every name is missing, as after an unmount
}

func (s *harmedSource) Unlink(ctx context.Context, name string) error {
	do := func() error { return s.Filesystem.Unlink(ctx, name) }
	if s.unlink != nil {
		return s.unlink(name, do)
	}
	return do()
}

func (s *harmedSource) SyncDir(ctx context.Context, name string) error {
	if s.syncDir != nil {
		if err := s.syncDir(); err != nil {
			return err
		}
	}
	return s.Filesystem.SyncDir(ctx, name)
}

func (s *harmedSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if ctx.Value(checkerKey{}) != nil && s.gone { // the volume's own check may be at its first open
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return s.Filesystem.Open(ctx, name, flag, perm)
}

// harmed returns the harmedSource below the volume, while no commit and no trim runs. It is there from the
// start: the volume's own check opens its first file at any time after it.
func (x *trimTail) harmed() *harmedSource {
	x.service.applied.Store.WaitTrimmed()
	return x.src.Filesystem.(*harmedSource)
}

func (x *trimTail) removed() int { return x.service.Trim().Removed }

// pass runs one whole pass in which every piece is due, and returns how often it opened each file.
func (x *trimTail) pass(opening func(name string)) (map[string]int, error) {
	x.t.Helper()
	opened := map[string]int{}
	x.src.opening = func(name string) {
		opened[name]++
		if opening != nil {
			opening(name)
		}
	}
	defer func() { x.src.opening = nil }()
	_, done, err := x.service.prefixPass(x.checker(), time.Now().Add(-1000*time.Hour))
	if err == nil && !done {
		x.t.Fatal("no pass")
	}
	return opened, err
}

func (x *trimTail) serving(what string) {
	x.t.Helper()
	x.w()
	if s := x.service.Status(); s.State != Serving {
		x.t.Fatalf("%s: %+v", what, s)
	}
}

// A trim that stops half way, at each unlink and at the directory sync after each. What it unlinked is
// forgiven, every segment that the cursor keeps is read, and damage to one of them is still found.
func TestPrefixCheckAfterHalfATrim(t *testing.T) {
	for _, call := range []string{"unlink", "sync"} {
		for at := 1; at <= 3; at++ {
			t.Run(fmt.Sprintf("%s %d", call, at), func(t *testing.T) {
				x := newTrimTail(t, 16<<10, time.Hour)
				x.commitUntil("five segments", func() bool { return len(x.pins()) >= 5 })
				h := x.harmed()
				before, removed, fails, unlinks, unlinked := x.pins(), x.removed(), 0, 0, false
				h.unlink = func(_ string, do func() error) error {
					if unlinks++; call == "unlink" && unlinks == at {
						fails++
						return errInjected
					}
					unlinked = true
					return do()
				}
				h.syncDir = func() error {
					if call == "sync" && unlinked && unlinks == at && fails == 0 {
						fails++
						return errInjected
					}
					unlinked = false
					return nil
				}
				x.commitUntil("a trim that fails", func() bool { return fails > 0 })
				if n := x.removed() - removed; call == "sync" && n < at || call == "unlink" && n < at-1 {
					t.Fatalf("fixture: %d removed", n)
				}
				now := x.pins()
				if (now[0].First == before[0].First) != (x.removed() == removed) {
					t.Errorf("the cursor starts at %d, before at %d, %d removed", now[0].First, before[0].First, x.removed()-removed)
				}
				opened, err := x.pass(nil)
				if err != nil {
					t.Fatalf("a healthy volume after half a trim: %v", err)
				}
				for _, v := range now {
					if opened[v.Name] != 1 {
						t.Errorf("%s was opened %d times", v.Name, opened[v.Name])
					}
				}
				x.serving("after half a trim")
				x.commitUntil("the next trim", func() bool { return x.removed() > removed+at && x.pins()[0].Sealed })
				segmentHarm["missing"](x, x.pins()[0].Name)
				if _, err := x.pass(nil); !errors.Is(err, segment.ErrPrefixChanged) {
					t.Errorf("a retained segment is gone: %v", err)
				}
			})
		}
	}
}

// An unlink that did its work and still returns an error, on the first segment of a trim: the trim counts nothing, so the
// cursor keeps the name and the check stops the volume. That is the safe side.
func TestPrefixCheckUnlinkThatLies(t *testing.T) {
	x := newTrimTail(t, 16<<10, time.Hour)
	x.commitUntil("five segments", func() bool { return len(x.pins()) >= 5 })
	h, lied := x.harmed(), false
	h.unlink = func(_ string, do func() error) error {
		if lied {
			return do()
		}
		lied = true
		return errors.Join(do(), errInjected)
	}
	x.commitUntil("a trim", func() bool { return lied })
	if _, err := x.pass(nil); !errors.Is(err, segment.ErrPrefixChanged) {
		t.Errorf("%v", err)
	}
}

// The check meets the missing file while the trim is between its unlink and its look at the cursor. It has to wait for the
// trim; without the wait it finds the old name still in the cursor.
func TestPrefixCheckInsideATrim(t *testing.T) {
	x := newTrimTail(t, 16<<10, time.Hour)
	x.commitUntil("five segments", func() bool { return len(x.pins()) >= 5 })
	h := x.harmed()
	x.src.opening = func(string) {}
	result, asked := make(chan error, 1), 0
	h.unlink = func(name string, do func() error) error {
		if err := do(); err != nil || asked > 0 {
			return err
		}
		for _, v := range x.pins() {
			if v.Name != name {
				continue
			}
			asked++
			missing := make(chan struct{})
			ctx := &toldContext{Context: x.checker(), missing: missing}
			go func() { result <- x.service.checkSegment(ctx, v.First, noWait) }()
			<-missing
			if x.service.sourceCut.TryRLock() {
				x.service.sourceCut.RUnlock()
				t.Error("the trim does not hold sourceCut for writing")
			}
		}
		return nil
	}
	x.commitUntil("a trim", func() bool { return asked > 0 })
	if err := <-result; err != nil {
		t.Fatalf("a segment in the middle of its trim: %v", err)
	}
	x.serving("after the trim")
}

// toldContext tells when the check opens its file: that asks for checkerKey, and the file is gone already.
type toldContext struct {
	context.Context
	missing chan struct{}
	told    bool
}

func (c *toldContext) Value(key any) any {
	if key == (checkerKey{}) && !c.told {
		c.told = true
		close(c.missing)
	}
	return c.Context.Value(key)
}

// Commits seal and trims unlink before every single open of a pass, or only when it is at the open segment; six passes. Each segment that is there at the start of a
// pass and at its end is read in it, also one that came during the pass before. No segment is opened more than twice, so
// the loop does not spin.
func TestPrefixCheckUnderPermanentTrims(t *testing.T) {
	x := newTrimTail(t, 8<<10, time.Hour)
	x.commitUntil("four segments", func() bool { return len(x.pins()) >= 4 })
	twice, came := 0, 0
	last := map[uint64]bool{}
	for n := range 6 {
		began, newest := map[uint64]bool{}, uint64(0)
		for _, v := range x.pins() {
			began[v.First], newest = true, v.First
			if n > 0 && !last[v.First] {
				came++
			}
		}
		last = began
		removed, opens := x.removed(), 0
		read := map[uint64]int{}
		_, err := x.pass(func(name string) {
			opens++
			first, err := strconv.ParseUint(path.Base(name)[:20], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			read[first]++
			if n%2 == 1 && first != newest {
				return // so the open segment is still open when the pass comes to it
			}
			if opens%2 == 1 {
				at := x.removed()
				x.commitUntil("a trim", func() bool { return x.removed() > at })
			} else {
				at := x.pins()
				x.commitUntil("a SEAL", func() bool { return x.pins()[len(x.pins())-1].First != at[len(at)-1].First })
			}
		})
		if err != nil {
			t.Fatalf("pass %d: %v", n, err)
		}
		if n%2 == 0 && x.removed() == removed {
			t.Fatalf("pass %d without a trim", n)
		}
		for _, v := range x.pins() {
			if began[v.First] && read[v.First] == 0 {
				t.Errorf("pass %d left out %d", n, v.First)
			}
		}
		for first, times := range read {
			if times > 2 || !began[first] {
				t.Errorf("pass %d opened %d %d times, there at its start: %t", n, first, times, began[first])
			}
			if times == 2 {
				twice++
			}
		}
	}
	if twice == 0 || came == 0 {
		t.Errorf("fixture: %d renamed, %d new", twice, came)
	}
	x.serving("after the passes")
}

// While the check is about to open a segment, that very file goes away for real, and in the same moment a trim moves every
// segment in the cursor. The trim excuses only its own segments.
func TestPrefixCheckGoneBesideATrim(t *testing.T) {
	x := newTrimTail(t, 16<<10, time.Hour)
	x.commitUntil("five segments", func() bool { return len(x.pins()) >= 5 })
	pins := x.pins()
	victim := pins[len(pins)-2]
	if !victim.Sealed {
		t.Fatalf("fixture: %+v", victim)
	}
	once := false
	_, err := x.pass(func(name string) {
		if name != victim.Name || once {
			return
		}
		once = true
		removed := x.removed()
		x.commitUntil("a trim", func() bool { return x.removed() > removed })
		if x.pins()[0].First >= victim.First {
			t.Fatal("fixture: the victim was trimmed")
		}
		segmentHarm["missing"](x, victim.Name)
	})
	if !once || !errors.Is(err, segment.ErrPrefixChanged) {
		t.Fatalf("hit %t: %v", once, err)
	}
}

// Nothing can be opened any more, as after an unmount, before the first open and right after a SEAL renamed the file. The
// name in the cursor is missing, so the check fails, after one more try at most.
func TestPrefixCheckEverythingGone(t *testing.T) {
	for _, renamed := range []bool{false, true} {
		x := newTrimTail(t, 1<<20, time.Hour)
		h, first, opens := x.harmed(), x.pins()[0], 0
		x.src.opening = func(name string) {
			if opens++; opens == 1 {
				if renamed {
					x.commitUntil("a SEAL", func() bool { return x.gone(name) })
				}
				h.gone = true
			}
		}
		err := x.service.checkSegment(x.checker(), first.First, noWait)
		h.gone, x.src.opening = false, nil
		if !errors.Is(err, segment.ErrPrefixChanged) || opens > 2 {
			t.Errorf("renamed %t: %d opens, %v", renamed, opens, err)
		}
	}
}

// A commit seals and renames, and then fails before its advance. The cursor is invalid, so the check has nothing to say; the commit
// has blocked the volume already, before anybody else gets sourceCut.
func TestPrefixCheckSealWhoseCommitFails(t *testing.T) {
	x := newTailFixture(t, PrefixCheck{Pass: time.Hour})
	tail := &x.service.tail
	first, _ := tail.pinned(1)
	result := make(chan error, 1)
	tail.stage = func(stage string) error {
		if _, err := x.sim.Stat(t.Context(), first.Name); stage != "appended" || err == nil {
			return nil
		}
		go func() {
			x.service.sourceCut.RLock()
			state := x.service.State()
			x.service.sourceCut.RUnlock()
			if state != Blocked {
				result <- fmt.Errorf("%v after the failed commit", state)
				return
			}
			result <- x.service.checkSegment(context.Background(), first.First, noWait)
		}()
		return errInjected
	}
	for i := 1; i <= 400 && x.service.State() == Serving; i++ {
		x.request(fsapi.Command{Operation: fsapi.Write, Handle: x.handle, Data: content(i)})
	}
	if err := <-result; err != nil {
		t.Error(err)
	}
	if s := x.service.Status(); s.State != Blocked || s.WaitReason != "operation-failed-preserve-state" {
		t.Errorf("%+v", s)
	}
}

// With Storage.Trim off the old fault cannot happen: over many commits inside the check no segment leaves its place in
// the cursor, none is missing more than once, and nothing calls Unlink.
func TestPrefixCheckTrimOffMovesNothing(t *testing.T) {
	x := newTailFixtureOn(t, PrefixCheck{Pass: time.Hour}, func(s storage.Filesystem) storage.Filesystem {
		return &harmedSource{Filesystem: s, unlink: func(name string, do func() error) error {
			t.Errorf("unlink %s", name)
			return do()
		}}
	})
	place := map[uint64]int{}
	n := 0
	for range 4 {
		segments, _ := x.service.passSize()
		for i, first := range segments {
			if at, ok := place[first]; ok && at != i {
				t.Errorf("segment %d moved from %d to %d", first, at, i)
			}
			place[first] = i
			v, _ := x.service.tail.pinned(first)
			for range 10 {
				n++
				x.writeCommit(x.handle, n)
			}
			now, ok := x.service.tail.pinned(first)
			if !ok || v.Sealed && now != v {
				t.Errorf("segment %d: %+v, then %+v", first, v, now)
			}
			if _, err := x.sim.Stat(t.Context(), now.Name); err != nil {
				t.Errorf("the cursor names a missing file: %v", err)
			}
		}
	}
	if len(place) < 4 {
		t.Fatalf("fixture: %d segments", len(place))
	}
}

// Finding R1 of the review, closed: a pass took its interval from the pieces at its start, but it pins the
// open segment when it comes to it. What that one had grown meanwhile was read at the same slow interval, and a
// pass took many times as long as docs/spec/Durability/02 promises. Now it takes its period, by a clock that
// only the waits of the pass move on: the first piece not right after the start, the last at the end, and no
// two closer than BusyInterval.
func TestAGrowingSegmentDoesNotStretchThePass(t *testing.T) {
	f := setup(t, "sim")
	x := &trimTail{fixture: f, sim: f.c.Source.(*vfs.Simulator), src: &checkedSource{Filesystem: f.c.Source}}
	f.c.Source = x.src
	f.c.Storage.Reuse, f.c.Storage.Trim = true, true
	f.c.Segment.MaximumBytes = 64 << 10 // 16 pieces, as the daemon's 1 MiB in pieces of 64 KiB
	f.c.PrefixCheck = PrefixCheck{Pass: time.Hour, PieceBytes: 4 << 10}
	f.start()
	h := f.create(f.c.Storage.Root, "f").Handle
	x.w = func() {
		f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: make([]byte, 4<<10)})
		f.ok(fsapi.Command{Operation: fsapi.Sync, Handle: h, Durability: fsapi.FileDurability})
	}
	// The next commit takes a step of the history, which seals (takeStep). Only a commit may: it holds
	// sourceCut until the cursor has the new name, else the volume's own check finds a file missing.
	x.service.pace.grown = x.service.pace.limits
	f.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: f.c.Storage.Root, Name: "d", Mode: 0o755})
	segments, planned := x.service.passSize()
	if len(segments) != 2 {
		t.Fatalf("fixture: %d segments", len(segments))
	}
	before := x.service.tail.pieces.Load()
	grown := false
	x.src.opening = func(string) {
		if !grown {
			grown = true
			x.commitUntil("a SEAL", func() bool { v, ok := x.service.tail.pinned(segments[1]); return !ok || v.Sealed })
		}
	}
	hand := &handClock{at: paceStart}
	clock := hand.clock()
	clock.until = func(ctx context.Context, at time.Time) error {
		hand.at = at
		hand.reads = append(hand.reads, at)
		return ctx.Err()
	}
	if _, done, err := x.service.prefixPassBy(x.checker(), paceStart, clock); err != nil || !done {
		t.Fatalf("pass: done %t, %v", done, err)
	}
	read := x.service.tail.pieces.Load() - before
	t.Logf("planned %d pieces, read %d: the pass took %v of %v", planned, read, hand.at.Sub(paceStart), time.Hour)
	if read <= 2*planned {
		t.Fatalf("fixture: planned %d pieces, read %d, so the segment did not grow", planned, read)
	}
	if took := hand.at.Sub(paceStart); (took - time.Hour).Abs() > time.Microsecond {
		t.Errorf("the pass took %v, want its period of %v", took, time.Hour)
	}
	if first := hand.reads[0].Sub(paceStart); first < time.Hour/time.Duration(planned) {
		t.Errorf("the first piece was read after %v", first)
	}
	if gap := hand.closest(); gap < DefaultPrefixCheckBusyInterval {
		t.Errorf("two reads only %v apart", gap)
	}
}
