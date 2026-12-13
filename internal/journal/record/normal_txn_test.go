package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

// TestTxnKindsRoundTripInMinorThree encodes one frame of every kind 40-53 and
// checks the envelope tag, minor 3 and the canonical roundtrip.
func TestTxnKindsRoundTripInMinorThree(t *testing.T) {
	w := newTxnWorld(t)
	buildTxn(t, w, nil)
	buildHomeAndLifetime(t, w)
	buildFloorAndClose(t, w)
	seen := map[uint16]bool{}
	for ref, b := range w.frames {
		kind := binary.BigEndian.Uint16(b[12:])
		if !txnKind(kind) {
			continue
		}
		seen[kind] = true
		if minor := binary.BigEndian.Uint16(b[10:]); minor != 3 || ref.Kind != kind {
			t.Fatalf("kind %d minor %d ref kind %d", kind, minor, ref.Kind)
		}
		r, err := DecodeNormal(b)
		if err != nil {
			t.Fatalf("kind %d: %v", kind, err)
		}
		again, err := EncodeNormal(r)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("kind %d roundtrip: %v", kind, err)
		}
	}
	for kind := TxnSessionKind; kind <= TxnCompleteKind; kind++ {
		if !seen[kind] {
			t.Fatalf("kind %d not exercised", kind)
		}
	}
}

// TestTxnReservedAndOlderMinorsRejected keeps kind 54 unknown, refuses a txn
// kind in another minor and keeps the holes 34..39 and 55 unknown in refs.
func TestTxnReservedAndOlderMinorsRejected(t *testing.T) {
	w := newTxnWorld(t)
	x := buildTxn(t, w, nil)
	b := bytes.Clone(w.frames[x.claim])
	binary.BigEndian.PutUint16(b[10:], 2)
	requireError(t, decodeErr(fixedCRC(b)), Unsupported)
	b = bytes.Clone(w.frames[x.claim])
	binary.BigEndian.PutUint16(b[12:], 54)
	binary.BigEndian.PutUint16(b[10:], 3)
	requireError(t, decodeErr(fixedCRC(b)), Unsupported)
	for _, kind := range []uint16{34, 39, 54, 55} {
		ref := x.claim
		ref.Kind = kind
		if _, err := marshal(ref); err == nil {
			t.Fatalf("ref kind %d accepted", kind)
		}
	}
	for kind := TxnSessionKind; kind <= TxnCompleteKind; kind++ {
		ref := x.claim
		ref.Kind = kind
		if _, err := marshal(ref); err != nil {
			t.Fatalf("ref kind %d: %v", kind, err)
		}
	}
}

func decodeErr(b []byte) error {
	_, err := DecodeNormal(b)
	return err
}

// TestTxnFrameValidation applies the per-kind validateNormal rules of the
// Normal-format table to otherwise valid frames.
func TestTxnFrameValidation(t *testing.T) {
	for name, mutate := range txnFrameMutations() {
		t.Run(name, func(t *testing.T) {
			w := newTxnWorld(t)
			x := buildTxn(t, w, nil)
			r := mutate(w, x)
			if _, err := EncodeNormal(r); err == nil {
				t.Fatal("invalid frame encoded")
			}
		})
	}
}

func txnRecord(w *txnWorld, ref NormalRef, change func(any) any) NormalRecord {
	r := w.records[ref]
	r.Payload = change(r.Payload)
	return r
}

