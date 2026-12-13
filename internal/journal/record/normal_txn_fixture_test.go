package record

import (
	"bytes"
	"crypto/sha256"
	"sort"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// txnWorld builds one closure authority over two volumes and protects phase
// grants with the exact P1-P7 exchange of the SN20 phase rule. O is an
// outside-placement origin, so M is A.
type txnWorld struct {
	a       NormalAuthority
	hash    Hash
	o       Launch
	frames  map[NormalRef][]byte
	records map[NormalRef]NormalRecord
	nodes   map[NormalRef]RecoveryNode
	seq     map[OriginStream]uint64
	serial  uint64
	prev    *SelectedRef
	ops     byte
	// opFor replaces the operation UUID of the next issued phase grant of a
	// kind; reorder writes the next selection below its CHOICE_ACCEPT in A's
	// stream. Both exist only to build negatives.
	opFor   map[uint16]UUID
	reorder bool
}

var (
	txnV1 = fixtureUUID(0x11)
	txnV2 = fixtureUUID(0x12)
)

func newTxnWorld(t testing.TB) *txnWorld {
	t.Helper()
	replicas := []UUID{fixtureUUID(0x44), fixtureUUID(0x66), fixtureUUID(0x88)}
	a := NormalAuthority{Cluster: fixtureUUID(1), Registry: fixtureUUID(2), RegistryRevision: 1, RecoveryGeneration: fixtureUUID(3), Closure: fixtureUUID(4), ManifestVersion: 1,
		Admitted: []UUID{fixtureUUID(0x44), fixtureUUID(0x66), fixtureUUID(0x88), fixtureUUID(0xaa)},
		Volumes: []NormalVolume{
			{Volume: txnV1, Generation: fixtureUUID(0x22), Configuration: fixtureUUID(0x33), Epoch: 7, Replicas: replicas},
			{Volume: txnV2, Generation: fixtureUUID(0x23), Configuration: fixtureUUID(0x34), Epoch: 7, Replicas: replicas},
		},
		Sequencer: Launch{fixtureUUID(0x44), fixtureUUID(0x55)}, OwnerPartner: Launch{fixtureUUID(0x66), fixtureUUID(0x77)}, FenceLineage: []Hash{sha256.Sum256([]byte("positive fence lineage"))}}
	h, err := NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return &txnWorld{a: a, hash: h, o: Launch{fixtureUUID(0xaa), fixtureUUID(0xac)}, frames: map[NormalRef][]byte{}, records: map[NormalRef]NormalRecord{}, nodes: map[NormalRef]RecoveryNode{}, seq: map[OriginStream]uint64{}}
}

func (w *txnWorld) stream(volume UUID, origin, journal UUID) OriginStream {
	for _, v := range w.a.Volumes {
		if v.Volume == volume {
			return OriginStream{w.a.Cluster, volume, v.Generation, v.Configuration, v.Epoch, origin, journal}
		}
	}
	panic("volume outside authority")
}

func (w *txnWorld) aStream(volume UUID) OriginStream {
	return w.stream(volume, w.a.Sequencer.Node, fixtureUUID(0xb0))
}

func (w *txnWorld) oStream(volume UUID) OriginStream {
	return w.stream(volume, w.o.Node, fixtureUUID(0xab))
}

func (w *txnWorld) freshOp() UUID {
	w.ops++
	return UUID{0xe0, w.ops, 1, 1, 1, 1, 0x41, 1, 0x81, 1, 1, 1, 1, 1, 1, 1}
}

// header is the TxnSlot of the next serial in the closure chain.
func (w *txnWorld) header(volume UUID) TxnSlot {
	return TxnSlot{Authority: w.a, Slot: OrderedSlot{w.hash, w.a.Sequencer, w.serial + 1}, Predecessor: w.prev, Baseline: sha256.Sum256([]byte("verified baseline")), Origin: w.oStream(volume), OriginLaunch: w.o, Recipient: w.a.Sequencer, NoEffectResult: GrantResult{Code: 1}}
}

// txnSortedRefs returns refs deduplicated and in set-key order.
func txnSortedRefs(refs []NormalRef) []NormalRef {
	set := map[NormalRef]bool{}
	out := []NormalRef{}
	for _, r := range refs {
		if !set[r] {
			set[r] = true
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		x, _ := sortKey(out[i])
		y, _ := sortKey(out[j])
		return bytes.Compare(x, y) < 0
	})
	return out
}

// add encodes r in the next sequence of its stream and declares exactly its
// typed dependencies.
func (w *txnWorld) add(t testing.TB, r NormalRecord) NormalRef {
	t.Helper()
	w.seq[r.Stream]++
	r.Sequence = w.seq[r.Stream]
	b, err := EncodeNormal(r)
	if err != nil {
		t.Fatalf("encode %T: %v", r.Payload, err)
	}
	ref, err := NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	w.frames[ref], w.records[ref] = b, r
	w.nodes[ref] = RecoveryNode{ref, txnSortedRefs(normalDependencies(r.Payload))}
	return ref
}

func (w *txnWorld) atA(volume, op UUID, payload any) NormalRecord {
	return NormalRecord{Stream: w.aStream(volume), Operation: op, Creator: w.a.Sequencer, Payload: payload}
}

func (w *txnWorld) atO(volume, op UUID, payload any) NormalRecord {
	return NormalRecord{Stream: w.oStream(volume), Operation: op, Creator: w.o, Payload: payload}
}

// issue is P1: A orders the phase grant in the next serial.
func (w *txnWorld) issue(t testing.TB, volume, op UUID, payload any) NormalRef {
	t.Helper()
	w.serial++
	if o, ok := w.opFor[normalKind(payload)]; ok {
		op = o
	}
	return w.add(t, w.atA(volume, op, payload))
}

// protect runs P2-P7 for grant with the given origin choice (COMMIT or
// DECLINE) and returns its selection and result.
func (w *txnWorld) protect(t testing.TB, grant NormalRef, choiceValue uint8) (SelectedRef, NormalRef) {
	t.Helper()
	r := w.records[grant]
	g, _ := grantOf(r)
	volume, op := g.Origin.Volume, r.Operation
	var prepared *NormalRef
	if choiceValue == 1 {
		p := w.add(t, w.atA(volume, op, MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: 1, Target: grant, Dependencies: []NormalRef{grant}}))
		prepared = &p
	}
	fragment := w.add(t, w.atO(volume, op, OriginFragment{w.frames[grant]}))
	choice := w.add(t, w.atO(volume, op, OriginChoice{Grant: grant, Slot: g.Slot, Choice: choiceValue, Prepared: prepared, Fragment: []NormalRef{fragment}}))
	a := w.aStream(volume)
	base := w.seq[a]
	if w.reorder {
		w.seq[a] += 4
	}
	accepted := w.add(t, w.atA(volume, op, MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: 2, Target: choice, DurableThrough: choice.Sequence, Dependencies: []NormalRef{choice}}))
	if w.reorder {
		w.seq[a], w.reorder = base+1, false
	}
	selection := w.add(t, w.atA(volume, op, SlotSelection{Grant: grant, Slot: g.Slot, Predecessor: g.Predecessor, Outcome: choiceValue, Choice: choice, Acceptance: accepted, Volumes: []UUID{volume}}))
	selected := SelectedRef{g.Slot, selection}
	value := g.Result
	if choiceValue == 2 {
		value = g.NoEffectResult
	}
	result := w.add(t, w.atO(volume, op, NormalResult{Grant: grant, Selected: selected, Value: value}))
	w.add(t, w.atA(volume, op, MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: 3, Target: result, DurableThrough: result.Sequence, Dependencies: []NormalRef{result}}))
	w.prev = &selected
	return selected, result
}

