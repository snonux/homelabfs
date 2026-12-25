package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c2: when A's memory role releases a published slot, and what A says
// about it afterwards.

// releaseWorld is a client world with ClientOptions.Retirement. A's copies are those of
// the production receiver, on a disk of their own that a test feeds, breaks and
// crashes, behind a CatchUp without its loop.
type releaseWorld struct {
	*clientWorld
	disk *gcDisk
	rcv  *receiver.Receiver
	mu   sync.Mutex // one feed at a time
}

func newReleaseWorld(t *testing.T, seed uint64) *releaseWorld {
	t.Helper()
	return copiesFor(newClientWorldWith(t, seed, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}))
}

func copiesFor(c *clientWorld) *releaseWorld {
	c.t.Helper()
	w := &releaseWorld{clientWorld: c, disk: newStoreDisk(c.t, vfs.Config{})}
	w.reopen()
	return w
}

// reopen starts the receiver from what is on the disk. It writes nothing of its own.
func (w *releaseWorld) reopen() {
	w.t.Helper()
	ctx, r := w.t.Context(), w.nodes[roleA].r
	own := originStream(w.authority, w.nodes[roleA].launch.Node, r.roles.cfg.Journal)
	err := makeOriginDirectory(ctx, w.disk, own)
	var src *segment.OriginSource
	if err == nil {
		src, err = segment.OpenRollingOriginSource(ctx, w.disk, own, trimLimits)
	}
	if err == nil {
		w.rcv, err = receiver.Open(ctx, receiver.Config{Backend: w.disk, Self: w.nodes[roleA].launch, Authority: w.authority, Volume: w.authority.Volumes[0].Volume,
			Own: src, OwnStream: own, OwnLimits: trimLimits, CopyLimits: trimLimits, Interval: time.Second})
	}
	if err != nil {
		w.t.Fatal(err)
	}
	w.hosts[roleA].catchUp.Store(&CatchUp{round: &catchUpRound{receiver: w.rcv}})
}

