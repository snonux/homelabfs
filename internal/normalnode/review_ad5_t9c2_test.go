package normalnode

// Attacks of the review of T9c-2 (docs/reviews/REVIEW-ad5-t18.md, "Part T9c-2"). Those that showed a finding
// are turned round: they hold the cure.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// opened is what a round of the catch-up would find on a copy of u's disk: how far each stream goes, and why
// not all of it is known. It is built from the calls of CatchUp.begin and openReceiver, without their roles.
func (u *unopened) opened() (through map[record.OriginStream]uint64, doubt error) {
	u.t.Helper()
	dir := u.t.TempDir()
	u.copies(dir, u.dir)
	root, err := vfs.NewOS(u.t.Context(), dir)
	u.must(err)
	defer func() { u.must(root.Close()) }()
	ctx, limits := u.t.Context(), u.c.journals.limits
	js := NewSharedJournals(root, limits)
	now := originStream(u.auth, id(2), id(250))
	own, err := js.Journal(ctx, now)
	u.must(err)
	earlier, unknown := js.Earlier(ctx, u.auth, id(2), id(250))
	through = map[record.OriginStream]uint64{}
	var sources []*segment.OriginSource
	for _, j := range earlier {
		sources = append(sources, j.OriginSource)
		through[j.stream] = j.Next() - 1
	}
	rcv, err := receiver.Open(ctx, receiver.Config{Backend: root, Self: record.Launch{Node: id(2), Incarnation: id(22)}, Authority: u.auth, Volume: id(13),
		Own: own.OriginSource, OwnStream: now, OwnLimits: limits, CopyLimits: limits, Earlier: sources, EarlierUnknown: unknown != nil})
	if err != nil {
		return through, errors.Join(unknown, err)
	}
	doubt = unknown
	seen := map[record.UUID]bool{id(2): true}
	for _, r := range rcv.Refused() {
		doubt = errors.Join(doubt, r.Err)
	}
	if s := rcv.Strays(); len(s) > 0 {
		doubt = errors.Join(doubt, fmt.Errorf("strays %q", s))
	}
	for _, s := range rcv.Copies() {
		through[s], seen[s.Origin] = rcv.Status(s).Through, true
	}
	for _, l := range withoutCopy(u.auth, id(2), seen) {
		doubt = errors.Join(doubt, l.err)
	}
	return through, doubt
}

// copies makes to a copy of the tree from, with its modes.
func (u *unopened) copies(to, from string) {
	u.t.Helper()
	u.must(os.CopyFS(to, os.DirFS(from)))
	u.must(filepath.WalkDir(from, func(name string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		return errors.Join(err, os.Chmod(filepath.Join(to, strings.TrimPrefix(name, from)), info.Mode().Perm()))
	}))
}

// servesAgain is a second launch before this one, with a journal of its own: two more frames of A, of which it
// confirmed the first, and one of B that nobody confirmed.
func (u *unopened) servesAgain() {
	u.t.Helper()
	js := NewSharedJournals(u.disk, trimLimits)
	next := originStream(u.auth, id(2), id(66))
	own, err := js.Journal(u.t.Context(), next)
	u.must(err)
	earlier, err := js.Earlier(u.t.Context(), u.auth, id(2), id(66))
	u.must(err)
	rcv, err := receiver.Open(u.t.Context(), receiver.Config{Backend: u.disk, Self: record.Launch{Node: id(2), Incarnation: id(22)}, Authority: u.auth, Volume: id(13),
		Own: own.OriginSource, OwnStream: next, OwnLimits: trimLimits, CopyLimits: trimLimits, Earlier: []*segment.OriginSource{earlier[0].OriginSource}, Interval: time.Nanosecond})
	u.must(err)
	for i, f := range [][]byte{ownFrame(u.t, u.a, 5), ownFrame(u.t, u.a, 6), ownFrame(u.t, u.b, 3)} {
		stream := u.a
		if i == 2 {
			stream = u.b
		}
		if r, err := rcv.Ingest(u.t.Context(), stream.Origin, f); err != nil || r.Action != receiver.Appended {
			u.t.Fatal(r, err)
		}
		if i == 0 {
			u.must(rcv.Flush(u.t.Context()))
		}
	}
	u.disk.writes = nil
}

