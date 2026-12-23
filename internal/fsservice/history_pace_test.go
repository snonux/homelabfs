package fsservice

import (
	"bytes"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task ub5: with Trim on no journal history limit is reached by a workload
// that only makes history (history_pace.go), whatever the sizes are.

// paceSizes is one set of sizes with Reuse and Trim on. commands is several
// times what filled its first limit before ub5 (review of q65).
type paceSizes struct {
	name      string
	commands  int
	configure func(*Config)
}

func trimOn(c *Config) {
	c.Storage.Reuse, c.Storage.Trim = true, true
	c.Segment.MaximumBytes = 0 // the fixture's 5,000 bytes are no default
	c.Reclamation = &LocalReclamation{profile: *c.Validation}
	c.Logf = func(string, ...any) {}
}

// nfsSizes are the limits nfsbudget sets for its 64 MiB default (that
// package imports this one).
func nfsSizes(c *Config) {
	c.Limits.LogicalBytes, c.Limits.IOBytes = 64<<20, 64<<10
	c.Segment.MaximumBytes = 1 << 20
	c.Segment.Recovery.Limits.Bytes, c.Segment.Recovery.Limits.Segments = 256<<20, 256
	c.Apply.MaxBytes, c.Apply.MaxFrames = 256<<20, 131072
	c.Storage.Limits.Operations = 16384
}

func reviewedSizes() []paceSizes {
	return []paceSizes{
		{"defaults", 7000, func(*Config) {}},
		{"64KiB-segments", 7000, func(c *Config) { c.Segment.MaximumBytes = 64 << 10 }},
		{"131072-frames", 20000, func(c *Config) { c.Apply.MaxFrames = 131072 }},
		{"nfs-64MiB", 20000, nfsSizes},
	}
}

// tightSizes put each limit in turn far below the others.
func tightSizes() []paceSizes {
	return []paceSizes{
		{"frames", 1500, func(c *Config) { c.Apply.MaxFrames = 256 }},
		{"operations", 1500, func(c *Config) { c.Storage.Limits.Operations = 128 }},
		{"replay-bytes", 3000, func(c *Config) { c.Limits.IOBytes, c.Apply.MaxBytes = 4<<10, 256<<10 }},
		{"journal-bytes", 3000, func(c *Config) { c.Limits.IOBytes, c.Segment.Recovery.Limits.Bytes = 4<<10, 256<<10 }},
		{"segments", 3000, func(c *Config) { c.Segment.MaximumBytes, c.Segment.Recovery.Limits.Segments = 8<<10, 16 }},
	}
}

// historyLoad makes only history: it keeps one file of a few bytes and
// never more than one other name.
type historyLoad struct {
	f    *fixture
	name string
	h    fsapi.OpenHandle
	want []byte
	i    int
	peak history
}

const loadBytes = 16

func (l *historyLoad) run(c fsapi.Command) fsapi.Result {
	l.f.t.Helper()
	r := l.f.try(c)
	st := l.f.service.Trim()
	if r.Code != fsapi.OK {
		l.f.t.Fatalf("%s: command %d, operation %d: %v; journal %+v; %d trims, %d failed %q", l.name, l.i, c.Operation, r.Code, l.f.service.writer.Usage(), st.Trims, st.Failures, st.Last)
	}
	l.bounded()
	return r
}

// bounded requires what checkTrimLimits assumes: at most paceHeld steps of
// each limit are held. It reads the worker's state between two commands.
func (l *historyLoad) bounded() {
	l.f.t.Helper()
	s := l.f.service
	held, err := s.heldHistory(l.f.t.Context())
	if err != nil {
		l.f.t.Fatal(err)
	}
	most := func(limit, command int64) int64 { return paceHeld * (paceStep(limit, paceShare) + command) }
	m := s.pace.limits
	bound := history{most(m.frames, paceFrames), most(m.bytes, int64(s.config.Limits.IOBytes)+paceBytes), most(m.effects, 1), most(m.segments, 1)}
	if held.anyOf(bound, func(used, most int64) bool { return used > most }) {
		l.f.t.Fatalf("%s: command %d: held %+v, bound %+v of %+v", l.name, l.i, held, bound, m)
	}
	l.peak = history{max(l.peak.frames, held.frames), max(l.peak.bytes, held.bytes), max(l.peak.effects, held.effects), max(l.peak.segments, held.segments)}
}

func (l *historyLoad) open() {
	l.f.t.Helper()
	if l.want == nil {
		l.want = make([]byte, loadBytes)
		r := l.f.create(l.f.c.Storage.Root, "kept")
		l.run(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
		l.h = r.Handle
		l.run(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: l.want})
		return
	}
	h, code := openFile(l.f, "kept")
	if code != fsapi.OK {
		l.f.t.Fatalf("%s: open after a restart: %v", l.name, code)
	}
	l.h = h
	l.check()
}

func (l *historyLoad) check() {
	l.f.t.Helper()
	r := l.run(fsapi.Command{Operation: fsapi.Read, Handle: l.h, Size: 1024})
	if !bytes.Equal(r.Data, l.want) {
		l.f.t.Fatalf("%s: command %d: read %x, want %x", l.name, l.i, r.Data, l.want)
	}
}

func (l *historyLoad) write() {
	l.f.t.Helper()
	at := l.i % loadBytes
	l.want[at] = byte(l.i)
	l.run(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Offset: int64(at), Data: []byte{byte(l.i)}})
	l.i++
}

