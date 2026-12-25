package normalnode

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The marks of the write floor, to the byte. A new write needs twice what is kept, each further
// grant that may come one slot more, and what can wait leaves what is kept.
func TestDiskRoom(t *testing.T) {
	var space vfs.Space
	var broken error
	d := newDiskRoom(func(context.Context) (vfs.Space, error) { return space, broken }, simLimits)
	const slot = 8 * (128<<10 + 4<<10 + 128<<10)
	if d.slot != slot || d.kept() != 2*slot || d.floor() != 4*slot {
		t.Fatalf("a slot of %d, %d kept, a floor of %d", d.slot, d.kept(), d.floor())
	}
	// A's checkpoints stop far above it: half of their smallest limit is more.
	if limit := archiveLimit(vfs.Space{}, checkpointBytes(simLimits)); d.floor() > limit/2 {
		t.Errorf("a floor of %d, and checkpoints stop at %d", d.floor(), limit)
	}
	for _, c := range []struct {
		n    int
		free uint64
		want error
	}{{1, 4 * slot, nil}, {1, 4*slot - 1, fsapi.NoSpace}, {3, 6 * slot, nil}, {3, 6*slot - 1, fsapi.NoSpace}} {
		space.Free = c.free
		if err := d.begin(t.Context(), c.n); !errors.Is(err, c.want) || errors.Is(err, ErrWriteFloor) != (c.want != nil) {
			t.Errorf("%d grants with %d bytes free: %v", c.n, c.free, err)
		}
	}
	for free, want := range map[uint64]bool{2*slot + 5 + floorFrameDisk: true, 2*slot + 4 + floorFrameDisk: false} {
		if space.Free = free; d.spares(t.Context(), 5) != want {
			t.Errorf("5 bytes that can wait with %d free: not %v", free, want)
		}
	}
	if space.Free = 3 * slot; d.sparesAgain(t.Context()) || !d.spares(t.Context(), 5) {
		t.Error("the creators send again without the room of a slot")
	}
	for free, want := range map[uint64]bool{slot + 4*(2048+128<<10): true, slot + 4*(2048+128<<10) - 1: false} {
		if space.Free = free; d.sparesCheckpoint(t.Context(), true) != want || d.sparesCheckpoint(t.Context(), false) {
			t.Errorf("a checkpoint that a trim waits for with %d free: not %v", free, want)
		}
	}
	space.Free, broken = 1<<40, errInjected
	if err := d.begin(t.Context(), 1); !errors.Is(err, fsapi.Unavailable) || errors.Is(err, fsapi.NoSpace) || d.spares(t.Context(), 1) || d.sparesCheckpoint(t.Context(), true) {
		t.Errorf("an unknown space: %v", err)
	}
	if none := newDiskRoom(nil, simLimits); none.begin(t.Context(), 9) != nil || !none.spares(t.Context(), 1<<30) || !none.sparesAgain(t.Context()) || !none.sparesCheckpoint(t.Context(), false) || none.floor() != 0 {
		t.Error("a node without the client path has a floor")
	}
}

type countingSource struct{ expected []int }

func (s *countingSource) Append(context.Context, []byte) (record.NormalRef, error) {
	return record.NormalRef{Kind: record.NormalFragmentKind}, nil
}

func (s *countingSource) ExpectGrants(n int) error {
	s.expected = append(s.expected, n)
	return nil
}

// The origin's stream asks the disk for each grant more, also after an earlier one was staged,
// and never when it gives room back.
func TestFencedSourceAsksForEachGrant(t *testing.T) {
	free, inner := uint64(1<<40), &countingSource{}
	f := &fencedSource{source: inner, room: newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free}, nil }, simLimits)}
	if err := errors.Join(f.ExpectGrants(1), f.ExpectGrants(2)); err != nil {
		t.Fatal(err)
	}
	free = 0
	if err := f.ExpectGrants(3); !errors.Is(err, segment.ErrNoRoom) || !errors.Is(err, fsapi.NoSpace) {
		t.Errorf("one more: %v", err)
	}
	if err := f.ExpectGrants(1); err != nil {
		t.Errorf("one less: %v", err)
	}
	if _, err := f.Append(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := f.ExpectGrants(1); !errors.Is(err, segment.ErrNoRoom) {
		t.Errorf("the next one after a fragment: %v", err)
	}
	if len(inner.expected) != 3 {
		t.Errorf("the stream heard %v", inner.expected)
	}
}

