package memory_test

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
)

func uuid(b byte) record.UUID {
	var id record.UUID
	for i := range id {
		id[i] = b
	}
	return id
}

var (
	nodeA, nodeB, nodeC, nodeO = uuid(0x44), uuid(0x66), uuid(0x88), uuid(0xaa)
	launchA                    = record.Launch{Node: nodeA, Incarnation: uuid(0x55)}
	staleA                     = record.Launch{Node: nodeA, Incarnation: uuid(0x56)}
	launchB                    = record.Launch{Node: nodeB, Incarnation: uuid(0x77)}
	launchC                    = record.Launch{Node: nodeC, Incarnation: uuid(0x99)}
	launchO                    = record.Launch{Node: nodeO, Incarnation: uuid(0xac)}
	baseline                   = sha256.Sum256([]byte("baseline"))
)

func authorityFor(t *testing.T, sequencer record.Launch) (record.NormalAuthority, record.Hash) {
	t.Helper()
	a := record.NormalAuthority{Cluster: uuid(1), Registry: uuid(2), RegistryRevision: 1, RecoveryGeneration: uuid(3), Closure: uuid(4), ManifestVersion: 1,
		Admitted:  []record.UUID{nodeA, nodeB, nodeC, nodeO},
		Volumes:   []record.NormalVolume{{Volume: uuid(0x11), Generation: uuid(0x22), Configuration: uuid(0x33), Epoch: 7, Replicas: []record.UUID{nodeA, nodeB, nodeC}}},
		Sequencer: sequencer, OwnerPartner: launchB, FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return a, h
}

func stream(node record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: uuid(1), Volume: uuid(0x11), Generation: uuid(0x22), Configuration: uuid(0x33), Epoch: 7, Origin: node, Journal: record.UUID{node[0], 0xb0, 0, 0, 0, 0, 0x40, 0, 0x80, 0, 0, 0, 0, 0, 0, 1}}
}

func mutation() record.Mutation {
	tm := record.Time{Seconds: -1, Nanoseconds: 123456789}
	object := record.ObjectID{Home: uuid(0x11), Allocation: record.UUID{0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x47, 0x77, 0x87, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77}}
	after := record.Metadata{Revision: 4, Type: 1, UID: 1000, GID: 1000, Mode: 0644, Size: 5, Nlink: 1, Atime: tm, Mtime: tm, Ctime: tm}
	chosen := []record.ObjectEdit{{Object: object, ExpectedRevision: 3, After: after}}
	return record.Mutation{Intent: record.Intent{Kind: 8, Arguments: record.Write{Object: object, Offset: 2, Data: []byte{0, 255, 65}}, SelectedMetadata: chosen}, Redo: record.Redo{Objects: chosen},
		Authorizations: []record.Authorization{{Object: object, ObjectRevision: 3, View: uuid(0x88), PolicyRevision: 1, Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}}}}
}

// world shares one creator-sequence space per node between frames the test
// writes and acceptances the recipient allocates, as one node stream would.
type world struct {
	t         *testing.T
	sequences map[record.UUID]uint64
	frames    map[record.NormalRef][]byte
}

func newWorld(t *testing.T) *world {
	return &world{t: t, sequences: map[record.UUID]uint64{}, frames: map[record.NormalRef][]byte{}}
}

func (w *world) Next(history record.OriginStream, creator record.Launch) (record.OriginStream, uint64, error) {
	s := history
	s.Origin, s.Journal = creator.Node, stream(creator.Node).Journal
	w.sequences[creator.Node]++
	return s, w.sequences[creator.Node], nil
}

func (w *world) add(creator record.Launch, operation record.UUID, payload any) (record.NormalRef, []byte) {
	w.t.Helper()
	w.sequences[creator.Node]++
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream(creator.Node), Sequence: w.sequences[creator.Node], Operation: operation, Creator: creator, Payload: payload})
	if err != nil {
		w.t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		w.t.Fatal(err)
	}
	w.frames[ref] = raw
	return ref, raw
}

// slot is one grant and the frames its origin and sequencer create around M.
type slot struct {
	w                            *world
	grant                        record.NormalGrant
	grantRef, fragmentRef        record.NormalRef
	fragment                     []byte
	choiceRef, selectionRef      record.NormalRef
	choice, selection, result    []byte
	resultRef                    record.NormalRef
	sequencer, origin, recipient record.Launch
}

