package verify_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

func uuid(b byte) record.UUID {
	var id record.UUID
	for i := range id {
		id[i] = b
	}
	return id
}

var (
	nodeA, nodeB, nodeO = uuid(0x44), uuid(0x66), uuid(0xaa)
	launchA             = record.Launch{Node: nodeA, Incarnation: uuid(0x55)}
	launchB             = record.Launch{Node: nodeB, Incarnation: uuid(0x77)}
	launchO             = record.Launch{Node: nodeO, Incarnation: uuid(0xac)}
)

func authority(t *testing.T) (record.NormalAuthority, record.Hash) {
	t.Helper()
	a := record.NormalAuthority{Cluster: uuid(1), Registry: uuid(2), RegistryRevision: 1, RecoveryGeneration: uuid(3), Closure: uuid(4), ManifestVersion: 1,
		Admitted:  []record.UUID{nodeA, nodeB, uuid(0x88), nodeO},
		Volumes:   []record.NormalVolume{{Volume: uuid(0x11), Generation: uuid(0x22), Configuration: uuid(0x33), Epoch: 7, Replicas: []record.UUID{nodeA, nodeB, uuid(0x88)}}},
		Sequencer: launchA, OwnerPartner: launchB, FenceLineage: []record.Hash{sha256.Sum256([]byte("fence"))}}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return a, h
}

func stream(a record.NormalAuthority, node record.UUID) record.OriginStream {
	return record.OriginStream{Cluster: a.Cluster, Volume: uuid(0x11), Generation: uuid(0x22), Configuration: uuid(0x33), Epoch: 7, Origin: node, Journal: record.UUID{node[0], 0xb0, 0, 0, 0, 0, 0x40, 0, 0x80, 0, 0, 0, 0, 0, 0, 1}}
}

func mutation() record.Mutation {
	tm := record.Time{Seconds: -1, Nanoseconds: 123456789}
	object := record.ObjectID{Home: uuid(0x11), Allocation: record.UUID{0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x47, 0x77, 0x87, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77}}
	after := record.Metadata{Revision: 4, Type: 1, UID: 1000, GID: 1000, Mode: 0644, Size: 5, Nlink: 1, Atime: tm, Mtime: tm, Ctime: tm}
	chosen := []record.ObjectEdit{{Object: object, ExpectedRevision: 3, After: after}}
	return record.Mutation{Intent: record.Intent{Kind: 8, Arguments: record.Write{Object: object, Offset: 2, Data: []byte{0, 255, 65}}, SelectedMetadata: chosen}, Redo: record.Redo{Objects: chosen},
		Authorizations: []record.Authorization{{Object: object, ObjectRevision: 3, View: uuid(0x88), PolicyRevision: 1, Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}}}}
}

// options alter one honest chain to model a specific forged or missing fact.
type options struct {
	owner, decline bool
	acceptBy       *record.Launch             // COMMIT_ACCEPT creator/recipient instead of M
	prev           *chain                     // selected predecessor slot sharing frames
	choiceBy       *record.Launch             // choice creator instead of O's launch
	resultBy       *record.Launch             // result creator instead of O's launch
	tweak          func(*record.NormalRecord) // edits each record before encoding
}

// claimFor derives a distinct operation identity per slot serial, because
// normal3 allows one grant per operation.
func claimFor(serial uint64) record.UUID {
	id := uuid(0xad)
	binary.BigEndian.PutUint64(id[8:], serial)
	return id
}

type chain struct {
	authority                                  record.NormalAuthority
	stage                                      logicalview.Stage
	frames                                     verify.FrameMap
	choice, prepared, accepted, result, resAcc record.NormalRef
	fragment                                   record.NormalRef
	evidence                                   logicalview.Evidence
	sequences                                  map[record.UUID]uint64
	own                                        []record.NormalRef // frames this slot created
	tweak                                      func(*record.NormalRecord)
}

