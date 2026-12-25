package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/retention"
)

// Tests of the pin of B's copy of A's stream (part 9 of the transactions, item 4).

// pinnedFrom is the one pin of node on A's own stream; held is false if there is none.
func (r *runWorld) pinnedFrom(node int) (from uint64, id string, held bool) {
	r.t.Helper()
	a := r.nodes[roleA]
	pins, err := r.nodes[node].r.partnerPins(r.t.Context(), r.streamOfA(), 0)
	if err != nil {
		r.t.Fatal(err)
	}
	if len(pins) > 1 {
		r.t.Fatalf("%d pins on one stream: %+v", len(pins), pins)
	}
	if len(pins) == 0 {
		return 0, "", false
	}
	if pins[0].Category != retention.CategoryRecovery || pins[0].Stream.Origin != a.launch.Node {
		r.t.Fatalf("the pin is %+v", pins[0])
	}
	return pins[0].From, pins[0].ID, true
}

// streamOfA is A's own stream under the world's authority.
func (r *runWorld) streamOfA() record.OriginStream {
	a := r.nodes[roleA]
	return originStream(r.authority, a.launch.Node, a.r.roles.cfg.Journal)
}

// slotOf is what B's ordinary role holds of the own write w: its lowest frame, which is
// the grant, and its highest, the result.
func (r *runWorld) slotOf(w ownAsk) (first, last uint64) {
	r.t.Helper()
	for _, h := range r.partner().Writes().Retained() {
		if h.Grant != *w.status().Grant {
			continue
		}
		first = h.Grant.Sequence
		for _, raw := range [][]byte{h.Fragment, h.Choice, h.Result} {
			ref, err := record.NormalReference(raw)
			if err != nil {
				r.t.Fatal(err)
			}
			first, last = min(first, ref.Sequence), max(last, ref.Sequence)
		}
	}
	if first == 0 || last == 0 {
		r.t.Fatal("B's role does not hold the write with its result")
	}
	return first, last
}

// B pins its copy of A's stream from the first frame of the oldest own slot of A that it
// released, which is the slot's grant (before the pin's ends were built: its fragment), and from nowhere before it released one: what its ordinary role holds is in its
// RAM and in its seal. A later release does not move the pin up, a seal does not lift it,
// and only B has it, and only on A's stream.
func TestBPinsItsCopyOfAsStreamFromTheOldestReleasedSlot(t *testing.T) {
	r := newRunWorldWith(t, 181, func(role int, c *RoleConfig) {
		if role == roleB {
			c.holds = func(context.Context, []record.NormalRef) error { return nil }
		}
	})
	r.ready()
	first := r.asks("first")
	if err := r.published(first, "first"); err != nil {
		t.Fatal(err)
	}
	if from, id, held := r.pinnedFrom(roleB); held {
		t.Fatalf("before a release B pins from %d (%s)", from, id)
	}
	grant, _ := r.slotOf(first)
	b := r.nodes[roleB].r
	release := func() {
		if mine, err := b.releaseOwn(); !mine || err != nil {
			t.Fatalf("B's release: %v, %v", mine, err)
		}
	}
	release()
	pinned := func(when string) {
		t.Helper()
		from, id, held := r.pinnedFrom(roleB)
		if !held || from != grant || !strings.Contains(id, "own writes of A") {
			t.Fatalf("%s B pins %v from %d (%s); the grant of the first released slot is frame %d", when, held, from, id, grant)
		}
	}
	pinned("behind the release")
	if err := r.published(r.asks("second"), "second"); err != nil {
		t.Fatal(err)
	}
	release()
	pinned("behind the second release")
	if _, err := b.roles.partners.Seal(b.hash); err != nil {
		t.Fatal(err)
	}
	pinned("behind the seal")
	onlyBPinsAsStream(t, r)
}