// phase issues and protects one phase grant built from its header.
func (w *txnWorld) phase(t testing.TB, volume, op UUID, build func(TxnSlot) any) (NormalRef, SelectedRef, NormalRef) {
	t.Helper()
	grant := w.issue(t, volume, op, build(w.header(volume)))
	selected, result := w.protect(t, grant, 1)
	return grant, selected, result
}

func (w *txnWorld) recovery() NormalRecovery {
	graph := make([]RecoveryNode, 0, len(w.nodes))
	for _, n := range w.nodes {
		graph = append(graph, n)
	}
	sort.Slice(graph, func(i, j int) bool {
		x, _ := sortKey(graph[i])
		y, _ := sortKey(graph[j])
		return bytes.Compare(x, y) < 0
	})
	return NormalRecovery{Authority: w.a, IssuedThrough: w.serial, Selected: w.prev, Graph: graph}
}

// txnRefs names the frames of one built transaction.
type txnRefs struct {
	op                                        UUID
	id                                        TxnID
	session, claim, bind, affinity1           NormalRef
	affinity2, coord, part, prep1, prep2      NormalRef
	decision, install1, install2, barrier     NormalRef
	complete, result                          NormalRef
	prep1Sel, prep2Sel, decisionSel, inst1Sel SelectedRef
	inst2Sel                                  SelectedRef
	decisionResult                            NormalRef
	outcome                                   TxnOutcome
}