// Without room B neither stores a frame nor confirms one that it has, and its creator does not
// send again and again. With room both go on by themselves.
func TestCatchUpWaitsForRoom(t *testing.T) {
	c := newCatchUpWorld(t, 63)
	var free atomic.Uint64
	free.Store(1 << 40)
	b := c.svc[roleB]
	b.roles.room = newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free.Load()}, nil }, simLimits)
	c.openAll()
	c.write(roleC, 2)
	c.until("C's first frames at B", func() bool { return c.through(roleC, roleB) >= 2 })
	copied := func() receiver.Status { return b.current().receiver.Status(c.own(roleC).Stream()) }
	c.write(roleC, 3)
	c.await("frames that B has and did not confirm", func() bool { return copied().Through >= 5 })
	free.Store(b.roles.room.kept())
	end := c.own(roleB).Next()
	for range 20 {
		c.tick()
	}
	if now := c.own(roleB).Next(); now != end || !copied().Pending {
		t.Errorf("B's own stream went on from %d to %d, %+v", end, now, copied())
	}
	c.write(roleC, 3)
	c.until("the report", func() bool { return c.reported(roleB, "not taken") })
	said := func() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.reports[roleB]) }
	before := said()
	for range 100 {
		c.tick()
	}
	if now := said(); now > before || copied().Through >= 8 {
		t.Errorf("%d reports more without room, %+v", now-before, copied())
	}
	free.Store(1 << 40)
	c.until("the rest", func() bool { return c.through(roleC, roleB) >= 8 })
}

// C's disk has no more than what it keeps for granted writes while B trims a stream (review
// F2). The checkpoint that this waits for is written all the same, down to its own limit, else one
// such node ends the trims of all. A release that C does not have yet, and B's checkpoints in front
// of it, go down as far.
func TestTrimPassesANodeWithoutRoom(t *testing.T) {
	for name, c := range map[string]struct {
		has  bool
		free func(*diskRoom) uint64
		done bool
	}{
		"at what is kept":                       {true, (*diskRoom).kept, true},
		"at its own limit":                      {true, func(d *diskRoom) uint64 { return d.slot }, false},
		"without the release":                   {false, (*diskRoom).kept, true},
		"without the release, at its own limit": {false, func(d *diskRoom) uint64 { return d.slot }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTrimWorld(t, 340)
			var free atomic.Uint64
			free.Store(1 << 40)
			node := w.svc[roleC]
			node.roles.room = newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free.Load()}, nil }, simLimits)
			s := w.own(roleB)
			if !c.has {
				free.Store(c.free(node.roles.room))
			}
			if p := w.pass(s.Stream()); !errors.Is(p.err, retention.ErrNotDischarged) {
				t.Fatalf("%+v", p)
			}
			if c.has {
				w.await("the release at C", func() bool { return node.current().receiver.Status(s.Stream()).Through == s.Next()-1 })
				free.Store(c.free(node.roles.room))
			}
			for range 50 {
				w.tick()
				w.pass(s.Stream())
			}
			if w.trimmed(s.Stream()) != c.done {
				t.Errorf("trimmed: %v, C: %+v", !c.done, node.current().receiver.Status(s.Stream()))
			}
			free.Store(node.roles.room.kept()) // no room for ordinary frames is needed to go on
			w.finish(s.Stream())
		})
	}
}

// However many copied checkpoints come first, what follows them up to the unlink finds its room
// (review T3): the release behind them, its checkpoint, and then a release of this node with its
// intent and its anchor, which nobody asks for. The open slot loses nothing.
func TestTrimFramesLeaveRoomForWhatFollows(t *testing.T) {
	var free uint64
	d := newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free}, nil }, simLimits)
	const small = 2048
	stop := d.slot + uint64(copiedCheckpoint)*smallFile // 10 files since task 8l5, 6 before
	for _, start := range []uint64{d.kept(), stop, stop + 1, stop + smallFile - 1} {
		free = start
		took := 0
		for ; d.sparesCopy(t.Context(), small, receiver.CopiedCheckpoint); took++ {
			free -= smallFile
		}
		if took == 0 || d.sparesCopy(t.Context(), small, receiver.Ordinary) {
			t.Errorf("%d checkpoints from %d", took, start)
		}
		for i, spares := range []func() bool{
			func() bool { return d.sparesCopy(t.Context(), small, receiver.CopiedRelease) },
			func() bool { return d.sparesCheckpoint(t.Context(), true) },
			func() bool { return d.sparesTrim(t.Context(), ownRelease) },
		} {
			if !spares() {
				t.Errorf("from %d: step %d finds no room", start, i)
			}
			free -= smallFile
		}
		if free -= 2 * smallFile; free < d.slot {
			t.Errorf("from %d: the open slot lost %d bytes", start, d.slot-free)
		}
	}
	free = d.kept()
	if d.sparesCopy(t.Context(), small+1, receiver.CopiedRelease) || d.sparesCopy(t.Context(), small+1, receiver.CopiedCheckpoint) {
		t.Error("a large frame goes below what is kept")
	}
}

