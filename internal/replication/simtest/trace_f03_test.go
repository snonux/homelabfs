package simtest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/fence"
)

// F03 (Simulation.md "F03: etcd-only partition, then replication-only
// partition", SN06): authority and data readiness are enforced
// independently. Every cell runs on 8 seeds x 3 rotations, so the
// partitioned role sits on every replica machine.

// eachCoord runs fn per rotation and seed in a fresh F03 world.
func eachCoord(t *testing.T, fn func(*testing.T, *CoordWorld)) {
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) { fn(t, NewCoord(NewRotated(t, seed, rot))) })
}

// coordFlagged requires the F03 check to report a problem containing want.
func coordFlagged(t *testing.T, cw *CoordWorld, want string) {
	t.Helper()
	got := cw.Check()
	for _, p := range got {
		if strings.Contains(p, want) {
			return
		}
	}
	t.Fatalf("F03 check %q does not flag %q", got, want)
}

func coordClean(t *testing.T, cw *CoordWorld) {
	t.Helper()
	if got := cw.Check(); len(got) != 0 {
		t.Fatalf("F03 check: %q", got)
	}
}

// requireRecords requires n's P7 log to hold exactly the kinds.
func requireRecords(t *testing.T, cw *CoordWorld, n Node, kinds ...fence.RecordKind) {
	t.Helper()
	var got []fence.RecordKind
	for _, r := range cw.Logs[n].Records() {
		got = append(got, r.Kind)
	}
	if !slices.Equal(got, kinds) {
		t.Fatalf("%s records %v, want %v", n, got, kinds)
	}
}

// onlyDetected requires n alone to have written the detection and the fence
// request, every other node nothing.
func onlyDetected(t *testing.T, cw *CoordWorld, n Node) {
	t.Helper()
	for o := range nodeCount {
		if o == n {
			requireRecords(t, cw, o, fence.Detected, fence.FenceRequested)
		} else {
			requireRecords(t, cw, o)
		}
	}
}

// busHealthy requires the replication links to have refused and lost
// nothing: the outcome is the gate's, not the bus's.
func busHealthy(t *testing.T, cw *CoordWorld) {
	t.Helper()
	if len(cw.Bus.Rejected) != 0 || len(cw.Bus.Failed) != 0 || slices.ContainsFunc(cw.Bus.Log, func(l string) bool { return strings.HasPrefix(l, "drop ") }) {
		t.Fatalf("bus not healthy: rejected %v failed %v", cw.Bus.Rejected, cw.Bus.Failed)
	}
}

// f03PhaseOneAtA runs F03 steps 1-3: the workload, then A's coordination
// client alone partitioned. A detects, gates and requests the fence; a
// remote write and an owner write stay pending and A's read is refused
// although every replication link works.
func f03PhaseOneAtA(t *testing.T, cw *CoordWorld) (remote, own *Call) {
	t.Helper()
	workload(t, cw.FenceWorld, "prefix")
	passes(t, cw.FenceWorld)
	cw.PartitionCoord(NodeA)
	onlyDetected(t, cw, NodeA)
	remote = cw.SubmitAt(NodeD, "d-gated", write("f", 2, "DD"))
	own = cw.SubmitAt(NodeA, "own-gated", write("f", 0, "QQ"))
	cw.Run()
	if cw.History.Reply(remote) != nil || cw.History.Reply(own) != nil {
		t.Fatalf("a write completed at a gated A: remote %v own %v", cw.History.Reply(remote), cw.History.Reply(own))
	}
	if len(cw.Bus.Held()) == 0 {
		t.Fatal("the remote request was not held at A's admission gate")
	}
	if _, err := cw.ReadAt(NodeA, "gated"); !errors.Is(err, fence.ErrGated) {
		t.Fatalf("read at a gated A: %v", err)
	}
	busHealthy(t, cw)
	return remote, own
}