type grantOptions struct {
	owner        bool
	sequencer    record.Launch // authority sequencer; zero means launchA
	recipient    *record.Launch
	predecessor  *record.SelectedRef
	serial       uint64
	baseline     *record.Hash
	dependencies []record.NormalRef
	cuts         []record.NormalCut // overrides the default cut at the predecessor
}

func operation(serial uint64) record.UUID {
	id := uuid(0xad)
	binary.BigEndian.PutUint64(id[8:], serial)
	return id
}

func (w *world) grant(o grantOptions) *slot {
	w.t.Helper()
	sequencer := o.sequencer
	if sequencer == (record.Launch{}) {
		sequencer = launchA
	}
	a, h := authorityFor(w.t, sequencer)
	origin, recipient := launchO, sequencer
	if o.owner {
		origin, recipient = sequencer, launchB
	}
	if o.recipient != nil {
		recipient = *o.recipient
	}
	serial := max(o.serial, 1)
	base := baseline
	if o.baseline != nil {
		base = *o.baseline
	}
	m := mutation()
	document := record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uuid(0x11), Subject: "u"}, Anchor: uuid(0x22), Nonce: uuid(0x33)}, Number: serial}, NamespaceVolume: uuid(0x11), View: uuid(0x55), Intent: m.Intent}}
	g := record.NormalGrant{Authority: a, Slot: record.OrderedSlot{Authority: h, Sequencer: sequencer, Serial: serial}, Predecessor: o.predecessor, Baseline: base,
		Origin: stream(origin.Node), OriginLaunch: origin, Recipient: recipient, Operation: operation(serial), Document: document, Credentials: m.Authorizations[0].Credentials,
		Mutation: m, Result: record.GrantResult{AcceptedBytes: 3}, NoEffectResult: record.GrantResult{Code: 1}, Dependencies: o.dependencies}
	if o.predecessor != nil {
		g.Cuts = []record.NormalCut{{Volume: g.Origin.Volume, Selected: *o.predecessor}}
	}
	if o.cuts != nil {
		g.Cuts = o.cuts
	}
	s := &slot{w: w, grant: g, sequencer: sequencer, origin: origin, recipient: recipient}
	var grantRaw []byte
	s.grantRef, grantRaw = w.add(sequencer, g.Operation, g)
	s.fragmentRef, s.fragment = w.add(origin, g.Operation, record.OriginFragment{GrantBytes: grantRaw})
	return s
}

func (s *slot) prepare() memory.Prepare {
	return memory.Prepare{Fragment: s.fragment}
}

func (s *slot) commit(prepared record.NormalRef) memory.Choice {
	return s.choose(1, &prepared)
}

func (s *slot) choose(outcome uint8, prepared *record.NormalRef) memory.Choice {
	s.w.t.Helper()
	s.choiceRef, s.choice = s.w.add(s.origin, s.grant.Operation, record.OriginChoice{Grant: s.grantRef, Slot: s.grant.Slot, Choice: outcome, Prepared: prepared, Fragment: []record.NormalRef{s.fragmentRef}})
	return memory.Choice{Grant: s.grantRef, Choice: s.choice, Durable: record.Durable{Stream: s.grant.Origin, Through: s.choiceRef.Sequence, Last: s.choiceRef}}
}

func (s *slot) resolve(outcome uint8, accepted record.NormalRef) memory.Result {
	s.w.t.Helper()
	return s.resolveWith(outcome, accepted, nil)
}

// resolveWith lets a test forge A's selection; O's result value still follows
// the honest outcome, so only the selection binding differs.
func (s *slot) resolveWith(outcome uint8, accepted record.NormalRef, tweak func(*record.SlotSelection)) memory.Result {
	s.w.t.Helper()
	selection := record.SlotSelection{Grant: s.grantRef, Slot: s.grant.Slot, Predecessor: s.grant.Predecessor, Outcome: outcome, Choice: s.choiceRef, Acceptance: accepted, Volumes: []record.UUID{s.grant.Origin.Volume}}
	if tweak != nil {
		tweak(&selection)
	}
	s.selectionRef, s.selection = s.w.add(s.sequencer, s.grant.Operation, selection)
	value := s.grant.Result
	if outcome == 2 {
		value = s.grant.NoEffectResult
	}
	s.resultRef, s.result = s.w.add(s.origin, s.grant.Operation, record.NormalResult{Grant: s.grantRef, Selected: s.selected(), Value: value})
	return memory.Result{Grant: s.grantRef, Result: s.result, Selection: s.selection, Durable: record.Durable{Stream: s.grant.Origin, Through: s.resultRef.Sequence, Last: s.resultRef}}
}

