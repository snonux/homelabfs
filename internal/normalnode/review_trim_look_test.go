package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A second review of hb5-floor-trim (REVIEW-hb5-trim-look.md), 5645d25c: the limits of
// write_floor.go and the older checkpoints of progress.go. The tests named ...Shows... pass today
// and describe a gap.

// lookCheckpoint is a receiver checkpoint that from wrote as frame seq of its stream own: it has
// s through last.
func lookCheckpoint(t *testing.T, own record.OriginStream, seq uint64, from record.Launch, s record.OriginStream, last record.NormalRef) []byte {
	t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: own, Sequence: seq, Operation: id(77), Creator: from,
		Payload: record.NormalFrontier{Stream: s, Received: last.Sequence, Durable: last.Sequence,
			Sources: []record.SourceCoverage{{Stream: s, Holder: from, Through: last.Sequence, Last: last}}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The checkpoint that stands in for A's newest one decides how far B's copy of C's stream is
// trimmed, and nothing else of A does. One that ends below the sealed instance trims nothing,
// though A's newest one covers all. One that names another frame at its end proves nothing.
// Only one that reaches the end of the instance, with the frame that B has there, lets it go.
func TestLookATrimRestsOnTheCheckpointThatStandsIn(t *testing.T) {
	w := newTrimWorld(t, 7210)
	s, a := w.kind(kindCopy), w.w.nodes[roleA].launch
	refs := map[uint64]record.NormalRef{}
	if err := segment.ScanOriginSource(t.Context(), w.disks[roleC].Simulator, s, trimLimits, func(ref record.NormalRef, _ []byte) error {
		refs[ref.Sequence] = ref
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sealed := uint64(trimLimits.Instance.Segments)
	if len(refs) < trimFrames || durableOf(t, w.svc[roleB].transport.table.checkpoint(a, s)) < trimFrames {
		t.Fatalf("%d frames of C", len(refs))
	}
	trims := w.svc[roleB].current().trims
	real := trims.within
	var standIn []byte
	var asked int
	trims.within = func(l record.Launch, of record.OriginStream, end uint64) []byte {
		if l == a && of == s && standIn != nil {
			asked++
			return standIn
		}
		return real(l, of, end)
	}
	other := refs[sealed]
	other.SHA256[0] ^= 1
	for name, c := range map[string]struct {
		durable uint64
		last    record.NormalRef
	}{
		"far below the instance's end": {50, refs[50]},
		"one below the instance's end": {sealed - 1, refs[sealed-1]},
		"another frame at the end":     {sealed, other},
		"another frame beyond the end": {sealed + 2, func() record.NormalRef { r := refs[sealed+2]; r.SHA256[3] ^= 1; return r }()},
		"a frame that B does not have": {trimFrames + 40, func() record.NormalRef { r := refs[trimFrames]; r.Sequence = trimFrames + 40; return r }()},
	} {
		standIn = lookCheckpoint(t, w.own(roleA).Stream(), 100000+c.durable, a, s, c.last)
		asked = 0
		var p gcPass
		for range 15 {
			p = w.pass(s)
			w.tick()
		}
		if asked == 0 {
			t.Fatalf("%s: the stand-in was not asked for", name)
		}
		if anchors, _, lowest := w.layout(s); anchors != 0 || lowest != 1 || p.trim.Changed {
			t.Fatalf("%s: trimmed to %d: %+v", name, lowest, p)
		}
		t.Logf("%s: err %v, blocked %v", name, p.err, p.blocked)
	}
	standIn = lookCheckpoint(t, w.own(roleA).Stream(), 200000, a, s, refs[sealed])
	w.finish(s)
	if _, _, lowest := w.layout(s); lowest != sealed+1 {
		t.Errorf("trimmed to %d with a checkpoint at %d", lowest, sealed)
	}
}

// Random reports of two lifetimes of one node and a third node, for two streams, with a copy whose
// end goes up and, as after a loss, down; the table is told of it now and then, and lifetimes are
// forgotten. Whatever comes: what the table gives for an end is a frame that this very lifetime
// reported for this very stream, it ends at or below that end, and it is the newest one if that
// fits. A report that goes back changes nothing. Few are kept.
func TestLookProgressTableNeverGivesWhatWasNotSaid(t *testing.T) {
	n := newCatchUpNet(t, 59)
	b1, c1 := n.w.nodes[roleB].launch, n.w.nodes[roleC].launch
	b2 := b1
	b2.Incarnation = id(99) // B after a restart
	streams := []record.OriginStream{n.stream(roleA, "a1"), n.stream(roleA, "a2")}
	launches := []record.Launch{b1, b2, c1}
	type key struct {
		l record.Launch
		s record.OriginStream
	}
	for seed := range uint64(200) {
		rng := rand.New(rand.NewPCG(seed, 7))
		table := newProgressTable()
		if seed%4 != 0 {
			table.keepOlder()
		}
		said := map[key]map[uint64][]byte{} // by what it ends at
		newest := map[key]uint64{}
		seq := map[record.Launch]uint64{}
		ends := map[record.OriginStream]uint64{}
		check := func(k key, end uint64) {
			t.Helper()
			frame := table.within(k.l, k.s, end)
			if frame == nil {
				if d, ok := newest[k]; ok && d <= end {
					t.Fatalf("seed %d: the newest one, %d, fits %d and is not given", seed, d, end)
				}
				return
			}
			r, err := record.DecodeNormal(frame)
			if err != nil {
				t.Fatal(err)
			}
			f := r.Payload.(record.NormalFrontier)
			if r.Creator != k.l || f.Stream != k.s || f.Durable > end || !bytes.Equal(said[k][f.Durable], frame) {
				t.Fatalf("seed %d: for an end of %d a checkpoint to %d of %v, which was not said so", seed, end, f.Durable, r.Creator == k.l)
			}
			if d := newest[k]; d <= end && f.Durable != d {
				t.Fatalf("seed %d: %d given, the newest one is %d, the end %d", seed, f.Durable, d, end)
			}
			if seed%4 == 0 && f.Durable != newest[k] {
				t.Fatalf("seed %d: an older one without trims", seed)
			}
		}
		for range 400 {
			k := key{launches[rng.IntN(len(launches))], streams[rng.IntN(len(streams))]}
			switch op := rng.IntN(10); {
			case op < 5: // a report, now and then one that goes back or stands still
				d := newest[k] + uint64(rng.IntN(4))
				back := rng.IntN(8) == 0 && newest[k] > 1
				if back {
					d = newest[k] - 1 - uint64(rng.IntN(int(newest[k]-1)))
				}
				if d == 0 {
					d = 1
				}
				seq[k.l]++
				own := n.stream(roleB, "own")
				own.Origin = k.l.Node
				last, err := record.NormalReference(n.frame(k.s, roleA, d))
				if err != nil {
					t.Fatal(err)
				}
				frame := lookCheckpoint(t, own, seq[k.l], k.l, k.s, last)
				err = table.take(k.l, id(byte(rng.IntN(3))), frame)
				if back != (err != nil) {
					t.Fatalf("seed %d: %d after %d: %v", seed, d, newest[k], err)
				}
				if err == nil {
					if said[k] == nil {
						said[k] = map[uint64][]byte{}
					}
					said[k][d], newest[k] = frame, d
				}
			case op < 7: // the copy moves, mostly up
				s := k.s
				if rng.IntN(6) == 0 {
					ends[s] = uint64(rng.IntN(int(ends[s]) + 1))
				} else {
					ends[s] += uint64(rng.IntN(5))
				}
			case op < 9:
				table.reached(func(s record.OriginStream) uint64 { return ends[s] })
			default: // a new authority, or a lifetime that is over
				gone := launches[rng.IntN(len(launches))]
				table.keep(func(l record.Launch) bool { return l != gone })
				for _, s := range streams {
					delete(said, key{gone, s})
					delete(newest, key{gone, s})
				}
			}
			for _, l := range launches {
				for _, s := range streams {
					check(key{l, s}, ends[s])
					check(key{l, s}, uint64(rng.IntN(60)))
					if kept := len(table.older[l][s]); kept > olderKept {
						t.Fatalf("seed %d: %d are kept", seed, kept)
					}
				}
			}
		}
	}
}

// B is low, and its room is counted down by what its releases take. Each release is asked for with
// the room of itself, its intent and its anchor, and the last two are not asked for again. The
// question was no reservation: a second and a third release, for other streams, were asked for
// while the intent and the anchor of the first were still to come (L3 of the review).
//
// Closed by task 8l5, and so turned round: below what is kept one release waits at a time, so
// with the room of five small files above the slot never more than those are due.
func TestLookSeveralReleasesDoNotTakeTheRoomOfOne(t *testing.T) {
	w := newTrimWorld(t, 7220)
	var free atomic.Uint64
	free.Store(1 << 40)
	room := newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free.Load()}, nil }, simLimits)
	w.svc[roleB].roles.room = room
	trims := w.svc[roleB].current().trims
	real, releases := trims.room, 0
	trims.room = func(target gcTarget, write func() error) error {
		return real(target, func() error {
			err := write()
			if err == nil {
				releases++
				free.Add(^uint64(smallFile - 1))
			}
			return err
		})
	}
	const above = 5
	free.Store(room.slot + above*smallFile)
	waits := 0
	for kind := range trimKinds {
		p := w.pass(w.kind(kind))
		if errors.Is(p.err, retention.ErrNotDischarged) {
			waits++
		}
		t.Logf("kind %d: %v, %d small files above the slot", kind, p.err, (int64(free.Load())-int64(room.slot))/smallFile)
	}
	if releases != waits || releases != 1 {
		t.Fatalf("%d releases, %d trims wait for the others", releases, waits)
	}
	due := releases * int(ownRelease)
	t.Logf("%d releases are written and wait for the others; %d small files are due in all, with room for %d", releases, due, above)
	switch {
	case releases == 0:
		t.Error("no release with room for one")
	case due > above:
		t.Errorf("%d small files are due with room for %d", due, above)
	}
	for kind := range trimKinds { // each in its turn
		w.finish(w.kind(kind))
	}
	if releases != trimKinds {
		t.Errorf("%d releases for %d trims", releases, trimKinds)
	}
}

// B and C are low at once, each with a stream of its own to trim. Every trim, also that of a copy,
// waits until every other node has taken its release and confirmed it. The release stands behind
// the checkpoints of its node, so the other one needs the room of a copied checkpoint for it.
//
// Showed that below that room each of the two waits for the other, for ever (L2 of the review).
// Since task 8l5 a node whose release waits takes the other's without the room of a further
// release of its own, so with the room of a copied release both end. The disks here answer the
// same whatever is written; TestTwoLowNodesFreeEachOther counts.
//
// Still shows what stays open: below that neither frees anything, its copies included. Room on
// one of them ends the trims of the other, and only then, with room there too, its own.
func TestLookShowsTwoLowNodesWaitForEachOther(t *testing.T) {
	for _, c := range []struct {
		name  string
		above int // small files above the slot; -1: what is kept
		ends  bool
	}{
		{"what is kept", -1, true},
		{"the room of a copied checkpoint", int(copiedCheckpoint), true},
		{"the room of a copied release", int(copiedRelease), true},
		{"the room of an awaited checkpoint", int(awaitedCheckpoint), false},
		{"the room of a release", int(ownRelease), false},
		{"less", int(ownRelease) - 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := newTrimWorld(t, 7230)
			var freeB, freeC atomic.Uint64
			for m, free := range map[int]*atomic.Uint64{roleB: &freeB, roleC: &freeC} {
				free.Store(1 << 40)
				w.svc[m].roles.room = newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free.Load()}, nil }, simLimits)
			}
			low := w.svc[roleB].roles.room.kept()
			if c.above >= 0 {
				low = w.svc[roleB].roles.room.slot + uint64(c.above)*smallFile
			}
			freeB.Store(low)
			freeC.Store(low)
			ofB, ofC := w.own(roleB).Stream(), w.own(roleC).Stream()
			nextB, nextC := w.own(roleB).Next(), w.own(roleC).Next()
			cTrimmed := false
			var pb, pc gcPass
			passes := func(most int, b bool) {
				for n := 0; n < most && (b && !w.trimmed(ofB) || !cTrimmed); n++ {
					if b {
						pb = w.pass(ofB)
					}
					if !cTrimmed {
						pc = w.passAt(roleC) // recorded, as trimAll does: what C's release holds decides (8l5)
						cTrimmed = pc.trim.Changed && pc.err == nil
					}
					w.tick()
				}
			}
			passes(60, true)
			t.Logf("B trimmed %v (%v), C trimmed %v (%v); B wrote %d frames, C %d; B has C's to %d of %d, C has B's to %d of %d", w.trimmed(ofB), pb.err, cTrimmed, pc.err,
				w.own(roleB).Next()-nextB, w.own(roleC).Next()-nextC,
				w.svc[roleB].current().receiver.Status(ofC).Through, w.own(roleC).Next()-1, w.svc[roleC].current().receiver.Status(ofB).Through, w.own(roleB).Next()-1)
			if w.trimmed(ofB) != c.ends || cTrimmed != c.ends {
				t.Fatalf("B %v, C %v, want %v", w.trimmed(ofB), cTrimmed, c.ends)
			}
			if c.ends {
				return
			}
			// Its copy of the other's stream is what a low node has most of.
			copyOfC := w.kind(kindCopy)
			var p gcPass
			for n := 0; n < 30 && !w.trimmed(copyOfC); n++ {
				p = w.pass(copyOfC)
				w.tick()
			}
			t.Logf("B's copy of C's stream: trimmed %v (%v, blocked %v)", w.trimmed(copyOfC), p.err, p.blocked)
			if w.trimmed(copyOfC) {
				t.Error("closed: B frees itself by its copy; turn this test round")
			}
			// Room at C alone: B's trims end if B could write its release, and C's still wait for B.
			freeC.Store(1 << 40)
			wrote := c.above >= int(ownRelease)
			passes(60, true)
			for n := 0; n < 60 && wrote && !w.trimmed(copyOfC); n++ {
				w.pass(copyOfC)
				w.tick()
			}
			if w.trimmed(ofB) != wrote || w.trimmed(copyOfC) != wrote || cTrimmed {
				t.Errorf("with room at C: B's stream %v, its copy %v, want %v; C's stream %v, want false", w.trimmed(ofB), w.trimmed(copyOfC), wrote, cTrimmed)
			}
			freeB.Store(1 << 40)
			w.finish(ofB)
			w.finish(copyOfC)
			passes(200, false)
			if !cTrimmed {
				t.Errorf("C never trimmed with room: %+v", pc)
			}
			if w.svc[roleB].trimsStopped() || w.svc[roleC].trimsStopped() {
				t.Error("a stream is closed")
			}
		})
	}
}