// ruins does one random thing to a random file or directory of the journals, and says what.
func (u *unopened) ruins(r *rand.Rand) string {
	u.t.Helper()
	var files, dirs []string
	u.must(filepath.WalkDir(u.dir, func(name string, d os.DirEntry, err error) error {
		if err == nil && name != u.dir {
			if d.IsDir() {
				dirs = append(dirs, name)
			} else {
				files = append(files, name)
			}
		}
		return err
	}))
	if len(files) == 0 {
		return "nothing is left"
	}
	name := files[r.IntN(len(files))]
	raw, err := os.ReadFile(name)
	u.must(err)
	at := func(what string) string { return what + " " + strings.TrimPrefix(name, u.dir) }
	switch r.IntN(9) {
	case 0:
		u.write(name, raw[:r.IntN(len(raw)+1)])
		return at("shortened")
	case 1:
		if len(raw) > 0 {
			raw[r.IntN(len(raw))] ^= 1 << r.IntN(8)
		}
		u.write(name, raw)
		return at("flipped")
	case 2:
		u.must(os.Remove(name))
		return at("removed")
	case 3:
		u.write(name, make([]byte, len(raw)))
		return at("zeros in")
	case 4: // the end of the stream was set back
		names, err := filepath.Glob(filepath.Join(filepath.Dir(name), "s*.hfsn"))
		u.must(err)
		slices.Sort(names)
		for n := r.IntN(3) + 1; n > 0 && len(names) > 0; n-- {
			u.must(os.Remove(names[len(names)-1]))
			names = names[:len(names)-1]
		}
		return at("set back the stream of")
	case 5: // a write behind the end was cut off
		s, n := u.b, uint64(4)
		if r.IntN(2) == 0 {
			s, n = u.own, u.next
		}
		whole := ownFrame(u.t, s, n)
		u.write(u.at(s, n), whole[:r.IntN(len(whole)+1)])
		return fmt.Sprintf("a cut or whole frame %d of %s", n, s.Origin)
	case 6:
		u.must(os.RemoveAll(dirs[r.IntN(len(dirs))]))
		return "removed a directory"
	case 7:
		other := files[r.IntN(len(files))]
		u.write(name, func() []byte { b, err := os.ReadFile(other); u.must(err); return b }())
		return at("the bytes of another file in")
	default:
		u.must(os.Chmod(name, 0o640))
		return at("mode of")
	}
}