func (c *chain) add(t *testing.T, creator record.Launch, payload any) record.NormalRef {
	t.Helper()
	c.sequences[creator.Node]++
	r := record.NormalRecord{Stream: stream(c.authority, creator.Node), Sequence: c.sequences[creator.Node], Operation: c.stage.Claim, Creator: creator, Payload: payload}
	if c.tweak != nil {
		c.tweak(&r)
	}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	c.frames[ref] = raw
	c.own = append(c.own, ref)
	return ref
}

func build(t *testing.T, o options) *chain {
	t.Helper()
	a, h := authority(t)
	origin, recipient := launchO, launchA
	if o.owner {
		origin, recipient = launchA, launchB
	}
	c := &chain{authority: a, frames: verify.FrameMap{}, sequences: map[record.UUID]uint64{}, tweak: o.tweak}
	c.stage = logicalview.Stage{Slot: record.OrderedSlot{Authority: h, Sequencer: launchA, Serial: 1}, Origin: stream(a, origin.Node), OriginLaunch: origin, Recipient: recipient, Intent: []byte("intent")}
	if o.prev != nil {
		c.frames, c.sequences = o.prev.frames, o.prev.sequences
		c.stage.Slot.Serial, c.stage.Previous = o.prev.stage.Slot.Serial+1, &o.prev.evidence.Selected
	}
	c.stage.Claim = claimFor(c.stage.Slot.Serial)
	m := mutation()
	document := record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uuid(0x11), Subject: "u"}, Anchor: uuid(0x22), Nonce: uuid(0x33)}, Number: c.stage.Slot.Serial}, NamespaceVolume: uuid(0x11), View: uuid(0x55), Intent: m.Intent}}
	g := record.NormalGrant{Authority: a, Slot: c.stage.Slot, Predecessor: c.stage.Previous, Baseline: sha256.Sum256([]byte("baseline")), Origin: c.stage.Origin, OriginLaunch: origin, Recipient: recipient, Operation: c.stage.Claim, Document: document, Credentials: m.Authorizations[0].Credentials, Mutation: m, Result: record.GrantResult{AcceptedBytes: 3}, NoEffectResult: record.GrantResult{Code: 1}}
	grant := c.add(t, launchA, g)
	c.fragment = c.add(t, origin, record.OriginFragment{GrantBytes: c.frames[grant]})
	c.prepared = c.add(t, recipient, record.MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: recipient, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}})
	outcome, prepared, value := uint8(1), &c.prepared, g.Result
	if o.decline {
		outcome, prepared, value = 2, nil, g.NoEffectResult
	}
	chooser, resulter := origin, origin
	if o.choiceBy != nil {
		chooser = *o.choiceBy
	}
	if o.resultBy != nil {
		resulter = *o.resultBy
	}
	c.choice = c.add(t, chooser, record.OriginChoice{Grant: grant, Slot: g.Slot, Choice: outcome, Prepared: prepared, Fragment: []record.NormalRef{c.fragment}})
	acceptor := recipient
	if o.acceptBy != nil {
		acceptor = *o.acceptBy
	}
	c.accepted = c.add(t, acceptor, record.MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: acceptor, Phase: 2, Target: c.choice, DurableThrough: c.choice.Sequence, Dependencies: []record.NormalRef{c.choice}})
	selection := c.add(t, launchA, record.SlotSelection{Grant: grant, Slot: g.Slot, Predecessor: g.Predecessor, Outcome: outcome, Choice: c.choice, Acceptance: c.accepted, Volumes: []record.UUID{g.Origin.Volume}})
	cut := record.SelectedRef{Slot: g.Slot, Certificate: selection}
	c.result = c.add(t, resulter, record.NormalResult{Grant: grant, Selected: cut, Value: value})
	c.resAcc = c.add(t, recipient, record.MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: recipient, Phase: 3, Target: c.result, DurableThrough: c.result.Sequence, Dependencies: []record.NormalRef{c.result}})
	c.evidence = logicalview.Evidence{NoEffect: o.decline, Digest: sha256.Sum256([]byte("digest")), Selected: cut,
		Sources:     []record.SourceCoverage{{Stream: g.Origin, Holder: origin, Through: c.result.Sequence, Last: c.result}},
		Acceptances: []record.NormalRef{c.accepted, c.resAcc}, Result: c.frames[c.result], Proof: []byte("fixture")}
	return c
}