func txnFrameMutations() map[string]func(*txnWorld, txnRefs) NormalRecord {
	return map[string]func(*txnWorld, txnRefs) NormalRecord{
		"header result not empty": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.claim, func(p any) any { c := p.(TxnClaim); c.Header.Result.AcceptedBytes = 1; return c })
		},
		"header no-effect code zero": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.claim, func(p any) any { c := p.(TxnClaim); c.Header.NoEffectResult.Code = 0; return c })
		},
		"header self recipient": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.claim, func(p any) any { c := p.(TxnClaim); c.Header.Recipient = c.Header.OriginLaunch; return c })
		},
		"creator not sequencer": func(w *txnWorld, x txnRefs) NormalRecord {
			r := w.records[x.claim]
			r.Creator.Incarnation = fixtureUUID(0xfe)
			return r
		},
		"origin of another volume": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.claim, func(p any) any { c := p.(TxnClaim); c.Header.Origin = w.oStream(txnV2); return c })
		},
		"session open with previous": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.session, func(p any) any { s := p.(TxnSession); s.Previous = &x.session; return s })
		},
		"session anchor not stream": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.session, func(p any) any { s := p.(TxnSession); s.Anchor = txnV2; return s })
		},
		"claim digest": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.claim, func(p any) any { c := p.(TxnClaim); c.ID.Digest[0] ^= 1; return c })
		},
		"claim original id": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.claim, func(p any) any { c := p.(TxnClaim); c.Original.ID.Number = 2; return c })
		},
		"claim session kind": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.claim, func(p any) any { c := p.(TxnClaim); c.Session = x.bind; return c })
		},
		"bind coordinator not participant": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.bind, func(p any) any { b := p.(TxnBind); b.Participants = []UUID{txnV2}; return b })
		},
		"bind intent not rename or link": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.bind, func(p any) any {
				b := p.(TxnBind)
				b.Intent = fixtureInternal(0o644, 1000, true).Intent
				return b
			})
		},
		"result rejected with bind": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.result, func(p any) any {
				r := p.(TxnResult)
				r.Outcome = TxnOutcome{Outcome: TxnRejected, Code: 3}
				return r
			})
		},
		"outcome committed with code": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.complete, func(p any) any { c := p.(TxnComplete); c.Outcome.Code = 1; return c })
		},
		"outcome id conflict code": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.complete, func(p any) any {
				c := p.(TxnComplete)
				c.Outcome = TxnOutcome{Outcome: TxnAborted, Code: 15, Generation: 1}
				return c
			})
		},
		"complete rejected": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.complete, func(p any) any { c := p.(TxnComplete); c.Outcome = TxnOutcome{Outcome: TxnRejected, Code: 3}; return c })
		},
		"affinity members": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.affinity1, func(p any) any { a := p.(TxnAffinity); a.Members = []UUID{txnV1}; a.Cuts = a.Cuts[:1]; return a })
		},
		"affinity version one with previous": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.affinity1, func(p any) any { a := p.(TxnAffinity); a.Previous = &x.affinity2; return a })
		},
		"begin coordinator role in participant": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.part, func(p any) any { b := p.(TxnBegin); b.Role = TxnRoleCoordinator; b.Begin = nil; return b })
		},
		"prepared redo hash": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.prep1, func(p any) any { r := p.(TxnPrepared); r.RedoSHA256[0] ^= 1; return r })
		},
		"prepared foreign object home": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.prep1, func(p any) any {
				r := p.(TxnPrepared)
				r.Redo = txnPrepRedo(txnV2)
				r.RedoSHA256 = redoHash(r.Redo)
				return r
			})
		},
		"decision commit with code": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.decision, func(p any) any { d := p.(TxnDecision); d.Code = 1; return d })
		},
		"decision abort code 16": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.decision, func(p any) any { d := p.(TxnDecision); d.Outcome, d.Code, d.Prepares = TxnAbort, 16, nil; return d })
		},
		"decision commit without prepares": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.decision, func(p any) any { d := p.(TxnDecision); d.Prepares = nil; return d })
		},
		"install commit without prepared": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.install1, func(p any) any { i := p.(TxnInstall); i.Prepared = nil; return i })
		},
		"install prepared of another volume": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.install1, func(p any) any { i := p.(TxnInstall); i.Prepared = &x.prep2; return i })
		},
		"barrier decision of another volume": func(w *txnWorld, x txnRefs) NormalRecord {
			return txnRecord(w, x.barrier, func(p any) any { b := p.(TxnViewBarrier); b.Decision.Stream = w.aStream(txnV2); return b })
		},
	}
}