func (s *slot) selected() record.SelectedRef {
	return record.SelectedRef{Slot: s.grant.Slot, Certificate: s.selectionRef}
}

func (s *slot) coverage(holder record.Launch) record.SourceCoverage {
	return record.SourceCoverage{Stream: s.grant.Origin, Holder: holder, Through: s.resultRef.Sequence, Last: s.resultRef}
}

func memoryLimits(bytes uint64) admission.Limits {
	r := admission.Resources{Bytes: bytes, Operations: 64, OwnerRAM: bytes, Dependencies: bytes}
	return admission.Limits{Global: r, PerPeer: r, PerVolume: r}
}

type verifier struct {
	err   error
	calls int
}

func (v *verifier) VerifyCoverage(memory.Coverage) error { v.calls++; return v.err }
func (v *verifier) VerifyTransfer(memory.Transfer) error { v.calls++; return v.err }

type options struct {
	self     record.Launch
	limit    uint64
	coverage memory.CoverageVerifier
	transfer memory.TransferVerifier
}

func recipient(t *testing.T, w *world, o options) *memory.Recipient {
	t.Helper()
	if o.self == (record.Launch{}) {
		o.self = launchA
	}
	if o.limit == 0 {
		o.limit = 1 << 20
	}
	a, _ := authorityFor(t, launchA)
	r, err := memory.New(memory.Config{Self: o.self, Authority: a, Baseline: baseline, Limits: memoryLimits(o.limit), Stream: w, Coverage: o.coverage, Transfer: o.transfer})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func decodeAcceptance(t *testing.T, a memory.Acceptance) (record.NormalRecord, record.MemoryAcceptance) {
	t.Helper()
	r, err := record.DecodeNormal(a.Frame)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(a.Frame)
	if err != nil || ref != a.Ref {
		t.Fatalf("acceptance ref %v %v", ref, err)
	}
	p, ok := r.Payload.(record.MemoryAcceptance)
	if !ok {
		t.Fatalf("payload %T", r.Payload)
	}
	return r, p
}

// run drives one slot through all three acceptances and returns them.
func run(t *testing.T, r *memory.Recipient, s *slot, outcome uint8) [3]memory.Acceptance {
	t.Helper()
	var out [3]memory.Acceptance
	var err error
	if out[0], err = r.Prepare(s.prepare()); err != nil {
		t.Fatal(err)
	}
	var prepared *record.NormalRef
	if outcome == 1 {
		prepared = &out[0].Ref
	}
	if out[1], err = r.Choose(s.choose(outcome, prepared)); err != nil {
		t.Fatal(err)
	}
	if out[2], err = r.Result(s.resolve(outcome, out[1].Ref)); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRemoteOriginEmitsThreeAcceptances(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{})
	out := run(t, r, s, 1)
	targets := []record.NormalRef{s.grantRef, s.choiceRef, s.resultRef}
	durable := []uint64{0, s.choiceRef.Sequence, s.resultRef.Sequence}
	for i, a := range out {
		rec, p := decodeAcceptance(t, a)
		if rec.Creator != launchA || rec.Stream.Origin != nodeA || rec.Operation != s.grant.Operation {
			t.Fatalf("phase %d creator binding %+v", i+1, rec)
		}
		if p.Phase != uint8(i+1) || p.Grant != s.grantRef || p.Slot != s.grant.Slot || p.Recipient != launchA || p.Origin != s.grant.Origin || p.Target != targets[i] || p.DurableThrough != durable[i] {
			t.Fatalf("phase %d payload %+v", i+1, p)
		}
		if len(p.Dependencies) != 1 || p.Dependencies[0] != targets[i] {
			t.Fatalf("phase %d dependencies %v", i+1, p.Dependencies)
		}
	}
	h, ok := r.Holding(s.grantRef)
	if !ok || h.Phase != memory.ResultAccepted || h.Selected != s.selected() {
		t.Fatalf("holding %+v %v", h, ok)
	}
	if u := r.Usage(); u.Accepted != 3 || u.Used.Bytes == 0 {
		t.Fatalf("usage %+v", u)
	}
	// A repeated submission returns the original receipt, never a new one.
	again, err := r.Prepare(s.prepare())
	if err != nil || again.Ref != out[0].Ref {
		t.Fatalf("re-prepare after result: %v", err)
	}
}

func TestIdempotentPhasesReturnOriginalReceipts(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{})
	first, err := r.Prepare(s.prepare())
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.Prepare(s.prepare())
	if err != nil || second.Ref != first.Ref {
		t.Fatalf("duplicate prepare %v %v", second.Ref, err)
	}
	c := s.commit(first.Ref)
	one, err := r.Choose(c)
	if err != nil {
		t.Fatal(err)
	}
	two, err := r.Choose(c)
	if err != nil || two.Ref != one.Ref {
		t.Fatalf("duplicate choice %v", err)
	}
	if u := r.Usage(); u.Accepted != 2 {
		t.Fatalf("duplicates charged credits again: %+v", u)
	}
}

