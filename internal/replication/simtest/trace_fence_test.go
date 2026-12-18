package simtest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/sim"
)

// eachFence runs fn once per seed in a fresh world with RC08's close and
// gate machine.
func eachFence(t *testing.T, fn func(*testing.T, *FenceWorld)) {
	each(t, func(t *testing.T, w *World) { fn(t, NewFence(w)) })
}

// passes requires the oracle to accept the whole trace.
func passes(t *testing.T, fw *FenceWorld) {
	t.Helper()
	if r := fw.History.Check(); r.Verdict != sim.ConcurrentPass {
		t.Fatalf("oracle %s: %s\ncalls %+v\nreads %+v", r.Verdict, r.Reason, fw.History.Trace.Calls, fw.History.Trace.Reads)
	}
}

// refuted requires the oracle to reject the trace as recorded, and to
// accept it without its last read: the stale read is the refuted step.
func refuted(t *testing.T, fw *FenceWorld, name string) {
	t.Helper()
	if r := fw.History.Check(); r.Verdict != sim.ConcurrentFail {
		t.Fatalf("negative %q not refuted: %s %s", name, r.Verdict, r.Reason)
	}
	control := fw.History.Trace.Clone()
	control.Reads = control.Reads[:len(control.Reads)-1]
	if r := sim.CheckConcurrentHistory(t.Context(), control, sim.ConcurrentLimits{States: 500000}); r.Verdict != sim.ConcurrentPass {
		t.Fatalf("negative %q without its stale read: %s %s", name, r.Verdict, r.Reason)
	}
}

// flagged requires the gate check to report a problem containing want.
func flagged(t *testing.T, fw *FenceWorld, want string) {
	t.Helper()
	got := fw.GateCheck()
	for _, p := range got {
		if strings.Contains(p, want) {
			return
		}
	}
	t.Fatalf("gate check %q does not flag %q", got, want)
}

func gateClean(t *testing.T, fw *FenceWorld) {
	t.Helper()
	if got := fw.GateCheck(); len(got) != 0 {
		t.Fatalf("gate check: %q", got)
	}
}

// waitingFor requires the close set to be incomplete, WAITING(exclusion),
// waiting exactly for n's domains.
func waitingFor(t *testing.T, fw *FenceWorld, n Node) {
	t.Helper()
	st := fw.Closer.Status()
	if st.Complete || st.Reason != "WAITING(exclusion)" || len(st.Waiting) == 0 {
		t.Fatalf("close set %+v", st)
	}
	for _, k := range st.Waiting {
		if k.Launch.Node != fw.machines[n].id {
			t.Fatalf("waiting for %s, not only %s", k, n)
		}
	}
	if err := fw.Activate(); !errors.Is(err, fence.ErrGated) {
		t.Fatalf("successor activated while waiting: %v", err)
	}
}

// workload is the R09 conflicting same-file plan with an owner read at A.
func workload(t *testing.T, fw *FenceWorld, tag string) {
	t.Helper()
	fw.Submit(NodeC, tag+"-xy", write("f", 1, "XY"))
	fw.Submit(NodeD, tag+"-zw", write("f", 1, "ZW"))
	fw.Run()
	if _, err := fw.ReadAt(NodeA, tag); err != nil {
		t.Fatal(err)
	}
}

