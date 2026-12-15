package origin

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// ownerWorld turns w into the owner-origin case: O = A on A's own stream,
// M = B, with the sequencer's shared allocator over w.source.
func ownerWorld(t *testing.T) (*world, *sequencer.StreamAllocator) {
	t.Helper()
	w := newWorld(t)
	w.origin, w.launch, w.source = w.aStream, w.authority.Sequencer, &memorySource{}
	shared, err := sequencer.NewStreamAllocator(w.aStream, 1, w.source)
	if err != nil {
		t.Fatal(err)
	}
	w.o, err = New(w.ownerConfig(shared))
	if err != nil {
		t.Fatal(err)
	}
	return w, shared
}

func (w *world) ownerConfig(shared SharedStream) Config {
	return Config{Authority: w.authority, Stream: w.origin, Launch: w.launch, Session: uid(0xc0), Shared: shared, Peer: w.peer,
		Now: func() record.Time { return record.Time{Seconds: 1} }}
}

// install places one sequencer frame (grant or selection) at the allocator's
// next position, as the Machine's ledger install does.
func install(t *testing.T, w *world, shared *sequencer.StreamAllocator, build func() ([]byte, record.NormalRef)) ([]byte, record.NormalRef) {
	t.Helper()
	w.aNext = shared.Next()
	frame, ref := build()
	if err := shared.Install(ctx, ref, frame); err != nil {
		t.Fatal(err)
	}
	return frame, ref
}

// bAccept builds B's acceptance as M for the owner-origin op.
func (w *world) bAccept(op byte, grant record.NormalRef, phase uint8, target record.NormalRef, through uint64) []byte {
	return w.bFrame(uid(op), record.MemoryAcceptance{Grant: grant, Slot: w.slot(1), Origin: w.origin, Recipient: w.authority.OwnerPartner, Phase: phase,
		Target: target, DurableThrough: through, Dependencies: []record.NormalRef{target}})
}

// With the shared allocator configured, O = A completes the handshake with
// M = B: A's grant and selection and the origin's fragment, COMMIT and result
// take successive positions of A's one stream, and every frame goes to B.
func TestOwnerOriginCompletesOnSharedStream(t *testing.T) {
	w, shared := ownerWorld(t)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	toB := func(g *record.NormalGrant) { g.Recipient = w.authority.OwnerPartner }
	frame, grant := install(t, w, shared, func() ([]byte, record.NormalRef) { return w.grant(0xad, 1, toB) })
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	if err := w.o.HandleAcceptance(ctx, w.bAccept(0xad, grant, 1, grant, 0)); err != nil {
		t.Fatal(err)
	}
	_, choice := w.source.last(t)
	accepted := w.bAccept(0xad, grant, 2, choice, choice.Sequence)
	if err := w.o.HandleAcceptance(ctx, accepted); err != nil {
		t.Fatal(err)
	}
	acceptedRef, _ := record.NormalReference(accepted)
	sel, selRef := install(t, w, shared, func() ([]byte, record.NormalRef) { return w.selection(0xad, 1, grant, choice, acceptedRef, 1) })
	if err := w.o.HandleSelection(ctx, sel); err != nil {
		t.Fatal(err)
	}
	_, result := w.source.last(t)
	selected := record.SelectedRef{Slot: w.slot(1), Certificate: selRef}
	if err := w.o.HandlePublished(ctx, w.published(grant, result, selected)); err != nil {
		t.Fatal(err)
	}
	if err := w.o.HandleAcceptance(ctx, w.bAccept(0xad, grant, 3, result, result.Sequence)); err != nil {
		t.Fatal(err)
	}
	st, err := w.o.Wait(ctx, uid(0xad))
	if err != nil || st.State != Replied {
		t.Fatalf("status %+v err %v", st, err)
	}
	checkOwnerStream(t, w, shared)
}

func checkOwnerStream(t *testing.T, w *world, shared *sequencer.StreamAllocator) {
	t.Helper()
	kinds := w.source.kinds(t)
	want := []string{"NormalGrant", "OriginFragment", "OriginChoice", "SlotSelection", "NormalResult"}
	if len(kinds) != len(want) || shared.Next() != uint64(len(want)+1) {
		t.Fatalf("stream %d frames next %d, want %v", len(kinds), shared.Next(), want)
	}
	for i, k := range kinds {
		if got := strings.TrimPrefix(typeName(k), "record."); got != want[i] {
			t.Fatalf("frame %d is %s, want %s", i+1, got, want[i])
		}
	}
	for _, s := range w.peer.sent {
		if s.frame != nil && s.to != w.authority.OwnerPartner {
			t.Fatalf("DATA to %v, want M = B", s.to)
		}
	}
}

func typeName(v any) string {
	switch v.(type) {
	case record.NormalGrant:
		return "NormalGrant"
	case record.OriginFragment:
		return "OriginFragment"
	case record.OriginChoice:
		return "OriginChoice"
	case record.SlotSelection:
		return "SlotSelection"
	case record.NormalResult:
		return "NormalResult"
	}
	return "other"
}

// Off by default: without the shared allocator, O = A is refused exactly as
// before R10 wiring.
func TestOwnerOriginRefusedWithoutSharedStream(t *testing.T) {
	w := newWorld(t)
	_, err := New(Config{Authority: w.authority, Stream: w.aStream, Launch: w.authority.Sequencer, Session: uid(0xc0), Next: 1, Source: &memorySource{}, Peer: w.peer})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "owner-origin (O = A) is not implemented") {
		t.Fatalf("O = A without shared stream: %v", err)
	}
}