func (c *chain) verifier(t *testing.T) *verify.Verifier {
	t.Helper()
	v, err := verify.New(verify.Config{Authority: c.authority, Frames: c.frames, Trusted: c.stage.Previous})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (c *chain) check(t *testing.T, phase logicalview.Phase) error {
	t.Helper()
	return c.verifier(t).Check(context.Background(), logicalview.Check{Phase: phase, Authority: c.authority, Stage: c.stage, Evidence: c.evidence})
}

func TestHonestChainsPassAllThreePhases(t *testing.T) {
	for _, o := range []options{{}, {owner: true}, {decline: true}, {owner: true, decline: true}} {
		c := build(t, o)
		for _, phase := range []logicalview.Phase{logicalview.Candidate, logicalview.Selection, logicalview.Publication} {
			if err := c.check(t, phase); err != nil {
				t.Fatalf("owner=%v decline=%v phase=%d: %v", o.owner, o.decline, phase, err)
			}
		}
	}
}

func TestSelfMemoryRejected(t *testing.T) {
	// The codec cannot encode an acceptance whose recipient is the origin, so
	// self-counting arrives as O's own durable frame offered as acceptance.
	c := build(t, options{})
	c.evidence.Acceptances = []record.NormalRef{c.choice, c.resAcc}
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("origin-created frame counted as memory retention: %v", err)
	}
	c = build(t, options{})
	c.stage.Recipient = launchO
	for _, phase := range []logicalview.Phase{logicalview.Candidate, logicalview.Selection} {
		if err := c.check(t, phase); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("phase %d accepted O as its own recipient: %v", phase, err)
		}
	}
	// O=A cannot count A as its own memory recipient either.
	c = build(t, options{owner: true})
	c.stage.Recipient = launchA
	for _, phase := range []logicalview.Phase{logicalview.Candidate, logicalview.Selection} {
		if err := c.check(t, phase); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("phase %d accepted O=M: %v", phase, err)
		}
	}
}

func TestBSubstitutedForARejected(t *testing.T) {
	c := build(t, options{acceptBy: &launchB})
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("B's COMMIT_ACCEPT accepted for a remote origin: %v", err)
	}
	c = build(t, options{})
	c.stage.Recipient = launchB
	for _, phase := range []logicalview.Phase{logicalview.Candidate, logicalview.Selection} {
		if err := c.check(t, phase); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("phase %d accepted B as remote-origin recipient: %v", phase, err)
		}
	}
}

func TestMissingCommitAcceptRejected(t *testing.T) {
	c := build(t, options{})
	c.evidence.Acceptances = []record.NormalRef{c.prepared, c.resAcc}
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("selection without the COMMIT_ACCEPT in evidence: %v", err)
	}
	c = build(t, options{})
	delete(c.frames, c.accepted)
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("missing COMMIT_ACCEPT bytes: %v", err)
	}
}

func TestNoEffectOnlyFromDurableDecline(t *testing.T) {
	c := build(t, options{})
	c.evidence.NoEffect = true
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("NO_EFFECT from a COMMIT choice: %v", err)
	}
	c = build(t, options{decline: true})
	c.evidence.NoEffect = false
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("COMMIT effects from a DECLINE choice: %v", err)
	}
	c = build(t, options{decline: true})
	c.evidence.Sources[0].Through = c.choice.Sequence - 1
	c.evidence.Sources[0].Last = record.NormalRef{Stream: c.choice.Stream, Sequence: c.choice.Sequence - 1, Creator: c.choice.Creator, Kind: record.NormalFragmentKind, SHA256: sha256.Sum256([]byte("x"))}
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("NO_EFFECT from a non-durable DECLINE: %v", err)
	}
	c = build(t, options{decline: true})
	c.evidence.Sources[0].Holder = launchA
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("NO_EFFECT from DECLINE durability held only by A: %v", err)
	}
}

