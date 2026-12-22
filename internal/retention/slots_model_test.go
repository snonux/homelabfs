package retention

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// slotFrames builds the frames one node's own stream carries for grants. The
// node is the sequencer (with a remote or its own origin), a remote origin or
// the memory recipient of another node's grants.
type slotFrames struct {
	t         *testing.T
	authority record.NormalAuthority
	hash      record.Hash
	serial    uint64
}

type slotRole int

const (
	roleSequencer slotRole = iota // A, remote origin
	roleOwner                     // A = O
	roleOrigin                    // O
	roleRecipient                 // M = B
)

var slotOther = record.Launch{Node: uid(0x31), Incarnation: uid(0x41)}

func newSlotFrames(t *testing.T, role slotRole) *slotFrames {
	t.Helper()
	a := record.NormalAuthority{Cluster: trimStream.Cluster, Registry: uid(0x12), RegistryRevision: 1, RecoveryGeneration: uid(0x13), Closure: uid(0x14), ManifestVersion: 1,
		Admitted:  []record.UUID{trimSelf.Node, slotOther.Node, uid(0x61)},
		Volumes:   []record.NormalVolume{{Volume: trimStream.Volume, Generation: trimStream.Generation, Configuration: trimStream.Configuration, Epoch: trimStream.Epoch, Replicas: []record.UUID{trimSelf.Node, slotOther.Node, uid(0x61)}}},
		Sequencer: trimSelf, OwnerPartner: slotOther, FenceLineage: []record.Hash{{1}}}
	if role == roleOrigin || role == roleRecipient {
		a.Sequencer, a.OwnerPartner = slotOther, trimSelf
	}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return &slotFrames{t: t, authority: a, hash: h}
}

func (s *slotFrames) encode(st record.OriginStream, seq uint64, creator record.Launch, payload any) []byte {
	s.t.Helper()
	b, err := record.EncodeNormal(record.NormalRecord{Stream: st, Sequence: seq, Operation: uid(0x71), Creator: creator, Payload: payload})
	if err != nil {
		s.t.Fatalf("%T: %v", payload, err)
	}
	return b
}

func mustRef(t *testing.T, b []byte) record.NormalRef {
	t.Helper()
	r, err := record.NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// openSlot is one grant and the frames this node still has to write for it.
type openSlot struct {
	grant  record.NormalRef
	slot   record.OrderedSlot
	origin record.OriginStream
	launch record.Launch
	raw    []byte
	owed   []string
	last   record.NormalRef // of this node, for this slot
}

// grant encodes the next grant at seq of the sequencer's stream.
func (s *slotFrames) grant(role slotRole, seq uint64, size int) *openSlot {
	s.t.Helper()
	s.serial++
	o := &openSlot{slot: record.OrderedSlot{Authority: s.hash, Sequencer: s.authority.Sequencer, Serial: s.serial}, origin: trimStream, launch: trimSelf}
	st := trimStream
	recipient := s.authority.Sequencer
	switch role {
	case roleSequencer:
		o.origin.Origin, o.origin.Journal, o.launch = uid(0x61), uid(0x62), record.Launch{Node: uid(0x61), Incarnation: uid(0x63)}
		o.owed = []string{"prepared", "chosen", "selection", "kept"}
	case roleOwner:
		recipient = s.authority.OwnerPartner
		o.owed = []string{"fragment", "choice", "selection", "result"}
	case roleOrigin:
		st.Origin, st.Journal = slotOther.Node, uid(0x32)
		o.owed = []string{"fragment", "choice", "result"}
	case roleRecipient:
		st.Origin, st.Journal = slotOther.Node, uid(0x32)
		o.origin, o.launch, recipient = st, slotOther, trimSelf
		o.owed = []string{"prepared", "chosen", "kept"}
	}
	object := record.ObjectID{Home: trimStream.Volume, Allocation: uid(0x77)}
	creds := record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}
	edits := []record.ObjectEdit{{Object: object, ExpectedRevision: 3, After: record.Metadata{Revision: 4, Type: 1, UID: 1000, GID: 1000, Mode: 0o644, Size: uint64(size), Nlink: 1}}}
	intent := record.Intent{Kind: 8, Arguments: record.Write{Object: object, Data: make([]byte, size)}, SelectedMetadata: edits}
	id := record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uid(0x11), Subject: "u"}, Anchor: uid(0x22), Nonce: uid(0x23)}, Number: s.serial}
	o.raw = s.encode(st, seq, s.authority.Sequencer, record.NormalGrant{Authority: s.authority, Slot: o.slot, Baseline: sha256.Sum256([]byte("b")),
		Predecessor: s.predecessor(), Origin: o.origin, OriginLaunch: o.launch, Recipient: recipient, Operation: uid(0x71),
		Document:    record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: id, NamespaceVolume: trimStream.Volume, View: uid(0x55), Intent: intent}},
		Credentials: creds, Mutation: record.Mutation{Intent: intent, Redo: record.Redo{Objects: edits}, Authorizations: []record.Authorization{{Object: object, ObjectRevision: 3, View: uid(0x88), PolicyRevision: 1, Credentials: creds}}},
		Result: record.GrantResult{AcceptedBytes: uint64(size)}, NoEffectResult: record.GrantResult{Code: 1}})
	o.grant = mustRef(s.t, o.raw)
	return o
}