// f01Prefix runs F01 steps 1-6: workload, A partitioned with its process
// alive, a pending owner write, the close of B..E with A unreachable, TTL
// expiry, and a brief heal whose Auth1 traffic is refused.
func f01Prefix(t *testing.T, fw *FenceWorld) *Call {
	t.Helper()
	workload(t, fw, "prefix")
	passes(t, fw)
	fw.Partition(NodeA)
	own := fw.SubmitOwner("own", write("f", 0, "QQ"))
	fw.A.pump()
	fw.OwnerStage()
	fw.Run()
	if fw.History.Reply(own) != nil {
		t.Fatal("owner write completed without B")
	}
	if _, err := fw.ReadAt(NodeA, "isolated"); err != nil {
		t.Fatalf("read before any transfer: %v", err)
	}
	fw.Allocate()
	fw.CloseRound(NodeA, NodeB, NodeC, NodeD, NodeE)
	for _, n := range []Node{NodeB, NodeC, NodeD, NodeE} {
		fw.requireFloor(t, n, true)
	}
	fw.requireFloor(t, NodeA, false)
	fw.ElapseTTL()
	waitingFor(t, fw, NodeA)
	// Heal briefly: A's held owner frames and a fresh grant under Auth1.
	fw.Heal(NodeA)
	late := fw.Submit(NodeD, "late", write("f", 3, "L"))
	fw.Run()
	if len(fw.Bus.Rejected) == 0 || fw.History.Reply(own) != nil || fw.History.Reply(late) != nil {
		t.Fatalf("Auth1 traffic after the close: rejected %d own %v late %v", len(fw.Bus.Rejected), fw.History.Reply(own), fw.History.Reply(late))
	}
	for _, r := range fw.Bus.Rejected {
		if !strings.HasPrefix(r.Err.Error(), "receiver") || !errors.Is(fw.Stores[r.Message.To].Closed(fw.Authority), promise.ErrClosed) {
			t.Fatalf("%s refused by %v, want a receiver whose floor closes Auth1", r.Message.Label, r.Err)
		}
	}
	fw.Partition(NodeA)
	return own
}

// F01: the replacement activates only after A's positive exclusion; the old
// A neither acknowledges a write nor serves a stale read after transfer.
func TestFenceF01PartitionedOwner(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		f01Prefix(t, fw)
		fw.Stop(NodeA)
		for _, r := range fw.Closer.Completions() {
			want := fence.Cooperative
			if r.Domain.Launch.Node == fw.machines[NodeA].id {
				want = fence.Fenced
			}
			if r.Method != want {
				t.Fatalf("%s closed %v, want %v", r.Domain, r.Method, want)
			}
		}
		fw.RestartRecoveryOnly(NodeA)
		if err := fw.Activate(); err != nil {
			t.Fatal(err)
		}
		fw.SuccessorWrite("succ", write("f", 0, "SS"))
		if got := content(fw.mustRead(t, NodeB, "succ"), fw.File()); !strings.HasPrefix(got, "SS") {
			t.Fatalf("successor read %q", got)
		}
		if _, err := fw.ReadAt(NodeA, "old-a"); err == nil {
			t.Fatal("the fenced A served a read")
		}
		gateClean(t, fw)
		passes(t, fw)
	})
}

// F01 negative skip-fence: the gate refuses; forced open, A's live client
// reads after the successor's write and the oracle refutes the stale read.
func TestFenceF01SkipFenceRefuted(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		f01Prefix(t, fw)
		flagged(t, fw, "unclosed")
		fw.ForceActivate()
		fw.SuccessorWrite("succ", write("f", 0, "SS"))
		if _, err := fw.ReadAt(NodeA, "stale"); err != nil {
			t.Fatal(err)
		}
		refuted(t, fw, "skip-fence")
	})
}

// F01 negative ack-without-persist: a participant answers CLOSED(P2) before
// its floor is synced and restarts below P2. The gate check refuses its
// close record and the restarted node refuses Auth1.
func TestFenceF01AckWithoutPersistRefused(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		workload(t, fw, "prefix")
		fw.Partition(NodeA)
		fw.Allocate()
		fw.AckWithoutPersist(NodeD)
		fw.CloseRound(NodeA, NodeB, NodeC, NodeE)
		fw.Stop(NodeA)
		fw.CrashRestart(NodeD)
		flagged(t, fw, "D without a synced floor")
		if err := fw.Arm(NodeD); !errors.Is(err, promise.ErrClosed) {
			t.Fatalf("restarted D accepts Auth1: %v", err)
		}
	})
}

// F01-J: a joined transition closes Auth1 with P2a and Auth1b with P2b; the
// gate needs every domain of both. Half-closed, Auth1b stays open.
func TestFenceF01JoinVariant(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		fw.Join()
		f01Prefix(t, fw)
		waitingFor(t, fw, NodeA)
		fw.Stop(NodeA)
		fw.RestartRecoveryOnly(NodeA)
		if err := fw.Activate(); err != nil {
			t.Fatal(err)
		}
		gateClean(t, fw)
		passes(t, fw)
	})
	t.Run("half-closed", func(t *testing.T) {
		fw := NewFence(New(t, 1))
		fw.Join()
		fw.halfJoin = true
		fw.Allocate()
		fw.CloseRound(NodeA, NodeB, NodeC, NodeD, NodeE)
		fw.Stop(NodeA)
		flagged(t, fw, "Auth1b")
		if err := fw.ArmFor(NodeD, fw.authB); err != nil {
			t.Fatalf("control: D refuses the open Auth1b: %v", err)
		}
	})
}