// A disk with up to three random faults: where the look says that all is known, an open finds no loss either, and
// has exactly the same frames; and where an open finds nothing wrong, the look does not wait.
func TestReviewT9c2ALookAgreesWithAnOpen(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	if s := os.Getenv("T9C2_SEED"); s != "" {
		_, _ = fmt.Sscan(s, &seed)
	}
	t.Logf("T9C2_SEED=%d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	rounds := 150
	if s := os.Getenv("T9C2_ROUNDS"); s != "" {
		_, _ = fmt.Sscan(s, &rounds)
	}
	whole, waits := 0, 0
	u := newUnopened(t)
	u.servesAgain()
	first := t.TempDir()
	u.copies(first, u.dir)
	for n := range rounds {
		for _, name := range []string{"origin-v3", "replica-v3"} {
			u.must(os.RemoveAll(filepath.Join(u.dir, name)))
		}
		u.copies(u.dir, first)
		var did []string
		for range 1 + r.IntN(3) {
			did = append(did, u.ruins(r))
		}
		before := diskFiles(t, u.disk)
		d := u.n.planDisk(t.Context(), u.auth, u.hash())
		u.changedNothing(before)
		through, doubt := u.opened()
		if doubt == nil && (errors.Is(d.unknown, errOwnGone)) {
			continue // the look is stricter here, and says why
		}
		if d.all() != (doubt == nil) {
			t.Errorf("round %d, %q: the look %v; an open %v", n, did, map[bool]any{true: "knows all", false: d.doubt()}[d.all()], doubt)
			continue
		}
		if !d.all() {
			waits++
			continue
		}
		whole++
		for _, s := range d.streams {
			if through[s.stream] != s.through {
				t.Errorf("round %d, %q: %s goes to %d for the look, and to %d when it is opened", n, did, s.stream.Origin, s.through, through[s.stream])
			}
		}
	}
	t.Logf("%d whole, %d waits", whole, waits)
}

// The start found that the journals end before the note of the last clean stop: the disk was set back, own journal
// and copies together, so that no word is left that the copies do not have. It wrote the trace of a loss for good. The journals
// alone say that everything is known; the facts name the trace, as a block.
func TestReviewT9c2ADiskThatWasSetBackIsNotCalledWhole(t *testing.T) {
	u := newUnopened(t)
	u.must(os.RemoveAll(u.at(u.own, 0)))
	u.must(os.RemoveAll(filepath.Join(u.dir, "replica-v3")))
	u.serves(4, 1) // the snapshot is of a moment before frame 2 of B was taken and confirmed
	u.must(receiver.MarkDoubt(t.Context(), u.disk, "This disk does not have what the node noted at its last clean stop\n"))
	if _, err := os.Stat(filepath.Join(u.dir, receiver.LostRoot)); err != nil {
		t.Fatal(err)
	}
	if got := u.discovery(); got != "" {
		t.Fatalf("nothing is missing for the look: %s", got)
	}
	u.disk.writes = nil
	before := diskFiles(t, u.disk)
	u.namesTheTrace(true)
	u.changedNothing(before)
	// Whatever lies in its place is a trace too; without one there is no block.
	u.must(os.RemoveAll(filepath.Join(u.dir, receiver.LostRoot)))
	u.namesTheTrace(false)
	u.write(filepath.Join(u.dir, receiver.LostRoot), nil)
	u.namesTheTrace(true)
}

// namesTheTrace: the facts have the block of a loss, or not.
func (u *unopened) namesTheTrace(want bool) {
	u.t.Helper()
	f := u.facts(u.n)
	at := slices.IndexFunc(f.Blocks, func(b takeover.Line) bool { return b.Name == BlockLostFrames })
	if (at >= 0) != want || want && !strings.Contains(f.Blocks[at].Reason, receiver.LostRoot) {
		u.t.Fatalf("want %v: %+v", want, f.Blocks)
	}
}

// An open round names the trace too, and also one that comes while it reads. If the disk does not say whether there is
// one, that is a wait, and a lack of time is said as that.
func TestReviewT9c2AnOpenRoundNamesTheTrace(t *testing.T) {
	w := newTrimWorld(t, 9904)
	svc, disk := w.svc[roleB], w.disks[roleB]
	n := &Node{repl: svc.repl}
	n.catchUp.Store(svc)
	looks := func(ctx context.Context) planDisk { return n.planDisk(ctx, w.w.authority, record.Hash{}) }
	if d := looks(t.Context()); d.lost || !d.all() {
		t.Fatal(d.lost, d.doubt())
	}
	asked := 0
	real := svc.journals.backend
	svc.journals.backend = tracedDisk{real, func() error {
		if asked++; asked == 2 {
			return nil // it is there now
		}
		return fs.ErrNotExist
	}}
	if d := looks(t.Context()); !d.lost {
		t.Fatal("the one that came meanwhile is not seen")
	}
	svc.journals.backend = tracedDisk{real, func() error { return errors.New("bad sector") }}
	if d := looks(t.Context()); d.lost || d.all() || !strings.Contains(d.doubt().Error(), "bad sector") || d.onlyLate() {
		t.Fatal(d.lost, d.doubt())
	}
	svc.journals.backend = tracedDisk{real, func() error { return context.DeadlineExceeded }}
	if d := looks(t.Context()); d.lost || d.all() || !d.onlyLate() {
		t.Fatal(d.lost, d.doubt())
	}
	svc.journals.backend = real
	if err := receiver.MarkDoubt(t.Context(), disk, "set back"); err != nil {
		t.Fatal(err)
	}
	if d := looks(t.Context()); !d.lost {
		t.Fatal("no trace")
	}
}

// tracedDisk says of the trace of a loss what the test wants.
type tracedDisk struct {
	segment.Backend
	trace func() error
}

func (d tracedDisk) Stat(ctx context.Context, name string) (vfs.Info, error) {
	if name == receiver.LostRoot {
		return vfs.Info{}, d.trace()
	}
	return d.Backend.Stat(ctx, name)
}

// An own journal confirms a frame of a node that is no longer in S. Its copy is not looked at, as at an open, and
// neither is the word about it: a healthy node does not wait. An open is content too.
func TestReviewT9c2AWordAboutANodeThatLeftIsNoWait(t *testing.T) {
	u := newUnopened(t)
	a := u.auth
	a.Admitted = slices.DeleteFunc(slices.Clone(a.Admitted), func(n record.UUID) bool { return n == id(4) })
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Replicas = slices.DeleteFunc(slices.Clone(a.Volumes[0].Replicas), func(n record.UUID) bool { return n == id(4) })
	before, still := u.c.still()
	var d planDisk
	if u.c.lookUnopened(t.Context(), a, u.hash(), before, &d); !still || !d.all() {
		t.Fatal(still, d.doubt())
	}
	u.change(func(now *record.NormalAuthority) { *now = a })
	if _, doubt := u.opened(); doubt != nil {
		t.Fatalf("an open waits too: %v", doubt)
	}
}

// counted counts what is open.
type t9c2Disk struct {
	segment.Backend
	open  atomic.Int64
	calls atomic.Int64
	step  func(n int64)
}

type t9c2File struct {
	vfs.File
	d *t9c2Disk
}

func (f t9c2File) Close() error { f.d.open.Add(-1); return f.File.Close() }
func (f t9c2File) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}