func (s *slotFrames) predecessor() *record.SelectedRef {
	if s.serial == 1 {
		return nil
	}
	return &record.SelectedRef{Slot: record.OrderedSlot{Authority: s.hash, Sequencer: s.authority.Sequencer, Serial: s.serial - 1}, Certificate: s.foreign(record.NormalSelectionKind, s.authority.Sequencer)}
}

// foreign names a frame no test reads.
func (s *slotFrames) foreign(kind uint16, creator record.Launch) record.NormalRef {
	st := trimStream
	st.Origin, st.Journal = creator.Node, uid(0x33)
	return record.NormalRef{Stream: st, Sequence: 9, Creator: creator, Kind: kind, SHA256: record.Hash{byte(kind)}}
}

// next encodes the slot's next owed frame at seq.
func (s *slotFrames) next(o *openSlot, seq uint64) []byte {
	s.t.Helper()
	accept := func(phase uint8, target record.NormalRef) any {
		return record.MemoryAcceptance{Grant: o.grant, Slot: o.slot, Origin: o.origin, Recipient: trimSelf, Phase: phase, Target: target, DurableThrough: uint64(phase - 1), Dependencies: []record.NormalRef{target}}
	}
	choice, result := s.foreign(record.NormalChoiceKind, o.launch), s.foreign(record.NormalResultKind, o.launch)
	choice.Stream, result.Stream = o.origin, o.origin
	choice.Sequence, result.Sequence = 1, 2
	var p any
	switch o.owed[0] {
	case "fragment":
		p = record.OriginFragment{GrantBytes: o.raw}
	case "choice":
		p = record.OriginChoice{Grant: o.grant, Slot: o.slot, Choice: 2, Fragment: []record.NormalRef{o.last}}
	case "selection":
		p = record.SlotSelection{Grant: o.grant, Slot: o.slot, Predecessor: s.predecessor(), Outcome: 2, Choice: choice, Acceptance: s.foreign(record.NormalAcceptanceKind, slotOther), Volumes: []record.UUID{trimStream.Volume}}
	case "result":
		p = record.NormalResult{Grant: o.grant, Selected: record.SelectedRef{Slot: o.slot, Certificate: s.foreign(record.NormalSelectionKind, s.authority.Sequencer)}, Value: record.GrantResult{Code: 1}}
	case "prepared":
		p = accept(1, o.grant)
	case "chosen":
		p = accept(2, choice)
	case "kept":
		p = accept(3, result)
	}
	return s.encode(trimStream, seq, trimSelf, p)
}

// slotModel walks one random stream with real frames and real trims.
type slotModel struct {
	*trimFixture
	frames   *slotFrames
	role     slotRole
	r        *rand.Rand
	reserve  bool
	expected int
	open     *openSlot
	refused  int
	trims    int
}