// journal reads what node i has made durable so far.
func (w *releaseWorld) journal(i int) (frames [][]byte) {
	w.t.Helper()
	all, err := w.copies(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	at := slices.IndexFunc(all, func(s CheckpointStream) bool { return s.Stream.Origin == w.nodes[i].launch.Node })
	cursor, err := all[at].Source.Cursor(w.t.Context(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	for {
		frame, _, err := cursor.Next(w.t.Context())
		if err != nil {
			return frames
		}
		frames = append(frames, frame)
	}
}

// feed gives A's receiver the frames of node i up to the first one that last names (nil:
// all of them), and returns the receiver's first error.
func (w *releaseWorld) feed(i int, last *record.NormalRef) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, frame := range w.journal(i) {
		if _, err := w.rcv.Ingest(w.t.Context(), w.nodes[i].launch.Node, frame); err != nil {
			return err
		}
		if ref, err := record.NormalReference(frame); err != nil || last != nil && ref == *last {
			return err
		}
	}
	return nil
}

func (w *releaseWorld) feedAll() {
	w.t.Helper()
	for _, i := range []int{roleB, roleC} {
		if err := w.feed(i, nil); err != nil {
			w.t.Fatal(err)
		}
	}
}

// held are the slots whose results A's memory role still holds.
func (c *clientWorld) held() (serials []uint64) {
	for _, s := range c.closureOfA().recipient.Settled() {
		serials = append(serials, s.Slot.Serial)
	}
	return serials
}

// releases runs one release and wants it to leave held; fault says whether something
// other than a copy that is behind must be reported.
func (w *releaseWorld) releases(what string, fault bool, held ...uint64) {
	w.t.Helper()
	err := w.closureOfA().releasePublished()
	if got := w.held(); !slices.Equal(got, held) || (err != nil) != fault {
		w.t.Fatalf("%s: slots %v are held, want %v; error %v", what, got, held, err)
	}
}

// framesOf are the frames for the slot that its origin has sent to A: fragment, choice
// and result.
func (c *clientWorld) framesOf(serial uint64) (origin int, refs []record.NormalRef) {
	c.t.Helper()
	s := c.framesBySlot()[serial]
	return s.origin, s.refs
}

type sentFrames struct {
	origin int
	refs   []record.NormalRef
}

func (c *clientWorld) framesBySlot() map[uint64]sentFrames {
	c.t.Helper()
	all, seen := map[uint64]sentFrames{}, map[record.NormalRef]bool{}
	for _, i := range []int{roleB, roleC} {
		for _, f := range c.r9Sent(i, roleA) {
			ref, err := record.NormalReference(f.Body)
			if err != nil || seen[ref] {
				continue
			}
			seen[ref] = true
			if slot, err := originSlot(f.Body); err == nil && slot.Serial > 0 {
				all[slot.Serial] = sentFrames{i, append(all[slot.Serial].refs, ref)}
			}
		}
	}
	return all
}

// onTwoDisks wants the frames of every slot on A's disk and on the origin's after both
// lost their power. The world is of no use afterwards.
func (w *releaseWorld) onTwoDisks(serials ...uint64) {
	w.t.Helper()
	w.disk.Crash()
	w.reopen()
	all, found := w.framesBySlot(), map[record.NormalRef]bool{}
	for _, i := range []int{roleB, roleC} {
		disk := w.disks[i].(*vfs.Simulator)
		disk.Crash()
		stream := originStream(w.authority, w.nodes[i].launch.Node, w.nodes[i].r.roles.cfg.Journal)
		err := segment.ScanOriginSource(w.t.Context(), disk, stream, segment.OriginLimits{}, func(ref record.NormalRef, _ []byte) error {
			found[ref] = true
			return nil
		})
		if err != nil {
			w.t.Logf("the disk of node %d: %v", i, err) // what it has is judged below
		}
	}
	for _, serial := range serials {
		refs := all[serial].refs
		if len(refs) < 3 {
			w.t.Fatalf("slot %d has %d frames", serial, len(refs))
		}
		if err := w.rcv.Holds(w.t.Context(), refs...); err != nil {
			w.t.Errorf("slot %d is not on A's disk: %v", serial, err)
		}
		for _, ref := range refs {
			if !found[ref] {
				w.t.Errorf("slot %d: frame %d is not on its origin's disk", serial, ref.Sequence)
			}
		}
	}
}

// upTo are the serials that A published.
func (c *clientWorld) upTo() (serials []uint64) {
	for serial := uint64(1); serial <= c.published(); serial++ {
		serials = append(serials, serial)
	}
	return serials
}

func resultOf(t *testing.T, refs []record.NormalRef) record.NormalRef {
	t.Helper()
	at := slices.IndexFunc(refs, func(r record.NormalRef) bool { return r.Kind == record.NormalResultKind })
	if at < 0 {
		t.Fatal("no result")
	}
	return refs[at]
}

// A slot goes only once A's own copy has its last frame. A copy of another origin does
// nothing for it. The release gives all the memory back, and the frames are on two disks.
func TestReleaseOnlyOnTheOwnCopy(t *testing.T) {
	w := newReleaseWorld(t, 9000)
	w.writes(roleC, "one")
	w.writes(roleB, "two")
	w.writes(roleC, "three")
	w.net.settle()
	w.releases("no copy", false, 1, 2, 3)
	_, refs := w.framesOf(1)
	choice := refs[slices.IndexFunc(refs, func(r record.NormalRef) bool { return r.Kind == record.NormalChoiceKind })]
	if err := w.feed(roleC, &choice); err != nil {
		t.Fatal(err)
	}
	w.releases("without the result", false, 1, 2, 3)
	result := resultOf(t, refs)
	if err := w.feed(roleC, &result); err != nil {
		t.Fatal(err)
	}
	w.releases("the first slot", false, 2, 3)
	if err := w.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	w.releases("all of C", false, 2)
	w.feedAll()
	w.releases("all", false)
	if u := w.closureOfA().recipient.Usage(); u.Used != (admission.Resources{}) || u.Accepted != 0 {
		t.Fatalf("still used: %+v", u)
	}
	w.writes(roleB, "four")
	w.writes(roleC, "five")
	if names := w.slots(); !slices.Equal(names, []string{"one", "two", "three", "four", "five"}) {
		t.Fatalf("slots %q", names)
	}
	w.onTwoDisks(1, 2, 3)
}

// ingestsAnother gives A's receiver other bytes at the position of the first result.
func (w *releaseWorld) ingestsAnother() {
	w.t.Helper()
	_, refs := w.framesOf(1)
	ref := resultOf(w.t, refs)
	frame, _ := remade(w.t, w.journal(roleC)[ref.Sequence-1], ref.Sequence)
	if reply, err := w.rcv.Ingest(w.t.Context(), ref.Stream.Origin, frame); err != nil || reply.Action != receiver.Conflict {
		w.t.Fatal(reply, err)
	}
}

// failsToSync feeds all before the first result; the sync of the result's file fails.
func (w *releaseWorld) failsToSync() {
	w.t.Helper()
	_, refs := w.framesOf(1)
	last, err := record.NormalReference(w.journal(roleC)[resultOf(w.t, refs).Sequence-2])
	if err == nil {
		err = w.feed(roleC, &last)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	fail := func(op string) error {
		if op == "sync" {
			return errInjected
		}
		return nil
	}
	w.disk.step.Store(&fail)
	if err := w.feed(roleC, nil); !errors.Is(err, errInjected) {
		w.t.Fatal(err)
	}
}

// skips feeds C's first and last frame.
func (w *releaseWorld) skips() {
	w.t.Helper()
	frames := w.journal(roleC)
	for _, frame := range [][]byte{frames[0], frames[len(frames)-1]} {
		if _, err := w.rcv.Ingest(w.t.Context(), w.nodes[roleC].launch.Node, frame); err != nil {
			w.t.Fatal(err)
		}
	}
}

// What A's own disk does not have, or has with other bytes, keeps the slot.
func TestReleaseRefusesABadCopy(t *testing.T) {
	behind := func(c *CatchUp) func(*releaseWorld) {
		return func(w *releaseWorld) { w.feedAll(); w.hosts[roleA].catchUp.Store(c) }
	}
	for i, k := range []struct {
		name  string
		fault bool
		ruin  func(w *releaseWorld)
	}{
		{"no catch-up", false, behind(nil)},
		{"no round", false, behind(&CatchUp{})},
		{"a node without copies", true, behind(&CatchUp{round: &catchUpRound{}})},
		{"other bytes on the disk", true, func(w *releaseWorld) { w.feedAll(); damage(w.t, w.disk.Simulator, "/s0", nil) }},
		{"a conflict", true, func(w *releaseWorld) { w.feedAll(); w.ingestsAnother() }},
		{"a sync that failed", true, (*releaseWorld).failsToSync},
		{"a gap", false, (*releaseWorld).skips},
	} {
		t.Run(k.name, func(t *testing.T) {
			w := newReleaseWorld(t, 9010+uint64(i))
			w.writes(roleC, "one")
			w.net.settle()
			k.ruin(w)
			w.releases(k.name, k.fault, 1)
			w.writes(roleC, "two") // A goes on with what it holds
		})
	}
}

// Nobody else's word about a copy counts, whatever this node's own copy says, nor does
// coverage that ends at another frame than those that the role holds.
func TestReleaseTakesOnlyItsOwnWord(t *testing.T) {
	c := newHolderWorld(t, 9030)
	c.writes(roleC, "one")
	_, refs := c.framesOf(1)
	result := resultOf(t, refs)
	asked := 0
	own := ownCopies{self: c.nodes[roleA].launch, holds: func(context.Context, []record.NormalRef) error { asked++; return nil }}
	coverage := func(holder int, last record.NormalRef) memory.Coverage {
		return memory.Coverage{Source: record.SourceCoverage{Stream: last.Stream, Holder: c.nodes[holder].launch, Through: last.Sequence, Last: last}, Frames: refs}
	}
	for _, i := range []int{roleB, roleC} {
		if err := own.VerifyCoverage(coverage(i, result)); !errors.Is(err, fsapi.Permission) {
			t.Errorf("node %d: %v", i, err)
		}
	}
	earlier := coverage(roleA, result)
	earlier.Source.Holder.Incarnation[0] ^= 1
	if err := own.VerifyCoverage(earlier); !errors.Is(err, fsapi.Permission) {
		t.Errorf("another lifetime of A: %v", err)
	}
	later := result
	later.Sequence++
	if err := own.VerifyCoverage(coverage(roleA, later)); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("a later frame: %v", err)
	}
	if asked != 0 {
		t.Fatal("the copy was asked for a claim that does not count")
	}
	if err := own.VerifyCoverage(coverage(roleA, result)); err != nil || asked != 1 {
		t.Fatal(err, asked)
	}
}

// A result that A accepted but could not publish is not released, though A's copy has
// all its frames: only the memory role can answer C's repeat, which publishes the slot.
func TestReleaseOnlyPublished(t *testing.T) {
	w := newReleaseWorld(t, 9040)
	w.writes(roleB, "before")
	cl := w.closureOfA()
	read, err := cl.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r, err := w.create(roleC, "file")
	if err != nil {
		t.Fatal(err)
	}
	session := w.ac
	w.until("the failed publication", func() bool { return !w.nodes[roleA].r.SessionReady(session) })
	w.feedAll()
	w.releases("accepted and not published", false, 2)
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
	w.nodes[roleC].r.CloseSession(session)
	if code := w.code(r); code != fsapi.IO {
		t.Fatalf("C's call: %v", code)
	}
	w.net.settle()
	w.releases("before the repeat", false, 2)
	w.net.open(roleA, roleC)
	w.until("the slot ends", w.quiescent)
	w.releases("after it", false)
	w.writes(roleC, "after")
	if names := w.slots(); !slices.Equal(names, []string{"before", "file", "after"}) {
		t.Fatalf("slots %q", names)
	}
}

// The evidence of a resolved slot is exactly its fragment, choice and result, also while
// it is not published. Other bytes for it that A retained are none, so they can go.
func TestWhatIsEvidence(t *testing.T) {
	c := newHolderWorld(t, 9045)
	c.writes(roleC, "one")
	cl := c.closureOfA()
	_, refs := c.framesOf(1)
	if len(refs) != 3 {
		t.Fatalf("%d frames", len(refs))
	}
	for _, ref := range refs {
		frame, _ := cl.frames.Frame(ref)
		if ref.Kind == record.NormalResultKind { // A keeps it in the claim
			frame = c.talks()[1].result
		}
		other, otherRef := remade(t, frame, ref.Sequence+100)
		if err := errors.Join(cl.frames.Retain(ref, frame), cl.frames.Retain(otherRef, other)); err != nil {
			t.Fatal(err)
		}
		if !cl.isEvidence(ref) || cl.isEvidence(otherRef) {
			t.Errorf("kind %d: %v, other bytes %v", ref.Kind, cl.isEvidence(ref), cl.isEvidence(otherRef))
		}
	}
	c.retire(1, 1)
	for _, ref := range refs {
		if !cl.isEvidence(ref) {
			t.Errorf("kind %d is none once the view retired the claim", ref.Kind)
		}
	}
}

// The table must have the whole answer, and about this very slot, grant and result.
func TestReleaseNeedsTheWholeAnswer(t *testing.T) {
	w := newReleaseWorld(t, 9050)
	w.writes(roleC, "one")
	w.feedAll()
	table := w.closureOfA().published
	good := table.complete(1)
	for name, spoil := range map[string]func(*answer){
		"incomplete":     func(a *answer) { a.complete = false },
		"another grant":  func(a *answer) { a.grant.hash[0] ^= 1 },
		"another result": func(a *answer) { a.result.hash[0] ^= 1 },
		"another slot": func(a *answer) {
			slot := *a.slot
			slot.Authority[0] ^= 1
			a.slot = &slot
		},
	} {
		bad := *good
		spoil(&bad)
		table.mu.Lock()
		table.serials[1] = &bad
		table.mu.Unlock()
		w.releases(name, false, 1)
	}
	table.mu.Lock()
	table.serials[1] = good
	table.mu.Unlock()
	w.releases("the whole answer", false)
}

// Everything that a released slot can still be asked for: the result and its DURABLE
// get the first answers again, byte for byte; a reader gets its cut; CANCEL gets what it
// got before the release. The fragment and the choice, which a correct origin does not
// send again, are refused and change nothing.
func TestReleasedSlotRepeats(t *testing.T) {
	w := newReleaseWorld(t, 9060)
	w.writes(roleC, "one")
	w.writes(roleC, "two")
	w.net.settle()
	before := w.talks()
	cancelled := w.cancels()
	w.feedAll()
	w.releases("both", false)
	cl := w.closureOfA()
	next := cl.serial.Next()
	if again := w.cancels(); again != cancelled {
		t.Errorf("CANCEL got %s, and %s after the release", cancelled, again)
	}
	for serial := uint64(1); serial <= 2; serial++ {
		w.refusesFrames(cl, serial)
		for n, frame := range []bool{true, false} {
			w.again(before[serial], frame)
			s, first := w.talks()[serial], before[serial]
			if len(s.accepted) != n+2 || len(s.published) != n+2 || !slices.Equal(s.accepted[n+1], first.accepted[0]) || s.published[n+1] != first.published[0] {
				t.Errorf("slot %d, repeat %d: %d and %d answers; A: %v", serial, n, len(s.accepted), len(s.published), w.net.carriers[roleA].LastError())
			}
		}
		if cut, ok := cl.published.PublishedAt(serial); !ok || w.readAt(cut) != nil {
			t.Errorf("slot %d: a reader of its cut is refused", serial)
		}
	}
	if len(w.held()) != 0 || cl.serial.Next() != next {
		t.Errorf("held %v; A's stream %d, then %d", w.held(), next, cl.serial.Next())
	}
	w.writes(roleC, "three")
}

// refusesFrames sends A the fragment and the choice of a released slot again.
func (w *releaseWorld) refusesFrames(cl *closure, serial uint64) {
	w.t.Helper()
	header, journal := w.net.b.header(roleC, roleA), w.journal(roleC)
	_, refs := w.framesOf(serial)
	tried := 0
	for _, ref := range refs {
		var err error
		switch ref.Kind {
		case record.NormalFragmentKind:
			err = cl.data(w.t.Context(), header, ref, journal[ref.Sequence-1])
		case record.NormalChoiceKind:
			err = cl.durable(w.t.Context(), header, record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref})
		default:
			continue
		}
		tried++
		if !errors.Is(err, memory.ErrState) && !errors.Is(err, memory.ErrOrder) {
			w.t.Errorf("slot %d, kind %d: %v", serial, ref.Kind, err)
		}
		if _, kept := cl.frames.Frame(ref); !kept {
			w.t.Errorf("slot %d, kind %d: the evidence is gone", serial, ref.Kind)
		}
	}
	if tried != 2 {
		w.t.Errorf("slot %d: %d frames tried", serial, tried)
	}
}

// cancels sends A a CANCEL for each of C's operations and returns the answers.
func (c *clientWorld) cancels() string {
	c.t.Helper()
	cl, header := c.closureOfA(), c.net.b.header(roleC, roleA)
	var out strings.Builder
	for _, f := range c.r9Sent(roleC, roleA) {
		m, err := record.DecodeControl(f.Body)
		if err != nil {
			continue
		}
		p, ok := m.Payload.(record.Request)
		if !ok {
			continue
		}
		before := len(c.r9Sent(roleA, roleC))
		err = cl.cancel(c.t.Context(), header, record.Cancel{Operation: p.Operation})
		fmt.Fprintf(&out, "%v", err)
		for _, a := range c.r9Sent(roleA, roleC)[before:] {
			if m, err := record.DecodeControl(a.Body); err == nil {
				fmt.Fprintf(&out, " %+v", m.Payload)
			}
		}
		out.WriteString(";")
	}
	if out.Len() == 0 {
		c.t.Fatal("no CANCEL was tried")
	}
	return out.String()
}

// No message of a client makes A look at its copies: that would hold up the one worker
// of all its sessions (review, U2). The slots wait for the catch-up's step.
func TestReleaseNotBesideAReservation(t *testing.T) {
	w := newReleaseWorld(t, 9070)
	cl := w.closureOfA()
	holds := cl.copies.holds
	cl.copies.holds = func(context.Context, []record.NormalRef) error {
		t.Error("a write looks at A's copies")
		return errInjected
	}
	for n := uint64(1); n <= 6; n++ {
		w.writes(roleC, fmt.Sprint(n))
		w.net.settle()
		if held := w.held(); uint64(len(held)) != n {
			t.Fatalf("after slot %d the slots %v are held", n, held)
		}
		w.feedAll()
	}
	cl.copies.holds = holds
	w.releases("all six at the catch-up's step", false)
}

// A read of A's copy that hangs stops the catch-up's step. It is reported while it
// hangs, again each hour, and once more with its end, before the release's own result.
func TestReleaseHangIsReported(t *testing.T) {
	w := newReleaseWorld(t, 9076)
	w.writes(roleC, "one")
	w.feedAll()
	a := w.nodes[roleA]
	cl, volume := w.closureOfA(), w.authority.Volumes[0]
	_, _, generation, _ := a.r.installedAt()
	var mu sync.Mutex
	var told []string
	list := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(told)
	}
	c := &CatchUp{self: a.launch, repl: a.r, late: 20 * time.Millisecond, o: CatchUpOptions{Report: func(op string, _ record.UUID, err error) {
		mu.Lock()
		defer mu.Unlock()
		told = append(told, fmt.Sprint(op, ": ", err))
	}}}
	c.round = &catchUpRound{generation: generation, volume: volume, replicas: c.replicas(volume)}
	holds, answer := cl.copies.holds, make(chan struct{})
	cl.copies.holds = func(ctx context.Context, frames []record.NormalRef) error {
		<-answer
		return holds(ctx, frames)
	}
	stepped := make(chan struct{})
	go func() { c.step(t.Context()); close(stepped) }()
	late, ended, result := fmt.Sprint(releaseHang, ": ", errReleaseLate), releaseHang+": <nil>", "memory role: <nil>"
	w.until("the report", func() bool { return slices.Equal(list(), []string{late}) })
	time.Sleep(3 * c.late)
	if got := list(); !slices.Equal(got, []string{late}) {
		t.Errorf("told %q", got)
	}
	close(answer)
	<-stepped
	if got := list(); !slices.Equal(got, []string{late, ended, result}) || len(w.held()) != 0 {
		t.Errorf("told %q, held %v", got, w.held())
	}
	c.late = time.Hour
	if c.step(t.Context()); !slices.Equal(list()[3:], []string{ended, result}) {
		t.Errorf("a quick one: told %q", list())
	}
}