// F03 steps 1-4, variant heal: the healed client and a working bus reopen
// nothing; the G-06 check, equal counters and the recorded withdrawal do.
func TestF03EtcdOnlyHealAtA(t *testing.T) {
	t.Parallel()
	eachCoord(t, func(t *testing.T, cw *CoordWorld) {
		remote, _ := f03PhaseOneAtA(t, cw)
		if err := cw.RevalidateAt(NodeA); err == nil || cw.Gates[NodeA].State() != fence.Gated {
			t.Fatalf("revalidation through a partitioned client: %v %v", err, cw.Gates[NodeA].State())
		}
		cw.HealCoord(NodeA)
		cw.Run()
		if cw.Gates[NodeA].State() != fence.Gated || cw.History.Reply(remote) != nil {
			t.Fatalf("A reopened on the heal: %v", cw.Gates[NodeA].State())
		}
		if err := cw.RevalidateAt(NodeA); err != nil {
			t.Fatal(err)
		}
		requireRecords(t, cw, NodeA, fence.Detected, fence.FenceRequested, fence.Withdrawn)
		cw.Run()
		if cw.History.Reply(remote) == nil {
			t.Fatal("the held remote write did not complete after the reopen")
		}
		workload(t, cw.FenceWorld, "reopened")
		busHealthy(t, cw)
		coordClean(t, cw)
		passes(t, cw.FenceWorld)
	})
}

// f03Promote runs F03 step 5: the controller allocates P2 and B..E close.
// A persists P2 through its partitioned client (P2 rises above its floor)
// and its grant gate closes over the healthy bus, but its mounted view
// refuses, so the successor waits for A's view alone.
func f03Promote(t *testing.T, cw *CoordWorld) {
	t.Helper()
	f03PhaseOneAtA(t, cw)
	cw.Allocate()
	cw.CloseRoundVia(NodeA, NodeB, NodeC, NodeD, NodeE)
	for n := range nodeCount {
		cw.requireFloor(t, n, true)
	}
	for _, r := range cw.Closer.Completions() {
		if r.Method != fence.Cooperative {
			t.Fatalf("%s closed %v before any fence", r.Domain, r.Method)
		}
	}
	if !slices.ContainsFunc(cw.Closer.Completions(), func(r fence.Completion) bool {
		return r.Domain.Kind == fence.SequencerGate && r.Domain.Launch == cw.Launch(NodeA)
	}) {
		t.Fatal("A's grant gate did not close cooperatively")
	}
	waitingFor(t, cw.FenceWorld, NodeA)
	st := cw.Closer.Status()
	if len(st.Waiting) != 1 || st.Waiting[0].Kind != fence.View {
		t.Fatalf("waiting %v, want A's view domain only", st.Waiting)
	}
	busHealthy(t, cw)
}

// F03 steps 5-6, variant promote: a working bus closes no mounted domain;
// the gate opens only after A's fence.
func TestF03EtcdOnlyPromoteAtA(t *testing.T) {
	t.Parallel()
	eachCoord(t, func(t *testing.T, cw *CoordWorld) {
		f03Promote(t, cw)
		cw.Stop(NodeA)
		cw.RestartRecoveryOnly(NodeA)
		if err := cw.Activate(); err != nil {
			t.Fatal(err)
		}
		cw.SuccessorWrite("succ", write("f", 0, "SS"))
		if got := content(cw.mustRead(t, NodeB, "succ"), cw.File()); !strings.HasPrefix(got, "SS") {
			t.Fatalf("successor read %q", got)
		}
		coordClean(t, cw)
		passes(t, cw.FenceWorld)
	})
}

// f03PhaseTwoAtA runs F03 steps 1-4 (heal) and step 7: every bus link of A
// drops while every coordination client is healthy. A detects nothing and
// keeps Auth1, completes no write, and still reads its committed view.
func f03PhaseTwoAtA(t *testing.T, cw *CoordWorld) (own, remote *Call) {
	t.Helper()
	f03PhaseOneAtA(t, cw)
	cw.HealCoord(NodeA)
	if err := cw.RevalidateAt(NodeA); err != nil {
		t.Fatal(err)
	}
	cw.Run()
	cw.DropLinks(NodeA)
	own = cw.SubmitAt(NodeA, "own-cut", write("f", 1, "OO"))
	cw.A.pump()
	cw.OwnerStage()
	remote = cw.SubmitAt(NodeC, "c-cut", write("f", 3, "CC"))
	cw.Run()
	requireRecords(t, cw, NodeA, fence.Detected, fence.FenceRequested, fence.Withdrawn)
	for _, n := range []Node{NodeB, NodeC, NodeD, NodeE} {
		requireRecords(t, cw, n)
	}
	if cw.Gates[NodeA].State() != fence.Serving || !cw.AuthorityHealthy(NodeA) {
		t.Fatalf("A lost its authority on a replication partition: %v", cw.Gates[NodeA].State())
	}
	if cw.History.Reply(own) != nil || cw.History.Reply(remote) != nil {
		t.Fatalf("a write completed at a cut A: own %v remote %v", cw.History.Reply(own), cw.History.Reply(remote))
	}
	if _, err := cw.ReadAt(NodeA, "cut-read"); err != nil {
		t.Fatalf("committed read at a cut A: %v", err)
	}
	return own, remote
}