// onlyBPinsAsStream: A and C pin nothing of A's stream, B pins nothing of C's, and a copy of
// a stream of another authority than the installed one is kept whole.
func onlyBPinsAsStream(t *testing.T, r *runWorld) {
	t.Helper()
	b := r.nodes[roleB].r
	for _, node := range []int{roleA, roleC} {
		if from, id, held := r.pinnedFrom(node); held {
			t.Fatalf("node %d pins A's stream from %d (%s)", node, from, id)
		}
	}
	c := r.nodes[roleC]
	if pins, err := b.partnerPins(t.Context(), originStream(r.authority, c.launch.Node, c.r.roles.cfg.Journal), 0); err != nil || len(pins) != 0 {
		t.Fatalf("B pins its copy of C's stream: %+v, %v", pins, err)
	}
	other := r.streamOfA()
	other.Epoch++
	if pins, err := b.partnerPins(t.Context(), other, 7); err != nil || len(pins) != 1 || pins[0].From != 0 || !strings.Contains(pins[0].ID, "another authority") {
		t.Fatalf("a copy of a stream of another authority: %+v, %v", pins, err)
	}
}

// The trim of B's copy of A's stream takes the pin. A B with runs that has no roles under
// the installed authority does not know what was released: it trims nothing of that copy,
// and the pass says why. Without runs, as every daemon is, the same copy is trimmed.
func TestTheTrimOfBsCopyOfAsStreamTakesThePin(t *testing.T) {
	for _, runs := range []bool{true, false} {
		w := newTrimWorld(t, 360)
		s := w.own(roleA).Stream()
		if !runs {
			w.finish(s)
			continue
		}
		b := w.w.nodes[roleB].r
		named := false
		for range 12 {
			b.roles.cfg.runs = &runsConfig{} // only for the pass: A's frames go the old way
			p := w.pass(s)
			b.roles.cfg.runs = nil
			for _, reason := range p.blocked {
				named = named || reason.Stream == s && strings.Contains(reason.ID, "own writes of A")
			}
			w.tick()
		}
		if w.trimmed(s) || !named {
			t.Fatalf("B with runs and without roles: trimmed %v, the pin named %v", w.trimmed(s), named)
		}
	}
}

// coveredAt makes node's disk say that the current checkpoint of the closure covers these
// streams through these frames (runsConfig.cuts), and returns how to change that.
func (r *runWorld) coveredAt(node int) (set func(...record.SourceCut)) {
	var mu sync.Mutex
	var cuts []record.SourceCut
	r.nodes[node].r.roles.cfg.runs.cuts = func(context.Context) ([]record.SourceCut, error) {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(cuts), nil
	}
	return func(now ...record.SourceCut) {
		mu.Lock()
		defer mu.Unlock()
		cuts = now
	}
}

// The first end of the pin: a checkpoint of A's closure on B's own disk that covers a
// released slot whole frees it. The pin then begins at the oldest slot that the checkpoint
// does not cover whole, also if it cuts into that slot, and there is none once it covers
// all. A disk that cannot say what it covers frees nothing: the look fails.
func TestACheckpointOfAsClosureOnBsDiskEndsThePin(t *testing.T) {
	r := newRunWorldWith(t, 182, func(role int, c *RoleConfig) {
		if role == roleB {
			c.holds = func(context.Context, []record.NormalRef) error { return nil }
		}
	})
	r.ready()
	covered := r.coveredAt(roleB)
	var first, last [2]uint64
	for i, name := range []string{"first", "second"} {
		w := r.asks(name)
		if err := r.published(w, name); err != nil {
			t.Fatal(err)
		}
		first[i], last[i] = r.slotOf(w)
	}
	b := r.nodes[roleB].r
	if mine, err := b.releaseOwn(); !mine || err != nil {
		t.Fatalf("B's release: %v, %v", mine, err)
	}
	s := r.streamOfA()
	for _, c := range []struct {
		through uint64
		from    uint64 // 0: no pin
	}{
		{0, first[0]}, {last[0] - 1, first[0]}, {last[0], first[1]}, {first[1], first[1]}, {last[1] - 1, first[1]}, {last[1], 0},
	} {
		covered(record.SourceCut{Stream: s, Anchor: 1, Through: c.through})
		from, id, held := r.pinnedFrom(roleB)
		if held != (c.from != 0) || from != c.from {
			t.Fatalf("the checkpoint on B's disk covers frame %d: B pins %v from %d (%s), want from %d", c.through, held, from, id, c.from)
		}
		if held && !strings.Contains(id, "checkpoint of A's closure") {
			t.Fatalf("the pin does not name the end that it waits for: %s", id)
		}
	}
	covered(record.SourceCut{Stream: r.streamOfA(), Anchor: 1})
	b.roles.cfg.runs.cuts = func(context.Context) ([]record.SourceCut, error) { return nil, errInjected }
	if pins, err := b.partnerPins(t.Context(), s, 0); !errors.Is(err, errInjected) || len(pins) != 0 {
		t.Fatalf("a disk that cannot say what it covers: %+v, %v", pins, err)
	}
}