func newSlotModel(t *testing.T, r *rand.Rand, role slotRole, limit segment.OriginLimits) *slotModel {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	f := &trimFixture{t: t, ctx: context.Background(), sim: sim, limit: limit, leases: &fakeLeases{floors: floors(nil)}}
	for _, dir := range []string{segment.OriginDirectory(trimStream), trimIntentDir} {
		mkdirAll(t, sim, dir)
	}
	f.src = f.open(sim)
	return &slotModel{trimFixture: f, frames: newSlotFrames(t, role), role: role, r: r}
}

// put appends one frame; a frame that was promised its room must be taken.
func (m *slotModel) put(b []byte, promised bool) bool {
	m.t.Helper()
	_, err := m.src.Append(m.ctx, b)
	if errors.Is(err, segment.ErrLimit) {
		if promised && m.reserve {
			m.t.Fatalf("a frame that finishes an open slot was refused at %d: %+v", nextSequence(m.src), m.src.Reserve())
		}
		if !errors.Is(err, segment.ErrNoRoom) {
			m.t.Fatalf("refusal without its own error: %v", err)
		}
		m.refused++
		return false
	}
	if err != nil {
		m.t.Fatal(err)
	}
	return true
}

func (m *slotModel) ordinary() bool {
	return m.put(trimFrame(m.t, nextSequence(m.src)), false)
}

// begin opens a slot as the role does: the sequencer writes its grant, an
// origin first announces its request.
func (m *slotModel) begin() bool {
	switch {
	case m.role == roleOrigin:
		if err := m.src.ExpectGrants(m.expected + 1); err != nil {
			if !errors.Is(err, segment.ErrNoRoom) {
				m.t.Fatal(err)
			}
			return false
		}
		m.expected++
		return true
	case m.open != nil:
		return true
	}
	o := m.frames.grant(m.role, nextSequence(m.src), 1+m.r.IntN(900))
	if len(o.raw) > segment.SlotFrameOverhead {
		m.t.Fatalf("grant of %d bytes is beyond what TooSmall speaks of", len(o.raw))
	}
	if !m.put(o.raw, false) {
		m.frames.serial--
		return false
	}
	m.open = o
	return true
}

// advance writes the next frame of the open slot, if any.
func (m *slotModel) advance() {
	if m.open == nil {
		if m.expected == 0 {
			return
		}
		m.expected--
		m.open = m.frames.grant(m.role, 500+m.frames.serial, 1+m.r.IntN(900))
	}
	b := m.frames.next(m.open, nextSequence(m.src))
	if !m.put(b, true) {
		m.open = nil // without the reserve the slot is stuck; the walk ends
		return
	}
	m.open.last = mustRef(m.t, b)
	if m.open.owed = m.open.owed[1:]; len(m.open.owed) == 0 {
		m.open = nil
	}
}

// release runs one trim as the loop does: not at all while a grant is open.
func (m *slotModel) release() int {
	m.t.Helper()
	if m.open != nil || nextSequence(m.src) == 1 {
		return 0
	}
	m.leases.cover = nextSequence(m.src) - 1
	m.leases.next = byte(m.trims)%0x60 + 1
	m.trims++
	res, err := m.trim()
	if err != nil && !errors.Is(err, ErrNotDischarged) && !errors.Is(err, segment.ErrLimit) {
		m.t.Fatal(err)
	}
	if res.Changed {
		if err := m.src.Reopen(m.ctx); err != nil {
			m.t.Fatal(err)
		}
	}
	for _, name := range m.intents() { // a lease ID may come again
		if err := m.sim.Unlink(m.ctx, trimIntentDir+"/"+name); err != nil {
			m.t.Fatal(err)
		}
	}
	return len(res.Reclaimed)
}