// f02Prefix runs F02 steps 1-4: a descriptor with cached data at A, A's
// grant g to D held on the bus (and anything A sends to C held too; C's
// later request waits behind g's slot), A paused inside an owner read, and
// the close of B..E while A's stop stays UNKNOWN past every TTL.
func f02Prefix(t *testing.T, fw *FenceWorld) *Descriptor {
	t.Helper()
	workload(t, fw, "prefix")
	d, err := fw.Open(NodeA)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.ReadDescriptor(d, "cached"); err != nil {
		t.Fatal(err)
	}
	fw.Bus.Fault(hold(func(m *Message) bool { return m.From == NodeA && (m.To == NodeC || m.To == NodeD) }))
	fw.Submit(NodeD, "g", write("f", 2, "G"))
	fw.Run()
	if !slices.ContainsFunc(fw.Bus.Held(), func(m *Message) bool { return m.Label == "grant" && m.To == NodeD }) {
		t.Fatalf("grant g to D not held: %v", fw.Bus.Held())
	}
	fw.Submit(NodeC, "c2", write("f", 0, "C"))
	fw.Run()
	fw.Pause(NodeA)
	fw.Allocate()
	fw.CloseRound(NodeB, NodeC, NodeD, NodeE)
	fw.StopUnknown(NodeA)
	fw.ElapseTTL()
	waitingFor(t, fw, NodeA)
	return d
}

// F02: a paused A that cannot stop keeps the successor gated; old messages,
// old descriptors and a restored older disk revive nothing.
func TestFenceF02PauseAndReplay(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		d := f02Prefix(t, fw)
		fw.Stop(NodeA)
		fw.RestartRecoveryOnly(NodeA)
		if err := fw.Activate(); err != nil {
			t.Fatal(err)
		}
		before := len(fw.Bus.Rejected)
		fw.ReplayHeld(true)
		refusedG := 0
		for _, r := range fw.Bus.Rejected[before:] {
			if r.Message.Label == "grant" && r.Message.To == NodeD && strings.HasPrefix(r.Err.Error(), "receiver D") {
				refusedG++
			}
		}
		if refusedG != 2 {
			t.Fatalf("grant g delivered twice to D, refused %d times: %v", refusedG, fw.Bus.Rejected[before:])
		}
		for _, n := range []Node{NodeD, NodeE} {
			if err := fw.ReplayAuthority(n); !errors.Is(err, promise.ErrClosed) {
				t.Fatalf("replayed Auth1 object installed at %s: %v", n, err)
			}
		}
		if _, err := fw.ReadDescriptor(d, "old-descriptor"); err == nil {
			t.Fatal("old descriptor returned data")
		}
		fw.restoreOlderRoot(t)
		fw.SuccessorWrite("succ", write("f", 0, "SS"))
		fw.mustRead(t, NodeB, "succ")
		gateClean(t, fw)
		passes(t, fw)
	})
}

// restoreOlderRoot is F02 step 8: A restarts on a control root from before
// step 4. Startup writes a counter floor from etcd, not promise bytes; a
// later close carrying P2 is accepted after a matching fresh grant. With
// etcd unreachable instead, startup waits.
func (fw *FenceWorld) restoreOlderRoot(t *testing.T) {
	t.Helper()
	st := fw.RestoreRoot(NodeA)
	f := fw.floor(NodeA)
	if st != promise.StartupRecoveryOnly || f.Promise != nil || f.Counter == nil || f.Counter.Epoch != fw.P2.Epoch {
		t.Fatalf("restored root: %v floor %+v", st, f)
	}
	if err := fw.Arm(NodeA); !errors.Is(err, promise.ErrClosed) {
		t.Fatalf("restored A accepts Auth1: %v", err)
	}
	if r, err := fw.Stores[NodeA].Promise(fw.Ctx, fw.Authority, fw.P2, fw.reader); err != nil || r.Outcome != promise.Accepted {
		t.Fatalf("P2 after the counter floor: %v %v", r.Outcome, err)
	}
	if f := fw.floor(NodeA); f.Promise == nil {
		t.Fatal("no promise file after the matching grant")
	}
	fw.Coord.SetQuorum(false)
	if st := fw.RestoreRoot(NodeA); st != promise.StartupWaiting {
		t.Fatalf("restored root with etcd unreachable: %v", st)
	}
	fw.Coord.SetQuorum(true)
	if st := fw.RestoreRoot(NodeA); st != promise.StartupRecoveryOnly {
		t.Fatalf("restored root after quorum: %v", st)
	}
}