func TestPublicationRequiresProtectedResultAndEmptyDomains(t *testing.T) {
	c := build(t, options{})
	c.evidence.Acceptances = []record.NormalRef{c.accepted}
	if err := c.check(t, logicalview.Publication); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("publication without RESULT_ACCEPT: %v", err)
	}
	c = build(t, options{})
	c.evidence.Result = nil
	if err := c.check(t, logicalview.Publication); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("publication without result bytes: %v", err)
	}
	c = build(t, options{})
	c.evidence.Sources[0].Through, c.evidence.Sources[0].Last = c.choice.Sequence, c.choice
	if err := c.check(t, logicalview.Publication); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("publication of a non-durable result: %v", err)
	}
	c = build(t, options{})
	domain := logicalview.Domain{ID: uuid(0x91), Session: uuid(0x92)}
	c.evidence.Acks = []logicalview.Domain{domain}
	err := c.verifier(t).Check(context.Background(), logicalview.Check{Phase: logicalview.Publication, Authority: c.authority, Stage: c.stage, Evidence: c.evidence, Domains: []logicalview.Domain{domain}})
	if !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("mounted-domain publication before G-08: %v", err)
	}
}

func TestAuthorityAndPhaseFailClosed(t *testing.T) {
	c := build(t, options{})
	other := c.authority
	other.RegistryRevision++
	err := c.verifier(t).Check(context.Background(), logicalview.Check{Phase: logicalview.Selection, Authority: other, Stage: c.stage, Evidence: c.evidence})
	if !errors.Is(err, fsapi.Stale) {
		t.Fatalf("foreign authority: %v", err)
	}
	if err := c.check(t, logicalview.ReadObservation); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("undelegated phase: %v", err)
	}
	if _, err := verify.New(verify.Config{Authority: c.authority}); err == nil {
		t.Fatal("verifier without retained frames")
	}
}

func TestPredecessorClosureFromRetainedFrames(t *testing.T) {
	first := build(t, options{})
	second := build(t, options{prev: first})
	for _, phase := range []logicalview.Phase{logicalview.Candidate, logicalview.Selection, logicalview.Publication} {
		if err := second.check(t, phase); err != nil {
			t.Fatalf("serial 2 phase %d: %v", phase, err)
		}
	}
	// Frames behind the trusted cut are not needed.
	for _, ref := range first.own {
		delete(second.frames, ref)
	}
	for _, phase := range []logicalview.Phase{logicalview.Candidate, logicalview.Selection, logicalview.Publication} {
		if err := second.check(t, phase); err != nil {
			t.Fatalf("serial 2 phase %d without predecessor frames: %v", phase, err)
		}
	}
	third := build(t, options{})
	third.stage.Previous = &first.evidence.Selected
	if err := third.check(t, logicalview.Candidate); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("serial 1 with predecessor: %v", err)
	}
}

func TestTamperedCreatorBytesRejected(t *testing.T) {
	c := build(t, options{})
	raw := append([]byte(nil), c.frames[c.choice]...)
	raw[len(raw)-1] ^= 1
	c.frames[c.choice] = raw
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("tampered choice bytes: %v", err)
	}
}

func TestLongChainStaysBoundedByTrustedCut(t *testing.T) {
	// One verifier follows 1100 slots, recording each verified selection as
	// the next trusted cut, while frames two slots back are deleted.
	first := build(t, options{})
	v, err := verify.New(verify.Config{Authority: first.authority, Frames: first.frames})
	if err != nil {
		t.Fatal(err)
	}
	var older *chain
	c := first
	for serial := uint64(1); serial <= 1100; serial++ {
		if serial > 1 {
			older, c = c, build(t, options{prev: c, decline: serial%7 == 0})
		}
		for _, phase := range []logicalview.Phase{logicalview.Candidate, logicalview.Selection, logicalview.Publication} {
			if err := v.Check(context.Background(), logicalview.Check{Phase: phase, Authority: c.authority, Stage: c.stage, Evidence: c.evidence}); err != nil {
				t.Fatalf("serial %d phase %d: %v", serial, phase, err)
			}
		}
		if older != nil && older.stage.Previous != nil {
			for _, ref := range older.own {
				delete(c.frames, ref)
			}
		}
	}
	if n := len(c.frames); n > 40 {
		t.Fatalf("test retained %d frames; older frames were expected to be gone", n)
	}
}

