package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Task 9d5, slice 6c5b, conditions 2 and 3 of Core-client-release.md: what this node says
// about its copies while its own stream does not open, and when it cannot tell how far one
// goes.

// lifetime opens the catch-up of a new daemon of A over w's disk, which writes the own
// stream journal, as CatchUp.begin does but without the loop.
func (w *releaseWorld) lifetime(journal byte) *CatchUp {
	w.t.Helper()
	a := w.nodes[roleA]
	c := &CatchUp{o: CatchUpOptions{storeWait: time.Millisecond, Report: func(string, record.UUID, error) {}}, repl: a.r, roles: a.r.roles.cfg,
		self: record.Launch{Node: a.launch.Node, Incarnation: id(journal)}, journals: NewSharedJournals(w.disk, trimLimits)}
	c.roles.Journal = id(journal)
	w.opens(c)
	return c
}

// opens gives c a new round.
func (w *releaseWorld) opens(c *CatchUp) {
	w.t.Helper()
	ctx := w.t.Context()
	_, _, generation, _ := c.repl.installedAt()
	r := &catchUpRound{generation: generation, volume: w.authority.Volumes[0], delivery: &asyncDelivery{}}
	var err error
	if r.own, err = c.journals.Journal(ctx, originStream(w.authority, c.self.Node, c.roles.Journal)); err != nil {
		w.t.Fatal(err)
	}
	r.earlier, r.unknown = c.journals.Earlier(ctx, w.authority, c.self.Node, c.roles.Journal)
	if err := c.openReceiver(ctx, w.authority, r); err != nil {
		w.t.Fatal(err)
	}
	c.round, w.rcv = r, r.receiver
	w.hosts[roleA].catchUp.Store(c)
}