// TestTxnHomeLifetimeAndFloorValidation covers the kinds outside one
// transaction (41, 46, 47) and CLOSED 40.
func TestTxnHomeLifetimeAndFloorValidation(t *testing.T) {
	w := newTxnWorld(t)
	x := buildTxn(t, w, nil)
	home, lifetime := buildHomeAndLifetime(t, w)
	floor, closed := buildFloorAndClose(t, w)
	for name, r := range map[string]NormalRecord{
		"home edit object elsewhere": txnRecord(w, home, func(p any) any { h := p.(TxnHome); h.Edits[0].Object.Home = txnV1; return h }),
		"home edit local volume":     txnRecord(w, home, func(p any) any { h := p.(TxnHome); h.Edits[0].Volume = txnV2; return h }),
		"home install kind":          txnRecord(w, home, func(p any) any { h := p.(TxnHome); h.Install = x.decision; return h }),
		"lifetime linked without link": txnRecord(w, lifetime, func(p any) any {
			l := p.(TxnLifetime)
			l.Nlink = 0
			return l
		}),
		"lifetime reclaimable pinned": txnRecord(w, lifetime, func(p any) any {
			l := p.(TxnLifetime)
			l.State, l.Nlink, l.Pins = TxnReclaimable, 0, []UUID{fixtureUUID(0xd2)}
			return l
		}),
		"lifetime cause kind":    txnRecord(w, lifetime, func(p any) any { l := p.(TxnLifetime); l.Cause = x.claim; return l }),
		"floor does not advance": txnRecord(w, floor, func(p any) any { f := p.(TxnFloor); f.NewFloor = f.PreviousFloor; return f }),
		"floor step too large":   txnRecord(w, floor, func(p any) any { f := p.(TxnFloor); f.NewFloor = 1025; return f }),
		"floor terminal kind":    txnRecord(w, floor, func(p any) any { f := p.(TxnFloor); f.Terminal = []NormalRef{x.complete}; return f }),
		"closed without previous": txnRecord(w, closed, func(p any) any {
			s := p.(TxnSession)
			s.Previous = nil
			return s
		}),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := EncodeNormal(r); err == nil {
				t.Fatal("invalid frame encoded")
			}
		})
	}
}

// buildHomeAndLifetime indexes the V2 foreign reference after its install and
// the object's lifetime, both written by A as owner origin (O=A, M=B).
func buildHomeAndLifetime(t testing.TB, w *txnWorld) (NormalRef, NormalRef) {
	t.Helper()
	var install NormalRef
	for ref, r := range w.records {
		if i, ok := r.Payload.(TxnInstall); ok && r.Stream.Volume == txnV2 {
			install, _ = ref, i
		}
	}
	object := ObjectID{Home: txnV2, Allocation: fixtureObject().Allocation}
	owner := func(h TxnSlot) TxnSlot {
		h.Origin, h.OriginLaunch, h.Recipient = w.aStream(txnV2), w.a.Sequencer, w.a.OwnerPartner
		return h
	}
	home := w.issue(t, txnV2, w.freshOp(), TxnHome{Header: owner(w.header(txnV2)), Install: install, Edits: []HomeEdit{{Object: object, Action: TxnHomeAdd, Volume: txnV1, Parent: fixtureParent(), Name: "b", EntryRevision: 1}}})
	w.protectOwner(t, home)
	lifetime := w.issue(t, txnV2, w.freshOp(), TxnLifetime{Header: owner(w.header(txnV2)), Object: object, State: TxnLinked, Nlink: 2, Cause: home})
	w.protectOwner(t, lifetime)
	return home, lifetime
}

// protectOwner runs P2-P7 for an owner-origin phase grant: O=A, M=B.
func (w *txnWorld) protectOwner(t testing.TB, grant NormalRef) {
	t.Helper()
	r := w.records[grant]
	g, _ := grantOf(r)
	volume, op := g.Origin.Volume, r.Operation
	atB := func(p any) NormalRecord {
		return NormalRecord{Stream: w.stream(volume, w.a.OwnerPartner.Node, fixtureUUID(0xb1)), Operation: op, Creator: w.a.OwnerPartner, Payload: p}
	}
	prepared := w.add(t, atB(MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: 1, Target: grant, Dependencies: []NormalRef{grant}}))
	fragment := w.add(t, w.atA(volume, op, OriginFragment{w.frames[grant]}))
	choice := w.add(t, w.atA(volume, op, OriginChoice{Grant: grant, Slot: g.Slot, Choice: 1, Prepared: &prepared, Fragment: []NormalRef{fragment}}))
	accepted := w.add(t, atB(MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: 2, Target: choice, DurableThrough: choice.Sequence, Dependencies: []NormalRef{choice}}))
	selection := w.add(t, w.atA(volume, op, SlotSelection{Grant: grant, Slot: g.Slot, Predecessor: g.Predecessor, Outcome: 1, Choice: choice, Acceptance: accepted, Volumes: []UUID{volume}}))
	selected := SelectedRef{g.Slot, selection}
	result := w.add(t, w.atA(volume, op, NormalResult{Grant: grant, Selected: selected, Value: g.Result}))
	w.add(t, atB(MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: 3, Target: result, DurableThrough: result.Sequence, Dependencies: []NormalRef{result}}))
	w.prev = &selected
}

