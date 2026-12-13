package record

import (
	"crypto/sha256"
	"testing"
)

// txnRuleCase builds a graph that breaks exactly one VerifyTxnGraph rule and
// names that rule's own error.
type txnRuleCase struct {
	name, want string
	build      func(testing.TB, *txnWorld) NormalRecovery
}

// TestVerifyTxnGraphRuleNegatives pins each graph rule: removing or weakening
// the rule makes its case pass VerifyTxnGraph or fail with another error.
func TestVerifyTxnGraphRuleNegatives(t *testing.T) {
	cases := append(append(txnOrderRuleCases(), txnSessionRuleCases()...), txnPhaseRuleCases()...)
	cases = append(append(cases, txnClauseRuleCases()...), txnAdoptionRuleCases()...)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newTxnWorld(t)
			requireTxnDetail(t, VerifyTxnGraph(c.build(t, w), w.frames), c.want)
		})
	}
}

// txnAbortTweaks turn the fixture into an ABORT with outcome code.
func txnAbortTweaks(code uint16) txnTweaks {
	outcome := TxnOutcome{Outcome: TxnAborted, Code: code, Generation: 1}
	return txnTweaks{
		TxnDecisionKind: func(p any) any {
			d := p.(TxnDecision)
			d.Outcome, d.Code, d.Prepares = TxnAbort, txnAbortRequested, nil
			return d
		},
		TxnInstallKind: func(p any) any {
			i := p.(TxnInstall)
			i.Outcome, i.Prepared = TxnAbort, nil
			return i
		},
		TxnCompleteKind: func(p any) any { c := p.(TxnComplete); c.Outcome = outcome; return c },
		TxnResultKind:   func(p any) any { r := p.(TxnResult); r.Outcome = outcome; return r },
	}
}

// TestVerifyTxnGraphAcceptsAbort checks an ABORT (code 17, AbortRequested)
// whose installs carry no prepare.
func TestVerifyTxnGraphAcceptsAbort(t *testing.T) {
	w := newTxnWorld(t)
	buildTxn(t, w, txnAbortTweaks(txnAbortRequested))
	if err := VerifyTxnGraph(w.recovery(), w.frames); err != nil {
		t.Fatal(err)
	}
}

// txnClaimNumber is the fixture claim for another request number.
func txnClaimNumber(w *txnWorld, session NormalRef, number uint64) func(TxnSlot) any {
	_, build := txnClaimAndID(w, session, number)
	return build
}

// txnClaimAndID also returns the claim's transaction ID.
func txnClaimAndID(w *txnWorld, session NormalRef, number uint64) (TxnID, func(TxnSlot) any) {
	original, id := txnRequest(w)
	original.ID.Number, id.Request.Number = number, number
	b, err := marshal(original)
	if err != nil {
		panic(err)
	}
	id.Digest = sha256.Sum256(b)
	return id, func(h TxnSlot) any {
		return TxnClaim{Header: h, ID: id, Session: session, Original: original, Credentials: Credentials{UID: 1000, GID: 1000}}
	}
}

func txnOrderRuleCases() []txnRuleCase {
	return []txnRuleCase{
		{"G-T2 same-stream ref to a later sequence", "normal transaction graph ref is not earlier in its stream (cyclic order)", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			w.reorder = true
			w.phase(t, txnV1, w.freshOp(), func(h TxnSlot) any {
				s := payloadOf[TxnSession](txnIndex{graph: w.records}, x.session)
				s.Header, s.Nonce = h, fixtureUUID(0x3e)
				return s
			})
			return w.recovery()
		}},
		{"G-T4 bind under another operation", "normal transaction identity differs from its claim (ID, operation or origin)", func(t testing.TB, w *txnWorld) NormalRecovery {
			w.opFor = map[uint16]UUID{TxnBindKind: fixtureUUID(0xef)}
			buildTxn(t, w, nil)
			return w.recovery()
		}},
		{"G-T1 two phase grants at one slot", "normal conflicting grants at one ordered slot", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			w.add(t, w.atA(txnV1, w.freshOp(), w.records[x.affinity1].Payload))
			return w.recovery()
		}},
	}
}

func txnSessionRuleCases() []txnRuleCase {
	return []txnRuleCase{
		{"G-T8 claim at or below a retired floor", "normal transaction claim at or below a retired floor", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			buildFloor(t, w, func(*TxnFloor) {})
			w.phase(t, txnV1, w.freshOp(), txnClaimNumber(w, x.session, 1))
			return w.recovery()
		}},
		{"G-T8 claim after CLOSED", "normal transaction claim after a CLOSED session", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			buildFloorAndClose(t, w)
			w.phase(t, txnV1, w.freshOp(), txnClaimNumber(w, x.session, 2))
			return w.recovery()
		}},
		{"G-T8 floor does not repeat the previous floor", "normal transaction session floor chain", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, nil)
			buildFloor(t, w, func(f *TxnFloor) { f.PreviousFloor, f.NewFloor, f.Terminal = 1, 2, nil })
			return w.recovery()
		}},
		{"G-T8 CLOSED states another floor", "normal transaction CLOSED session does not repeat the latest floor", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, nil)
			buildClose(t, w, buildFloor(t, w, func(*TxnFloor) {}), 2)
			return w.recovery()
		}},
		{"G-T8 floor misses a claimed result", "normal transaction floor misses a claimed number's result", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, nil)
			buildFloor(t, w, func(f *TxnFloor) { f.Terminal = nil })
			return w.recovery()
		}},
	}
}