// confirms writes the receiver checkpoints that are due into c's own stream.
func (w *releaseWorld) confirms(c *CatchUp) {
	w.t.Helper()
	if err := c.round.flush(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
}

// streamOfC is C's stream, and copyFile the file of its frame n in A's copy.
func (w *releaseWorld) streamOfC() record.OriginStream {
	return originStream(w.authority, w.nodes[roleC].launch.Node, w.nodes[roleC].r.roles.cfg.Journal)
}

func (w *releaseWorld) copyFile(n uint64) string {
	return fmt.Sprintf("replica-v3/%s/s%020d.hfsn", strings.TrimPrefix(segment.OriginDirectory(w.streamOfC()), "origin-v3/"), n)
}

// cutCopy leaves half of C's frame n in A's copy, durably.
func (w *releaseWorld) cutCopy(n uint64) {
	w.t.Helper()
	frame := w.journal(roleC)[n-1]
	f, err := w.disk.Simulator.Open(w.t.Context(), w.copyFile(n), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, err = f.WriteAt(w.t.Context(), frame[:len(frame)/2], 0)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

// drops takes the last frames of A's copy of C's stream away, from frame n on.
func (w *releaseWorld) drops(n, last uint64) {
	w.t.Helper()
	for ; last >= n; last-- {
		if err := w.disk.Simulator.Unlink(w.t.Context(), w.copyFile(last)); err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *releaseWorld) knows(what string, c *CatchUp, want uint64) {
	w.t.Helper()
	if got, err := c.CopyExtent(w.t.Context(), w.streamOfC()); err != nil || got != want {
		w.t.Fatalf("%s: the copy goes to %d, %v, want %d", what, got, err, want)
	}
}

func (w *releaseWorld) unknown(what string, c *CatchUp, reason string) {
	w.t.Helper()
	if got, err := c.CopyExtent(w.t.Context(), w.streamOfC()); !errors.Is(err, ErrCopyUnknown) || got != 0 || !strings.Contains(err.Error(), reason) {
		w.t.Fatalf("%s: the copy goes to %d, %v; want unknown, %q", what, got, err, reason)
	}
}

// releaseOwnTail releases the cut end of A's own stream on the existing way.
func (w *releaseWorld) releaseOwnTail(own record.OriginStream) {
	w.t.Helper()
	seen, err := segment.InspectOriginSource(w.t.Context(), w.disk, own, trimLimits)
	if err != nil || seen.Torn == nil {
		w.t.Fatal(seen, err)
	}
	if _, err = segment.ReleaseOriginTornTail(w.t.Context(), w.disk, own, segment.TornRelease{Limits: trimLimits, Sealed: *seen.Torn,
		Authorize: func(context.Context, record.TornTail) error { return nil }}); err != nil {
		w.t.Fatal(err)
	}
}

// One power loss cuts A's own stream, and in one case also its copy of C's. The copy has the
// whole of slot 1 in both. A releases nothing and lists no copy for its checkpoints until its
// own tail is released; then the copy is opened again, repaired, and the slots go.
func TestReleaseAsksForTheOwnTail(t *testing.T) {
	for i, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("the copy too %v", both), func(t *testing.T) {
			w := newReleaseWorld(t, 9900+uint64(i))
			w.writes(roleC, "one")
			w.writes(roleC, "two")
			w.net.settle()
			_, refs := w.framesOf(1)
			result := resultOf(t, refs)
			first := w.lifetime(101)
			if err := w.feed(roleC, &result); err != nil {
				t.Fatal(err)
			}
			w.confirms(first)
			own := first.round.own
			tear(t, w.disk.Simulator, own.Stream(), own.Next())
			if both {
				w.cutCopy(result.Sequence + 1)
			}
			before := diskFiles(t, w.disk.Simulator)
			cut := w.lifetime(102)
			w.releases("the own stream is cut", true, 1, 2)
			if err := cut.holds(t.Context(), refs); !errors.Is(err, errOwnUnknown) {
				t.Fatal(err)
			}
			if _, err := cut.inventory(); err == nil {
				t.Fatal("the checkpoint producer gets the copies")
			}
			w.unknown("the own stream is cut", cut, "own stream")
			for name, data := range before {
				if after := diskFiles(t, w.disk.Simulator); after[name] != data {
					t.Fatalf("%s changed", name)
				}
			}
			w.releaseOwnTail(own.Stream())
			w.unknown("the copies are not opened again yet", cut, "own stream")
			whole := w.lifetime(103)
			w.knows("after the own tail", whole, result.Sequence)
			w.releases("after the own tail", false, 2)
			w.feedAll()
			w.releases("C sent the rest again", false)
			w.onTwoDisks(1, 2)
		})
	}
}

// Each thing that keeps A from knowing how far a copy goes is "unknown", never a number and
// never "none".
func TestCopyExtentUnknown(t *testing.T) {
	for i, k := range []struct {
		name, reason string
		ruin         func(w *releaseWorld, c *CatchUp, last uint64) *CatchUp
	}{
		{"no round", "no catch-up round", func(_ *releaseWorld, c *CatchUp, _ uint64) *CatchUp { c.round = nil; return c }},
		{"a round of another install", "no catch-up round", func(_ *releaseWorld, c *CatchUp, _ uint64) *CatchUp { c.round.generation++; return c }},
		{"a node without copies", "keeps no copies", func(_ *releaseWorld, c *CatchUp, _ uint64) *CatchUp { c.round.receiver = nil; return c }},
		{"the own stream is cut", "own stream", func(w *releaseWorld, c *CatchUp, _ uint64) *CatchUp {
			tear(w.t, w.disk.Simulator, c.round.own.Stream(), c.round.own.Next())
			return w.lifetime(112)
		}},
		{"the copy does not open", "CRC32C", func(w *releaseWorld, _ *CatchUp, _ uint64) *CatchUp {
			damage(w.t, w.disk.Simulator, "replica-v3", nil)
			return w.lifetime(112)
		}},
		{"a sync that failed", errInjected.Error(), func(w *releaseWorld, c *CatchUp, _ uint64) *CatchUp {
			w.writes(roleC, "more")
			w.net.settle()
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
			return c
		}},
		{"a conflict", "conflict", func(w *releaseWorld, c *CatchUp, _ uint64) *CatchUp { w.ingestsAnother(); return c }},
		{"lost frames", "lost", func(w *releaseWorld, _ *CatchUp, last uint64) *CatchUp { w.drops(last, last); return w.lifetime(112) }},
		{"the whole copy is lost", "lost", func(w *releaseWorld, _ *CatchUp, last uint64) *CatchUp { w.drops(1, last); return w.lifetime(112) }},
		{"the disk of the copies is another one", "no copy of it is open", func(w *releaseWorld, _ *CatchUp, _ uint64) *CatchUp {
			return copiesFor(w.clientWorld).lifetime(112)
		}},
		{"it ends before a retired claim", "gave claims up", func(w *releaseWorld, c *CatchUp, last uint64) *CatchUp {
			ref := record.NormalRef{Stream: w.streamOfC(), Sequence: last + 1}
			c.repl.retired.through(1, map[record.NormalRef]bool{ref: true})
			return c
		}},
	} {
		t.Run(k.name, func(t *testing.T) {
			w := newReleaseWorld(t, 9920+uint64(i))
			w.writes(roleC, "one")
			w.net.settle()
			c := w.lifetime(111)
			w.feedAll()
			w.confirms(c)
			last := uint64(len(w.journal(roleC)))
			w.knows("the whole copy", c, last)
			w.unknown(k.name, k.ruin(w, c, last), k.reason)
		})
	}
}

// What is known: a copy with a gap goes up to the gap, and one that was opened for C's stream
// and never confirmed anything has nothing. A stream that this node never met, and its own,
// are unknown.
func TestCopyExtentKnown(t *testing.T) {
	w := newReleaseWorld(t, 9940)
	w.writes(roleC, "one")
	w.net.settle()
	c := w.lifetime(121)
	w.unknown("before C's first frame", c, "no copy")
	if _, err := w.rcv.Need(t.Context(), w.streamOfC()); err != nil {
		t.Fatal(err)
	}
	w.knows("an empty copy", c, 0)
	w.skips()
	w.knows("a gap", c, 1)
	other := w.streamOfC()
	other.Journal = id(122)
	for _, s := range []record.OriginStream{other, c.round.own.Stream()} {
		if n, err := c.CopyExtent(w.t.Context(), s); !errors.Is(err, ErrCopyUnknown) || n != 0 {
			t.Errorf("%s: %d, %v", s.Journal, n, err)
		}
	}
}

// The receiver ends a loss when the confirmed frame is back, not with a lower checkpoint nor
// in a later round. The answer stays unknown until a later lifetime finds that frame.
func TestCopyExtentStaysUnknownAfterALoss(t *testing.T) {
	w := newReleaseWorld(t, 9950)
	w.writes(roleC, "one")
	w.net.settle()
	c := w.lifetime(131)
	w.feedAll()
	w.confirms(c)
	frames := w.journal(roleC)
	last := uint64(len(frames))
	w.drops(last-1, last)
	stream := w.streamOfC()
	lost := func(what string, c *CatchUp) {
		t.Helper()
		if l := w.rcv.Lost(); len(l) != 1 || l[0].Confirmed != last {
			t.Fatalf("%s: the receiver has %+v", what, l)
		}
		w.unknown(what, c, "it lost frames that it had")
	}
	open := func(what string, c *CatchUp) {
		t.Helper()
		if l := w.rcv.Lost(); len(l) != 0 {
			t.Fatalf("%s: the receiver has %+v", what, l)
		}
		w.unknown(what, c, fmt.Sprintf("ended at %d when it was opened, and this node had confirmed %d", last-2, last))
	}
	c = w.lifetime(132)
	w.confirms(c)
	if st := w.rcv.Status(stream); st.State != receiver.StateLost || st.Through != last-2 || st.CheckpointThrough != last-2 {
		t.Fatalf("the receiver says %+v", st)
	}
	lost("a lower checkpoint", c)
	w.opens(c)
	lost("a later round", c)
	w.drops(last-2, last-2)
	w.opens(c)
	lost("a second, smaller loss", c)
	w.feedAll()
	w.opens(c)
	open("the frames are back, unproven", c)
	w.drops(last, last)
	c = w.lifetime(133)
	w.unknown("a later lifetime, one frame short", c, "lost")
	w.feedAll()
	w.knows("the lifetime that finds the confirmed frame", w.lifetime(134), last)
}

// The status of A names what A cannot judge: every copy through its own stream, and a copy
// that lost frames also once the receiver goes on.
func TestStatusNamesUnknownCopies(t *testing.T) {
	r := newRetireWorld(t, 9960, 3)
	w := r.copies
	w.writes(roleC, "one")
	w.net.settle()
	status := func(c *CatchUp, name fsapi.UUID, reason string) {
		t.Helper()
		lag, err := c.AdminReplicationLag(t.Context())
		if err != nil || lag.Retirement == nil {
			t.Fatal(lag, err)
		}
		if reason == "" {
			if lag.Retirement.State != "OK" {
				t.Fatalf("%+v", lag.Retirement)
			}
			return
		}
		if s := lag.Retirement; s.State != "WARNING(one-disk)" || !slices.ContainsFunc(s.Refused, func(l string) bool {
			return strings.Contains(l, name.String()) && strings.Contains(l, reason)
		}) {
			t.Fatalf("%+v; want %q", s, reason)
		}
	}
	self, origin := w.nodes[roleA].launch.Node, w.nodes[roleC].launch.Node
	c := w.lifetime(141)
	w.feedAll()
	w.confirms(c)
	status(c, self, "")
	last := uint64(len(w.journal(roleC)))
	w.drops(last, last)
	c = w.lifetime(142)
	if lag, err := c.AdminReplicationLag(t.Context()); err != nil || len(lag.Retirement.Refused) != 1 {
		t.Fatalf("a lost copy is not named once: %+v, %v", lag.Retirement, err)
	}
	w.confirms(c)
	status(c, origin, "it lost frames that it had")
	w.feedAll()
	status(c, origin, "had confirmed")
	tear(t, w.disk.Simulator, c.round.own.Stream(), c.round.own.Next())
	status(w.lifetime(143), self, "does not know all")
}