// One low node at the lowest limit, that of its own release, which lacks the last frames of A and
// C: it trims each kind of stream, its copy too, as long as the two others have room.
func TestLookOneLowNodeAtItsLowestLimit(t *testing.T) {
	for kind := range trimKinds {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			t.Parallel()
			w := newTrimWorld(t, 7240+uint64(kind))
			free, room := w.lowNode(roleB)
			free.Store(room.slot + uint64(ownRelease)*smallFile)
			w.write(roleA, 3)
			w.write(roleC, 3)
			for range 20 {
				w.tick()
			}
			s := w.kind(kind)
			if st := w.svc[roleB].current().receiver.Status(w.own(roleC).Stream()); st.Through >= w.own(roleC).Next()-1 {
				t.Fatalf("B has all of C: %+v", st)
			}
			var p gcPass
			for n := 0; n < 200 && !w.trimmed(s); n++ {
				p = w.pass(s)
				w.tick()
			}
			if !w.trimmed(s) {
				t.Errorf("err %v, blocked %v", p.err, p.blocked)
			}
			free.Store(room.slot + uint64(ownRelease)*smallFile - 1)
			if w.svc[roleB].trimsStopped() {
				t.Error("B's stream is closed")
			}
		})
	}
}

// The limits in plain numbers. TestReviewAReleaseAsksForRoom takes its limit from the constant of
// write_floor.go since T3, so a release that asks for one file again passes it.
func TestLookTheLimitsInNumbers(t *testing.T) {
	var free uint64
	d := newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free}, nil }, simLimits)
	const file = 2048 + 128<<10
	slot := uint64(8 * (2*64<<10 + segment.SlotFrameOverhead + 128<<10))
	if d.slot != slot || d.kept() != 2*slot || d.floor() != 4*slot || smallFile != file {
		t.Fatalf("slot %d, kept %d, floor %d, a small file %d", d.slot, d.kept(), d.floor(), smallFile)
	}
	for files, spares := range map[uint64]func() bool{
		3:  func() bool { return d.sparesTrim(t.Context(), ownRelease) },
		4:  func() bool { return d.sparesCheckpoint(t.Context(), true) },
		5:  func() bool { return d.sparesCopy(t.Context(), 2048, 2) },
		10: func() bool { return d.sparesCopy(t.Context(), 2048, 1) }, // 6 until task 8l5: four more stay for two low nodes
	} {
		free = slot + files*file - 1
		low := spares()
		free++
		if low || !spares() {
			t.Errorf("%d files: %v one byte below, %v at the limit", files, low, spares())
		}
	}
	free = 2*slot + file - 1
	if d.sparesCopy(t.Context(), 2048, 0) || d.sparesCheckpoint(t.Context(), false) || d.sparesCopy(t.Context(), 2049, 1) || d.sparesCopy(t.Context(), 2049, 2) {
		t.Error("something that no trim waits for goes below what is kept")
	}
}