// drain is the sequence the bound promises: every open slot finishes, then a
// trim frees an instance, and new work is admitted.
func (m *slotModel) drain() {
	m.t.Helper()
	for m.open != nil || m.expected > 0 {
		m.advance()
	}
	m.blockers = nil
	st := m.src.Reserve()
	if st.Open != 0 || st.Owed != 0 || st.Short {
		m.t.Fatalf("finished stream: %+v", st)
	}
	freed := m.release()
	if st.Full && freed == 0 && len(m.src.Anchors()) == 0 {
		m.t.Fatalf("a full stream freed nothing: %+v %+v", st, m.src.Instances())
	}
	if m.src.Reserve().TooSmall {
		return
	}
	for range 3 {
		if m.release() == 0 {
			break
		}
	}
	if !m.begin() {
		m.t.Fatalf("no new work after everything was released: %+v %+v", m.src.Reserve(), m.src.Instances())
	}
}

func (m *slotModel) switchOn() {
	m.t.Helper()
	if err := m.src.ReserveRelease(m.ctx, []record.UUID{}); err != nil {
		m.t.Fatal(err)
	}
	m.reserve = true
}

// From every reachable state with retention on, the frames that finish the
// open slots are taken, and then a trim frees an instance: random streams of
// every role, with retention switched on at a random time, restarts, replicas
// that are away, and grants of random size (review ib5, B1).
func TestReserveModelAlwaysFinishesAndTrims(t *testing.T) {
	const streams, steps = 200, 90
	late, short, full := 0, 0, 0
	for seed := range uint64(streams) {
		r := rand.New(rand.NewPCG(seed, 5))
		role := slotRole(r.IntN(3))
		limit := segment.OriginLimits{Instance: segment.Limits{Segments: 3 + r.IntN(24)}, Instances: 2 + r.IntN(4)}
		if role != roleOrigin && r.IntN(2) == 0 {
			limit.Instance.Bytes = int64(20+r.IntN(100)) << 10
		}
		if limit.Instance.Segments <= 16 { // two would be refused
			limit.Instances = max(limit.Instances, 3)
		}
		m := newSlotModel(t, r, role, limit)
		on := 0
		if r.IntN(2) == 0 {
			on = r.IntN(steps)
		}
		where := fmt.Sprintf("stream %d role %d %+v", seed, role, limit)
		ok := t.Run(where, func(t *testing.T) {
			m.t, m.frames.t = t, t
			for step := range steps {
				if !m.reserve && step >= on {
					m.switchOn()
					if step > 0 {
						late++
					}
					if m.src.Reserve().Short { // no bound was kept before: raise it
						short++
						m.limit.Instances += 8
						m.src = m.reopened()
						m.switchOn()
						if st := m.src.Reserve(); st.Short {
							t.Fatalf("%+v", st)
						}
					}
				}
				refused := m.refused
				switch x := r.IntN(20); {
				case x < 7:
					m.ordinary()
				case x < 11:
					m.begin()
				case x < 16:
					stuck := m.open != nil
					m.advance()
					if stuck && m.open == nil && m.refused > refused {
						return // filled up without the reserve
					}
				case x < 18:
					m.blockers = nil
					if r.IntN(2) == 0 {
						m.blockers = []record.Launch{trimReplica}
					}
					if m.reserve {
						m.release()
					}
				case x < 19 && m.reserve: // a restart forgets unanswered requests
					m.src, m.expected = m.reopened(), 0
					m.switchOn()
				}
				if m.reserve && (m.refused > refused || r.IntN(15) == 0) {
					if m.src.Reserve().Full {
						full++
					}
					m.drain()
				}
			}
		})
		if !ok {
			return
		}
	}
	if late < 50 || full < 50 {
		t.Fatalf("weak walk: %d switched on late (%d short), %d drained while full", late, short, full)
	}
	t.Logf("%d switched on late, %d of them short; %d drained while full", late, short, full)
}

func (m *slotModel) reopened() *segment.OriginSource { return m.trimFixture.open(m.sim) }

