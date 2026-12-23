package fsservice

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// smallVolume is a volume of empty files under a small history limit.
type smallVolume struct {
	*fixture
	next  int
	names []string
}

func newSmallVolume(t *testing.T, s paceSizes, trim bool) *smallVolume {
	t.Helper()
	v := &smallVolume{fixture: setup(t, "os")}
	v.c.Segment.MaximumBytes = 0
	v.c.Storage.Reuse, v.c.Storage.Trim = true, trim
	v.c.Reclamation = localPolicy(t, v.fixture)
	v.c.Logf = func(string, ...any) {}
	s.configure(&v.c)
	v.start()
	return v
}

// command runs c: it succeeds or is refused for the journal's history, and
// the volume serves on.
func (v *smallVolume) command(c fsapi.Command) (fsapi.Result, bool) {
	v.t.Helper()
	r := v.try(c)
	if r.Code != fsapi.OK && r.Code != fsapi.NoSpace || v.service.State() != Serving {
		v.t.Fatalf("operation %d: %v, state %v, journal %+v", c.Operation, r.Code, v.service.State(), v.service.writer.Usage())
	}
	return r, r.Code == fsapi.OK
}

// grow creates a file and drops every reference to it.
func (v *smallVolume) grow() bool {
	v.t.Helper()
	name := fmt.Sprintf("f%d", v.next)
	r, ok := v.command(fsapi.Command{Operation: fsapi.Create, Parent: v.c.Storage.Root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if !ok {
		return false
	}
	v.next++
	v.names = append(v.names, name)
	v.ok(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	v.ok(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
	return true
}

func (v *smallVolume) remove() bool {
	v.t.Helper()
	if len(v.names) == 0 {
		return false
	}
	if _, ok := v.command(fsapi.Command{Operation: fsapi.Unlink, Parent: v.c.Storage.Root, Name: v.names[0]}); !ok {
		return false
	}
	v.names = v.names[1:]
	return true
}

// restart starts the volume again and requires all its names.
func (v *smallVolume) restart() {
	v.t.Helper()
	v.fixture.restart()
	r := v.ok(fsapi.Command{Operation: fsapi.Readdir, Object: v.c.Storage.Root, Limit: 1000})
	if len(r.Entries) != len(v.names) {
		v.t.Fatalf("%d names after a start, want %d", len(r.Entries), len(v.names))
	}
}

func upTo(most int, f func() bool) int {
	n := 0
	for n < most && f() {
		n++
	}
	return n
}

// TestTrimWithSmallLimits: switching Trim on never costs a volume its start
// or its files, however small its limits are. A new volume with Trim on goes
// on for ever, where the same limits with Trim off end after a few files; at
// fewer than 13 segments, the value trimLimits names, it may fill. A volume that Trim off had filled
// starts with Trim on and allows at most one remove fewer: a step's own
// frames take room, and in the smallest limits the history ends before the
// step that would make room.
func TestTrimWithSmallLimits(t *testing.T) {
	const files = 60
	for _, s := range smallLimits() {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			var limit int
			if _, err := fmt.Sscanf(s.name, "Segment.Recovery.Limits.Segments-%d", &limit); err != nil || limit >= 13 {
				on := newSmallVolume(t, s, true)
				for range 2 {
					if n := upTo(files, on.grow); n != files {
						t.Fatalf("Trim on: %d creates, want %d: %+v", n, files, on.service.writer.Usage())
					}
					if n := upTo(files, on.remove); n != files {
						t.Fatalf("Trim on: %d removes, want %d: %+v", n, files, on.service.writer.Usage())
					}
					on.restart()
				}
			}
			off, switched := newSmallVolume(t, s, false), newSmallVolume(t, s, false)
			if a, b := upTo(files, off.grow), upTo(files, switched.grow); a != b || a == 0 {
				t.Fatalf("fixture: %d and %d creates", a, b)
			}
			switched.c.Storage.Trim = true
			switched.restart()
			if a, b := upTo(files, off.remove), upTo(files, switched.remove); b < a-1 {
				t.Fatalf("%d removes with Trim switched on, %d with it off", b, a)
			}
			for range 4 {
				switched.restart()
				upTo(files, switched.grow)
			}
			switched.c.Storage.Trim = false
			switched.restart()
		})
	}
}

// smallLimits are limits below the value trimLimits names as enough, and
// that value for the segments.
func smallLimits() []paceSizes {
	var all []paceSizes
	add := func(name string, set func(*Config, int), values ...int) {
		for _, n := range values {
			all = append(all, paceSizes{name: fmt.Sprintf("%s-%d", name, n), configure: func(c *Config) { set(c, n) }})
		}
	}
	add("Apply.MaxFrames", func(c *Config, n int) { c.Apply.MaxFrames = n }, 32, 48, 64)
	add("Storage.Limits.Operations", func(c *Config, n int) { c.Storage.Limits.Operations = n }, 8, 12, 16)
	add("Apply.MaxBytes", func(c *Config, n int) { c.Apply.MaxBytes = int64(n) }, 32<<10, 155170)
	add("Segment.Recovery.Limits.Bytes", func(c *Config, n int) { c.Segment.Recovery.Limits.Bytes = int64(n) }, 32<<10, 155170)
	add("Segment.Recovery.Limits.Segments", func(c *Config, n int) {
		c.Segment.Recovery.Limits.Segments, c.Segment.MaximumBytes = n, 5000
	}, 4, 5, 6, 7, 8, 9, 10, 12, 13)
	return all
}

// TestFullVolumeWithLeftoversStarts: a clean stop raises the floor and
// unlinks nothing, so the next start finds segments below its anchor. They
// count against the limits of every later start, so they must count while
// the volume fills: uncounted, a volume filled to its limit never started
// again. With Trim switched off nothing unlinks them either.
func TestFullVolumeWithLeftoversStarts(t *testing.T) {
	for _, trim := range []bool{false, true} {
		for _, s := range smallLimits() {
			if !strings.Contains(s.name, "Limits.Segments") && !strings.Contains(s.name, "Bytes") {
				continue
			}
			t.Run(fmt.Sprintf("%s/trim=%v", s.name, trim), func(t *testing.T) {
				t.Parallel()
				v := newSmallVolume(t, s, true)
				upTo(12, v.grow)
				v.c.Storage.Trim = trim
				for range 4 {
					v.restart()
					upTo(150, v.grow)
					upTo(150, v.remove)
				}
				v.restart()
			})
		}
	}
}

// TestStartUnlinksLeftovers: with Trim on a start unlinks what lies below its
// anchor before the first command, and not before the front end has synced its
// workspace and pointer (WorkspaceReady, task dc5). With Trim off it unlinks
// nothing.
func TestStartUnlinksLeftovers(t *testing.T) {
	for _, trim := range []bool{false, true} {
		v := newSmallVolume(t, paceSizes{configure: func(c *Config) { c.Segment.MaximumBytes, c.Apply.MaxFrames = 5000, 200 }}, true)
		upTo(40, v.grow)
		first := func() uint64 {
			n, err := segment.FirstRetained(t.Context(), v.c.Source, v.c.Stream, segment.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		v.stop()
		stopped, ready := first(), uint64(0)
		v.c.Storage.Trim = trim
		v.c.WorkspaceReady = func(context.Context) error { ready = first(); return nil }
		v.counter++
		v.c.Workspace.ID = uid(v.counter)
		v.start()
		anchor := storage.MarkSequence(v.service.Trim().Anchor)
		if stopped > anchor || ready != stopped {
			t.Fatalf("trim %v: first segment %d after the stop, %d when ready, anchor %d: want leftovers until then", trim, stopped, ready, anchor)
		}
		want := stopped
		if trim {
			want = anchor + 1
		}
		if got := first(); got != want {
			t.Fatalf("trim %v: first segment %d after the start, want %d", trim, got, want)
		}
		v.stop()
	}
}

// TestTrimNamesSmallLimits: a start with Trim on takes limits in which a
// command may meet the limit before a trim, and logs the limit with the
// smallest value that is enough. From that value on it logs nothing, and one
// less is not enough. With Trim off it logs nothing.
func TestTrimNamesSmallLimits(t *testing.T) {
	for _, s := range []struct {
		name string
		set  func(*Config, int64)
	}{
		{"Apply.MaxFrames", func(c *Config, n int64) { c.Apply.MaxFrames = int(n) }},
		{"Storage.Limits.Operations", func(c *Config, n int64) { c.Storage.Limits.Operations = int(n) }},
		{"Apply.MaxBytes", func(c *Config, n int64) { c.Apply.MaxBytes = n }},
		{"Segment.Recovery.Limits.Bytes", func(c *Config, n int64) { c.Segment.Recovery.Limits.Bytes = n }},
		{"Segment.Recovery.Limits.Segments", func(c *Config, n int64) { c.Segment.Recovery.Limits.Segments = int(n) }},
	} {
		t.Run(s.name, func(t *testing.T) {
			lines := func(n int64, trim bool) []string {
				v := &smallVolume{fixture: setup(t, "os")}
				v.c.Segment.MaximumBytes, v.c.Storage.Limits = 0, storage.Limits{}
				v.c.Storage.Reuse, v.c.Storage.Trim = true, trim
				s.set(&v.c, n)
				var got []string
				v.c.Logf = func(format string, args ...any) {
					if line := fmt.Sprintf(format, args...); strings.Contains(line, "Storage.Trim:") {
						got = append(got, line)
					}
				}
				v.start()
				v.stop()
				return got
			}
			small := int64(8)
			if strings.HasSuffix(s.name, "Bytes") {
				small = 155170
			}
			got := lines(small, true)
			if len(got) != 1 || !strings.Contains(got[0], fmt.Sprintf("%s is %d: below ", s.name, small)) {
				t.Fatalf("lines %q", got)
			}
			var enough int64
			if _, err := fmt.Sscanf(got[0][strings.Index(got[0], "below "):], "below %d", &enough); err != nil {
				t.Fatal(err)
			}
			if off, at, less := lines(small, false), lines(enough, true), lines(enough-1, true); len(off) != 0 || len(at) != 0 || len(less) != 1 {
				t.Fatalf("Trim off %q, %d %q, one less %q", off, enough, at, less)
			}
		})
	}
}

// TestRoomForIsSmallest: every limit from roomFor on holds the steps, and the
// one below it does not.
func TestRoomForIsSmallest(t *testing.T) {
	growing := func(n int64) int64 { return n - n/8 }
	segments := func(n int64) int64 { return n - max(3, n/8) }
	for _, v := range []struct {
		command int64
		share   func(int64) int64
	}{{1, growing}, {1, segments}, {paceFrames, growing}, {paceBytes + 64<<10, growing}, {paceBytes + 1<<20, growing}} {
		holds := func(n int64) bool { return 5*(max(1, n/16)+v.command) <= v.share(n) }
		enough := roomFor(v.command, v.share)
		if holds(enough - 1) {
			t.Fatalf("command %d: %d is enough too, not only %d", v.command, enough-1, enough)
		}
		for n := enough; n < enough+1000; n++ {
			if !holds(n) {
				t.Fatalf("command %d: %d is not enough, but %d is named", v.command, n, enough)
			}
		}
	}
}

// TestAnchorReadUnderSourceLock: a start's trim to its anchor beside the trim
// of the start sweep's last commit, which moves the anchor (for -race).
func TestAnchorReadUnderSourceLock(t *testing.T) {
	v := newSmallVolume(t, paceSizes{configure: func(c *Config) { c.Segment.MaximumBytes, c.Apply.MaxFrames = 5000, 200 }}, true)
	upTo(40, v.grow)
	s := v.service
	s.applied.Store.WaitTrimmed()
	floor := s.Trim().Anchor
	if storage.MarkSequence(floor) == 0 {
		t.Fatal("fixture: no trim")
	}
	for i := range 300 {
		s.sourceCut.Lock()
		s.anchor = index.Mark{}
		s.sourceCut.Unlock()
		start, done := make(chan struct{}), make(chan error)
		go func() {
			<-start
			done <- s.trimJournal(t.Context(), floor)
		}()
		close(start)
		// Only a write that comes first shows an unlocked read.
		time.Sleep(time.Duration(i) * 5 * time.Microsecond)
		s.trimLeftovers(t.Context())
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	v.stop()
}

// TestVolumeFilledWithoutTrimStaysFull: a volume that Trim off filled, its
// removes included, stays full with Trim on. The start names every limit in
// the way, one that is enough, and how little must be used before the old
// limits take the volume again. Followed to the letter, the advice frees it.
func TestVolumeFilledWithoutTrimStaysFull(t *testing.T) {
	const frames, effects, bytes, replay, segments = "Apply.MaxFrames", "Storage.Limits.Operations", "Apply.MaxBytes", "Segment.Recovery.Limits.Bytes", "Segment.Recovery.Limits.Segments"
	set := map[string]func(*Config, int){
		frames:   func(c *Config, n int) { c.Apply.MaxFrames = n },
		effects:  func(c *Config, n int) { c.Storage.Limits.Operations = n },
		bytes:    func(c *Config, n int) { c.Apply.MaxBytes = int64(n) },
		replay:   func(c *Config, n int) { c.Segment.Recovery.Limits.Bytes = int64(n) },
		segments: func(c *Config, n int) { c.Segment.Recovery.Limits.Segments, c.Segment.MaximumBytes = n, 5000 },
	}
	for _, v := range []struct {
		limit int
		names []string
	}{
		{512, []string{frames}}, {4096, []string{frames}}, {200, []string{effects}}, {40, []string{segments}},
		{155170, []string{bytes}}, {155170, []string{replay}}, {155170, []string{bytes, replay}},
	} {
		t.Run(fmt.Sprintf("%s-%d", strings.Join(v.names, "+"), v.limit), func(t *testing.T) {
			t.Parallel()
			limits := func(c *Config, n int) {
				for _, name := range v.names {
					set[name](c, n)
				}
			}
			followFullAdvice(t, v.limit, v.names, limits)
		})
	}
}

func followFullAdvice(t *testing.T, limit int, names []string, limits func(*Config, int)) {
	v := newSmallVolume(t, paceSizes{configure: func(c *Config) { limits(c, limit) }}, false)
	upTo(2000, v.grow)
	upTo(2000, v.remove)
	for v.setMode() {
	}
	var full, used []string
	v.c.Logf = func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		if strings.Contains(line, "may never come") {
			full = append(full, line)
		} else if strings.Contains(line, "history used:") {
			used = append(used, line)
		}
	}
	v.restart()
	if len(full)+len(used) != 0 {
		t.Fatalf("Trim off: %q, %q", full, used)
	}
	v.c.Storage.Trim = true
	v.restart()
	if len(full) != 1 {
		t.Fatalf("lines %q", full)
	}
	for _, name := range names {
		if !strings.Contains(full[0], fmt.Sprintf("%s is %d", name, limit)) {
			t.Fatalf("%s is not named: %s", name, full[0])
		}
	}
	var room, most int
	if _, err := fmt.Sscanf(full[0][strings.Index(full[0], "start with "):], "start with %d or more and keep that until a start logs at most %d", &room, &most); err != nil {
		t.Fatalf("%v: %s", err, full[0])
	}
	if v.grow() || v.remove() {
		t.Fatal("fixture: the volume is not full")
	}
	limits(&v.c, room)
	for starts := 0; ; starts++ {
		used = nil
		v.restart()
		if len(used) != 1 {
			t.Fatalf("history lines %q", used)
		}
		name := names[0]
		if strings.HasSuffix(name, "Bytes") {
			name = "journal bytes"
		}
		var n int
		if _, err := fmt.Sscanf(used[0][strings.Index(used[0], name):], name+" %d", &n); err != nil {
			t.Fatalf("%v: %s", err, used[0])
		}
		if n <= most {
			break
		}
		if n := upTo(5, v.grow); n != 5 || starts == 50 {
			t.Fatalf("%d creates with the limit %d after %d starts: %+v", n, room, starts, v.service.writer.Usage())
		}
	}
	limits(&v.c, limit)
	full = nil
	v.restart()
	if n := upTo(100, v.grow); n != 100 || len(full) != 0 {
		t.Fatalf("%d creates with the old limit, want 100; lines %q", n, full)
	}
}

// TestOldLimitTooEarlyRefusesTheStart is why the advice says how long to keep
// the larger limit: after one change the old one refuses the start, and the
// larger one takes the volume again.
func TestOldLimitTooEarlyRefusesTheStart(t *testing.T) {
	limit := func(c *Config, n int) { c.Segment.Recovery.Limits.Segments, c.Segment.MaximumBytes = n, 5000 }
	v := newSmallVolume(t, paceSizes{configure: func(c *Config) { limit(c, 40) }}, false)
	upTo(2000, v.grow)
	upTo(2000, v.remove)
	for v.setMode() {
	}
	v.c.Storage.Trim = true
	limit(&v.c, 60)
	v.restart()
	if !v.grow() {
		t.Fatal("a create with the larger limit was refused")
	}
	v.stop()
	limit(&v.c, 40)
	v.counter++
	v.c.Workspace.ID = uid(v.counter)
	if s, err := New(t.Context(), v.c); err == nil {
		v.service = s
		v.stop()
		t.Fatal("the old limit took the volume after one change")
	}
	limit(&v.c, 60)
	v.counter++
	v.c.Workspace.ID = uid(v.counter)
	v.start()
	if !v.grow() {
		t.Fatal("a create after the refused start was refused")
	}
	v.stop()
}

// TestHistoryLinesNeverRefuseAStart: a start whose context ends when its
// workspace is ready serves; the lines about the history are left out.
func TestHistoryLinesNeverRefuseAStart(t *testing.T) {
	v := newSmallVolume(t, paceSizes{configure: func(*Config) {}}, true)
	v.grow()
	v.stop()
	v.counter++
	v.c.Workspace.ID = uid(v.counter)
	ctx, cancel := context.WithCancel(t.Context())
	v.c.WorkspaceReady = func(context.Context) error { cancel(); return nil }
	s, err := New(ctx, v.c)
	if err != nil {
		t.Fatal(err)
	}
	v.service = s
	if !v.grow() {
		t.Fatal("a create was refused")
	}
	v.stop()
}

// setMode changes nothing but the root's mode.
func (v *smallVolume) setMode() bool {
	v.t.Helper()
	mode := uint16(0o700)
	_, ok := v.command(fsapi.Command{Operation: fsapi.Setattr, Object: v.c.Storage.Root, Attributes: fsapi.Attributes{Mode: &mode}})
	return ok
}