// What hangs on is told again each hour, and never after its end.
func TestWhileLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var told atomic.Int64
		end := whileLate(clientPassLimit, func() { told.Add(1) })
		for _, s := range []struct {
			wait time.Duration
			want int64
		}{{clientPassLimit - time.Second, 0}, {2 * time.Second, 1}, {lateAgain, 2}, {lateAgain, 3}} {
			time.Sleep(s.wait)
			if synctest.Wait(); told.Load() != s.want {
				t.Fatalf("told %d times, want %d", told.Load(), s.want)
			}
		}
		end()
		if time.Sleep(3 * lateAgain); told.Load() != 3 {
			t.Fatalf("told %d times after the end", told.Load()-3)
		}
	})
}

// Two calls may release the same slot at once. The one that comes second has nothing to report.
func TestReleaseTwiceAtOnce(t *testing.T) {
	w := newReleaseWorld(t, 9075)
	w.writes(roleC, "one")
	w.feedAll()
	cl := w.closureOfA()
	holds, nested := cl.copies.holds, false
	cl.copies.holds = func(ctx context.Context, frames []record.NormalRef) error {
		if !nested {
			nested = true
			if err := cl.releasePublished(); err != nil {
				t.Error(err)
			}
		}
		return holds(ctx, frames)
	}
	w.releases("the second", false)
	if u := cl.recipient.Usage(); !nested || u.Accepted != 0 || u.Used != (admission.Resources{}) {
		t.Fatalf("nested %v, usage %+v", nested, u)
	}
}