// The bound that a slot reserves holds for the real frames, whatever the size
// of the grant.
func TestSlotFramesFitReservedSize(t *testing.T) {
	for _, role := range []slotRole{roleSequencer, roleOwner, roleOrigin, roleRecipient} {
		for _, size := range []int{1, 1000, 60_000} {
			s := newSlotFrames(t, role)
			o := s.grant(role, 1, size)
			for seq := uint64(2); len(o.owed) > 0; seq++ {
				b := s.next(o, seq)
				if len(b) > len(o.raw)+segment.SlotFrameOverhead {
					t.Fatalf("role %d %s: %d bytes for a grant of %d", role, o.owed[0], len(b), len(o.raw))
				}
				o.last, o.owed = mustRef(t, b), o.owed[1:]
			}
		}
	}
}

// An owner that declines sends no PREPARED: the recipient's slot then begins
// with its CHOICE acceptance, which counts the last one.
func TestReserveRecipientOfDecline(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleRecipient, segment.OriginLimits{Instance: segment.Limits{Segments: 20}, Instances: 2})
	m.switchOn()
	for m.ordinary() {
	}
	var open []*openSlot
	for {
		o := m.frames.grant(roleRecipient, uint64(500+len(open)), 10)
		o.owed = o.owed[1:]
		if !m.put(m.frames.next(o, nextSequence(m.src)), false) {
			break
		}
		o.owed = o.owed[1:]
		open = append(open, o)
	}
	if st := m.src.Reserve(); st.Open != len(open) || st.Owed != len(open) || len(open) < 2 {
		t.Fatalf("%d open: %+v", len(open), st)
	}
	for _, o := range open {
		m.put(m.frames.next(o, nextSequence(m.src)), true)
	}
	if m.release() == 0 {
		t.Fatal("nothing released")
	}
}

// The memory recipient of another node's grants has no say in their number.
// It keeps one release frame's room, and finishes every slot it accepted.
func TestReserveRecipientFinishesAcceptedSlots(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleRecipient, segment.OriginLimits{Instance: segment.Limits{Segments: 20}, Instances: 2})
	m.switchOn()
	for m.ordinary() {
	}
	slots := 0
	for ; ; slots++ {
		o := m.frames.grant(roleRecipient, uint64(500+slots), 10)
		if !m.put(m.frames.next(o, nextSequence(m.src)), false) {
			break
		}
		o.owed = o.owed[1:]
		for len(o.owed) > 0 {
			if !m.put(m.frames.next(o, nextSequence(m.src)), true) {
				t.Fatal("refused")
			}
			o.owed = o.owed[1:]
		}
	}
	if slots != 5 || m.release() == 0 {
		t.Fatalf("%d slots", slots)
	}
}

// Every frame of a slot takes exactly its own step off what is owed.
func TestSlotOwesEachFrameOnce(t *testing.T) {
	for _, role := range []slotRole{roleSequencer, roleOwner, roleOrigin, roleRecipient} {
		m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), role, segment.OriginLimits{Instance: segment.Limits{Segments: 40}, Instances: 3})
		m.switchOn()
		o := m.frames.grant(role, nextSequence(m.src), 10)
		switch role {
		case roleSequencer, roleOwner:
			m.put(o.raw, false)
		default: // the first frame here opens the slot
			o.last = mustRef(t, m.frames.next(o, nextSequence(m.src)))
			m.put(m.frames.next(o, nextSequence(m.src)), false)
			o.owed = o.owed[1:]
		}
		for {
			if st := m.src.Reserve(); st.Owed != len(o.owed) {
				t.Fatalf("role %d: %+v, still to come %v", role, st, o.owed)
			}
			if len(o.owed) == 0 {
				break
			}
			b := m.frames.next(o, nextSequence(m.src))
			m.put(b, true)
			o.last, o.owed = mustRef(t, b), o.owed[1:]
		}
	}
}

// A slot's last frame needs no room but its own, also when its first frames
// are not in the stream any more.
func TestReserveLastFrameOwesNothing(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleRecipient, segment.OriginLimits{Instance: segment.Limits{Segments: 20}, Instances: 2})
	m.switchOn()
	for {
		o := m.frames.grant(roleRecipient, 500, 10)
		o.owed = o.owed[2:]
		if !m.put(m.frames.next(o, nextSequence(m.src)), false) {
			break
		}
	}
	if n := nextSequence(m.src); n != 40 { // one place left, for a release
		t.Fatalf("stopped at %d", n)
	}
}