// txnTweaks lets a negative case change one payload just before it is issued.
type txnTweaks map[uint16]func(any) any

func (tw txnTweaks) apply(kind uint16, p any) any {
	if f := tw[kind]; f != nil {
		return f(p)
	}
	return p
}

func txnRequest(w *txnWorld) (OriginalRequest, TxnID) {
	id := RequestID{Session: fsapi.SessionID{Principal: Principal{Realm: fixtureUUID(0x11), Subject: "u"}, Anchor: txnV1, Nonce: fixtureUUID(0x33)}, Number: 1}
	o := OriginalRequest{Version: 1, ID: id, Operation: 1, Source: Endpoint{Volume: txnV1, View: fixtureUUID(0x55), Components: []string{"a"}}, Destination: Endpoint{Volume: txnV2, View: fixtureUUID(0x55), Components: []string{"b"}}, Replacement: 1}
	b, err := marshal(o)
	if err != nil {
		panic(err)
	}
	return o, TxnID{id, sha256.Sum256(b)}
}

func txnIntent() Intent {
	return Intent{Kind: 7, Arguments: Rename{SourceParent: fixtureParent(), SourceName: "a", Source: fixtureObject(), DestinationParent: ObjectID{Home: txnV2, Allocation: fixtureParent().Allocation}, DestinationName: "b", Policy: 1, Noop: true}}
}

// txnPrepRedo is participant-local redo for volume; V2 adds a foreign
// reference from a V1 directory to its object, which TxnHome indexes.
func txnPrepRedo(volume UUID) Redo {
	if volume == txnV1 {
		return Redo{}
	}
	object := ObjectID{Home: txnV2, Allocation: fixtureObject().Allocation}
	return Redo{Ledgers: []LedgerEdit{{Object: object, ExpectedRevision: 1, ResultingRevision: 2, ExpectedNlink: 1, ResultingNlink: 2, Add: []Reference{{Parent: fixtureParent(), Name: "b", EntryRevision: 1}}}}}
}

func redoHash(r Redo) Hash {
	b, err := marshal(r)
	if err != nil {
		panic(err)
	}
	return sha256.Sum256(b)
}

// buildTxn records one complete committed rename from V1 to V2: session,
// affinity on both members, claim, bind, both begins, both prepares, the
// decision, both installs, the barrier, COMPLETE and the anchor's result.
func buildTxn(t testing.TB, w *txnWorld, tw txnTweaks) txnRefs {
	t.Helper()
	x := txnRefs{op: w.freshOp()}
	original, id := txnRequest(w)
	x.id = id
	creds := Credentials{UID: 1000, GID: 1000}
	x.session, _, _ = w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any {
		return tw.apply(TxnSessionKind, TxnSession{Header: h, Principal: id.Request.Session.Principal, Anchor: txnV1, Nonce: id.Request.Session.Nonce, State: TxnSessionOpen, Credentials: creds})
	})
	buildAffinity(t, w, tw, &x)
	x.claim, _, _ = w.phase(t, txnV1, x.op, func(h TxnSlot) any {
		return tw.apply(TxnClaimKind, TxnClaim{Header: h, ID: id, Session: x.session, Original: original, Credentials: creds})
	})
	x.bind, _, _ = w.phase(t, txnV1, x.op, func(h TxnSlot) any {
		return tw.apply(TxnBindKind, TxnBind{Header: h, ID: id, Claim: x.claim, Affinity: x.affinity1, Coordinator: txnV1, Participants: []UUID{txnV1, txnV2}, Intent: txnIntent(), Credentials: creds})
	})
	buildBegins(t, w, tw, &x)
	buildPrepares(t, w, tw, &x)
	x.decision, x.decisionSel, x.decisionResult = w.phase(t, txnV1, x.op, func(h TxnSlot) any {
		return tw.apply(TxnDecisionKind, TxnDecision{Header: h, ID: id, Begin: x.coord, Term: 1, Outcome: TxnCommit, Prepares: []TxnPrepareRef{
			{txnV1, x.prep1, x.prep1Sel, redoHash(txnPrepRedo(txnV1))}, {txnV2, x.prep2, x.prep2Sel, redoHash(txnPrepRedo(txnV2))}}})
	})
	buildInstalls(t, w, tw, &x)
	buildFinish(t, w, tw, &x)
	return x
}