// Without the option A holds every slot, whatever its copies have.
func TestReleaseOffByDefault(t *testing.T) {
	w := copiesFor(newHolderWorld(t, 9080))
	for n := range 3 {
		w.writes(roleC, fmt.Sprint(n))
		w.feedAll()
	}
	cl := w.closureOfA()
	w.releases("off", false, 1, 2, 3)
	if cl.copies != nil || w.nodes[roleA].r.releasing() != nil || w.nodes[roleA].r.HeldResults() != 3 || w.nodes[roleB].r.HeldResults() != 0 {
		t.Fatal("A may release")
	}
	s := cl.recipient.Settled()[0]
	if err := cl.recipient.Release(s.Grant, record.SourceCoverage{Stream: s.Result.Stream, Holder: w.nodes[roleA].launch, Through: s.Result.Sequence, Last: s.Result}); !errors.Is(err, memory.ErrCoverage) {
		t.Fatalf("the role releases: %v", err)
	}
}

// A is killed at every step of the disk below its copy, and loses its power. If the
// slot was released before, all its frames are there afterwards; if not, it is still
// held, and the copy can be completed.
func TestReleaseSurvivesAKillAtEveryStep(t *testing.T) {
	kept, released := 0, 0
	for k := 0; ; k++ {
		w := newReleaseWorld(t, 9100+uint64(k))
		w.writes(roleC, "one")
		w.net.settle()
		steps := 0
		kill := func(string) error {
			if steps++; steps > k {
				return errInjected
			}
			return nil
		}
		w.disk.step.Store(&kill)
		if err := w.feed(roleC, nil); err != nil && !errors.Is(err, errInjected) {
			t.Fatal(err)
		}
		_ = w.closureOfA().releasePublished()
		w.disk.step.Store(nil)
		if len(w.held()) == 0 {
			released++
			w.onTwoDisks(1)
		} else {
			kept++
			w.disk.Crash()
			w.reopen()
			w.feedAll()
			w.releases(fmt.Sprintf("step %d, after the restart", k), false)
		}
		if steps <= k {
			break
		}
	}
	if kept < 10 || released == 0 {
		t.Fatalf("%d times kept, %d times released", kept, released)
	}
}