// buildFloorAndClose retires request number 1 and then closes the session.
func buildFloorAndClose(t testing.TB, w *txnWorld) (NormalRef, NormalRef) {
	t.Helper()
	var session, result NormalRef
	var open TxnSession
	for ref, r := range w.records {
		switch p := r.Payload.(type) {
		case TxnSession:
			session, open = ref, p
		case TxnResult:
			result = ref
		}
	}
	floor, _, _ := w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any {
		return TxnFloor{Header: h, Session: session, Previous: session, NewFloor: 1, Terminal: []NormalRef{result}}
	})
	closed, _, _ := w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any {
		s := open
		s.Header, s.State, s.Floor, s.Previous = h, TxnSessionClosed, 1, &floor
		return s
	})
	return floor, closed
}

// TestVerifyTxnGraphAcceptsProtectedTransaction checks the complete graph,
// including floors, homes and lifetimes.
func TestVerifyTxnGraphAcceptsProtectedTransaction(t *testing.T) {
	w := newTxnWorld(t)
	buildTxn(t, w, nil)
	buildHomeAndLifetime(t, w)
	buildFloorAndClose(t, w)
	if err := VerifyTxnGraph(w.recovery(), w.frames); err != nil {
		t.Fatal(err)
	}
}

// TestVerifyNormalGraphRefusesTxnKinds keeps the fail-closed boundary:
// VerifyNormalGraph never accepts a graph holding a kind 40-54 frame.
func TestVerifyNormalGraphRefusesTxnKinds(t *testing.T) {
	w := newTxnWorld(t)
	buildTxn(t, w, nil)
	requireError(t, VerifyNormalGraph(w.recovery(), w.frames), Unsupported)
}

// TestVerifyTxnGraphNegatives refutes each graph rule with one change.
func TestVerifyTxnGraphNegatives(t *testing.T) {
	for _, c := range txnGraphCases() {
		t.Run(c.name, func(t *testing.T) {
			w := newTxnWorld(t)
			x := buildTxn(t, w, c.tweaks)
			recovery := w.recovery()
			if c.after != nil {
				recovery = c.after(t, w, x, recovery)
			}
			err := VerifyTxnGraph(recovery, w.frames)
			if err == nil {
				t.Fatal("graph accepted")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not mention %q", err, c.want)
			}
		})
	}
}

type txnGraphCase struct {
	name, want string
	tweaks     txnTweaks
	after      func(testing.TB, *txnWorld, txnRefs, NormalRecovery) NormalRecovery
}

func txnGraphCases() []txnGraphCase {
	cases := []txnGraphCase{
		{name: "cycle", want: "cyclic", after: func(t testing.TB, w *txnWorld, x txnRefs, r NormalRecovery) NormalRecovery {
			for i, n := range r.Graph {
				if n.Frame == x.claim {
					r.Graph[i].Dependencies = sortRefs(append(append([]NormalRef{}, n.Dependencies...), x.result))
				}
			}
			return r
		}},
		{name: "missing prepared", want: "every participant's prepare", tweaks: txnTweaks{TxnDecisionKind: func(p any) any {
			d := p.(TxnDecision)
			d.Prepares = d.Prepares[:1]
			return d
		}}},
		{name: "unprotected prepared", want: "every participant's prepare", after: func(t testing.TB, w *txnWorld, x txnRefs, r NormalRecovery) NormalRecovery {
			return dropResultAccept(t, w, x.prep2)
		}},
		{name: "foreign result", want: "result", after: func(t testing.TB, w *txnWorld, x txnRefs, r NormalRecovery) NormalRecovery {
			w.add(t, w.atO(txnV1, x.op, NormalResult{Grant: x.claim, Selected: x.decisionSel, Value: GrantResult{}}))
			return w.recovery()
		}},
		{name: "result outcome differs from complete", want: "result outcome", tweaks: txnTweaks{TxnResultKind: func(p any) any {
			r := p.(TxnResult)
			r.Outcome.Generation = 2
			return r
		}}},
		{name: "bind id differs from claim", want: "identity", tweaks: txnTweaks{TxnBindKind: func(p any) any {
			b := p.(TxnBind)
			b.ID.Digest[0] ^= 1
			return b
		}}},
		{name: "coordinator not lowest member", want: "coordinator", tweaks: txnTweaks{TxnBindKind: func(p any) any {
			b := p.(TxnBind)
			b.Coordinator = txnV2
			return b
		}}},
		{name: "participant begin term", want: "coordinator", tweaks: txnTweaks{TxnBeginKind: func(p any) any {
			b := p.(TxnBegin)
			b.Term = 2
			return b
		}}},
		{name: "install outcome differs", want: "install", tweaks: txnTweaks{TxnInstallKind: func(p any) any {
			i := p.(TxnInstall)
			i.Outcome = TxnAbort
			return i
		}}},
		{name: "barrier misses a member cut", want: "barrier", tweaks: txnTweaks{TxnViewBarrierKind: func(p any) any {
			b := p.(TxnViewBarrier)
			b.Cuts = b.Cuts[:1]
			return b
		}}},
		{name: "complete generation", want: "complete", tweaks: txnTweaks{TxnCompleteKind: func(p any) any {
			c := p.(TxnComplete)
			c.Outcome.Generation = 2
			return c
		}}},
		{name: "affinity copies differ", want: "affinity", tweaks: txnTweaks{TxnAffinityKind: func(p any) any {
			a := p.(TxnAffinity)
			a.Predecessors = []Hash{sha256.Sum256([]byte("other"))}
			return a
		}}},
		{name: "claim names a foreign session", want: "session", tweaks: txnTweaks{TxnSessionKind: func(p any) any {
			s := p.(TxnSession)
			s.Nonce = fixtureUUID(0x3f)
			return s
		}}},
	}
	return append(cases, txnOrderCases()...)
}