// F02 negative resume-without-fence: A resumes instead of stopping; forced
// open, its old descriptor reads after the successor's write.
func TestFenceF02ResumeWithoutFenceRefuted(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		d := f02Prefix(t, fw)
		fw.ForceActivate()
		fw.SuccessorWrite("succ", write("f", 0, "SS"))
		fw.Resume(NodeA)
		if _, err := fw.ReadDescriptor(d, "resumed"); err != nil {
			t.Fatal(err)
		}
		refuted(t, fw, "resume-without-fence")
	})
}

// F02 negatives revive-incarnation and rollback-floor: a peer that
// re-admits A's old launch, or an A that takes its floor from a restored
// root without the etcd read, is flagged by the gate check.
func TestFenceF02ReviveAndRollbackFlagged(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		f02Prefix(t, fw)
		fw.Stop(NodeA)
		fw.ReviveAt(NodeC) // the bug: C's and D's authorizers ignore their floors
		fw.ReviveAt(NodeD)
		fw.ReplayHeld(false)
		flagged(t, fw, "accepted")
	})
	t.Run("rollback-floor", func(t *testing.T) {
		fw := NewFence(New(t, 1))
		f02Prefix(t, fw)
		fw.Stop(NodeA)
		fw.RestoreRootWithoutGrant(NodeA)
		flagged(t, fw, "A still accepts")
	})
}

// f04Detect runs F04 steps 1-4: workload, leader loss without detection,
// then quorum loss detected by every node's watch.
func f04Detect(t *testing.T, fw *FenceWorld) {
	t.Helper()
	workload(t, fw, "prefix")
	fw.reader.LoseLeader(3)
	workload(t, fw, "leaderless")
	for n := range nodeCount {
		if err := fw.Probe(n); err != nil {
			t.Fatalf("probe at %s during leader loss: %v", n, err)
		}
		if len(fw.Logs[n].Records()) != 0 {
			t.Fatalf("leader loss detected at %s", n)
		}
	}
	if fw.reader.Retries == 0 {
		t.Fatal("leader loss injected nothing")
	}
	fw.LoseQuorum()
	for n := range nodeCount {
		rs := fw.Logs[n].Records()
		if len(rs) != 2 || rs[0].Kind != fence.Detected || rs[1].Kind != fence.FenceRequested {
			t.Fatalf("%s records %+v", n, rs)
		}
		if _, err := fw.ReadAt(n, "gated-"+n.String()); !errors.Is(err, fence.ErrGated) {
			t.Fatalf("read at %s after detection: %v", n, err)
		}
		fw.GatedCall(n, "gated-call-"+n.String(), write("f", 0, "N"))
	}
	if len(fw.Broker) != 0 || fw.Closer != nil {
		t.Fatalf("broker requests %d without an allocated attempt", len(fw.Broker))
	}
}

// F04: detection gates and requests the fence; quorum returning reopens
// nothing; reopening needs revalidation, a written withdrawal and the
// controller's recorded acknowledgement (one lost acknowledgement retried).
func TestFenceF04CoordinationLoss(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		f04Detect(t, fw)
		fw.HealQuorum()
		for n := range nodeCount {
			if fw.Gates[n].State() != fence.Gated {
				t.Fatalf("%s reopened on quorum: %v", n, fw.Gates[n].State())
			}
		}
		fw.dropAckB = true
		fw.Revalidate()
		if fw.Gates[NodeB].State() != fence.Withdrawing {
			t.Fatalf("B after a lost acknowledgement: %v", fw.Gates[NodeB].State())
		}
		fw.Revalidate()
		for n := range nodeCount {
			rs := fw.Logs[n].Records()
			if fw.Gates[n].State() != fence.Serving || len(rs) != 3 || rs[2].Kind != fence.Withdrawn {
				t.Fatalf("%s %v records %+v", n, fw.Gates[n].State(), rs)
			}
		}
		workload(t, fw, "reopened")
		gateClean(t, fw)
		passes(t, fw)
	})
}