// A trim that passed a slot's first frame has it resolved; one that did not
// keeps it, and so does a restart.
func TestReopenForgetsReleasedSlots(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleSequencer, segment.OriginLimits{Instance: segment.Limits{Segments: 6}, Instances: 5})
	m.switchOn()
	put := func() {
		m.put(m.frames.grant(roleSequencer, nextSequence(m.src), 10).raw, false)
	}
	m.ordinary()
	put() // 2
	for nextSequence(m.src) < 7 {
		m.ordinary()
	}
	put() // 7, the first frame of the next instance
	if st := m.src.Reserve(); st.Open != 2 || st.Owed != 8 {
		t.Fatalf("%+v", st)
	}
	m.leases.cover = 7
	if res, err := m.trim(); err != nil || res.Through != 6 {
		t.Fatalf("%+v %v", res, err)
	}
	if err := m.src.Reopen(m.ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if st := m.src.Reserve(); st.Open != 1 || st.Owed != 4 {
			t.Fatalf("%+v", st)
		}
		m.src = m.reopened()
		m.switchOn()
	}
}

// Switched on in a stream that cannot hold what is owed, the reserve reports
// Short, still takes a trim's release frame while there is a place, and never
// minds fewer announced grants.
func TestReserveSwitchedOnShort(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleSequencer, segment.OriginLimits{Instance: segment.Limits{Segments: 20}, Instances: 2})
	if err := m.src.ExpectGrants(3); err != nil {
		t.Fatal(err)
	}
	for nextSequence(m.src) < 36 {
		m.ordinary()
	}
	m.switchOn()
	if st := m.src.Reserve(); !st.Short || st.Open != 3 || st.Owed != 9 {
		t.Fatalf("%+v", st)
	}
	if err := m.src.ExpectGrants(4); !errors.Is(err, segment.ErrNoRoom) || m.src.Reserve().Open != 3 {
		t.Fatalf("%v", err)
	}
	if err := m.src.ExpectGrants(2); err != nil || m.src.Reserve().Open != 2 {
		t.Fatalf("%v", err)
	}
	m.leases.cover = 30
	if res, err := m.trim(); err != nil || res.Through != 20 {
		t.Fatalf("%+v %v", res, err)
	}
}

// An announced grant counts three frames of the largest size: two instances of
// 64 MiB hold four of them, with a release, and not five.
func TestExpectGrantsCountsLargestFrames(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleOrigin, segment.OriginLimits{Instance: segment.Limits{Segments: 100, Bytes: 64 << 20}, Instances: 2})
	m.switchOn()
	if err := m.src.ExpectGrants(4); err != nil {
		t.Fatal(err)
	}
	if err := m.src.ExpectGrants(5); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatalf("%v", err)
	}
}

// What a trim's release may never take is the room of an open slot: release
// frames stop before it, and the slot still finishes.
func TestReleaseFramesLeaveOwedRoom(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleSequencer, segment.OriginLimits{Instance: segment.Limits{Segments: 20}, Instances: 2})
	m.switchOn()
	m.begin()
	for m.ordinary() {
	}
	releases := 0
	for ; ; releases++ {
		n := nextSequence(m.src)
		_, err := m.src.AppendSpooled(m.ctx, trimFrame(t, n), fmt.Sprintf("tmp-%020d", n))
		if errors.Is(err, segment.ErrNoRoom) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if releases != 16 || nextSequence(m.src) != 37 {
		t.Fatalf("%d release frames, next %d", releases, nextSequence(m.src))
	}
	for m.open != nil {
		m.advance() // fails the test when one is refused
	}
}