func buildAffinity(t testing.TB, w *txnWorld, tw txnTweaks, x *txnRefs) {
	t.Helper()
	cuts := []NormalCut{{txnV1, *w.prev}, {txnV2, *w.prev}}
	body := func(h TxnSlot) TxnAffinity {
		return TxnAffinity{Header: h, Closure: w.a.Closure, ManifestVersion: 1, Members: []UUID{txnV1, txnV2}, Cuts: cuts}
	}
	x.affinity1, _, _ = w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any { return body(h) })
	x.affinity2, _, _ = w.phase(t, txnV2, w.freshOp(), func(h TxnSlot) any { return tw.apply(TxnAffinityKind, body(h)) })
}

func buildBegins(t testing.TB, w *txnWorld, tw txnTweaks, x *txnRefs) {
	t.Helper()
	begin := func(h TxnSlot, role uint8, previous *NormalRef) TxnBegin {
		return TxnBegin{Header: h, ID: x.id, Bind: x.bind, Role: role, Coordinator: txnV1, Term: 1, Participants: []UUID{txnV1, txnV2}, Affinity: x.affinity1, Begin: previous}
	}
	x.coord, _, _ = w.phase(t, txnV1, x.op, func(h TxnSlot) any { return begin(h, TxnRoleCoordinator, nil) })
	coord := x.coord
	x.part, _, _ = w.phase(t, txnV2, x.op, func(h TxnSlot) any {
		return tw.apply(TxnBeginKind, begin(h, TxnRoleParticipant, &coord))
	})
}

func buildPrepares(t testing.TB, w *txnWorld, tw txnTweaks, x *txnRefs) {
	t.Helper()
	prepared := func(h TxnSlot, volume UUID, begin NormalRef) any {
		redo := txnPrepRedo(volume)
		return tw.apply(TxnPreparedKind, TxnPrepared{Header: h, ID: x.id, Begin: begin, Coordinator: txnV1, Term: 1, Redo: redo, RedoSHA256: redoHash(redo)})
	}
	x.prep1, x.prep1Sel, _ = w.phase(t, txnV1, x.op, func(h TxnSlot) any { return prepared(h, txnV1, x.coord) })
	x.prep2, x.prep2Sel, _ = w.phase(t, txnV2, x.op, func(h TxnSlot) any { return prepared(h, txnV2, x.part) })
}

func buildInstalls(t testing.TB, w *txnWorld, tw txnTweaks, x *txnRefs) {
	t.Helper()
	install := func(h TxnSlot, prepared NormalRef) any {
		return tw.apply(TxnInstallKind, TxnInstall{Header: h, ID: x.id, Decision: x.decision, DecisionSelected: x.decisionSel, DecisionResult: x.decisionResult, Outcome: TxnCommit, Prepared: &prepared})
	}
	x.install1, x.inst1Sel, _ = w.phase(t, txnV1, x.op, func(h TxnSlot) any { return install(h, x.prep1) })
	x.install2, x.inst2Sel, _ = w.phase(t, txnV2, x.op, func(h TxnSlot) any { return install(h, x.prep2) })
}

func buildFinish(t testing.TB, w *txnWorld, tw txnTweaks, x *txnRefs) {
	t.Helper()
	cuts := []NormalCut{{txnV1, x.inst1Sel}, {txnV2, x.inst2Sel}}
	x.barrier, _, _ = w.phase(t, txnV1, x.op, func(h TxnSlot) any {
		return tw.apply(TxnViewBarrierKind, TxnViewBarrier{Header: h, ID: x.id, Decision: x.decision, Installs: []TxnInstallRef{{txnV1, x.install1, x.inst1Sel}, {txnV2, x.install2, x.inst2Sel}}, Cuts: cuts, Domains: []TxnDomain{{fixtureUUID(0xd1), TxnDomainView, sha256.Sum256([]byte("view ack"))}}, Generation: 1})
	})
	source := fixtureObject()
	x.outcome = TxnOutcome{Outcome: TxnCommitted, Source: &source, Committed: cuts, Generation: 1}
	x.complete, _, _ = w.phase(t, txnV1, x.op, func(h TxnSlot) any {
		return tw.apply(TxnCompleteKind, TxnComplete{Header: h, ID: x.id, Decision: x.decision, Barrier: x.barrier, Outcome: x.outcome})
	})
	bind, complete := x.bind, x.complete
	x.result, _, _ = w.phase(t, txnV1, x.op, func(h TxnSlot) any {
		return tw.apply(TxnResultKind, TxnResult{Header: h, ID: x.id, Claim: x.claim, Bind: &bind, Complete: &complete, Outcome: x.outcome})
	})
}