// churn creates, writes and removes one file.
func (l *historyLoad) churn() {
	l.f.t.Helper()
	root, name := l.f.c.Storage.Root, fmt.Sprintf("n%d", l.i)
	r := l.run(fsapi.Command{Operation: fsapi.Create, Parent: root, Name: name, Mode: 0o666, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	l.run(fsapi.Command{Operation: fsapi.Write, Handle: r.Handle, Data: []byte{1}})
	l.run(fsapi.Command{Operation: fsapi.Release, Handle: r.Handle})
	l.run(fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: name})
	l.run(fsapi.Command{Operation: fsapi.Forget, Object: r.Attr.Object, Count: 1})
	l.i += 5
}

// restartKept stops cleanly and reuses the workspace.
func (l *historyLoad) restartKept() {
	l.f.t.Helper()
	l.run(fsapi.Command{Operation: fsapi.Release, Handle: l.h})
	l.f.restart()
	l.open()
}

func startLoad(t *testing.T, backend string, sizes paceSizes) *historyLoad {
	t.Helper()
	f := setup(t, backend)
	trimOn(&f.c)
	sizes.configure(&f.c)
	f.start()
	l := &historyLoad{f: f, name: sizes.name}
	l.open()
	return l
}

func (l *historyLoad) trimmed() {
	l.f.t.Helper()
	st := l.f.service.Trim()
	if st.Trims == 0 || st.Failures != 0 {
		l.f.t.Fatalf("%s: %+v", l.name, st)
	}
	l.f.t.Logf("%s: %d commands, %d trims, at most %+v held of %+v", l.name, l.i, st.Trims, l.peak, l.f.service.pace.limits)
}

// TestSmallWritesNeverFillHistory is the table of q65's review: one-byte
// writes, as fast as they go.
func TestSmallWritesNeverFillHistory(t *testing.T) {
	for _, s := range append(reviewedSizes(), tightSizes()...) {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			l := startLoad(t, "sim", s)
			for l.i < s.commands {
				l.write()
			}
			l.check()
			l.trimmed()
			// Steps are far rarer than commands (review N2), whichever limit
			// asks for them.
			if n := l.f.service.Trim().Trims; n > l.i/6 {
				t.Fatalf("%d trims for %d commands", n, l.i)
			}
		})
	}
}

// TestMixedHistoryOverRestarts: small writes, creates and removes on a real
// directory, with restarts in between, never get NO_SPACE.
func TestMixedHistoryOverRestarts(t *testing.T) {
	for _, s := range append(reviewedSizes()[:1], tightSizes()...) {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			l := startLoad(t, "os", s)
			every := s.commands / 12
			trims := 0
			for next := every; l.i < s.commands; {
				l.write()
				l.churn()
				if l.i >= next {
					trims += l.f.service.Trim().Trims
					l.restartKept()
					next += every
				}
			}
			l.check()
			if trims == 0 {
				t.Fatal("no trim")
			}
		})
	}
}