// beside feeds A's copies and releases all the time until stop is called, which ends
// with one more of both. It returns the first contradiction.
func (w *releaseWorld) beside() (stop func() error) {
	cl := w.closureOfA()
	end, done := make(chan struct{}), make(chan error, 1)
	pass := func() error {
		for _, i := range []int{roleB, roleC} {
			if err := w.feed(i, nil); err != nil {
				return err
			}
		}
		return cl.releasePublished()
	}
	go func() {
		var first error
		for {
			select {
			case <-end:
				done <- errors.Join(first, pass())
				return
			case <-time.After(time.Millisecond):
				if err := pass(); first == nil {
					first = err
				}
			}
		}
	}()
	return func() error { close(end); return <-done }
}

// C's session is lost at every message of its write while A releases, and comes back.
// The slot ends as without releases, and nothing stays held.
func TestReleaseBesideALostSession(t *testing.T) {
	total := messages(t, 9200)
	var applied, not int
	for k := int64(1); k <= total; k++ {
		w := newReleaseWorld(t, 9200+uint64(k))
		w.writes(roleC, "earlier")
		stop := w.beside()
		at := w.lost(w.ac, k)
		r, err := w.create(roleC, "file")
		if err != nil {
			t.Fatal(err)
		}
		<-at
		w.away(roleC, w.ac)
		code := w.code(r)
		w.net.settle()
		w.net.lose.set(nil)
		w.net.open(roleA, roleC)
		if w.ends(fmt.Sprintf("cut %d", k), code) {
			applied++
		} else {
			not++
		}
		if err := stop(); err != nil {
			t.Fatalf("cut %d: %v", k, err)
		}
		if held := w.held(); len(held) != 0 {
			t.Fatalf("cut %d: the slots %v are held", k, held)
		}
		w.onTwoDisks(w.upTo()...)
	}
	if applied == 0 || not == 0 {
		t.Fatalf("%d messages: %d applied, %d without effect", total, applied, not)
	}
}