// F03 steps 7-8, variant promote2: an allocation in coordination is no
// close; the successor waits for A's domains until A's fence.
func TestF03ReplicationOnlyAtA(t *testing.T) {
	t.Parallel()
	eachCoord(t, func(t *testing.T, cw *CoordWorld) {
		f03PhaseTwoAtA(t, cw)
		cw.Allocate()
		cw.CloseRoundVia(NodeA, NodeB, NodeC, NodeD, NodeE)
		cw.requireFloor(t, NodeA, false)
		waitingFor(t, cw.FenceWorld, NodeA)
		cw.Stop(NodeA)
		cw.RestartRecoveryOnly(NodeA)
		if err := cw.Activate(); err != nil {
			t.Fatal(err)
		}
		cw.SuccessorWrite("succ", write("f", 0, "SS"))
		cw.mustRead(t, NodeB, "succ")
		coordClean(t, cw)
		passes(t, cw.FenceWorld)
	})
}

// F03 other roles, phase 1: B or C detects and gates its own admissions;
// A's closure keeps its authority and remote writes complete; reopening at
// that node needs the same three conditions as at A.
func TestF03EtcdOnlyAtPartnerAndReplica(t *testing.T) {
	t.Parallel()
	for _, n := range []Node{NodeB, NodeC} {
		t.Run(n.String(), func(t *testing.T) {
			eachCoord(t, func(t *testing.T, cw *CoordWorld) {
				workload(t, cw.FenceWorld, "prefix")
				cw.PartitionCoord(n)
				onlyDetected(t, cw, n)
				gated := cw.SubmitAt(n, "gated", write("f", 2, "GG"))
				remote := cw.SubmitAt(NodeD, "d-open", write("f", 3, "DD"))
				cw.Run()
				if cw.History.Reply(remote) == nil || cw.History.Reply(gated) != nil {
					t.Fatalf("remote %v gated %v", cw.History.Reply(remote), cw.History.Reply(gated))
				}
				if cw.Gates[NodeA].State() != fence.Serving {
					t.Fatalf("A gated by %s's partition", n)
				}
				if _, err := cw.ReadAt(NodeA, "a-serves"); err != nil {
					t.Fatal(err)
				}
				cw.HealCoord(n)
				if cw.Gates[n].State() != fence.Gated {
					t.Fatalf("%s reopened on the heal", n)
				}
				if err := cw.RevalidateAt(n); err != nil {
					t.Fatal(err)
				}
				requireRecords(t, cw, n, fence.Detected, fence.FenceRequested, fence.Withdrawn)
				workload(t, cw.FenceWorld, "reopened")
				busHealthy(t, cw)
				coordClean(t, cw)
				passes(t, cw.FenceWorld)
			})
		})
	}
}