// TestShortRunsNeverFillHistory: runs far shorter than one limit, each
// ended by a clean restart, still let the floor rise.
func TestShortRunsNeverFillHistory(t *testing.T) {
	l := startLoad(t, "os", tightSizes()[0])
	for range 150 {
		l.write()
		l.write()
		l.restartKept()
	}
	if u := l.f.service.writer.Usage(); u.Frames >= 256 {
		t.Fatalf("journal %+v", u)
	}
}

// TestLargeWritesNeverFillHistory: overwrites of 64 KiB fill the journal's
// bytes long before the catalog layer reaches its cut trigger.
func TestLargeWritesNeverFillHistory(t *testing.T) {
	l := startLoad(t, "sim", paceSizes{name: "64KiB-writes", configure: func(*Config) {}})
	data := make([]byte, 64<<10)
	for i := range 3000 { // 188 MiB through a 64 MiB replay limit
		data[0] = byte(i)
		l.run(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: data})
		l.i++
	}
	l.trimmed()
}

// TestTrimAfterFullWithoutTrim: a volume that filled its history with Trim
// off grows again once Trim is on and a few removes and setattrs moved the
// floor.
func TestTrimAfterFullWithoutTrim(t *testing.T) {
	f := setup(t, "os")
	f.c.Storage.Reuse = true
	f.c.Segment.MaximumBytes = 0
	f.c.Apply.MaxFrames = 512
	f.c.Logf = func(string, ...any) {}
	f.start()
	h := f.create(f.c.Storage.Root, "kept").Handle
	write := func() fsapi.Errno {
		return f.try(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte{1}}).Code
	}
	for i := 0; ; i++ {
		if code := write(); code == fsapi.NoSpace {
			break
		} else if code != fsapi.OK || i > 1000 {
			t.Fatalf("write %d: %v", i, code)
		}
	}
	f.c.Storage.Trim = true
	f.restart()
	mode := uint16(0o700)
	var code fsapi.Errno
	h, code = openFile(f, "kept")
	if code != fsapi.OK {
		t.Fatal(code)
	}
	for i := 0; write() != fsapi.OK; i++ {
		if code := f.try(fsapi.Command{Operation: fsapi.Setattr, Object: f.c.Storage.Root, Attributes: fsapi.Attributes{Mode: &mode}}).Code; code != fsapi.OK {
			t.Fatalf("setattr %d on the full history: %v, %+v, trim %+v", i, code, f.service.writer.Usage(), f.service.Trim())
		}
	}
}

// TestTrimRefusesLimitsWithoutRoom: a start with Trim on refuses limits so
// small that a trim could not come before them, names the limit, and
// accepts the same limits with Trim off.
func TestTrimRefusesLimitsWithoutRoom(t *testing.T) {
	for _, s := range []paceSizes{
		{name: "Apply.MaxFrames", configure: func(c *Config) { c.Apply.MaxFrames = 40 }},
		{name: "Storage.Limits.Operations", configure: func(c *Config) { c.Storage.Limits.Operations = 4 }},
		{name: "Apply.MaxBytes", configure: func(c *Config) { c.Apply.MaxBytes = 4 << 20 }},
		{name: "Segment.Recovery.Limits.Bytes", configure: func(c *Config) { c.Segment.Recovery.Limits.Bytes = 4 << 20 }},
		{name: "Segment.Recovery.Limits.Segments", configure: func(c *Config) { c.Segment.Recovery.Limits.Segments = 8 }},
	} {
		t.Run(s.name, func(t *testing.T) {
			c := fixtureConfig("sim")
			c.Workspace.ID = uid(1)
			c.Storage.Limits = storage.Limits{}
			c.Segment.MaximumBytes = 0
			s.configure(&c)
			off := c
			if err := configure(&off); err != nil {
				t.Fatalf("Trim off: %v", err)
			}
			c.Storage.Reuse, c.Storage.Trim = true, true
			err := configure(&c)
			if errno(err) != fsapi.Invalid || !bytes.Contains([]byte(err.Error()), []byte(s.name)) {
				t.Fatalf("Trim on: %v", err)
			}
		})
	}
}