func TestForgedPredecessorRefused(t *testing.T) {
	first := build(t, options{})
	fork := build(t, options{decline: true}) // a self-consistent other slot 1
	forged := build(t, options{prev: fork})
	for _, phase := range []logicalview.Phase{logicalview.Candidate, logicalview.Selection, logicalview.Publication} {
		v, err := verify.New(verify.Config{Authority: forged.authority, Frames: forged.frames, Trusted: &first.evidence.Selected})
		if err != nil {
			t.Fatal(err)
		}
		err = v.Check(context.Background(), logicalview.Check{Phase: phase, Authority: forged.authority, Stage: forged.stage, Evidence: forged.evidence})
		if !errors.Is(err, fsapi.Stale) {
			t.Fatalf("phase %d accepted a predecessor that is not the trusted cut: %v", phase, err)
		}
	}
	// A verifier with no trusted cut (genesis) refuses any predecessor.
	v, err := verify.New(verify.Config{Authority: forged.authority, Frames: forged.frames})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Check(context.Background(), logicalview.Check{Phase: logicalview.Selection, Authority: forged.authority, Stage: forged.stage, Evidence: forged.evidence}); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("genesis verifier accepted serial 2: %v", err)
	}
	// Trust re-seeds the cut, for example from the Store's Selected frontier.
	if err := v.Trust(fork.evidence.Selected); err != nil {
		t.Fatal(err)
	}
	if err := v.Check(context.Background(), logicalview.Check{Phase: logicalview.Selection, Authority: forged.authority, Stage: forged.stage, Evidence: forged.evidence}); err != nil {
		t.Fatalf("trusted cut set by Trust: %v", err)
	}
	foreign := fork.evidence.Selected
	foreign.Slot.Authority[0] ^= 1
	if err := v.Trust(foreign); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("Trust accepted a cut from another authority: %v", err)
	}
}

func TestGrantMustMatchStage(t *testing.T) {
	// A grant created by a node other than A cannot be encoded (the codec
	// binds grant creator to the sequencer), so only stage mismatches remain.
	for _, prev := range []bool{false, true} {
		for name, mutate := range map[string]func(*logicalview.Stage){
			"claim":         func(g *logicalview.Stage) { g.Claim[0] ^= 1 },
			"origin launch": func(g *logicalview.Stage) { g.OriginLaunch.Incarnation = uuid(0xe1) },
		} {
			c := build(t, options{})
			if prev {
				c = build(t, options{prev: c})
			}
			mutate(&c.stage)
			if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
				t.Fatalf("prev=%v stage %s differs from grant: %v", prev, name, err)
			}
		}
	}
}

func TestChoiceAndResultFromOtherOriginIncarnationRejected(t *testing.T) {
	other := record.Launch{Node: nodeO, Incarnation: uuid(0xe2)}
	for _, prev := range []bool{false, true} {
		for name, o := range map[string]options{"choice": {choiceBy: &other}, "result": {resultBy: &other}} {
			c := build(t, options{})
			if prev {
				o.prev = c
			}
			c = build(t, o)
			phase := logicalview.Selection
			if name == "result" {
				phase = logicalview.Publication
			}
			if err := c.check(t, phase); !errors.Is(err, fsapi.Invalid) {
				t.Fatalf("prev=%v %s from another origin incarnation: %v", prev, name, err)
			}
		}
	}
}