func txnPhaseRuleCases() []txnRuleCase {
	return append(txnBindRuleCases(), txnDecisionRuleCases()...)
}

func txnBindRuleCases() []txnRuleCase {
	return []txnRuleCase{
		{"G-T6 bind participant outside the members", "normal transaction bind participant outside the affinity members", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, txnTweaks{TxnBindKind: func(p any) any {
				b := p.(TxnBind)
				b.Participants = []UUID{txnV1, txnV2, fixtureUUID(0x13)}
				return b
			}})
			return w.recovery()
		}},
		{"kind 43 affinity copy unprotected", "normal transaction bind requires the affinity on every member", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			return dropResultAccept(t, w, x.affinity2)
		}},
		{"G-T5 prepared term differs from its begin", "normal transaction prepared differs from its begin coordinator or term", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, txnTweaks{TxnPreparedKind: func(p any) any { r := p.(TxnPrepared); r.Term = 2; return r }})
			return w.recovery()
		}},
		{"G-T10 home edits differ from the ledgers", "normal transaction home edits differ from the install's foreign ledger entries", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, nil)
			buildHomeAndLifetimeWith(t, w, func(e *HomeEdit) { e.EntryRevision = 2 })
			return w.recovery()
		}},
		{"G-T11 second protected install", "normal transaction duplicate protected phase grant for one role", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			w.phase(t, txnV1, x.op, func(h TxnSlot) any {
				i := payloadOf[TxnInstall](txnIndex{graph: w.records}, x.install1)
				i.Header = h
				return i
			})
			return w.recovery()
		}},
	}
}

func txnDecisionRuleCases() []txnRuleCase {
	later := func(w *txnWorld, x txnRefs, outcome uint8, adopted *NormalRef) func(TxnSlot) any {
		return func(h TxnSlot) any {
			d := payloadOf[TxnDecision](txnIndex{graph: w.records}, x.decision)
			d.Header, d.Term, d.Adopted = h, 2, adopted
			if outcome == TxnAbort {
				d.Outcome, d.Code, d.Prepares = TxnAbort, txnAbortRequested, nil
			}
			return d
		}
	}
	return []txnRuleCase{
		{"G-T7 adopted decision changes the outcome", "normal transaction adopted decision differs", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			w.phase(t, txnV1, x.op, later(w, x, TxnAbort, &x.decision))
			return w.recovery()
		}},
		{"G-T7 later term without adoption", "normal transaction later decision does not adopt the protected COMMIT", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			w.phase(t, txnV1, x.op, later(w, x, TxnCommit, nil))
			return w.recovery()
		}},
		{"G-T5 complete code differs from the decision", "normal transaction complete differs from its barrier or decision", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, txnAbortTweaks(3))
			return w.recovery()
		}},
		{"G-T5 complete cuts differ from the barrier", "normal transaction complete differs from its barrier or decision", func(t testing.TB, w *txnWorld) NormalRecovery {
			cut := func(o TxnOutcome) TxnOutcome { o.Committed = o.Committed[:1]; return o }
			buildTxn(t, w, txnTweaks{
				TxnCompleteKind: func(p any) any { c := p.(TxnComplete); c.Outcome = cut(c.Outcome); return c },
				TxnResultKind:   func(p any) any { r := p.(TxnResult); r.Outcome = cut(r.Outcome); return r },
			})
			return w.recovery()
		}},
	}
}

// txnCutTweaks move the second cut of the barrier, and of the COMPLETE and
// result that copy it, to a volume outside the affinity members.
func txnCutTweaks() txnTweaks {
	move := func(cuts []NormalCut) []NormalCut {
		cuts = append([]NormalCut(nil), cuts...)
		cuts[1].Volume = fixtureUUID(0x13)
		return cuts
	}
	return txnTweaks{
		TxnViewBarrierKind: func(p any) any { b := p.(TxnViewBarrier); b.Cuts = move(b.Cuts); return b },
		TxnCompleteKind:    func(p any) any { c := p.(TxnComplete); c.Outcome.Committed = move(c.Outcome.Committed); return c },
		TxnResultKind:      func(p any) any { r := p.(TxnResult); r.Outcome.Committed = move(r.Outcome.Committed); return r },
	}
}