// A launch of B that does not know what was released keeps the whole copy, up to the
// frame at which the copy ended when it first looked: a checkpoint of A's closure on its
// disk that covers that frame frees the copy for good, also when the copy has grown
// since. The same holds for a copy of a stream of an earlier authority, and that one is
// free too once the disk has a checkpoint in which the installed authority, its
// successor, has frames of its own: the successor serves.
func TestThePinOfALaunchThatDoesNotKnowEndsAtTheCopysEnd(t *testing.T) {
	w := newTrimWorld(t, 361)
	b := w.w.nodes[roleB].r
	var cuts []record.SourceCut
	b.roles.cfg.runs = &runsConfig{cuts: func(context.Context) ([]record.SourceCut, error) { return cuts, nil }}
	defer func() { b.roles.cfg.runs = nil }()
	s := w.own(roleA).Stream()
	earlier := s
	earlier.Epoch--
	pinned := func(stream record.OriginStream, last uint64) bool {
		t.Helper()
		pins, err := b.partnerPins(t.Context(), stream, last)
		if err != nil || len(pins) > 1 || len(pins) == 1 && pins[0].From != 0 {
			t.Fatalf("%+v, %v", pins, err)
		}
		return len(pins) == 1
	}
	for _, stream := range []record.OriginStream{s, earlier} {
		cuts = nil
		if !pinned(stream, 10) {
			t.Fatal("no pin on a copy that ends at frame 10")
		}
		cuts = []record.SourceCut{{Stream: stream, Anchor: 1, Through: 9}}
		if !pinned(stream, 20) {
			t.Fatal("a checkpoint through frame 9 freed a copy that ended at frame 10")
		}
		cuts[0].Through = 10
		if pinned(stream, 20) {
			t.Fatal("a checkpoint through frame 10 does not free the copy that ended at frame 10 when B first looked")
		}
	}
	other := earlier
	other.Journal = id(211)
	cuts = nil
	if !pinned(other, 5) {
		t.Fatal("no pin on a copy of an earlier authority")
	}
	cuts = []record.SourceCut{{Stream: w.own(roleC).Stream(), Anchor: 1}}
	if !pinned(other, 5) {
		t.Fatal("a checkpoint that has no frame of the installed authority freed the copy of an earlier one")
	}
	cuts[0].Through = 1
	if pinned(other, 5) {
		t.Fatal("the successor serves, and the copy of the earlier authority is still pinned")
	}
}

// The bound of the pin. With the pinned bytes at Limits.PartnerPin B's receiver takes no
// further frame of A's stream: A's new frames stay owed and nothing of the copy goes. The
// status says PIN_FULL with the authority, the pin's first frame, the bytes and the limit.
// Below the limit the status names the pin too, and with room the frames arrive.
func TestAFullPinTakesNoFurtherFrameOfAsStream(t *testing.T) {
	w := newTrimWorld(t, 362)
	b, svc := w.w.nodes[roleB].r, w.svc[roleB]
	s := w.own(roleA).Stream()
	if b.PartnerPin() != nil {
		t.Fatal("a pin without runs")
	}
	b.roles.cfg.runs = &runsConfig{partnerPin: 1}
	defer func() { b.roles.cfg.runs = nil }()
	svc.step(t.Context())
	pin := b.PartnerPin()
	if pin == nil || !pin.Full || pin.Stream != s || pin.From != 0 || pin.Limit != 1 || pin.Bytes < 1 || pin.Authority != b.hash {
		t.Fatalf("the pin of a B that does not know, with a limit of one byte: %+v", pin)
	}
	for _, part := range []string{"PIN_FULL", "does not know what was released", "checkpoint of A's closure", fmt.Sprintf("%d of %d bytes", pin.Bytes, pin.Limit)} {
		if !strings.Contains(pin.String(), part) {
			t.Fatalf("the status lacks %q: %s", part, pin)
		}
	}
	if !w.reported(roleB, "PIN_FULL") {
		t.Fatal("the catch-up did not report the full pin")
	}
	if svc.roomAgain(t.Context(), svc.current(), s) {
		t.Fatal("at a full pin the copy says that it has room again, so A would be asked to send in vain at each step")
	}
	had := svc.current().receiver.Status(s).Through
	w.write(roleA, 3)
	for range 20 {
		w.tick()
	}
	if now := svc.current().receiver.Status(s).Through; now != had {
		t.Fatalf("at a full pin B's copy of A's stream went from frame %d to %d", had, now)
	}
	if w.trimmed(s) {
		t.Fatal("at a full pin B's copy was trimmed")
	}
	b.roles.cfg.runs.partnerPin = 0 // the default, 64 MiB
	w.until("A's frames arrive with room in the pin", func() bool {
		svc.step(t.Context())
		return svc.current().receiver.Status(s).Through >= had+3
	})
	pin = b.PartnerPin()
	if pin == nil || pin.Full || pin.Limit != partnerPinDefault || strings.Contains(pin.String(), "PIN_FULL") || !strings.Contains(pin.String(), "does not know what was released") {
		t.Fatalf("below the limit the status is %v", pin)
	}
}

