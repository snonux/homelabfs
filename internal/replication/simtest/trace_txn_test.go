package simtest

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/sim"
)

// The SN23 suite mirrors the OriginTransactions.tla traces: one transaction
// T and one ordinary request U race for A's single reservation in a
// two-volume closure. T enters through D, an admitted origin outside R (W in
// the model); U through C. The seed picks which of them A serves first.

// txnPass fails unless the engine is clean, its whole graph passes
// VerifyTxnGraph and the oracle finds a legal linearization.
func txnPass(t *testing.T, w *TxnWorld) {
	t.Helper()
	if err := w.Seq.Err(); err != nil || len(w.Bus.Failed) != 0 {
		t.Fatalf("sequencer %v, failed %v", err, w.Bus.Failed)
	}
	if err := w.Seq.Verify(); err != nil {
		t.Fatalf("VerifyTxnGraph: %v", err)
	}
	if r := w.Check(); r.Verdict != sim.ConcurrentPass {
		t.Fatalf("oracle %s: %s\ncalls %+v", r.Verdict, r.Reason, w.Trace.Calls)
	}
}

// txnRefuted requires the oracle to find no legal linearization.
func txnRefuted(t *testing.T, w *TxnWorld) {
	t.Helper()
	if r := w.Check(); r.Verdict != sim.ConcurrentFail {
		t.Fatalf("oracle did not refute the history: %s %s", r.Verdict, r.Reason)
	}
}

func txnStatus(t *testing.T, w *TxnWorld, c *TxnCall, status, code string) {
	t.Helper()
	if r := w.Reply(c); r == nil || r.Status != status || r.Code != code {
		t.Fatalf("%s reply %+v, want %s/%s", c.Attempt, r, status, code)
	}
}

// txnOrders counts which of the two requests A served first over the seeds.
type txnOrders struct{ txnFirst, ordinaryFirst int }

func (o *txnOrders) note(w *TxnWorld, txn, ordinary *TxnCall) {
	if w.Before(txn, ordinary) {
		o.txnFirst++
	} else {
		o.ordinaryFirst++
	}
}

func (o *txnOrders) both(t *testing.T) {
	t.Helper()
	if o.txnFirst == 0 || o.ordinaryFirst == 0 {
		t.Fatalf("seeds explored one grant order only: %+v", *o)
	}
}

func TestTxnRenameAgainstChmod(t *testing.T) {
	t.Parallel()
	var orders txnOrders
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewTxnWorld(t, seed, rot, NodeD, origintxn.BugNone)
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		chmod := w.Chmod("chmod", NodeC, "d", 0o555)
		w.Run()
		final := w.Read("final")
		txnStatus(t, w, chmod, "committed", "ok")
		if w.Before(rename, chmod) {
			// Ordered witness: T's rename precedes U's chmod.
			txnStatus(t, w, rename, "committed", "ok")
			if !txnHas(final, w.Volumes[1], "g") || txnHas(final, w.Volumes[0], "d/f") {
				t.Fatalf("rename not visible as a whole: %+v", final.Names)
			}
		} else {
			// Permission witness: the chmod precedes T, whose protected
			// rejection has no effect and no bind.
			txnStatus(t, w, rename, "rejected", "permission")
			if txnHas(final, w.Volumes[1], "g") || !txnHas(final, w.Volumes[0], "d/f") || w.Kinds(record.TxnBindKind) != 0 {
				t.Fatalf("denied rename had an effect: %+v", final.Names)
			}
		}
		orders.note(w, rename, chmod)
		txnPass(t, w)
	})
	orders.both(t)
}

func TestTxnLinkAgainstWrite(t *testing.T) {
	t.Parallel()
	var orders txnOrders
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewTxnWorld(t, seed, rot, NodeD, origintxn.BugNone)
		link := w.Execute("link", NodeD, 1, "link", "d/f", "g")
		write := w.Write("write", NodeC, "d/f", 2, "XY")
		w.Run()
		final := w.Read("final")
		txnStatus(t, w, link, "committed", "ok")
		txnStatus(t, w, write, "committed", "ok")
		// Alias witness: one home, two names, shared data, link count two.
		a, b := txnObject(final, w.Volumes[0], "d/f"), txnObject(final, w.Volumes[1], "g")
		if a == nil || b == nil || a.ID != b.ID || a.ID.Home != w.Volumes[0] || a.Nlink != 2 || string(a.Data) != "abXY" {
			t.Fatalf("alias state %+v %+v", a, b)
		}
		orders.note(w, link, write)
		txnPass(t, w)
	})
	orders.both(t)
}