// B is low, lacks the last frames of C, and is restarted with a power loss, still low. What it
// knew of A's older checkpoints was in memory. It must not trim its copy by anything but what A
// and C say to this lifetime: either it waits, or A's checkpoint within the copy is there again.
func TestLookALowNodeAfterItsRestart(t *testing.T) {
	w := newTrimWorld(t, 7250)
	free, room := w.lowNode(roleB)
	free.Store(room.kept())
	w.write(roleC, 3)
	for range 20 {
		w.tick()
	}
	s, a := w.kind(kindCopy), w.w.nodes[roleA].launch
	end := w.svc[roleB].current().receiver.Status(s).Through
	if end >= w.own(roleC).Next()-1 || w.svc[roleB].transport.table.within(a, s, end) == nil {
		t.Fatalf("B has C's to %d", end)
	}
	before := w.svc[roleB].transport.table
	w.relaunch(true)
	w.svc[roleB].roles.room = room
	table := w.svc[roleB].transport.table
	if table == before || len(table.older) != 0 {
		t.Fatal("the table outlived the restart")
	}
	var p gcPass
	for n := 0; n < 100 && !w.trimmed(s); n++ {
		now := w.svc[roleB].current().receiver.Status(s).Through
		stood := table.within(a, s, now)
		p = w.pass(s)
		if p.trim.Changed && stood == nil {
			t.Fatalf("trimmed without a checkpoint of A within the copy, which ends at %d", now)
		}
		w.tick()
	}
	now := w.svc[roleB].current().receiver.Status(s).Through
	t.Logf("after the restart: B has C's to %d of %d (before: %d), trimmed %v, err %v, blocked %v; A's newest ends at %d", now, w.own(roleC).Next()-1, end, w.trimmed(s), p.err, p.blocked,
		durableOf(t, table.checkpoint(a, s)))
	free.Store(1 << 40)
	w.finish(s)
}