// Only the first frame of each owed step is counted. A second one of the same
// step is refused like any frame without room.
func TestRepeatedSlotFrameIsNotCounted(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleSequencer, segment.OriginLimits{Instance: segment.Limits{Segments: 20}, Instances: 2})
	m.switchOn()
	m.begin()
	m.advance() // PREPARED
	for m.ordinary() {
	}
	again := *m.open
	again.owed = append([]string{"prepared"}, again.owed...)
	for i := 0; m.put(m.frames.next(&again, nextSequence(m.src)), false); i++ {
		if i == 16 {
			t.Fatal("repeated frames took the room of what is owed")
		}
	}
	for m.open != nil {
		m.advance()
	}
}

// larger names more dependencies in an acceptance.
func larger(t *testing.T, b []byte) []byte {
	t.Helper()
	r, err := record.DecodeNormal(b)
	if err != nil {
		t.Fatal(err)
	}
	p := r.Payload.(record.MemoryAcceptance)
	d := p.Dependencies[0]
	for range 14 {
		d.Sequence++
		p.Dependencies = append(p.Dependencies, d)
	}
	r.Payload = p
	if b, err = record.EncodeNormal(r); err != nil {
		t.Fatal(err)
	}
	return b
}

// Later frames can be larger than the first one of their slot. In a stream
// that its byte limit fills, their room and a release frame's are still there.
func TestSlotRoomCountsLargerFrames(t *testing.T) {
	for size := int64(17 << 10); size < 25<<10; size += 97 {
		m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleRecipient, segment.OriginLimits{Instance: segment.Limits{Bytes: size}, Instances: 2})
		m.switchOn()
		var open []*openSlot
		for {
			o := m.frames.grant(roleRecipient, uint64(500+len(open)), 10)
			first := m.frames.next(o, nextSequence(m.src))
			if !m.put(first, false) {
				break
			}
			if st := m.src.Reserve(); st.Short {
				t.Fatalf("%d bytes: slot %d was taken without the room for its later frames: %+v", size, len(open), st)
			}
			o.owed = o.owed[1:]
			if later := larger(t, m.frames.next(o, nextSequence(m.src))); len(later) <= len(first)+2048 || len(later) > len(first)+segment.SlotFrameOverhead {
				t.Fatalf("later frame of %d bytes, first of %d", len(later), len(first))
			}
			open = append(open, o)
		}
		for len(open) > 0 && len(open[0].owed) > 0 {
			for _, o := range open {
				m.put(larger(t, m.frames.next(o, nextSequence(m.src))), true)
				o.owed = o.owed[1:]
			}
		}
		if m.src.Reserve().Short {
			t.Fatalf("%d bytes: no room for a release: %+v", size, m.src.Reserve())
		}
	}
}

// Frames that finish something without a counted slot leave the checkpoint
// room too: the recipient's acceptances stop before it.
func TestAcceptancesLeaveCheckpointRoom(t *testing.T) {
	m := newSlotModel(t, rand.New(rand.NewPCG(1, 1)), roleRecipient, segment.OriginLimits{Instance: segment.Limits{Segments: 30}, Instances: 3})
	m.switchOn()
	about := trimStream
	about.Origin = uid(0x61)
	checkpoint := func() bool {
		return m.put(m.frames.encode(trimStream, nextSequence(m.src), trimSelf, record.NormalFrontier{Stream: about}), false)
	}
	if !checkpoint() {
		t.Fatal("first checkpoint")
	}
	for m.ordinary() {
	}
	var open []*openSlot
	for {
		o := m.frames.grant(roleRecipient, uint64(500+len(open)), 10)
		if !m.put(m.frames.next(o, nextSequence(m.src)), false) {
			break
		}
		o.owed = o.owed[1:]
		open = append(open, o)
	}
	for i := range 4 {
		if !checkpoint() {
			t.Fatalf("checkpoint %d refused behind %d slots: %+v", i, len(open), m.src.Reserve())
		}
	}
	for _, o := range open {
		for ; len(o.owed) > 0; o.owed = o.owed[1:] {
			m.put(m.frames.next(o, nextSequence(m.src)), true)
		}
	}
}