func TestCreditExhaustionRefusesBeforeAcceptance(t *testing.T) {
	w := newWorld(t)
	s := w.grant(grantOptions{})
	before := w.sequences[nodeA]
	r := recipient(t, w, options{limit: uint64(len(s.fragment)) - 1})
	if _, err := r.Prepare(s.prepare()); !errors.Is(err, memory.ErrCapacity) || !errors.Is(err, admission.ErrCapacity) {
		t.Fatalf("prepare over budget: %v", err)
	}
	if _, ok := r.Holding(s.grantRef); ok {
		t.Fatal("refused prepare left a holding")
	}
	if u := r.Usage(); u.Used != (admission.Resources{}) || u.Accepted != 0 {
		t.Fatalf("refused prepare kept credits %+v", u)
	}
	if w.sequences[nodeA] != before {
		t.Fatal("refused prepare allocated an acceptance position")
	}

	// Exhaustion at the CHOICE phase keeps the slot PREPARED and emits nothing.
	w2 := newWorld(t)
	s2 := w2.grant(grantOptions{})
	r2 := recipient(t, w2, options{limit: uint64(len(s2.fragment)) + 16})
	prepared, err := r2.Prepare(s2.prepare())
	if err != nil {
		t.Fatal(err)
	}
	seq := w2.sequences[nodeA]
	if _, err := r2.Choose(s2.commit(prepared.Ref)); !errors.Is(err, memory.ErrCapacity) {
		t.Fatalf("choice over budget: %v", err)
	}
	if h, _ := r2.Holding(s2.grantRef); h.Phase != memory.PreparedAccepted {
		t.Fatalf("phase after refused choice %v", h.Phase)
	}
	if w2.sequences[nodeA] != seq {
		t.Fatal("refused choice allocated an acceptance position")
	}
	if u := r2.Usage(); u.Accepted != 1 {
		t.Fatalf("refused choice changed obligations %+v", u)
	}
}

func TestReleaseRefusedOnDisconnect(t *testing.T) {
	w := newWorld(t)
	cov := &verifier{}
	r := recipient(t, w, options{coverage: cov})
	s := w.grant(grantOptions{})
	run(t, r, s, 1)
	used := r.Usage()
	if n := r.Disconnect(launchO); n != 1 {
		t.Fatalf("disconnect reported %d retained", n)
	}
	if u := r.Usage(); u != used {
		t.Fatalf("disconnect changed retention %+v -> %+v", used, u)
	}
	if _, ok := r.Holding(s.grantRef); !ok {
		t.Fatal("disconnect dropped the holding")
	}
}