// At a full pin B releases nothing more: its ordinary role keeps the slot, and the release
// says PIN_FULL. With room it releases.
func TestAtAFullPinBReleasesNothing(t *testing.T) {
	r := newRunWorldWith(t, 183, func(role int, c *RoleConfig) {
		if role == roleB {
			c.holds = func(context.Context, []record.NormalRef) error { return nil }
		}
	})
	r.ready()
	if err := r.published(r.asks("own"), "own"); err != nil {
		t.Fatal(err)
	}
	b := r.nodes[roleB].r
	b.pinned.Store(&PartnerPin{Authority: b.hash, Stream: r.streamOfA(), Why: pinUnknown, Bytes: 2, Limit: 1, Full: true})
	if mine, err := b.releaseOwn(); !mine || err == nil || !strings.Contains(err.Error(), "PIN_FULL") || !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("B's release at a full pin: %v, %v", mine, err)
	}
	if n := len(r.partner().Writes().Retained()); n != 1 {
		t.Fatalf("at a full pin B's role holds %d slots", n)
	}
	b.pinned.Store(nil)
	if mine, err := b.releaseOwn(); !mine || err != nil || len(r.partner().Writes().Retained()) != 0 {
		t.Fatalf("B's release with room: %v, %v", mine, err)
	}
}