func TestCandidateZeroDigestRejected(t *testing.T) {
	c := build(t, options{})
	c.evidence.Digest = record.Hash{}
	if err := c.check(t, logicalview.Candidate); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("candidate with zero digest: %v", err)
	}
}

func TestSelectionBeforeResultInRealisticOrder(t *testing.T) {
	// Spec order: SELECTED precedes RESULT_PROTECTED, so Selection may see
	// only the COMMIT_ACCEPT and coverage through the choice.
	for _, prev := range []bool{false, true} {
		c := build(t, options{})
		if prev {
			c = build(t, options{prev: c})
		}
		c.evidence.Result = nil
		c.evidence.Acceptances = []record.NormalRef{c.accepted}
		c.evidence.Sources[0].Through, c.evidence.Sources[0].Last = c.choice.Sequence, c.choice
		if err := c.check(t, logicalview.Selection); err != nil {
			t.Fatalf("prev=%v selection before result: %v", prev, err)
		}
	}
}

func TestBoundedSlotLinksRejected(t *testing.T) {
	// These links are what VerifyNormalGraph checks at serial 1; after it the
	// verifier checks them itself, so each case runs with and without a
	// predecessor.
	cases := map[string]func(*record.NormalRecord){
		"choice operation": func(r *record.NormalRecord) {
			if _, ok := r.Payload.(record.OriginChoice); ok {
				r.Operation = uuid(0xe3)
			}
		},
		"foreign selection volume": func(r *record.NormalRecord) {
			if p, ok := r.Payload.(record.SlotSelection); ok {
				p.Volumes = append(p.Volumes, uuid(0x12))
				r.Payload = p
			}
		},
		"result value": func(r *record.NormalRecord) {
			if p, ok := r.Payload.(record.NormalResult); ok {
				p.Value.AcceptedBytes++
				r.Payload = p
			}
		},
	}
	for _, prev := range []bool{false, true} {
		for name, tweak := range cases {
			o := options{tweak: tweak}
			if prev {
				o.prev = build(t, options{})
			}
			c := build(t, o)
			if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
				t.Fatalf("prev=%v %s: %v", prev, name, err)
			}
		}
		c := build(t, options{})
		if prev {
			c = build(t, options{prev: c})
		}
		c.evidence.Result = nil // RESULT_ACCEPT without the result it targets
		if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("prev=%v stray RESULT_ACCEPT: %v", prev, err)
		}
	}
}

func TestChoiceMustNameThisSlotsFragmentAndPrepared(t *testing.T) {
	// Point the choice at the previous slot's fragment or PREPARED_ACCEPT:
	// well-formed frames of another grant, which only the bounded check sees.
	for name, edit := range map[string]func(*record.OriginChoice, *chain){
		"fragment": func(p *record.OriginChoice, prev *chain) { p.Fragment = []record.NormalRef{prev.fragment} },
		"prepared": func(p *record.OriginChoice, prev *chain) { p.Prepared = &prev.prepared },
	} {
		prev := build(t, options{})
		c := build(t, options{prev: prev, tweak: func(r *record.NormalRecord) {
			if p, ok := r.Payload.(record.OriginChoice); ok {
				edit(&p, prev)
				r.Payload = p
			}
		}})
		if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("choice names the previous slot's %s: %v", name, err)
		}
	}
}