func TestReleaseRefusedOnUnverifiedCoverage(t *testing.T) {
	w := newWorld(t)
	cov := &verifier{}
	r := recipient(t, w, options{coverage: cov})
	s := w.grant(grantOptions{})
	run(t, r, s, 1)
	used := r.Usage()
	short := s.coverage(launchC)
	short.Through, short.Last = s.choiceRef.Sequence, s.choiceRef
	foreign := s.coverage(launchC)
	foreign.Stream = stream(nodeC)
	for name, c := range map[string]record.SourceCoverage{
		"origin itself":     s.coverage(launchO),
		"short of result":   short,
		"other stream":      foreign,
		"last not the tail": {Stream: s.grant.Origin, Holder: launchC, Through: s.resultRef.Sequence, Last: s.choiceRef},
	} {
		if err := r.Release(s.grantRef, c); !errors.Is(err, memory.ErrCoverage) {
			t.Fatalf("%s: release %v", name, err)
		}
	}
	if cov.calls != 0 {
		t.Fatal("structurally invalid coverage reached the verifier")
	}
	cov.err = errors.New("unauthenticated assertion")
	if err := r.Release(s.grantRef, s.coverage(launchC)); !errors.Is(err, memory.ErrCoverage) {
		t.Fatalf("unverified coverage: %v", err)
	}
	if u := r.Usage(); u != used {
		t.Fatalf("refused release changed retention %+v", u)
	}
	cov.err = nil
	if err := r.Release(s.grantRef, s.coverage(launchC)); err != nil {
		t.Fatal(err)
	}
	if u := r.Usage(); u.Used != (admission.Resources{}) || u.Accepted != 0 {
		t.Fatalf("release kept credits %+v", u)
	}
	if _, ok := r.Holding(s.grantRef); ok {
		t.Fatal("released holding still present")
	}
}

func TestReleaseRequiresVerifierAndResultPhase(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{})
	run(t, r, s, 1)
	if err := r.Release(s.grantRef, s.coverage(launchC)); !errors.Is(err, memory.ErrCoverage) {
		t.Fatalf("release without a coverage verifier: %v", err)
	}
	w2 := newWorld(t)
	r2 := recipient(t, w2, options{coverage: &verifier{}})
	s2 := w2.grant(grantOptions{})
	if _, err := r2.Prepare(s2.prepare()); err != nil {
		t.Fatal(err)
	}
	c := record.SourceCoverage{Stream: s2.grant.Origin, Holder: launchC, Through: s2.fragmentRef.Sequence, Last: s2.fragmentRef}
	if err := r2.Release(s2.grantRef, c); !errors.Is(err, memory.ErrState) {
		t.Fatalf("release before RESULT: %v", err)
	}
}

func TestOwnerPartnerRejectsNonInstalledSequencer(t *testing.T) {
	w := newWorld(t)
	b := recipient(t, w, options{self: launchB})
	stale := w.grant(grantOptions{owner: true, sequencer: staleA})
	if _, err := b.Prepare(stale.prepare()); !errors.Is(err, memory.ErrAuthority) {
		t.Fatalf("grant from a non-installed sequencer: %v", err)
	}
	if u := b.Usage(); u.Used != (admission.Resources{}) {
		t.Fatalf("rejected grant charged credits %+v", u)
	}
	honest := w.grant(grantOptions{owner: true})
	out := run(t, b, honest, 1)
	rec, p := decodeAcceptance(t, out[0])
	if rec.Creator != launchB || p.Recipient != launchB {
		t.Fatalf("B acceptance creator %+v", rec.Creator)
	}
}

func TestRoleChecks(t *testing.T) {
	w := newWorld(t)
	// A remote-origin grant must not be counted by B.
	b := recipient(t, w, options{self: launchB})
	remote := w.grant(grantOptions{})
	if _, err := b.Prepare(remote.prepare()); !errors.Is(err, memory.ErrRole) {
		t.Fatalf("B accepting a remote-origin grant: %v", err)
	}
	// An owner-origin grant is never accepted by A itself.
	a := recipient(t, w, options{})
	owner := w.grant(grantOptions{owner: true})
	if _, err := a.Prepare(owner.prepare()); !errors.Is(err, memory.ErrRole) {
		t.Fatalf("A self-accepting an owner-origin grant: %v", err)
	}
	// A third replica is never a memory recipient of this authority.
	if _, err := memory.New(memory.Config{Self: launchC, Authority: remote.grant.Authority, Baseline: baseline, Limits: memoryLimits(1 << 20), Stream: w}); err == nil {
		t.Fatal("recipient for a node that is neither A nor B")
	}
}