// What another node confirmed before, for a copy that lags (review T2): the newest one within the
// copy, however far that node is ahead, and never one beyond it. Few are kept, and none by a
// node that trims nothing.
func TestProgressTableKeepsOneWithinTheCopy(t *testing.T) {
	n := newCatchUpNet(t, 58)
	s, b, session := n.stream(roleC, "c"), n.w.nodes[roleB].launch, id(9)
	table := newProgressTable()
	take := func(through uint64) {
		t.Helper()
		ref, err := record.NormalReference(n.frame(s, roleC, through))
		if err != nil {
			t.Fatal(err)
		}
		if err := table.take(b, session, n.checkpointOf(roleB, 10+through, s, ref).Frame); err != nil {
			t.Fatal(err)
		}
	}
	within := func(end uint64) uint64 {
		t.Helper()
		frame := table.within(b, s, end)
		if frame == nil {
			return 0
		}
		return durableOf(t, frame)
	}
	take(1)
	take(2)
	if within(1) != 0 || within(2) != 2 {
		t.Error("an older one is kept without trims")
	}
	table.keepOlder()
	// The copy is always two frames behind, and is looked at only now and then.
	for through := uint64(3); through <= 40; through++ {
		take(through)
		end := through - 2
		if through%7 == 0 {
			table.reached(func(record.OriginStream) uint64 { return end })
		}
		if got := within(end); got > end || through > 14 && got+14 < end {
			t.Errorf("%d with a copy to %d", got, end)
		}
		if kept := len(table.older[b][s]); kept > olderKept {
			t.Fatalf("%d are kept", kept)
		}
	}
	// The copy stands still at 38, and the other node goes on.
	stands := within(38)
	for through := uint64(41); through <= 60; through++ {
		take(through)
		table.reached(func(record.OriginStream) uint64 { return 38 })
	}
	if got := within(38); stands == 0 || got != stands || within(60) != 60 {
		t.Errorf("%d, then %d", stands, got)
	}
	table.reached(func(record.OriginStream) uint64 { return 60 })
	if len(table.older[b]) != 0 {
		t.Error("older ones are kept for a copy that has all")
	}
	take(61)
	table.keep(func(record.Launch) bool { return false })
	if within(60) != 0 {
		t.Error("a forgotten launch is still known")
	}
}

// While frames come, the older checkpoints move on with the copy. So when B gets low it still has
// one of A near the end of its copy, and not only one from the beginning.
func TestOlderCheckpointsFollowTheCopy(t *testing.T) {
	w := newTrimWorld(t, 7140)
	b, a, s := w.svc[roleB], w.w.nodes[roleA].launch, w.own(roleC)
	copied := func() uint64 { return b.current().receiver.Status(s.Stream()).Through }
	const rounds = 8
	for range rounds {
		n := s.Next()
		w.write(roleC, 1)
		w.until("the frame at A and B", func() bool { return w.through(roleC, roleA) >= n && copied() >= n })
	}
	free, room := w.lowNode(roleB)
	free.Store(room.kept())
	end := copied()
	for range rounds {
		n := s.Next()
		w.write(roleC, 1)
		w.until("the frame at A", func() bool { return w.through(roleC, roleA) >= n })
	}
	if copied() != end {
		t.Fatalf("B took frames up to %d", copied())
	}
	frame := b.transport.table.within(a, s.Stream(), end)
	if frame == nil || durableOf(t, frame)+4 < end {
		t.Errorf("no checkpoint of A near %d", end)
	}
}