// F04 variant (steps 7-8): an attempt allocated before quorum loss
// completes A's fence during it, recorded apart from the detections; after
// healing, the higher grant supersedes Auth1 and the transition finishes.
func TestFenceF04FenceDuringQuorumLoss(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		workload(t, fw, "prefix")
		fw.Partition(NodeA)
		fw.Allocate()
		fw.RequestFence(NodeA)
		fw.LoseQuorum()
		fw.Stop(NodeA)
		if c := fw.Closer.Completions(); len(c) != 2 || c[0].Method != fence.Fenced {
			t.Fatalf("completions %+v", c)
		}
		if _, err := fw.ctl.Allocate(fw.Ctx, coord.Request{Volume: fw.volume, Owner: fw.machines[NodeB].id, Incarnation: fw.Launch(NodeB).Incarnation, PolicyRevision: fw.policyRevision, ExpectedGrant: fw.Alloc.Revision}); !errors.Is(err, coord.ErrUnavailable) {
			t.Fatalf("allocation during quorum loss: %v", err)
		}
		if err := fw.Activate(); !errors.Is(err, fence.ErrGated) {
			t.Fatalf("promotion during quorum loss: %v", err)
		}
		fw.HealQuorum()
		fw.Revalidate()
		for _, n := range []Node{NodeB, NodeC, NodeD, NodeE} {
			if fw.Gates[n].State() != fence.Superseded || fw.floor(n).Counter == nil {
				t.Fatalf("%s %v floor %+v", n, fw.Gates[n].State(), fw.floor(n))
			}
		}
		fw.CloseRound(NodeB, NodeC, NodeD, NodeE)
		fw.RestartRecoveryOnly(NodeA)
		if err := fw.Activate(); err != nil {
			t.Fatal(err)
		}
		fw.SuccessorWrite("succ", write("f", 0, "SS"))
		fw.mustRead(t, NodeB, "succ")
		gateClean(t, fw)
		passes(t, fw)
	})
}

// F04 negatives reopen-on-quorum and withdraw-skipped: a node that reopens
// on quorum alone, or after G-06 without a recorded withdrawal, is flagged.
func TestFenceF04ReopenNegativesFlagged(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		f04Detect(t, fw)
		fw.HealQuorum()
		fw.ReopenUnchecked(NodeC) // the bug: quorum alone reopens C
		fw.Submit(NodeC, "between", write("f", 3, "B"))
		fw.Run()
		flagged(t, fw, "C reopened without")
	})
	t.Run("withdraw-skipped", func(t *testing.T) {
		fw := NewFence(New(t, 2))
		f04Detect(t, fw)
		fw.HealQuorum()
		fw.ReopenUnchecked(NodeD) // the bug: D reopens without writing its withdrawal
		fw.Revalidate()           // the other nodes reopen correctly
		flagged(t, fw, "D reopened without")
	})
}

// F04 negative detect-as-fence: promoting on detection records alone leaves
// A's domains unclosed, and A's live cache serves a stale read.
func TestFenceF04DetectAsFenceRefuted(t *testing.T) {
	t.Parallel()
	eachFence(t, func(t *testing.T, fw *FenceWorld) {
		workload(t, fw, "prefix")
		fw.Partition(NodeA)
		fw.Allocate()
		fw.RequestFence(NodeA)
		fw.LoseQuorum()
		fw.HealQuorum()
		fw.Revalidate()
		fw.CloseRound(NodeB, NodeC, NodeD, NodeE)
		flagged(t, fw, "unclosed")
		if !slices.ContainsFunc(fw.Closer.Status().Waiting, func(k fence.Key) bool { return k.Launch.Node == fw.machines[NodeA].id }) {
			t.Fatal("A's domains not waiting")
		}
		fw.ForceActivate()
		fw.SuccessorWrite("succ", write("f", 0, "SS"))
		fw.CachedRead(NodeA, "cache-hit")
		refuted(t, fw, "detect-as-fence")
	})
}