func TestOrderAndSlotReservation(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	wrong := record.Hash(sha256.Sum256([]byte("other baseline")))
	if _, err := r.Prepare(w.grant(grantOptions{baseline: &wrong}).prepare()); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("serial 1 with a foreign baseline: %v", err)
	}
	first := w.grant(grantOptions{})
	prepared, err := r.Prepare(first.prepare())
	if err != nil {
		t.Fatal(err)
	}
	// A different grant for the reserved slot is equivocation.
	rival := w.grant(grantOptions{})
	if _, err := r.Prepare(rival.prepare()); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("second grant for slot 1: %v", err)
	}
	accepted, err := r.Choose(first.commit(prepared.Ref))
	if err != nil {
		t.Fatal(err)
	}
	// Before the predecessor's RESULT, no successor slot is reservable.
	early := w.grant(grantOptions{serial: 2, predecessor: &record.SelectedRef{Slot: first.grant.Slot, Certificate: fake(record.NormalSelectionKind)}})
	if _, err := r.Prepare(early.prepare()); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("successor before predecessor result: %v", err)
	}
	if _, err := r.Result(first.resolve(1, accepted.Ref)); err != nil {
		t.Fatal(err)
	}
	forged := first.selected()
	forged.Certificate = fake(record.NormalSelectionKind)
	if _, err := r.Prepare(w.grant(grantOptions{serial: 2, predecessor: &forged}).prepare()); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("successor naming a foreign predecessor: %v", err)
	}
	unseen := first.grant.Slot
	unseen.Serial = 2
	if _, err := r.Prepare(w.grant(grantOptions{serial: 3, predecessor: &record.SelectedRef{Slot: unseen, Certificate: fake(record.NormalSelectionKind)}}).prepare()); !errors.Is(err, memory.ErrOrder) {
		t.Fatalf("skipped serial: %v", err)
	}
	second := w.grant(grantOptions{serial: 2, predecessor: ptr(first.selected())})
	run(t, r, second, 1)
}

func ptr[T any](v T) *T { return &v }

// fake is a well-formed reference to sequencer bytes that were never created.
func fake(kind uint16) record.NormalRef {
	return record.NormalRef{Stream: stream(nodeA), Sequence: 999, Creator: launchA, Kind: kind, SHA256: sha256.Sum256([]byte("never created"))}
}

func TestCompleteDependenciesRequired(t *testing.T) {
	w := newWorld(t)
	depRef, depRaw := w.add(launchC, uuid(0xd0), record.OriginOpen{Segment: uuid(0xd1), MaximumBytes: 1 << 20})
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{dependencies: []record.NormalRef{depRef}})
	if _, err := r.Prepare(s.prepare()); !errors.Is(err, memory.ErrDependency) {
		t.Fatalf("missing dependency bytes: %v", err)
	}
	tampered := append([]byte(nil), depRaw...)
	tampered[len(tampered)-1] ^= 1
	if _, err := r.Prepare(memory.Prepare{Fragment: s.fragment, Dependencies: [][]byte{tampered}}); !errors.Is(err, memory.ErrDependency) {
		t.Fatalf("tampered dependency bytes: %v", err)
	}
	_, extra := w.add(launchB, uuid(0xd2), record.OriginOpen{Segment: uuid(0xd3), MaximumBytes: 1 << 20})
	if _, err := r.Prepare(memory.Prepare{Fragment: s.fragment, Dependencies: [][]byte{depRaw, extra}}); !errors.Is(err, memory.ErrDependency) {
		t.Fatalf("unreferenced dependency bytes: %v", err)
	}
	if u := r.Usage(); u.Used != (admission.Resources{}) {
		t.Fatalf("refused prepares charged credits %+v", u)
	}
	if _, err := r.Prepare(memory.Prepare{Fragment: s.fragment, Dependencies: [][]byte{depRaw}}); err != nil {
		t.Fatal(err)
	}
	h, _ := r.Holding(s.grantRef)
	if h.Bytes != uint64(len(s.fragment)+len(depRaw)) {
		t.Fatalf("owned bytes %d", h.Bytes)
	}
	// The recipient owns copies: changing the caller's buffers changes nothing.
	depRaw[0] ^= 0xff
	s.fragment[0] ^= 0xff
	if _, err := r.Prepare(memory.Prepare{Fragment: s.fragment}); err == nil {
		t.Fatal("mutated fragment accepted")
	}
	s.fragment[0] ^= 0xff
	if _, err := r.Prepare(memory.Prepare{Fragment: s.fragment}); err != nil {
		t.Fatalf("idempotent prepare after owning dependencies: %v", err)
	}
}