type t9c2Dir struct {
	vfs.Dir
	d *t9c2Disk
}

func (f t9c2Dir) Close() error { f.d.open.Add(-1); return f.Dir.Close() }

func (d *t9c2Disk) call() {
	if n := d.calls.Add(1); d.step != nil {
		d.step(n)
	}
}

func (d *t9c2Disk) Open(ctx context.Context, name string, flag int, perm os.FileMode) (vfs.File, error) {
	d.call()
	f, err := d.Backend.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	d.open.Add(1)
	return t9c2File{f, d}, nil
}

func (d *t9c2Disk) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	d.call()
	f, err := d.Backend.OpenDir(ctx, name)
	if err != nil {
		return nil, err
	}
	d.open.Add(1)
	return t9c2Dir{f, d}, nil
}

// counts puts a counting disk below the look.
func (u *unopened) counts() *t9c2Disk {
	c := &t9c2Disk{Backend: u.disk}
	u.c.journals = NewSharedJournals(c, trimLimits)
	return c
}

// At each call to the disk the time ends: nothing stays open, and it is never called damage nor whole.
func TestReviewT9c2NothingStaysOpen(t *testing.T) {
	u := newUnopened(t)
	u.write(u.at(u.b, 3), ownFrame(t, u.b, 3)[:50]) // a cut end, which is read in more ways
	disk := u.counts()
	before, _ := u.c.still()
	var d planDisk
	u.c.lookUnopened(t.Context(), u.auth, u.hash(), before, &d)
	all := disk.calls.Load()
	if !d.all() || disk.open.Load() != 0 {
		t.Fatal(d.doubt(), disk.open.Load())
	}
	for at := int64(1); at <= all; at++ {
		ctx, cancel := context.WithCancel(t.Context())
		disk.calls.Store(0)
		disk.step = func(n int64) {
			if n == at {
				cancel()
			}
		}
		var d planDisk
		u.c.lookUnopened(ctx, u.auth, u.hash(), before, &d)
		cancel()
		if disk.open.Load() != 0 {
			t.Fatalf("call %d of %d: %d are open", at, all, disk.open.Load())
		}
		if at < all && d.all() || !d.all() && !d.onlyLate() {
			t.Errorf("call %d of %d: %v", at, all, d.doubt())
		}
	}
	t.Logf("%d calls", all)
}