// TestPaceOffWithoutTrim: with Trim off nothing is paced: no SEAL the sizes
// do not ask for, and no cut before its trigger, also far into the limits.
func TestPaceOffWithoutTrim(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		f := setup(t, "sim")
		f.c.Segment.MaximumBytes = 0
		f.c.Apply.MaxFrames = 512
		f.c.Storage.Reuse = reuse
		f.c.Logf = func(string, ...any) {}
		f.start()
		h := f.create(f.c.Storage.Root, "a").Handle
		epoch, before := f.service.Status().Catalog.Epoch, f.service.writer.Usage()
		for i := 0; f.try(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: []byte{byte(i)}}).Code == fsapi.OK; i++ {
			if i == 300 {
				t.Fatal("fixture: the history never filled")
			}
		}
		if e, u := f.service.Status().Catalog.Epoch, f.service.writer.Usage(); e != epoch || u.Segments > before.Segments+1 {
			t.Fatalf("reuse=%v: epoch %d -> %d, segments %d -> %d", reuse, epoch, e, before.Segments, u.Segments)
		}
	}
}

// TestPaceTakesFewCheckpoints (review N2): a step resets the growth, so the
// cost is one checkpoint per share of a limit (128 small writes with the
// defaults), not one per command.
func TestPaceTakesFewCheckpoints(t *testing.T) {
	const writes = 1280
	l := startLoad(t, "sim", reviewedSizes()[0])
	before := l.f.service.Status().Catalog.Epoch
	for l.i < writes {
		l.write()
	}
	l.f.service.applied.Store.WaitTrimmed()
	made := l.f.service.Status().Catalog.Epoch - before
	t.Logf("%d checkpoints for %d writes", made, writes)
	if made < 3 || made > 2*writes/128 {
		t.Fatalf("%d checkpoints for %d writes, want about %d", made, writes, writes/128)
	}
}

// TestStepGivesWayNearLimit (review N3): a command that fits under a limit
// without the step's rotation, but not with it, succeeds without the step;
// once a cut let a trim make room, the next command takes the step. Such a
// history comes from a volume filled with Trim off. Here the frame limit is
// lowered onto the held history between two commands, so that the test meets
// the exact edge.
func TestStepGivesWayNearLimit(t *testing.T) {
	l := startLoad(t, "sim", tightSizes()[0])
	for l.i < 100 {
		l.write()
	}
	s, mode := l.f.service, uint16(0o700)
	setattr := func() fsapi.Errno {
		return l.f.try(fsapi.Command{Operation: fsapi.Setattr, Object: l.f.c.Storage.Root, Attributes: fsapi.Attributes{Mode: &mode}}).Code
	}
	s.applied.Store.WaitTrimmed()
	held, grown := s.writer.Usage().Frames, s.pace.grown.effects
	limit := func(frames int64) {
		s.config.Apply.MaxFrames, s.pace.limits.frames = int(frames), frames
	}
	// The cut that the interval or the age would bring.
	s.applied.Store.RequestCut()
	edge := held
	for limit(edge); ; limit(edge) {
		if code := setattr(); code == fsapi.OK {
			break
		} else if code != fsapi.NoSpace || edge > 2*held {
			t.Fatalf("limit %d with %d frames held: %v", edge, held, code)
		}
		edge++
	}
	// Without a step the growth goes on; a step starts it anew at its batch.
	if s.pace.grown.effects != grown+1 {
		t.Fatalf("limit %d with %d frames held: the first command that fits took a step", edge, held)
	}
	if code := setattr(); code != fsapi.OK || s.pace.grown.effects != 1 {
		t.Fatalf("after the trim: %v, grown %+v, journal %+v, trim %+v", code, s.pace.grown, s.writer.Usage(), s.Trim())
	}
}