func TestGhostDependencyUnavailable(t *testing.T) {
	ghost := record.NormalRef{Stream: stream(record.NormalAuthority{Cluster: uuid(1)}, nodeO), Sequence: 999, Creator: launchO, Kind: record.NormalFragmentKind, SHA256: sha256.Sum256([]byte("ghost"))}
	for name, tweak := range map[string]func(*record.NormalRecord){
		"grant": func(r *record.NormalRecord) {
			if p, ok := r.Payload.(record.NormalGrant); ok {
				p.Dependencies = []record.NormalRef{ghost}
				r.Payload = p
			}
		},
		"COMMIT_ACCEPT": func(r *record.NormalRecord) {
			if p, ok := r.Payload.(record.MemoryAcceptance); ok && p.Phase == 2 {
				p.Dependencies = append(p.Dependencies, ghost)
				r.Payload = p
			}
		},
	} {
		for _, prev := range []bool{false, true} {
			o := options{tweak: tweak}
			if prev {
				o.prev = build(t, options{})
			}
			c := build(t, o)
			for _, phase := range []logicalview.Phase{logicalview.Selection, logicalview.Publication} {
				if err := c.check(t, phase); !errors.Is(err, fsapi.Unavailable) {
					t.Fatalf("prev=%v ghost dependency on %s, phase %d: %v", prev, name, phase, err)
				}
			}
		}
	}
}

// reselect issues a new selection certificate for c's slot from the original
// fields after mutate, as Selection would see it before any result exists.
func (c *chain) reselect(t *testing.T, mutate func(*record.SlotSelection)) {
	t.Helper()
	r, err := record.DecodeNormal(c.frames[c.evidence.Selected.Certificate])
	if err != nil {
		t.Fatal(err)
	}
	s := r.Payload.(record.SlotSelection)
	mutate(&s)
	cert := c.add(t, launchA, s)
	c.evidence.Selected = record.SelectedRef{Slot: s.Slot, Certificate: cert}
	c.evidence.Result = nil
	c.evidence.Acceptances = []record.NormalRef{s.Acceptance}
	c.evidence.Sources[0].Through, c.evidence.Sources[0].Last = c.choice.Sequence, c.choice
}

func TestPinnedDependencyResolvesUnpinnedDoesNot(t *testing.T) {
	for _, pinned := range []bool{true, false} {
		prev := build(t, options{})
		c := build(t, options{prev: prev, tweak: func(r *record.NormalRecord) {
			if p, ok := r.Payload.(record.NormalGrant); ok {
				p.Dependencies = []record.NormalRef{prev.result}
				r.Payload = p
			}
		}})
		if pinned {
			c.stage.Dependencies = []logicalview.Dependency{{Ref: prev.result, Bytes: c.frames[prev.result]}}
			delete(c.frames, prev.result) // owned through the stage, not retained
		}
		err := c.check(t, logicalview.Publication)
		if pinned && err != nil || !pinned && !errors.Is(err, fsapi.Unavailable) {
			t.Fatalf("pinned=%v retained dependency: %v", pinned, err)
		}
	}
}

func TestRetryAtSelectedSlotNeedsSameCertificate(t *testing.T) {
	prev := build(t, options{})
	c := build(t, options{prev: prev})
	v := c.verifier(t)
	check := func(phase logicalview.Phase) error {
		return v.Check(context.Background(), logicalview.Check{Phase: phase, Authority: c.authority, Stage: c.stage, Evidence: c.evidence})
	}
	if err := check(logicalview.Selection); err != nil {
		t.Fatal(err)
	}
	if err := check(logicalview.Selection); err != nil {
		t.Fatalf("identical retry: %v", err)
	}
	c.reselect(t, func(*record.SlotSelection) {}) // same content, new certificate frame
	if err := check(logicalview.Selection); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("second certificate for a selected slot: %v", err)
	}
	if err := check(logicalview.Candidate); err != nil {
		t.Fatalf("candidate retry on the trusted cut: %v", err)
	}
}

func TestSelectionCitingPreparedAcceptRejected(t *testing.T) {
	for _, prev := range []bool{false, true} {
		c := build(t, options{})
		if prev {
			c = build(t, options{prev: c})
		}
		c.reselect(t, func(s *record.SlotSelection) { s.Acceptance = c.prepared })
		if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("prev=%v selection cites PREPARED_ACCEPT: %v", prev, err)
		}
	}
}

func TestSelectionPredecessorDiffersFromGrant(t *testing.T) {
	prev := build(t, options{})
	fork := build(t, options{decline: true})
	c := build(t, options{prev: prev})
	c.reselect(t, func(s *record.SlotSelection) { s.Predecessor = &fork.evidence.Selected })
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("selection predecessor differs from grant: %v", err)
	}
}