// F03 other roles, phase 2. B's links dropping is a partner loss: a remote
// write through M = A completes, the owner write waits for B's acceptance
// and, as the head slot, holds the later slot behind it. C's is delivery
// only: D's write completes and C's own request is lost; in a second world
// the owner write completes. Nobody detects anything. (Neither the
// harness's B nor A's memory learns the other's grants, so owner and remote
// writes complete in one world only while the later one is blocked anyway.)
func TestF03ReplicationOnlyAtPartnerAndReplica(t *testing.T) {
	t.Parallel()
	t.Run("B", func(t *testing.T) {
		eachCoord(t, func(t *testing.T, cw *CoordWorld) {
			cw.DropLinks(NodeB)
			remote := cw.SubmitAt(NodeD, "d", write("f", 3, "DD"))
			cw.Run()
			own := ownerWrite(cw, "own", write("f", 1, "OO"))
			later := cw.SubmitAt(NodeC, "c", write("f", 2, "CC"))
			cw.Run()
			noDetection(t, cw)
			if cw.History.Reply(remote) == nil || cw.History.Reply(own) != nil || cw.History.Reply(later) != nil {
				t.Fatalf("B cut: remote %v own %v later %v", cw.History.Reply(remote), cw.History.Reply(own), cw.History.Reply(later))
			}
			phaseTwoEnd(t, cw)
		})
	})
	t.Run("C", func(t *testing.T) {
		eachCoord(t, func(t *testing.T, cw *CoordWorld) {
			cw.DropLinks(NodeC)
			remote := cw.SubmitAt(NodeD, "d", write("f", 3, "DD"))
			cut := cw.SubmitAt(NodeC, "c", write("f", 2, "CC"))
			cw.Run()
			noDetection(t, cw)
			if cw.History.Reply(remote) == nil || cw.History.Reply(cut) != nil {
				t.Fatalf("C cut: remote %v C %v", cw.History.Reply(remote), cw.History.Reply(cut))
			}
			phaseTwoEnd(t, cw)
		})
		eachCoord(t, func(t *testing.T, cw *CoordWorld) {
			cw.DropLinks(NodeC)
			own := ownerWrite(cw, "own", write("f", 1, "OO"))
			cw.Run()
			noDetection(t, cw)
			if cw.History.Reply(own) == nil {
				t.Fatal("C cut: the owner write did not complete")
			}
			phaseTwoEnd(t, cw)
		})
	})
}

// ownerWrite submits an owner write at A and stages its fragment.
func ownerWrite(cw *CoordWorld, attempt string, in Intent) *Call {
	c := cw.SubmitAt(NodeA, attempt, in)
	cw.A.pump()
	cw.OwnerStage()
	return c
}

func noDetection(t *testing.T, cw *CoordWorld) {
	t.Helper()
	for o := range nodeCount {
		requireRecords(t, cw, o)
	}
}

// phaseTwoEnd: A keeps serving committed reads, and every check passes.
func phaseTwoEnd(t *testing.T, cw *CoordWorld) {
	t.Helper()
	if _, err := cw.ReadAt(NodeA, "after"); err != nil {
		t.Fatal(err)
	}
	coordClean(t, cw)
	passes(t, cw.FenceWorld)
}

// F03 in the three-primary world: one machine's coordination client, then
// its bus links, fail in every closure at once. The machine is A of V1, C
// of V2 and B of V3 (machine 0); each closure shows its own role's outcome.
func TestF03ThreePrimary(t *testing.T) {
	t.Parallel()
	for _, seed := range seeds {
		t.Run(seedName(seed), func(t *testing.T) {
			h := NewHost(t, seed)
			cws := [Rotations]*CoordWorld{}
			for k := range Rotations {
				cws[k] = NewCoord(h.Closure(Rotate(k)))
			}
			roles := [Rotations]Node{}
			for k, cw := range cws {
				roles[k] = cw.role(0)
				workload(t, cw.FenceWorld, "prefix")
			}
			if roles != [Rotations]Node{NodeA, NodeC, NodeB} {
				t.Fatalf("machine 0 roles %v", roles)
			}
			threePrimaryPhaseOne(t, cws, roles)
			threePrimaryPhaseTwo(t, cws, roles)
			for _, cw := range cws {
				coordClean(t, cw)
				passes(t, cw.FenceWorld)
			}
		})
	}
}

func threePrimaryPhaseOne(t *testing.T, cws [Rotations]*CoordWorld, roles [Rotations]Node) {
	t.Helper()
	for k, cw := range cws {
		cw.PartitionCoord(roles[k])
	}
	calls := [Rotations]*Call{}
	for k, cw := range cws {
		onlyDetected(t, cw, roles[k])
		calls[k] = cw.SubmitAt(NodeD, "d-p1", write("f", 2, "DD"))
	}
	cws[0].Run()
	for k, cw := range cws {
		if (cw.History.Reply(calls[k]) == nil) != (roles[k] == NodeA) {
			t.Fatalf("closure %d (machine 0 is %s): remote write %v", k, roles[k], cw.History.Reply(calls[k]))
		}
		cw.HealCoord(roles[k])
		if err := cw.RevalidateAt(roles[k]); err != nil {
			t.Fatalf("closure %d: %v", k, err)
		}
	}
	cws[0].Run()
	for k, cw := range cws {
		if cw.History.Reply(calls[k]) == nil {
			t.Fatalf("closure %d: remote write pending after the reopen", k)
		}
	}
}