// The shared stream is only for O = A on its own stream, as the sole writer,
// with a distinct B; anything else is refused.
func TestSharedStreamMisuseIsRefused(t *testing.T) {
	w, shared := ownerWorld(t)
	remote := newWorld(t)
	other, err := sequencer.NewStreamAllocator(remote.origin, 1, &memorySource{})
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Config){
		"remote origin":   func(c *Config) { c.Stream, c.Launch, c.Shared = remote.origin, remote.launch, other },
		"wrong stream":    func(c *Config) { c.Shared = other },
		"second source":   func(c *Config) { c.Source = &memorySource{} },
		"explicit next":   func(c *Config) { c.Next = 1 },
		"self memory":     func(c *Config) { c.Authority.OwnerPartner = c.Authority.Sequencer },
		"missing partner": func(c *Config) { c.Authority.OwnerPartner = record.Launch{} },
	}
	for name, edit := range cases {
		c := w.ownerConfig(shared)
		edit(&c)
		if _, err := New(c); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// In owner-origin mode A cannot count itself as M. This pins the codec's
// refusal: a complete owner-origin grant encodes only with recipient B (not
// A, a third node or a stale B), and an acceptance A creates for its own op
// does not encode, so the staged op waits for B and no choice is written.
// The origin's own g.Recipient != o.m check (checkGrant) stays as defense in
// depth; no decodable owner-origin frame reaches it.
func TestOwnerOriginSelfCountingRefusedByCodec(t *testing.T) {
	w, shared := ownerWorld(t)
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	b := w.authority.OwnerPartner
	for name, r := range map[string]record.Launch{"A": w.authority.Sequencer, "third node": {Node: uid(0x88), Incarnation: uid(0x89)}, "stale B": {Node: b.Node, Incarnation: uid(0x99)}, "B": b} {
		g := record.NormalGrant{Authority: w.authority, Slot: w.slot(1), Baseline: [32]byte{1}, Origin: w.origin, OriginLaunch: w.launch, Recipient: r,
			Operation: uid(0xad), Document: grantDocument(0xad), Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}},
			Mutation: writeMutation(), Result: record.GrantResult{AcceptedBytes: 3}, NoEffectResult: record.GrantResult{Code: 1}}
		_, err := record.EncodeNormal(record.NormalRecord{Stream: w.aStream, Sequence: 1, Operation: uid(0xad), Creator: w.authority.Sequencer, Payload: g})
		if (err == nil) != (name == "B") {
			t.Fatalf("grant with recipient %s: encode err %v", name, err)
		}
	}
	toB := func(g *record.NormalGrant) { g.Recipient = w.authority.OwnerPartner }
	frame, grant := install(t, w, shared, func() ([]byte, record.NormalRef) { return w.grant(0xad, 1, toB) })
	if err := w.o.HandleGrant(ctx, frame); err != nil {
		t.Fatal(err)
	}
	self := record.MemoryAcceptance{Grant: grant, Slot: w.slot(1), Origin: w.origin, Recipient: w.authority.Sequencer, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}}
	if _, err := record.EncodeNormal(record.NormalRecord{Stream: w.aStream, Sequence: shared.Next(), Operation: uid(0xad), Creator: w.authority.Sequencer, Payload: self}); err == nil {
		t.Fatal("an acceptance A creates for its own owner-origin op encodes")
	}
	if n := len(w.source.kinds(t)); n != 2 {
		t.Fatalf("self-counting wrote frames: %d, want grant and fragment", n)
	}
	if st, _ := w.o.Status(uid(0xad)); st.State != Staged {
		t.Fatalf("state %v", st.State)
	}
}

// An A frame installed between the origin's encode and its sync takes the
// position: the allocator refuses the origin's stale frame, and the origin
// gates as uncertain instead of writing out of order.
func TestOwnerOriginLostPositionGates(t *testing.T) {
	w, shared := ownerWorld(t)
	racing := &racingStream{StreamAllocator: shared}
	var err error
	if w.o, err = New(w.ownerConfig(racing)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	toB := func(g *record.NormalGrant) { g.Recipient = w.authority.OwnerPartner }
	frame, _ := install(t, w, shared, func() ([]byte, record.NormalRef) { return w.grant(0xad, 1, toB) })
	racing.race = func() {
		install(t, w, shared, func() ([]byte, record.NormalRef) { return w.grant(0xae, 1, toB) }) // a stand-in A frame
	}
	if err := w.o.HandleGrant(ctx, frame); !errors.Is(err, ErrUncertain) {
		t.Fatalf("lost position: %v", err)
	}
	if _, err := w.o.Submit(ctx, w.request(0xaf)); !errors.Is(err, ErrBlocked) {
		t.Fatalf("origin not gated: %v", err)
	}
	for i, k := range w.source.kinds(t) {
		if _, ok := k.(record.NormalGrant); !ok {
			t.Fatalf("frame %d is %T: the stale origin frame was written", i+1, k)
		}
	}
}

// racingStream lets the sequencer take the next position once, between the
// origin's encode and its append.
type racingStream struct {
	*sequencer.StreamAllocator
	race func()
}

func (r *racingStream) Append(c context.Context, frame []byte) (record.NormalRef, error) {
	if r.race != nil {
		race := r.race
		r.race = nil
		race()
	}
	return r.StreamAllocator.Append(c, frame)
}