func TestTxnRenameAgainstBarrier(t *testing.T) {
	t.Parallel()
	var orders txnOrders
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewTxnWorld(t, seed, rot, NodeD, origintxn.BugNone)
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		barrier := w.Barrier("barrier", NodeC)
		w.Run()
		w.Read("final")
		txnStatus(t, w, rename, "committed", "ok")
		txnStatus(t, w, barrier, "committed", "ok")
		// The barrier's captured cut holds the whole rename or none of it.
		cut := w.BarrierView(barrier)
		if txnHas(cut, w.Volumes[1], "g") == txnHas(cut, w.Volumes[0], "d/f") {
			t.Fatalf("barrier cut splits the transaction: %+v", cut.Names)
		}
		if txnHas(cut, w.Volumes[1], "g") != w.Before(rename, barrier) {
			t.Fatalf("barrier cut does not match the reservation order")
		}
		orders.note(w, rename, barrier)
		txnPass(t, w)
	})
	orders.both(t)
}

// Lostreply and Retry witnesses: T commits, its reply to D is dropped, and a
// same-ID retry through E returns the same result with one effect and one
// path resolution. A retry while T is in flight is PENDING, and other bytes
// under the identity are ID_CONFLICT.
func TestTxnCrossOriginRetry(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewTxnWorld(t, seed, rot, NodeD, origintxn.BugNone)
		w.Bus.Fault(dropFirst(to("txn:reply", NodeD)))
		w.Bus.Fault(hold(to("txn:grant/decision", NodeD)))
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		w.Run()
		pending := w.Retry("pending", NodeE, rename)
		conflict := w.Execute("conflict", NodeE, 1, "rename", "d/f", "other")
		w.Run()
		txnStatus(t, w, pending, "pending", "")
		txnStatus(t, w, conflict, "conflict", "id_conflict")
		w.Bus.ClearFaults()
		w.Bus.Fault(dropFirst(to("txn:reply", NodeD)))
		w.Bus.Release(all)
		w.Run()
		if w.Reply(rename) != nil {
			t.Fatal("the dropped reply reached D")
		}
		retry := w.Retry("retry", NodeE, rename)
		again := w.Retry("again", NodeC, rename)
		w.Run()
		w.Read("final")
		txnStatus(t, w, retry, "committed", "ok")
		first, second := w.Reply(retry), w.Reply(again)
		if first.Origin != w.Origin(NodeD) || !slices.Equal(first.StableResult, second.StableResult) || second.Origin != first.Origin {
			t.Fatalf("retry results differ or moved origin: %+v %+v", first, second)
		}
		if w.Plans() != 1 || w.Kinds(record.TxnClaimKind) != 1 {
			t.Fatalf("retry resolved paths again: plans %d claims %d", w.Plans(), w.Kinds(record.TxnClaimKind))
		}
		txnPass(t, w)
	})
}

// Owner profile: T originates at A, so O = A and M = B.
func TestTxnOwnerOrigin(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewTxnWorld(t, seed, rot, NodeA, origintxn.BugNone)
		rename := w.Execute("rename", NodeA, 1, "rename", "d/f", "g")
		chmod := w.Chmod("chmod", NodeC, "d", 0o555)
		w.Run()
		w.Read("final")
		txnStatus(t, w, chmod, "committed", "ok")
		if r := w.Reply(rename); r == nil || r.Origin != w.Origin(NodeA) {
			t.Fatalf("owner-origin reply %+v", r)
		}
		txnPass(t, w)
	})
}

// Cancel: an ABORT wins before the decision is issued and leaves no effect.
func TestTxnCancelBeforeDecision(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		w := NewTxnWorld(t, seed, rot, NodeD, origintxn.BugNone)
		w.Bus.Fault(hold(to("txn:grant/prepared", NodeD)))
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		w.Run()
		w.Cancel(rename)
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		w.Run()
		final := w.Read("final")
		txnStatus(t, w, rename, "aborted", "cancelled")
		if txnHas(final, w.Volumes[1], "g") || !txnHas(final, w.Volumes[0], "d/f") {
			t.Fatalf("aborted rename had an effect: %+v", final.Names)
		}
		txnPass(t, w)
	})
}