func TestChoiceChecks(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{})
	if _, err := r.Choose(memory.Choice{Grant: s.grantRef}); !errors.Is(err, memory.ErrState) {
		t.Fatalf("choice before prepare: %v", err)
	}
	prepared, err := r.Prepare(s.prepare())
	if err != nil {
		t.Fatal(err)
	}
	// COMMIT must name this recipient's exact PREPARED acceptance.
	if _, err := r.Choose(s.commit(fake(record.NormalAcceptanceKind))); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("commit naming another prepared ref: %v", err)
	}
	c := s.commit(prepared.Ref)
	short := c
	short.Durable.Through, short.Durable.Last = s.fragmentRef.Sequence, s.fragmentRef
	if _, err := r.Choose(short); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("durable assertion short of the choice: %v", err)
	}
	if _, err := r.Choose(c); err != nil {
		t.Fatal(err)
	}
	// The other choice for the same grant is equivocation, never a replacement.
	if _, err := r.Choose(s.choose(2, nil)); !errors.Is(err, memory.ErrConflict) {
		t.Fatalf("DECLINE after COMMIT: %v", err)
	}
}

func TestDeclineResolvesNoEffect(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{})
	out := run(t, r, s, 2)
	_, p := decodeAcceptance(t, out[1])
	if p.Target != s.choiceRef {
		t.Fatal("CHOICE acceptance does not retain the exact DECLINE")
	}
	h, _ := r.Holding(s.grantRef)
	if h.Outcome != 2 || h.Phase != memory.ResultAccepted {
		t.Fatalf("holding %+v", h)
	}
	// A COMMIT-valued result for a declined slot is refused.
	w2 := newWorld(t)
	r2 := recipient(t, w2, options{})
	s2 := w2.grant(grantOptions{})
	if _, err := r2.Prepare(s2.prepare()); err != nil {
		t.Fatal(err)
	}
	accepted, err := r2.Choose(s2.choose(2, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Result(s2.resolve(1, accepted.Ref)); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("COMMIT selection for a DECLINE: %v", err)
	}
}

func TestResultChecks(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{})
	prepared, err := r.Prepare(s.prepare())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Choose(s.commit(prepared.Ref)); err != nil {
		t.Fatal(err)
	}
	// The selection must cite this recipient's CHOICE acceptance.
	if _, err := r.Result(s.resolve(1, prepared.Ref)); !errors.Is(err, memory.ErrInvalid) {
		t.Fatalf("selection citing the PREPARED acceptance: %v", err)
	}
	if h, _ := r.Holding(s.grantRef); h.Phase != memory.ChoiceAccepted {
		t.Fatalf("phase after refused result %v", h.Phase)
	}
}

func TestTransferIsTheOnlyOtherRelease(t *testing.T) {
	w := newWorld(t)
	r := recipient(t, w, options{})
	s := w.grant(grantOptions{})
	if _, err := r.Prepare(s.prepare()); err != nil {
		t.Fatal(err)
	}
	if err := r.Transfer(s.grantRef, launchC, []byte("handoff")); !errors.Is(err, memory.ErrTransfer) {
		t.Fatalf("transfer without a verifier: %v", err)
	}
	tv := &verifier{}
	w2 := newWorld(t)
	r2 := recipient(t, w2, options{transfer: tv})
	s2 := w2.grant(grantOptions{})
	p2, err := r2.Prepare(s2.prepare())
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []record.Launch{launchA, launchO} {
		if err := r2.Transfer(s2.grantRef, target, []byte("handoff")); !errors.Is(err, memory.ErrTransfer) {
			t.Fatalf("transfer to %v: %v", target, err)
		}
	}
	tv.err = errors.New("unprotected")
	if err := r2.Transfer(s2.grantRef, launchC, []byte("handoff")); !errors.Is(err, memory.ErrTransfer) {
		t.Fatalf("unprotected transfer: %v", err)
	}
	tv.err = nil
	if err := r2.Transfer(s2.grantRef, launchC, []byte("handoff")); err != nil {
		t.Fatal(err)
	}
	if u := r2.Usage(); u.Used != (admission.Resources{}) {
		t.Fatalf("transfer kept credits %+v", u)
	}
	if _, err := r2.Choose(s2.commit(p2.Ref)); !errors.Is(err, memory.ErrTransferred) {
		t.Fatalf("choice after transfer: %v", err)
	}
}