// An install with its round, begun and over again, a D4, and a round alone, each at every call to the disk.
func TestReviewT9c2AWriterAtEachCall(t *testing.T) {
	for name, writer := range map[string]struct {
		does   func(u *unopened)
		beside bool // the look has to be thrown away
	}{
		"an install that is over": {func(u *unopened) {
			u.must(u.n.repl.Install(u.auth))
			u.n.repl.auth.Uninstall()
		}, true},
		"a round that is over": {func(u *unopened) { u.c.begins()() }, true},
		"D4": {func(u *unopened) {
			_, err := u.c.journals.Earlier(u.t.Context(), u.auth, id(2), id(60))
			u.must(err)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUnopened(t)
			u.n.repl.before = nil
			disk := u.counts()
			u.c.lookUnopened(t.Context(), u.auth, u.hash(), first(u.c.still()), &planDisk{})
			all := disk.calls.Load()
			for at := int64(1); at <= all; at++ {
				disk = u.counts()
				armed := true
				disk.step = func(int64) {
					if armed && disk.calls.Load() == at {
						armed = false
						writer.does(u)
					}
				}
				var d planDisk
				u.c.lookUnopened(t.Context(), u.auth, u.hash(), first(u.c.still()), &d)
				if armed {
					break // D4 has opened what the look had to read
				}
				if writer.beside && (!errors.Is(d.unknown, errLookedBeside) || len(d.streams)+len(d.dependencies) > 0 || d.slot > 0) || !writer.beside && !d.all() {
					t.Fatalf("call %d of %d: %v, %d streams", at, all, d.doubt(), len(d.streams))
				}
			}
		})
	}
}

func first[A, B any](a A, _ B) A { return a }