// A pin below its bound is full too for a frame that does not fit: the receiver refuses
// that frame, the next look says PIN_FULL, and a frame that fits ends it.
func TestAPinIsFullForAFrameThatDoesNotFit(t *testing.T) {
	w := newTrimWorld(t, 363)
	b, svc := w.w.nodes[roleB].r, w.svc[roleB]
	s := w.own(roleA).Stream()
	b.roles.cfg.runs = &runsConfig{}
	defer func() { b.roles.cfg.runs = nil }()
	ev, err := svc.current().receiver.CopyEvidence(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.notePin(t.Context(), s, ev.Source); err != nil || b.PartnerPin() == nil {
		t.Fatalf("the pin of a B that does not know: %v, %v", b.PartnerPin(), err)
	}
	b.roles.cfg.runs.partnerPin = b.PartnerPin().Bytes + 1
	look := func() *PartnerPin {
		t.Helper()
		if err := b.notePin(t.Context(), s, ev.Source); (err != nil) != b.PartnerPin().Full || err != nil && !errors.Is(err, fsapi.NoSpace) {
			t.Fatalf("the look says %v for the pin %v", err, b.PartnerPin())
		}
		return b.PartnerPin()
	}
	if p := look(); p.Full {
		t.Fatalf("one byte below its bound the pin is full: %v", p)
	}
	if b.pinFull(w.own(roleC).Stream(), ev.Source, 2) {
		t.Fatal("the pin refused a frame of another stream")
	}
	if !b.pinFull(s, ev.Source, 2) {
		t.Fatal("a frame of two bytes was taken with one byte of room")
	}
	if p := look(); !p.Full {
		t.Fatalf("a frame was refused, and the pin is not full: %v", p)
	}
	if b.pinFull(s, ev.Source, 1) {
		t.Fatal("a frame of one byte was refused with one byte of room")
	}
	if p := look(); p.Full {
		t.Fatalf("the last frame was taken, and the pin is full: %v", p)
	}
}

// P5 of the review of slice 3c: another launch of B's node that takes the old authority
// again does not know what the launch before released, so it keeps the whole copy of A's
// stream, as part 9, item 4 says. Before, it pinned nothing: the pin asked for B's launch
// and not for B's node. Such a launch has no role under that authority (authz.Permitted),
// so its catch-up begins no round and it runs no trim; the pin is there for the day that
// changes.
func TestAnotherLaunchOfBKeepsTheWholeCopyOfAsStream(t *testing.T) {
	w := newReleasedWorld(t, 242)
	first := w.authority
	if s := w.asks("own").status(); !effect(s) {
		t.Fatalf("the own write: %+v", s)
	}
	if held, receipts := w.release(); held != 0 || receipts != 1 {
		t.Fatalf("B holds %d slots and has %d receipts", held, receipts)
	}
	a := w.nodes[roleA]
	stream := originStream(first, a.launch.Node, a.r.roles.cfg.Journal)
	w.cut(true)
	b := w.nodes[roleB].r
	if b.local == first.OwnerPartner || b.local.Node != first.OwnerPartner.Node {
		t.Fatalf("B came back as %+v, not as another launch of its node", b.local)
	}
	if err := b.Install(first); err != nil {
		t.Skipf("another launch of B does not take the old authority any more: %v", err)
	}
	pins, err := b.partnerPins(t.Context(), stream, 1<<20)
	if err != nil || len(pins) != 1 || pins[0].From != 0 || !strings.Contains(pins[0].ID, "does not know what was released") {
		t.Fatalf("another launch of B under the old authority pins %+v, %v; want the whole copy", pins, err)
	}
	if !b.pinsCopy(stream) {
		t.Fatal("the bound of the pin does not count the copy of another launch of B")
	}
	if mine, err := b.releaseOwn(); mine || err != nil {
		t.Fatalf("another launch of B releases: %v, %v", mine, err)
	}
	if roles := b.auth.Permitted(b.local); roles != 0 {
		t.Fatalf("another launch of B has the roles %v under the old authority: its catch-up would begin a round, and trim", roles)
	}
	c := w.nodes[roleC].r
	if pins, err := c.partnerPins(t.Context(), stream, 1<<20); err != nil || len(pins) != 0 {
		t.Fatalf("C pins A's stream under the authority of the write: %+v, %v", pins, err)
	}
}

// What a full pin ends in, read by the reviewer of slice 3c and shown here. At a full pin B
// releases nothing, so its ordinary role fills: it has room for so many own writes of A.
// The next one B refuses by name behind A's grant; that ends the session, A's slot stays
// open and holds A's Machine, and the write behind it gets no grant either: every writer
// waits, none is answered and nothing is shown that was not answered.
//
// What the operator sees: B's status says PIN_FULL with the bytes and the bound, B's
// release says PIN_FULL too, and B's carrier names the room of its role. A's status names
// the wait for its partner (PartnerWait): which slot, since when, which node. It is no
// wait that only a restart ends (RestartWait is nil). With room in the pin B lets every
// slot go.
//
// Not shown: that the two writes are then answered. This world has no client path, so
// A's origin, whose session ended with operations in doubt, does not return; and in the
// worlds with the client path A's view is full before B's role is.
func TestAtAFullPinTheRoleFillsAndEveryWriterBehindWaits(t *testing.T) {
	r, disk := ownReleaseWorld(t, 184)
	disk.set(true)
	b := r.nodes[roleB].r
	room := int(b.roles.memoryLimits().Global.Operations / 3)
	b.pinned.Store(&PartnerPin{Authority: b.hash, Stream: r.streamOfA(), Why: pinUnknown, Bytes: 2, Limit: 1, Full: true})
	for i := range room {
		name := fmt.Sprintf("own%d", i)
		if err := r.published(r.asks(name), name); err != nil {
			t.Fatalf("write %d of %d that B's role has room for: %v", i, room, err)
		}
		if mine, err := b.releaseOwn(); !mine || !errors.Is(err, fsapi.NoSpace) {
			t.Fatalf("B's release at a full pin: %v, %v", mine, err)
		}
	}
	if err := r.closure().checkHolder(time.Now, time.Hour); err != nil || r.nodes[roleA].r.PartnerWait() != nil {
		t.Fatalf("with no slot open A names a wait for B: %v (the look: %v)", r.nodes[roleA].r.PartnerWait(), err)
	}
	first, second := r.asks("first"), r.asks("second")
	for name, w := range map[string]ownAsk{"first": first, "second": second} {
		if s := w.status(); s.State == origin.Replied || r.shows(name) {
			t.Fatalf("with B's role full the write %s is %+v, shown %v", name, s, r.shows(name))
		}
	}
	if first.status().Grant == nil || second.status().Grant != nil {
		t.Fatalf("the first write has a grant: %v; the one behind the open slot has one: %v", first.status().Grant != nil, second.status().Grant != nil)
	}
	if _, open := r.closure().machine.Holder(); !open {
		t.Fatal("A's slot is not open")
	}
	fullPinSeen(t, r, room)
	b.pinned.Store(nil)
	if mine, err := b.releaseOwn(); !mine || err != nil || len(r.partner().Writes().Retained()) != 0 {
		t.Fatalf("B's release with room in the pin: %v, %v; its role holds %d slots", mine, err, len(r.partner().Writes().Retained()))
	}
}

// fullPinSeen is what the operator sees once B's role is full at a full pin.
func fullPinSeen(t *testing.T, r *runWorld, room int) {
	t.Helper()
	b := r.nodes[roleB].r
	if refusal := r.net.carriers[roleB].LastError(); !errors.Is(refusal, memory.ErrCapacity) {
		t.Fatalf("B's carrier says: %v", refusal)
	}
	if p := b.PartnerPin(); p == nil || !strings.Contains(p.String(), "PIN_FULL") || !strings.Contains(p.String(), "2 of 1 bytes") {
		t.Fatalf("B's status says: %v", p)
	}
	if mine, err := b.releaseOwn(); !mine || err == nil || !strings.Contains(err.Error(), "PIN_FULL") {
		t.Fatalf("B's release says: %v, %v", mine, err)
	}
	if held := len(r.partner().Writes().Retained()); held != room {
		t.Fatalf("B's role holds %d slots, and has room for %d", held, room)
	}
	aNamesItsPartner(t, r)
}

// aNamesItsPartner: with an own slot open that B does not accept, A's status names the wait
// for its partner, and no wait that only a restart ends.
func aNamesItsPartner(t *testing.T, r *runWorld) {
	t.Helper()
	a := r.nodes[roleA].r
	if err := a.RestartWait(); err != nil {
		t.Fatalf("A names a wait that only a restart ends: %v", err)
	}
	// A's status names the wait once two looks at the holder, the holder's wait apart, saw
	// the slot open: which slot, since when, and which partner it waits for.
	at := time.Unix(1700000000, 0).UTC()
	look := func(now time.Time) error {
		t.Helper()
		if err := r.closure().checkHolder(func() time.Time { return now }, time.Hour); err != nil {
			t.Fatal(err)
		}
		return a.PartnerWait()
	}
	if wait := look(at); wait != nil {
		t.Fatalf("at the first look A names a wait: %v", wait)
	}
	if wait := look(at.Add(slotHolderWait - time.Nanosecond)); wait != nil {
		t.Fatalf("before the holder's wait is over A names a wait: %v", wait)
	}
	h, _ := r.closure().machine.Holder()
	wait := look(at.Add(time.Minute))
	if wait == nil || !errors.Is(wait, fsapi.Unavailable) {
		t.Fatalf("A's status names no wait for B: %v", wait)
	}
	for _, part := range []string{"WAITING(owner-partner)", fmt.Sprintf("slot %d", h.Slot.Serial), "node " + r.nodes[roleB].launch.Node.String(), at.Format(time.RFC3339), "PIN_FULL"} {
		if !strings.Contains(wait.Error(), part) {
			t.Fatalf("A's wait lacks %q: %v", part, wait)
		}
	}
	for _, other := range []int{roleB, roleC} {
		if err := r.nodes[other].r.PartnerWait(); err != nil {
			t.Fatalf("node %d names a wait for B: %v", other, err)
		}
	}
}