// txnClauseRuleCases pin single clauses of rules whose other clauses have
// their own cases (review round 2).
func txnClauseRuleCases() []txnRuleCase {
	return []txnRuleCase{
		{"G-T5 prepared names another coordinator", "normal transaction prepared differs from its begin coordinator or term", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, txnTweaks{TxnPreparedKind: func(p any) any { r := p.(TxnPrepared); r.Coordinator = txnV2; return r }})
			return w.recovery()
		}},
		{"G-T5 barrier cuts a non-member", "normal transaction barrier misses a protected install or a member cut", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, txnCutTweaks())
			return w.recovery()
		}},
		{"G-T5 ABORT install keeps a prepare the decision does not list", "normal transaction install differs from its decision", func(t testing.TB, w *txnWorld) NormalRecovery {
			tw := txnAbortTweaks(txnAbortRequested)
			tw[TxnInstallKind] = func(p any) any { i := p.(TxnInstall); i.Outcome = TxnAbort; return i }
			buildTxn(t, w, tw)
			return w.recovery()
		}},
		{"G-T10 lifetime cause unprotected", "normal transaction lifetime cause or previous object", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, nil)
			home, _ := buildHomeAndLifetime(t, w)
			return dropResultAccept(t, w, home)
		}},
		{"G-T10 lifetime previous names another object", "normal transaction lifetime cause or previous object", func(t testing.TB, w *txnWorld) NormalRecovery {
			buildTxn(t, w, nil)
			_, lifetime := buildHomeAndLifetime(t, w)
			l := w.records[lifetime].Payload.(TxnLifetime)
			owner := l.Header // O=A for the owner-origin lifetime chain
			l.Header, l.Previous = w.header(txnV2), &lifetime
			l.Header.Origin, l.Header.OriginLaunch, l.Header.Recipient = owner.Origin, owner.OriginLaunch, owner.Recipient
			l.Object.Allocation[0] ^= 0xff
			w.protectOwner(t, w.issue(t, txnV2, w.freshOp(), l))
			return w.recovery()
		}},
		{"G-T8 floor terminal result above the new floor", "normal transaction floor terminal result outside its range", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			id, claim := txnClaimAndID(w, x.session, 2)
			op := w.freshOp()
			second, _, _ := w.phase(t, txnV1, op, claim)
			rejected, _, _ := w.phase(t, txnV1, op, func(h TxnSlot) any {
				return TxnResult{Header: h, ID: id, Claim: second, Outcome: TxnOutcome{Outcome: TxnRejected, Code: 1}}
			})
			buildFloor(t, w, func(f *TxnFloor) { f.Terminal = txnSortedRefs(append(f.Terminal, rejected)) })
			return w.recovery()
		}},
	}
}

// txnAdoptionRuleCases pin each clause of "adopted decision differs" alone.
func txnAdoptionRuleCases() []txnRuleCase {
	later := func(w *txnWorld, base NormalRef, term uint64, adopted *NormalRef, change func(*TxnDecision)) func(TxnSlot) any {
		return func(h TxnSlot) any {
			d := payloadOf[TxnDecision](txnIndex{graph: w.records}, base)
			d.Header, d.Term, d.Adopted = h, term, adopted
			change(&d)
			return d
		}
	}
	keep := func(*TxnDecision) {}
	const adoptedDiffers = "normal transaction adopted decision differs"
	return []txnRuleCase{
		{"G-T7 adoption changes only the outcome", adoptedDiffers, func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			w.phase(t, txnV1, x.op, later(w, x.decision, 2, &x.decision, func(d *TxnDecision) { d.Outcome, d.Code = TxnAbort, txnAbortRequested }))
			return w.recovery()
		}},
		{"G-T7 adoption changes only the prepares", adoptedDiffers, func(t testing.TB, w *txnWorld) NormalRecovery {
			tw := txnAbortTweaks(txnAbortRequested)
			tw[TxnDecisionKind] = func(p any) any { d := p.(TxnDecision); d.Outcome, d.Code = TxnAbort, txnAbortRequested; return d }
			x := buildTxn(t, w, tw)
			w.phase(t, txnV1, x.op, later(w, x.decision, 2, &x.decision, func(d *TxnDecision) { d.Prepares = nil }))
			return w.recovery()
		}},
		{"G-T7 NO_EFFECT decision with the other outcome in one term", "normal transaction conflicting decisions in one term", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			abort := later(w, x.decision, 1, nil, func(d *TxnDecision) { d.Outcome, d.Code, d.Prepares = TxnAbort, txnAbortRequested, nil })
			w.protect(t, w.issue(t, txnV1, x.op, abort(w.header(txnV1))), 2) // selected NO_EFFECT
			return w.recovery()
		}},
		{"G-T7 second effective decision in one term", "normal transaction conflicting decisions in one term", func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			w.issue(t, txnV1, x.op, later(w, x.decision, 1, nil, keep)(w.header(txnV1))) // not NO_EFFECT, not protected
			return w.recovery()
		}},
		{"G-T7 adoption of a later term", adoptedDiffers, func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, nil)
			third, _, _ := w.phase(t, txnV1, x.op, later(w, x.decision, 3, &x.decision, keep))
			w.phase(t, txnV1, x.op, later(w, x.decision, 2, &third, keep))
			return w.recovery()
		}},
	}
}