// txnOrderCases append frames after a complete transaction.
func txnOrderCases() []txnGraphCase {
	return []txnGraphCase{
		{name: "prepared after protected decision", want: "after", after: func(t testing.TB, w *txnWorld, x txnRefs, r NormalRecovery) NormalRecovery {
			redo := txnPrepRedo(txnV2)
			w.phase(t, txnV2, x.op, func(h TxnSlot) any {
				return TxnPrepared{Header: h, ID: x.id, Begin: x.part, Coordinator: txnV1, Term: 1, Redo: redo, RedoSHA256: redoHash(redo)}
			})
			return w.recovery()
		}},
		{name: "conflicting decision in one term", want: "decision", after: func(t testing.TB, w *txnWorld, x txnRefs, r NormalRecovery) NormalRecovery {
			w.phase(t, txnV1, x.op, func(h TxnSlot) any {
				return TxnDecision{Header: h, ID: x.id, Begin: x.coord, Term: 1, Outcome: TxnAbort, Code: 17}
			})
			return w.recovery()
		}},
		{name: "second claim different digest", want: "ID_CONFLICT", after: func(t testing.TB, w *txnWorld, x txnRefs, r NormalRecovery) NormalRecovery {
			original, id := txnRequest(w)
			original.Replacement = 2
			b, _ := marshal(original)
			id.Digest = sha256.Sum256(b)
			w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any {
				return TxnClaim{Header: h, ID: id, Session: x.session, Original: original, Credentials: Credentials{UID: 1000, GID: 1000}}
			})
			return w.recovery()
		}},
	}
}

// dropResultAccept removes the RESULT_ACCEPT of grant, so it is not protected.
func dropResultAccept(t testing.TB, w *txnWorld, grant NormalRef) NormalRecovery {
	t.Helper()
	for ref, r := range w.records {
		if m, ok := r.Payload.(MemoryAcceptance); ok && m.Grant == grant && m.Phase == 3 {
			delete(w.nodes, ref)
			delete(w.frames, ref)
			delete(w.records, ref)
		}
	}
	return w.recovery()
}

// TestTxnNoEffectReissue allows A to issue the same claim again after a
// NO_EFFECT selection (G-T11) and refuses a second COMMIT-selected claim.
func TestTxnNoEffectReissue(t *testing.T) {
	w := newTxnWorld(t)
	original, id := txnRequest(w)
	creds := Credentials{UID: 1000, GID: 1000}
	session, _, _ := w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any {
		return TxnSession{Header: h, Principal: id.Request.Session.Principal, Anchor: txnV1, Nonce: id.Request.Session.Nonce, State: TxnSessionOpen, Credentials: creds}
	})
	op := w.freshOp()
	claim := func() any {
		return TxnClaim{Header: w.header(txnV1), ID: id, Session: session, Original: original, Credentials: creds}
	}
	declined := w.issue(t, txnV1, op, claim())
	w.protect(t, declined, 2)
	w.phase(t, txnV1, op, func(TxnSlot) any { return claim() })
	if err := VerifyTxnGraph(w.recovery(), w.frames); err != nil {
		t.Fatalf("reissue after NO_EFFECT: %v", err)
	}
	w.phase(t, txnV1, op, func(TxnSlot) any { return claim() })
	err := VerifyTxnGraph(w.recovery(), w.frames)
	var e *Error
	if !errors.As(err, &e) || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("second protected claim: %v", err)
	}
}