// threePrimaryPhaseTwo drops machine 0's links in every closure. Its
// authority stays everywhere; only V1, whose A it is, completes no write.
// (Owner writes are covered by the single-closure cells: the harness's B
// learns no remote grants.)
func threePrimaryPhaseTwo(t *testing.T, cws [Rotations]*CoordWorld, roles [Rotations]Node) {
	t.Helper()
	remotes := [Rotations]*Call{}
	for k, cw := range cws {
		cw.DropLinks(roles[k])
		remotes[k] = cw.SubmitAt(NodeD, "d-p2", write("f", 3, "EE"))
	}
	cws[0].Run()
	for k, cw := range cws {
		role := roles[k]
		if cw.Gates[NodeA].State() != fence.Serving || len(cw.Logs[role].Records()) != 3 || !cw.AuthorityHealthy(role) {
			t.Fatalf("closure %d: the replication partition changed authority", k)
		}
		if (cw.History.Reply(remotes[k]) == nil) != (role == NodeA) {
			t.Fatalf("closure %d (%s cut): remote write %v", k, role, cw.History.Reply(remotes[k]))
		}
	}
}

// Negative ready-on-links: A reopens on the healthy bus without the G-06
// check or a recorded withdrawal. The F03 check flags the reopen.
func TestF03ReadyOnLinksFlagged(t *testing.T) {
	t.Parallel()
	eachCoord(t, func(t *testing.T, cw *CoordWorld) {
		f03PhaseOneAtA(t, cw)
		cw.HealCoord(NodeA)
		cw.ReopenUnchecked(NodeA) // the bug: the bus works, so A serves again
		cw.Run()
		coordFlagged(t, cw, "A reopened without")
	})
}

// Negative cooperative-mounted-close: the controller counts A's refusal as
// a cooperative close of its mounted view. The real closer refuses that
// record, the F03 check flags it, and A's cache reads stale data after the
// successor's first write.
func TestF03CooperativeMountedCloseRefuted(t *testing.T) {
	t.Parallel()
	eachCoord(t, func(t *testing.T, cw *CoordWorld) {
		f03Promote(t, cw)
		if err := cw.CountMountedAsClosed(NodeA); !errors.Is(err, fence.ErrG08) {
			t.Fatalf("closer accepted a cooperative close of A's mounted view: %v", err)
		}
		coordFlagged(t, cw, "cooperative close of mounted")
		cw.ForceActivate()
		cw.SuccessorWrite("succ", write("f", 0, "SS"))
		cw.CachedRead(NodeA, "stale")
		refuted(t, cw.FenceWorld, "cooperative-mounted-close")
	})
}

// Negative activate-on-etcd: the successor opens on the allocation in
// coordination with A's domains unclosed. The check flags it, and A, whose
// authority is healthy, serves a stale read.
func TestF03ActivateOnEtcdRefuted(t *testing.T) {
	t.Parallel()
	eachCoord(t, func(t *testing.T, cw *CoordWorld) {
		f03PhaseTwoAtA(t, cw)
		cw.Allocate()
		cw.CloseRoundVia(NodeB, NodeC, NodeD, NodeE)
		if err := cw.Activate(); !errors.Is(err, fence.ErrGated) {
			t.Fatalf("successor activated on the allocation: %v", err)
		}
		coordFlagged(t, cw, "unclosed")
		cw.ForceActivate() // the bug: coordination holds P2, so open
		cw.SuccessorWrite("succ", write("f", 0, "SS"))
		if _, err := cw.ReadAt(NodeA, "stale"); err != nil {
			t.Fatal(err)
		}
		refuted(t, cw.FenceWorld, "activate-on-etcd")
	})
}

// Negative ack-on-authority: with its links cut but its authority healthy,
// A replies success to an owner write without B's acceptance. The
// no-early-success check flags it.
func TestF03AckOnAuthorityFlagged(t *testing.T) {
	t.Parallel()
	eachCoord(t, func(t *testing.T, cw *CoordWorld) {
		own, _ := f03PhaseTwoAtA(t, cw)
		coordClean(t, cw)
		cw.AckOnAuthority(own) // the bug: healthy authority stands in for M's acceptance
		coordFlagged(t, cw, "without B's acceptance")
	})
}

func seedName(seed uint64) string { return fmt.Sprintf("seed%d", seed) }