// Partial witness: with the decision and the first install protected and
// the second install outstanding, nothing is published.
func TestTxnPartialInstallIsInvisible(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, carrier *World) {
		w := NewTxnWorldOn(carrier, NodeD, origintxn.BugNone)
		w.Bus.Fault(hold(func(m *Message) bool {
			return m.Label == "txn:grant/install" && m.To == NodeD && w.Kinds(record.TxnInstallKind) == 2
		}))
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		w.Run()
		mid := w.Read("partial")
		if w.Kinds(record.TxnInstallKind) != 2 || txnHas(mid, w.Volumes[1], "g") || !txnHas(mid, w.Volumes[0], "d/f") || w.Reply(rename) != nil {
			t.Fatalf("partial install visible: %+v", mid.Names)
		}
		w.Bus.ClearFaults()
		w.Bus.Release(all)
		w.Run()
		w.Read("final")
		txnStatus(t, w, rename, "committed", "ok")
		txnPass(t, w)
	})
}

// Crash control for NegativeSync: after O and M lose their RAM, O's durable
// journal alone still proves the committed transaction.
func TestTxnCommittedSurvivesOriginAndMemoryLoss(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, carrier *World) {
		w := NewTxnWorldOn(carrier, NodeD, origintxn.BugNone)
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		w.Run()
		txnStatus(t, w, rename, "committed", "ok")
		w.CrashRoles(NodeD, NodeA)
		after := w.ReadRecovered("recovered", NodeD)
		if !txnHas(after, w.Volumes[1], "g") {
			t.Fatalf("committed rename lost: %+v", after.Names)
		}
		if r := w.Check(); r.Verdict != sim.ConcurrentPass {
			t.Fatalf("oracle %s: %s", r.Verdict, r.Reason)
		}
	})
}

// The Negative profiles of OriginTransactions.tla. Each removes one check
// from the engine and the history oracle refutes what a client then sees.

func TestTxnNegativeVisibility(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, carrier *World) {
		w := NewTxnWorldOn(carrier, NodeD, origintxn.BugVisibility)
		w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		w.Run()
		w.Read("final")
		txnRefuted(t, w)
	})
}

func TestTxnNegativePrepare(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, carrier *World) {
		w := NewTxnWorldOn(carrier, NodeD, origintxn.BugPrepare)
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		w.Run()
		w.Read("final")
		txnStatus(t, w, rename, "committed", "ok")
		txnRefuted(t, w)
		if err := w.Seq.Verify(); err == nil {
			t.Fatal("VerifyTxnGraph accepted a COMMIT without every prepare")
		}
	})
}

func TestTxnNegativeResult(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, carrier *World) {
		w := NewTxnWorldOn(carrier, NodeD, origintxn.BugResult)
		w.Bus.Fault(hold(to("txn:grant/begin", NodeD)))
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		w.Run()
		txnStatus(t, w, rename, "committed", "ok")
		w.Read("after-reply")
		txnRefuted(t, w)
	})
}

func TestTxnNegativeSync(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, carrier *World) {
		w := NewTxnWorldOn(carrier, NodeD, origintxn.BugNone)
		w.NoSync(NodeD)
		rename := w.Execute("rename", NodeD, 1, "rename", "d/f", "g")
		w.Run()
		txnStatus(t, w, rename, "committed", "ok")
		w.CrashRoles(NodeD, NodeA)
		w.ReadRecovered("recovered", NodeD)
		txnRefuted(t, w)
	})
}

// NegativeSelf: the recipient rule refuses O's own memory as the second
// holder, so no grant exists and nothing is replied.
func TestTxnNegativeSelf(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, carrier *World) {
		w := NewTxnWorldOn(carrier, NodeD, origintxn.BugSelf)
		if w.Seq.Err() == nil || len(w.Seq.Issued()) != 0 {
			t.Fatalf("O's own memory counted: err %v issued %d", w.Seq.Err(), len(w.Seq.Issued()))
		}
	})
}