// A node whose own journals and copy were trimmed, all healthy, and that was started again. The look has to come to
// what the open round said of the same disk.
func TestReviewT9c2AHealthyTrimmedNodeDoesNotWait(t *testing.T) {
	w := newTrimWorld(t, 9902)
	for k := range trimKinds {
		w.finish(w.kind(k))
	}
	svc := w.svc[roleB]
	open, unknown := svc.planStreams(t.Context(), w.w.authority, closurestore.CheckCurrent)
	// What a checkpoint of B's own covers: all that its disk has. That of the world names frames that B was never sent.
	covers := &planCheckpoint{}
	for _, s := range open {
		last, err := s.src.LastFrame(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		covers.sources = append(covers.sources, record.SourceCut{Stream: s.stream, Through: last.Sequence, Last: last})
	}
	u := &planDisk{streams: open, unknown: unknown, checkpoint: covers}
	u.readAll(t.Context(), record.Hash{})
	for _, s := range w.svc {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	svc.repl.auth.Uninstall()
	c := &CatchUp{self: record.Launch{Node: svc.self.Node, Incarnation: id(251)}, repl: svc.repl, journals: NewSharedJournals(w.disks[roleB].Simulator, trimLimits)}
	d := planDisk{checkpoint: covers}
	now, still := c.still()
	c.lookUnopened(t.Context(), w.w.authority, record.Hash{}, now, &d)
	if !still || !d.all() || !u.all() {
		t.Errorf("still %v: %v; the open round: %v", still, d.doubt(), u.doubt())
	}
	ends := map[record.OriginStream][2]uint64{}
	for _, s := range u.streams {
		ends[s.stream] = [2]uint64{s.first, s.through}
	}
	for _, s := range d.streams {
		if ends[s.stream] != [2]uint64{s.first, s.through} {
			t.Errorf("%s %s: %d to %d, open %v", s.stream.Origin, s.stream.Journal, s.first, s.through, ends[s.stream])
		}
		t.Logf("%s %s: %d to %d, %v", s.stream.Origin, s.stream.Journal, s.first, s.through, s.err)
	}
}

// A checkpoint that says nothing of a stream whose first frames were released, or that ends before them: those frames are
// known from nowhere, so the stream counts as not read. It is so for an open round too (planDisk.readAll).
func TestReviewT9c2AReleasedBeginningThatNoCheckpointCovers(t *testing.T) {
	w := newTrimWorld(t, 9903)
	w.finish(w.kind(kindCopy))
	svc := w.svc[roleB]
	open, unknown := svc.planStreams(t.Context(), w.w.authority, closurestore.CheckCurrent)
	d := planDisk{streams: open, unknown: unknown, checkpoint: &planCheckpoint{}}
	d.readAll(t.Context(), record.Hash{})
	at := slices.IndexFunc(d.streams, func(s planStream) bool { return s.stream == w.kind(kindCopy) })
	first1 := d.streams[at].first
	if !errors.Is(d.streams[at].err, errPlanTrimmed) || first1 <= 1 {
		t.Fatalf("%+v", d.streams[at])
	}
	upTo := func(n uint64) *planCheckpoint {
		return &planCheckpoint{sources: []record.SourceCut{{Stream: w.kind(kindCopy), Through: n}}}
	}
	for n, all := range map[uint64]bool{first1 - 2: false, first1 - 1: true} {
		open, unknown := svc.planStreams(t.Context(), w.w.authority, closurestore.CheckCurrent)
		d := planDisk{streams: open, unknown: unknown, checkpoint: upTo(n)}
		if d.readAll(t.Context(), record.Hash{}); d.all() != all {
			t.Fatalf("up to %d, the first frame is %d: %v", n, first1, d.doubt())
		}
	}
	for _, s := range w.svc {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	svc.repl.auth.Uninstall()
	c := &CatchUp{self: svc.self, repl: svc.repl, journals: NewSharedJournals(w.disks[roleB].Simulator, trimLimits)}
	d = planDisk{checkpoint: &planCheckpoint{}}
	if c.lookUnopened(t.Context(), w.w.authority, record.Hash{}, first(c.still()), &d); d.all() || !errors.Is(d.doubt(), errPlanTrimmed) {
		t.Fatal(d.doubt())
	}
	d = planDisk{checkpoint: upTo(first1 - 1)}
	if c.lookUnopened(t.Context(), w.w.authority, record.Hash{}, first(c.still()), &d); !d.all() {
		t.Fatal(d.doubt())
	}
}

// How much a look reads beside what an open round reads for the same facts.
func TestReviewT9c2WhatALookReads(t *testing.T) {
	u := newUnopened(t)
	disk := u.counts()
	frames := 100
	if s := os.Getenv("T9C2_FRAMES"); s != "" {
		_, _ = fmt.Sscan(s, &frames)
	}
	src, err := u.c.journals.Journal(t.Context(), originStream(u.auth, id(2), id(67)))
	u.must(err)
	for n := range uint64(frames) {
		_, err := src.Append(t.Context(), ownFrame(t, src.stream, n+1))
		u.must(err)
	}
	open := planDisk{streams: []planStream{{stream: src.stream, src: src.OriginSource}}}
	disk.calls.Store(0)
	open.readAll(t.Context(), u.hash())
	whole := disk.calls.Load()
	disk = u.counts()
	var d planDisk
	began := time.Now()
	u.c.lookUnopened(t.Context(), u.auth, u.hash(), first(u.c.still()), &d)
	look := disk.calls.Load()
	t.Logf("the look took %v", time.Since(began))
	u.write(u.at(src.stream, uint64(frames)+1), ownFrame(t, src.stream, uint64(frames)+1)[:40]) // a cut end of its own
	disk = u.counts()
	u.c.lookUnopened(t.Context(), u.auth, u.hash(), first(u.c.still()), &d)
	t.Logf("%d frames: %d files are opened while the journal is open, %d by the look, %d with a cut end", frames, whole, look, disk.calls.Load())
	if look > 4*int64(frames) {
		t.Error("more than before")
	}
}