func TestGrantCutOlderThanPredecessorUnsupported(t *testing.T) {
	first := build(t, options{})
	second := build(t, options{prev: first})
	c := build(t, options{prev: second, tweak: func(r *record.NormalRecord) {
		if p, ok := r.Payload.(record.NormalGrant); ok {
			p.Cuts = []record.NormalCut{{Volume: uuid(0x11), Selected: first.evidence.Selected}}
			r.Payload = p
		}
	}})
	if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("grant cut older than the predecessor: %v", err)
	}
}

func TestAcceptanceBoundToAnotherSlotRejected(t *testing.T) {
	for _, prev := range []bool{false, true} {
		o := options{tweak: func(r *record.NormalRecord) {
			if p, ok := r.Payload.(record.MemoryAcceptance); ok && p.Phase == 2 {
				p.Slot.Serial += 7
				r.Payload = p
			}
		}}
		if prev {
			o.prev = build(t, options{})
		}
		c := build(t, o)
		if err := c.check(t, logicalview.Selection); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("prev=%v COMMIT_ACCEPT for another slot: %v", prev, err)
		}
	}
}

func TestTrustRejectsWrongKindOrCreator(t *testing.T) {
	c := build(t, options{})
	v := c.verifier(t)
	for name, edit := range map[string]func(*record.SelectedRef){
		"kind":    func(s *record.SelectedRef) { s.Certificate.Kind = record.NormalGrantKind },
		"creator": func(s *record.SelectedRef) { s.Certificate.Creator = launchB },
	} {
		cut := c.evidence.Selected
		edit(&cut)
		if err := v.Trust(cut); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("Trust accepted a cut with the wrong %s: %v", name, err)
		}
	}
}

// An acceptance dependency that no other slot check loads is resolved only by
// checkDependencies, so that check alone must hash the retained bytes (R04
// review mutant M3).
func TestRetainedDependencyBytesHashChecked(t *testing.T) {
	for _, tamper := range []bool{false, true} {
		prev := build(t, options{})
		c := build(t, options{prev: prev, tweak: func(r *record.NormalRecord) {
			if p, ok := r.Payload.(record.MemoryAcceptance); ok && p.Phase == 2 {
				p.Dependencies = append([]record.NormalRef{prev.result}, p.Dependencies...) // sorted: lower sequence
				r.Payload = p
			}
		}})
		if tamper {
			raw := append([]byte(nil), c.frames[prev.result]...)
			raw[len(raw)-1] ^= 1
			c.frames[prev.result] = raw
		}
		err := c.check(t, logicalview.Selection)
		if !tamper && err != nil || tamper && !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("tamper=%v retained dependency of COMMIT_ACCEPT: %v", tamper, err)
		}
	}
}

// Trust after an accepted Selection replaces both allowed predecessors: the
// accepted cut no longer admits its successor (R04 review mutant M9).
func TestTrustAfterAcceptedSelectionForgetsIt(t *testing.T) {
	first := build(t, options{})
	second := build(t, options{prev: first})
	third := build(t, options{prev: second})
	fork := build(t, options{decline: true})
	for _, reseed := range []bool{false, true} {
		v := second.verifier(t)
		check := func(c *chain, phase logicalview.Phase) error {
			return v.Check(context.Background(), logicalview.Check{Phase: phase, Authority: c.authority, Stage: c.stage, Evidence: c.evidence})
		}
		if err := check(second, logicalview.Selection); err != nil {
			t.Fatal(err)
		}
		if reseed {
			if err := v.Trust(fork.evidence.Selected); err != nil {
				t.Fatal(err)
			}
		}
		err := check(third, logicalview.Candidate)
		if !reseed && err != nil || reseed && !errors.Is(err, fsapi.Stale) {
			t.Fatalf("reseed=%v successor of the accepted selection: %v", reseed, err)
		}
	}
}
