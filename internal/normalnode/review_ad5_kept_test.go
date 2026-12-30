package normalnode

import (
	"errors"
	"io/fs"
	"runtime"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Attacks of the review of the look that goes on (docs/reviews/REVIEW-ad5-lost-a.md, "The look that goes on").

// K1. A disk that is set back under a daemon that runs loses the ends of its journals and copies at once, and the open sources do not
// hear of it. A look that begins anew finds it at the first frame that it reads, so D5 did. One that goes on reads
// nothing below the end that the source still names, so for an hour the plan and D5 say that all is there.
func TestReviewKeptK1AnOpenJournalThatLostItsEnd(t *testing.T) {
	w := newKeptWorld(t, 8)
	for len(w.frames[w.streams[0]]) < 7 {
		w.appends()
	}
	w.agrees(nil)
	s := w.streams[0]
	for n := uint64(len(w.frames[s])); n > uint64(len(w.frames[s])-2); n-- {
		w.unlink(s, segment.FrameName(n))
	}
	if d := w.looks(&planKept{}, 0); d.all() {
		t.Fatal("a look that begins anew does not find it, so this shows nothing")
	}
	if d := w.looks(&w.kept, 0); d.all() {
		t.Errorf("two frames of A's copy are gone from the disk, and the look that goes on says that all is there up to %d", d.streams[0].through)
	}
}

// K2. The margin rests on "one slot more than they know, or at the very most one for each of the 64 claims". A gives claims and
// memory up over its own disk alone, and no grant waits for a copy of A's stream. So what is under way is as much as the copies of
// that stream are behind. Here nobody ever gets one, and A goes on far beyond 64 slots.
func TestReviewKeptK2ACanBeFarAheadOfTheCopies(t *testing.T) {
	const slots = 300
	w := newRetireWorld(t, 41877, 16) // A alone has copies here
	file := w.file(roleC, "file")
	w.file(roleB, "of B")
	for i := 2; i < slots; i++ {
		if code := w.write(file); code != fsapi.OK {
			t.Fatal(i, code)
		}
		if i%8 == 7 {
			w.net.settle()
			w.copies.feedAll()
			if err := errors.Join(w.closureOfA().releasePublished(), w.p.pass(t.Context())); err != nil {
				t.Fatal(i, err)
			}
		}
	}
	w.net.settle()
	var a planStream
	sees := func(role int, stream record.OriginStream) (slot, work uint64) {
		d := planDisk{self: w.nodes[role].launch.Node}
		src, _, err := segment.LookAtOriginSource(t.Context(), w.disks[role], stream, segment.OriginLimits{})
		if err != nil {
			t.Fatal(err)
		}
		hash, err := record.NormalAuthorityHash(w.authority)
		if err != nil {
			t.Fatal(err)
		}
		d.streams = []planStream{{stream: stream, src: src}}
		d.readAll(t.Context(), hash)
		a = d.streams[0]
		return a.slot, a.work
	}
	slot, work := sees(roleA, originStream(w.authority, w.nodes[roleA].launch.Node, w.nodes[roleA].r.roles.cfg.Journal))
	if slot < slots {
		t.Fatalf("A is at slot %d", slot)
	}
	for _, role := range []int{roleB, roleC} {
		copies, err := receiver.LookAtCopies(t.Context(), w.disks[role], w.authority, w.nodes[role].launch.Node, segment.OriginLimits{}, &segment.OriginLooks{})
		if err != nil && !errors.Is(err, fs.ErrNotExist) || len(copies) > 0 {
			t.Fatal("somebody has a copy, which shows nothing", err, copies)
		}
	}
	t.Logf("A's stream alone: %d slots, %d frames, %d bytes of work, %d for each slot; %d slots fill record.ReportWorkUnderWay", slot, a.through, work, work/slot, record.ReportWorkUnderWay/(work/slot))
}

// The facts of a stream of the largest number of frames that an open source takes stay small, and to take the last ones is
// not slow. In the order in which looks read them: the newest first, in parts, while others come.
func TestReviewKeptMemoryAtTheLimits(t *testing.T) {
	const frames = 2 << 20 // eight times what one takeover takes
	k := &keptStream{span: keptSpan}
	ref := record.NormalRef{Kind: record.NormalGrantKind}
	began := time.Now()
	for end := uint64(frames); end > 0; end -= min(end, 100_000) {
		for n := end; n > end-min(end, 100_000); n-- {
			at := ref
			at.Sequence = n
			k.add(n, frameFacts{work: 1, slot: n, slotAt: n, workEnd: &at}, time.Unix(1000, 0))
		}
		k.settle()
	}
	took := time.Since(began)
	s := planStream{first: 1, end: frames, stands: true}
	k.tell(&s)
	if s.unread != 0 || s.work != frames || len(k.spans) != frames/keptSpan {
		t.Fatalf("%+v, %d spans", s, len(k.spans))
	}
	var with, without runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&with)
	runtime.KeepAlive(k)
	k = nil
	runtime.GC()
	runtime.ReadMemStats(&without)
	t.Logf("%d frames: %s, %d KiB are kept", frames, took, (int64(with.HeapAlloc)-int64(without.HeapAlloc))>>10)
}

// Two authorities in turn: a look about the one takes nothing from the other, and what a look about the first learned is not there for
// it again.
func TestReviewKeptTwoAuthoritiesInTurn(t *testing.T) {
	w := newKeptWorld(t, 12)
	for range 12 {
		w.appends()
	}
	first, second := w.hash, record.Hash{9} // the payloads name both
	differ := false
	for range 3 {
		for _, h := range []record.Hash{first, second} {
			w.hash = h
			fresh, went := plain(w.looks(&planKept{}, 0)), plain(w.looks(&w.kept, 0))
			if fresh.slot != went.slot || fresh.selected != went.selected || !went.all() {
				t.Fatalf("%x: slot %d, not %d", h[:2], went.slot, fresh.slot)
			}
			differ = differ || fresh.slot != plain(w.looks(&planKept{}, 0)).slot
		}
	}
	if differ {
		t.Fatal("a look anew is not stable")
	}
}

// What a look says of limits is a block only where it is one: a look that read a part says nothing smaller than that part and
// never "all", so no limit is passed by what it left out.
func TestReviewKeptAPartIsNeverAYes(t *testing.T) {
	for seed := range uint64(60) {
		w := newKeptWorld(t, 500+seed)
		for range 10 {
			w.appends()
		}
		whole, had := plain(w.looks(&planKept{}, 0)), planDisk{}
		for range 200 {
			d := w.looks(&w.kept, 1+w.r.IntN(6))
			if d.work > whole.work || d.slot > whole.slot || len(d.wrote) > len(whole.wrote) {
				t.Fatalf("a part has more than all: %+v", plain(d))
			}
			if d.work < had.work || d.slot < had.slot || len(d.wrote) < len(had.wrote) {
				t.Fatalf("a later look has less: %d of %d", d.work, had.work)
			}
			if had = d; !d.all() {
				if d.left() == 0 {
					t.Fatal("nothing is left, and not all is known")
				}
				continue
			}
			if d.work != whole.work || d.slot != whole.slot || len(d.wrote) != len(whole.wrote) || d.left() != 0 {
				t.Fatalf("it says all, with %d of %d", d.work, whole.work)
			}
			break
		}
		if !had.all() {
			t.Fatal("no look came to the end")
		}
	}
}
