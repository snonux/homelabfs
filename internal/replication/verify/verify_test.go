package verify_test

import (
	"context"
	"crypto/sha256"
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
	acceptBy       *record.Launch // COMMIT_ACCEPT creator/recipient instead of M
	prev           *chain         // selected predecessor slot sharing frames
}

type chain struct {
	authority                                  record.NormalAuthority
	stage                                      logicalview.Stage
	frames                                     verify.FrameMap
	choice, prepared, accepted, result, resAcc record.NormalRef
	evidence                                   logicalview.Evidence
	sequences                                  map[record.UUID]uint64
}

func (c *chain) add(t *testing.T, creator record.Launch, payload any) record.NormalRef {
	t.Helper()
	c.sequences[creator.Node]++
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream(c.authority, creator.Node), Sequence: c.sequences[creator.Node], Operation: c.stage.Claim, Creator: creator, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	c.frames[ref] = raw
	return ref
}

func build(t *testing.T, o options) *chain {
	t.Helper()
	a, h := authority(t)
	origin, recipient := launchO, launchA
	if o.owner {
		origin, recipient = launchA, launchB
	}
	c := &chain{authority: a, frames: verify.FrameMap{}, sequences: map[record.UUID]uint64{}}
	c.stage = logicalview.Stage{Slot: record.OrderedSlot{Authority: h, Sequencer: launchA, Serial: 1}, Origin: stream(a, origin.Node), OriginLaunch: origin, Recipient: recipient, Claim: uuid(0xad), Intent: []byte("intent")}
	if o.prev != nil {
		c.frames, c.sequences = o.prev.frames, o.prev.sequences
		c.stage.Slot.Serial, c.stage.Previous, c.stage.Claim = o.prev.stage.Slot.Serial+1, &o.prev.evidence.Selected, uuid(0xae)
	}
	m := mutation()
	document := record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uuid(0x11), Subject: "u"}, Anchor: uuid(0x22), Nonce: uuid(0x33)}, Number: c.stage.Slot.Serial}, NamespaceVolume: uuid(0x11), View: uuid(0x55), Intent: m.Intent}}
	g := record.NormalGrant{Authority: a, Slot: c.stage.Slot, Predecessor: c.stage.Previous, Baseline: sha256.Sum256([]byte("baseline")), Origin: c.stage.Origin, OriginLaunch: origin, Recipient: recipient, Operation: c.stage.Claim, Document: document, Credentials: m.Authorizations[0].Credentials, Mutation: m, Result: record.GrantResult{AcceptedBytes: 3}, NoEffectResult: record.GrantResult{Code: 1}}
	grant := c.add(t, launchA, g)
	fragment := c.add(t, origin, record.OriginFragment{GrantBytes: c.frames[grant]})
	c.prepared = c.add(t, recipient, record.MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: recipient, Phase: 1, Target: grant, Dependencies: []record.NormalRef{grant}})
	outcome, prepared, value := uint8(1), &c.prepared, g.Result
	if o.decline {
		outcome, prepared, value = 2, nil, g.NoEffectResult
	}
	c.choice = c.add(t, origin, record.OriginChoice{Grant: grant, Slot: g.Slot, Choice: outcome, Prepared: prepared, Fragment: []record.NormalRef{fragment}})
	acceptor := recipient
	if o.acceptBy != nil {
		acceptor = *o.acceptBy
	}
	c.accepted = c.add(t, acceptor, record.MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: acceptor, Phase: 2, Target: c.choice, DurableThrough: c.choice.Sequence, Dependencies: []record.NormalRef{c.choice}})
	selection := c.add(t, launchA, record.SlotSelection{Grant: grant, Slot: g.Slot, Predecessor: g.Predecessor, Outcome: outcome, Choice: c.choice, Acceptance: c.accepted, Volumes: []record.UUID{g.Origin.Volume}})
	cut := record.SelectedRef{Slot: g.Slot, Certificate: selection}
	c.result = c.add(t, origin, record.NormalResult{Grant: grant, Selected: cut, Value: value})
	c.resAcc = c.add(t, recipient, record.MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: recipient, Phase: 3, Target: c.result, DurableThrough: c.result.Sequence, Dependencies: []record.NormalRef{c.result}})
	c.evidence = logicalview.Evidence{NoEffect: o.decline, Digest: sha256.Sum256([]byte("digest")), Selected: cut,
		Sources:     []record.SourceCoverage{{Stream: g.Origin, Holder: origin, Through: c.result.Sequence, Last: c.result}},
		Acceptances: []record.NormalRef{c.accepted, c.resAcc}, Result: c.frames[c.result], Proof: []byte("fixture")}
	return c
}

func (c *chain) verifier(t *testing.T) *verify.Verifier {
	t.Helper()
	v, err := verify.New(verify.Config{Authority: c.authority, Frames: c.frames})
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
	// The predecessor's COMMIT_ACCEPT is part of the typed closure.
	delete(second.frames, first.accepted)
	if err := second.check(t, logicalview.Selection); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("missing predecessor evidence: %v", err)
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
