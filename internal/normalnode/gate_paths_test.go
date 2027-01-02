package normalnode

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// The lists are the tables "Who asks A's stream", "Who shows A's cut" and "Who answers a client" of
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md. Whoever adds a path changes list and table
// in the same change, and says in the review what stops it at a takeover. A list is by class.

// uses finds, in the product code of this package, every use of a watched field and what is done
// with it, as "file function: field.Method", and "file function: field" where it is handed on. So a
// name for it (m := c.machine) is seen too. what tells which ones count.
func uses(t *testing.T, what func(x, name string) bool) (out []string) {
	t.Helper()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range files {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			in := "a declaration"
			if fn, ok := d.(*ast.FuncDecl); ok {
				in = fn.Name.Name
				if fn.Recv != nil {
					typ := fn.Recv.List[0].Type
					if p, ok := typ.(*ast.StarExpr); ok {
						typ = p.X
					}
					in = typ.(*ast.Ident).Name + "." + in
				}
			}
			ast.Inspect(d, func(n ast.Node) bool {
				s, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				x := ""
				switch in := s.X.(type) {
				case *ast.SelectorExpr:
					x = in.Sel.Name
				case *ast.CallExpr:
					if f, ok := in.Fun.(*ast.SelectorExpr); ok {
						x = f.Sel.Name + "()"
					}
				case *ast.Ident:
					x = in.Name
				}
				if !what(x, s.Sel.Name) {
					return true
				}
				out = append(out, e.Name()+" "+in+": "+x+"."+s.Sel.Name)
				_, plain := s.X.(*ast.SelectorExpr)
				return !plain // the field itself is told already
			})
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func compareUses(t *testing.T, got []string, by map[string][]string) {
	t.Helper()
	want := map[string]string{}
	for class, uses := range by {
		for _, u := range uses {
			want[u] = class
		}
	}
	for _, g := range got {
		if want[g] == "" {
			t.Errorf("on no list: %s", g)
		}
		delete(want, g)
	}
	for w := range want {
		t.Errorf("on the list, and gone: %s", w)
	}
}

func TestWhoAsksTheStreamOfA(t *testing.T) {
	compareUses(t, uses(t, func(x, name string) bool {
		switch x {
		case "serial":
			return name != "Stream" && name != "Next" // these two only tell
		case "machine", "recipient":
			return true
		case "carrier", "next", "PublishedLog", "published":
			return slices.Contains([]string{"Data", "Control", "Grant", "Selected", "Published", "Reply"}, name)
		case "alloc", "Ledger()":
			return name == "Place" || name == "Install"
		}
		return slices.Contains([]string{"Exclusive", "serial", "machine", "recipient", "sequence", "sequenceThen"}, name)
	}), map[string][]string{
		"first seal and reply only: verify the shared lock and gate, then read and install inside Sequence": {
			"published_seal.go closure.retainedReport: machine.LeftBy",
			"serial_seal.go closure.neverSaved: machine.LeftBy",
			"published_seal.go closure.retainedReport: machine.Coverage",
			"published_seal.go closure.publishedEvidence: machine.Coverage",
			"published_install.go RestartSeal.applyPublished: cl.serial",
			"published_install.go RestartSeal.applyPublished: serial.Sequence",
			"published_install.go RestartSeal.applyPublished: serial.gate",
			"published_install.go RestartSeal.applyPublished: serial.mu",
			"published_install.go RestartSeal.applyPublished: machine.SeedCoverage",
			"restart_activate.go RestartSeal.install: cl.serial",
			"restart_activate.go RestartSeal.install: serial.Sequence",
			"restart_activate.go RestartSeal.install: machine.SeedCoverage",
			"serial_seal.go closure.firstHistory: c.serial",
			"serial_seal.go closure.serialSeal: c.serial",
			"serial_seal.go closure.serialSeal: serial.Sequence",
			"serial_seal.go closure.serialSeal: serial.gate",
			"serial_seal.go closure.serialSeal: serial.mu",
			"serial_seal.go closure.writeFirstSeal: Ledger().Install",
			"serial_seal.go closure.writeFirstSeal: serial.Ledger",
		},
		"the restarted origin of a lab mount: end its open write inside Sequence, before it is admitted": {
			"restart_finish.go RestartSeal.finish: serial.Sequence",
			"restart_finish.go closure.endResult: machine.Protect",
			"restart_finish.go closure.endResult: recipient.Result",
			"restart_finish.go closure.endWrite: machine.Choose",
			"restart_finish.go closure.endWrite: recipient.Choose",
			"restart_finish.go closure.endWrite: recipient.Prepare",
			"restart_finish.go closure.finishLeft: machine.Adopt",
			"restart_finish.go closure.finishLeft: machine.Adopted",
			"restart_finish.go closure.finishLeft: machine.EndRevokedBarriers",
			"restart_finish.go closure.finishLeft: machine.LeftBy",
			"restart_finish.go closure.finishLeft: recipient.Adopt",
			"restart_finish.go closure.step: Ledger().Install",
			"restart_finish.go closure.step: serial.Ledger",
			"serial_returns.go closure.completed: machine.Quiescent",
		},
		"a number, not the stream": {
			"answers.go answer.acceptance: a.serial",
			"answers.go answer.acceptance: accepted.sequence",
			"answers.go answer.cut: a.serial",
			"answers.go answer.published: a.serial",
			"answers.go answers.dropBelow: result.sequence",
			"answers.go answers.finishAt: a.serial",
			"answers.go answers.resultAt: a.serial",
			"answers.go frameAt.ref: f.sequence",
			"placement.go placementCounters.charge: o.serial",
			"placement.go placementCounters.charge: p.serial",
			"progress.go progressTable.take: old.sequence",
			"retention_own.go ownEvidencePins: c.sequence",
			"run_partner_release.go receipts.forget: s.serial",
			"slot_holder.go closure.checkHolder: hold.serial",
		},
		"a CREATE, or a store with one writer": {
			"lab_mount.go LabMount.create: Flags.Exclusive",
			"client_intent.go commandOf: a.Exclusive",
			"client_intent.go intentOf: Flags.Exclusive",
			"roles.go StoreBaseline.Baseline: b.Exclusive",
		},
		// The only two ways to a grant. Both end in sequencer.Machine.counted, which writes none
		// once a move stopped them (Issued.Stop; condition N1 of Takeover, part 17).
		"under the right, and can grant: refused after the stop of new grants too": {
			"closure.go closure.pump: machine.Step",
			"run_roles.go roleState.machineWithRuns: machine.HeldBy", // the phase grants of runs
		},
		"under the right": {
			"serving_quiesce.go closure.quiesced: c.sequence", // I6 of a move: it stops the grants and reads how far they went
			"serving_quiesce.go closure.quiesced: c.serial",
			"serving_quiesce.go closure.quiesced: machine.Holder",
			"answers.go closure.answerAgain: carrier.Data",
			"answers.go closure.answerAgain: next.Published",
			"answers.go closure.answerAgain: serial.hold",
			"client_checkpoint.go checkpointer.awaitCut: serial.Sequence",
			"client_checkpoint.go cutWish.take: c.serial",
			"client_checkpoint.go cutWish.take: machine.Between",
			"client_checkpoint.go cutWish.take: machine.Coverage",
			"copy_fill.go checkpointEvidence.awaitNew: machine.Coverage",
			"copy_fill.go checkpointEvidence.awaitNew: serial.Sequence",
			"copy_fill.go copyFiller.fillGone: machine.Coverage", // the same without a checkpoint, once a node is gone
			"copy_fill.go copyFiller.fillGone: machine.Chosen",
			"copy_fill.go copyFiller.fillGone: serial.Sequence",
			"client_retire.go checkpointer.takeTurn: serial.Sequence",
			"run_retire.go CatchUp.takeBelow: serial.Sequence",
			"run_starts_voices.go CatchUp.dropAnswers: serial.Sequence",
			"run_retire.go closure.forgetPhases: serial.Sequence",
			"run_starts_voices.go CatchUp.partnerLet: machine.PartnerForgot", // a count of bytes
			"run_starts_voices.go CatchUp.partnerLet: serial.Sequence",
			"closure.go closure.readConfig: machine.Base",
			"closure.go closure.readConfig: machine.Unfinished",
			"closure.go closure.readConfig: serial.enter",
			"earlier_report.go closure.refuseFirst: machine.InUse",
			"inbound.go Replication.enqueue: cl.sequence",
			"inbound.go closure.accept: Ledger().Install",
			"inbound.go closure.accept: c.sequenceThen",
			"inbound.go closure.accept: carrier.Data",
			"inbound.go closure.accept: serial.Ledger",
			"inbound.go closure.asserted: machine.Choose",
			"run_own.go closure.ownAccepted: c.sequence", // an own write of A: B's acceptance, kept and stepped in c.sequence, which has the right
			"run_own.go closure.stepOwn: machine.Choose", // inside that c.sequence
			"run_own.go closure.stepOwn: machine.Protect",
			"run_own.go closure.stepOwn: machine.Holder",
			"run_own.go closure.stepOwn: machine.Resend",
			"inbound.go closure.asserted: machine.Protect",
			"inbound.go closure.asserted: recipient.Choose",
			"inbound.go closure.asserted: recipient.Result",
			"inbound.go closure.data: recipient.Prepare",
			"inbound.go closure.submit: machine.Submit",
			"inbound.go closure.submit: published.Reply",
			"etcd_gate.go Replication.refuseGated: machine.InUse", // inside enqueue's c.sequence: it only denies, and what A has already goes on
			"published.go PublishedLog.Grant: next.Grant",
			"published.go PublishedLog.Published: next.Published",
			"published.go PublishedLog.Reply: next.Reply",
			"published.go PublishedLog.Selected: next.Selected",
			"published.go PublishedLog.again: next.Published",
			"serving_gate.go closure.sequenceThen: serial.hold",
			"slot_holder.go closure.cancel: c.sequence",
			"slot_holder.go closure.cancel: carrier.Control",
			"slot_holder.go closure.cancel: machine.CancelFrom",
			"slot_holder.go closure.cancel: machine.Resend",
			"slot_holder.go closure.checkHolder: c.sequence",
			"slot_holder.go closure.checkHolder: machine.AnswerOverdue",
			"slot_holder.go closure.checkHolder: machine.NoHurry", // a time in RAM
			"slot_holder.go closure.checkHolder: machine.RunsOff", // it only reads
			"slot_holder.go closure.checkHolder: machine.AnswerRoomWait",
			"slot_holder.go closure.checkHolder: machine.DenyQueued",
			"slot_holder.go closure.deny: published.Reply",
			"slot_holder.go closure.refuseBehind: machine.Holder",
			"slot_holder.go closure.refuseBehind: machine.InUse",
			"slot_holder.go closure.repeat: machine.Holder",
			"slot_holder.go closure.repeat: machine.Resend",
			"sync_route.go Replication.submitBarrier: c.sequence",
			"sync_route.go Replication.submitBarrier: machine.SubmitBarrier",
			"sync_route.go closure.barrierData: c.sequence",
			"sync_route.go closure.barrierData: machine.CheckBarrierFrame",
			"sync_route.go closure.lostBarrier: machine.CheckBarrierFrame", // inside that c.sequence
			"sync_route.go closure.lostBarrier: recipient.RetainBarrier",
			"sync_route.go closure.barrierDurable: c.sequence",
			"sync_route.go closure.checkSyncHolder: machine.DenyQueued",
			"sync_route.go closure.finishBarrier: machine.CompleteBarrier",
			"sync_route.go closure.finishBarrier: recipient.RetainBarrier",
			"sync_route.go closure.keptSyncs: recipient.HeldBarriers", // in submitBarrier's c.sequence
			"run_snapshot.go runCapturer.last: serial.Sequence",       // the last slot behind the closed gate, as snapshot_view.go
			"run_snapshot.go runCapturer.last: machine.Head",
			"run_snapshot.go runCapturer.last: machine.Quiescent",
			"run_snapshot.go runCapturer.last: machine.Unfinished",
			"snapshot_gate.go snapshotGate.drainStep: cl.sequence",
			"snapshot_gate.go snapshotGate.drainStep: machine.DenyWaiting",
			"snapshot_gate.go snapshotGate.drainStep: machine.Quiescent",
			"snapshot_gate.go snapshotGate.refuse: machine.InUse",
			"snapshot_gate.go snapshotGate.refuse: published.Reply",
			"snapshot_partner.go SnapshotLink.Place: cl.serial",
			"snapshot_partner.go SnapshotLink.Place: serial.Place",
			"snapshot_partner.go SnapshotLink.enter: serial.enter",
			"snapshot_view.go SnapshotGate.cut: cl.serial",
			"snapshot_view.go SnapshotGate.cut: machine.Coverage",
			"snapshot_view.go SnapshotGate.cut: machine.Quiescent",
			"snapshot_view.go SnapshotGate.cut: serial.Sequence",
			"stream.go SerialStream.Place: alloc.Place",
			"stream.go serialLedger.Install: alloc.Install",
		},
		"builds it, or tells": {
			// It reads who holds the slot, for the status (RestartWait's own slot), and changes nothing: under
			// the right in checkHolder's c.sequence, and at a stopped A inside denyLeft's quiet, where nothing runs.
			"slot_holder.go closure.noteHolder: machine.Holder",
			"slot_holder.go closure.noteHolder: machine.RunSlot", // whether that slot is a run's: it tells only
			"checkpoint.go checkpointer.gather: cl.serial",
			"client_retire.go closure.recipientNode: c.serial",
			"closure.go memoryStream.Next: m.serial",
			"closure.go roleState.buildOrigin: closure.serial",
			"closure.go roleState.sequencer: c.machine",
			"closure.go roleState.sequencer: c.recipient",
			"closure.go roleState.sequencer: c.serial",
			"closure.go roleState.sequencer: machine.Base",
			"closure.go roleState.sequencer: machine.GaveRun",
			"closure.go roleState.sequencer: machine.Unfinished",
			"closure.go roleState.sequencer: serial.Ledger",
			"closure.go roleState.stream: c.serial",
			// K1: it asks only whether the right is gone, and then stops A's own origin, which takes
			// rights away and gives none. It steps nothing of the stream.
			"run_own.go roleState.stopOwnOrigin: serial.stopped",
			// W1: it asks whether the right is gone, and then names no partner; RestartWait speaks.
			"run_own.go Replication.partnerWait: serial.stopped",
			// W1: noteHolder by the clock for the status, on a node without the client path. It reads,
			// and at a stopped A it starts the sweep that a stop starts.
			"slot_holder.go Replication.lookAtOwnSlot: serial.quiet",
			"slot_holder.go Replication.lookAtOwnSlot: serial.stopped",
			"serving_gate.go Replication.gateRight: serial.enter",
			"serving_gate.go roleState.takeGate: serial.gate",
			"slot_holder.go Replication.SlotWait: machine.Unfinished",
			"slot_holder.go Replication.SlotWait: serial.stopped",
		},
		"without the right": {
			"sync_route.go closure.endSync: machine.EndBarrier", // for CANCEL, also on a stopped A: it writes and tells nothing
			"client_release.go Replication.HeldResults: recipient.Settled",
			"client_release.go closure.releasePublished: recipient.Release",
			"client_release.go closure.releasePublished: recipient.Settled",
			"client_release.go closure.releaseSyncs: recipient.HeldBarriers",
			"client_release.go closure.releaseSyncs: recipient.ReleaseBarrier",
			"client_replies.go remoteReads.Serve: carrier.Control",
			"client_retire.go checkpointer.giveUp: recipient.Holding",
			"copy_fill.go copyFiller.missing: recipient.Barrier", // memory only; what it fills is A's own copy, as a delivery does
			"copy_fill.go copyFiller.missing: recipient.HeldBarriers",
			"run_retire.go closure.giveUpBelow: recipient.Holding",
			"closure.go closure.releaseUnder: c.machine",
			"closure.go closure.releaseUnder: c.serial",
			"closure.go closure.releaseUnder: machine.Spent",
			"closure.go closure.releaseUnder: machine.Abandon", // behind the fence, once a takeover ended the authority
			"closure.go closure.releaseUnder: serial.mu",
			"ended_sessions.go closure.withdraw: serial.quiet",
			"ended_sessions.go closure.withdrawEnded: machine.Withdraw",
			"ended_sessions.go closure.withdrawEnded: machine.CancelBarrier",
			"takeover_selected_owner.go Node.fillsLost: machine.Coverage", // it fills its own copy, also once a step of the attempt stopped it
			"takeover_selected_owner.go Node.fillsLost: serial.quiet",
			"serving_gate.go closure.cancelStopped: carrier.Control",
			"serving_gate.go closure.cancelStopped: machine.CancelFrom",
			"serving_gate.go closure.cancelStopped: serial.quiet",
			"serving_gate.go closure.denyLeft: machine.DenyUngranted",
			"serving_gate.go closure.denyLeft: serial.quiet",
			"serving_gate.go closure.denyStopped: machine.InUse",
			"serving_gate.go closure.denyStopped: serial.quiet",
		},
		"with runs, under the right": {
			"run_roles.go closure.drive: serial.Sequence",
			"run_roles.go closure.sequence: serial.Sequence",
			"run_roles.go roleState.machineWithRuns: c.machine",
			"run_roles.go roleState.machineWithRuns: c.serial",
			"run_roles.go roleState.machineWithRuns: machine.Last",
			"run_roles.go roleState.machineWithRuns: machine.Stuck",
			"run_roles.go roleState.reserve: serial.Sequence",
			"run_roles.go runNetwork.Grant: PublishedLog.Grant",
			"serving_runs.go closure.lockedOrder: serial.Sequence",
		},
		"beside the roles, without a right: it grants, accepts, selects and publishes nothing": { // C50
			"catchup.go catchUpRound.flush: own.Exclusive",          // checkpoints of the receiver
			"replica_resync.go writeReplicaPolicies: own.Exclusive", // ReplicaPolicy of a published checkpoint
			"resync_request.go CatchUp.appendPolicy: own.Exclusive", // the same, for an operator, and its completion
			"retention.go Node.startRetention: o.Exclusive",
			"retention.go gcTrim.run: o.Exclusive",             // the trim and its release
			"retention_cleanup.go gcTrim.compact: o.Exclusive", // its cleaning
			"retention_streams.go CatchUp.releaseRoom: receiver.Exclusive",
			"retention_streams.go CatchUp.reserve: own.Exclusive",
			"retention_streams.go CatchUp.startTrims: own.Exclusive",
			"retention_streams.go gcTrim.runCopy: o.Exclusive", // the trim of a copy, whose release is in the own stream
		},
		// S1 and S2 of a takeover. reportFor lets nobody come here before the promise closed the authority and each right of this
		// launch is drained, and endWork ended the writers above for the life of this launch. The frames are OriginCloseReports, and for
		// S2, by forward, the ForwardedReports that keep those of the other node. M2 and M3 write a NormalRecovery behind them. Nobody
		// reads any of these as work.
		"after every right has ended: the reports of a takeover and its recovery, and nothing else": {
			"takeover_report.go nodeReport.write: j.Exclusive",
		},
		// I3, in the same report and behind the same end of all writers. The journal is the one of the successor, which has no authority
		// before I4: one frame, OriginOpen, which no other node gets before V1 and which changes no file.
		"before the commit of a successor: the first frame of the journal that this launch will have under it": {
			"successor_prepare.go SharedJournals.begin: j.Exclusive",
		},
		"A's own origin, under OriginChoice": {
			"serving_gate.go ownerStream.Place: alloc.Place",
		},
	})
}

func TestWhoShowsACut(t *testing.T) {
	compareUses(t, uses(t, func(x, name string) bool {
		return x == "view" || x == "base()" || x == "published" || name == "view" || name == "published" || name == "Coverage" || name == "Begin"
	}), map[string][]string{
		"refused, or a denial: the origin of the write": {
			"answers.go closure.answerAgain: a.published",
			"answers.go closure.answerAgain: published.generations",
			"answers.go closure.answerAgain: published.next",
			"inbound.go closure.submit: published.Reply",
			"published.go PublishedLog.Published: a.published",
			"published.go PublishedLog.again: done.published",
			"slot_holder.go closure.deny: published.Reply",
			"slot_holder.go closure.repeat: published.again",
			"run_own.go closure.stepOwn: published.again", // the same for A's own write
			"run_own.go Replication.endsOwn: a.published", // A's own origin, which takes it only with its right
			"run_own.go Replication.endsOwn: published.generations",
			"run_own.go Replication.endsOwn: published.resultAt",
			"snapshot_gate.go snapshotGate.refuse: published.Reply",
		},
		"a replica, and A's own rebuild of a view: how far A's view shows, in A's session manifest": {
			"coverage.go roleState.coverage: view.Shown",
		},
		"the admin socket: a digest of the view that this node rebuilt from its disk, at a slot that A said is published": {
			"catchup_inspect.go CatchUp.InspectReplica: view.Close",
		},
		"nobody by itself: the same rebuild begins with what the old authority left, read from this disk, and shows a slot only at a cut that A said is published": {
			"replica_base.go viewRun.provenBase: view.Digest",
			"replica_base.go CatchUp.baseDigest: view.Digest",
			"replica_base.go viewRun.fromBase: view.Digest",
			"replica_base.go viewRun.fromBase: view.Replay",
		},
		"nobody: A checks publication under Sequence before sealing": {
			"serial_seal.go closure.firstHistory: view.Frontiers",
			"published_seal.go closure.retainedReport: machine.Coverage",
			"published_seal.go closure.publishedEvidence: machine.Coverage",
		},
		"the controller of a takeover, as digests: the view of the next authority, made of this disk": {
			"takeover_choice.go nodeReport.makesOf: r.view",
		},
		"the roles of a successor at V1, which begin with what the old authority left: no reply, and reads of it pass the gates of the new authority": {
			"successor_base.go Node.WriteBase: base().WriteBase",
			"successor_base.go Node.saveBase: base().WriteBase",
			"takeover_choice.go nodeReport.view: k.view",
			"takeover_choice.go nodeReport.view: view.Digest",
			"takeover_choice.go nodeReport.view: view.Inherited",
			"successor_roles.go inheritedTrust.same: view.Digest",
			"successor_roles.go inheritedTrust.same: view.Parts",
			"closure.go roleState.view: after.view",      // these ask only whether there is one: with transactions there is none
			"successor_roles.go succession.base: k.view", // whose callers stand here with base()
			"replica_base.go viewRun.provenBase: base().Digest",
			"restored.go Node.beginsRestored: k.view", // it takes the view of a volume with transactions out, as the files that a start begins from
			"successor_roles.go Replication.earlierAnswer: k.view",
			"closure.go roleState.resetFor: next.view",
			"successor_roles.go succession.replaces: k.view",
			"successor_roles.go succession.opens: k.view",
			"successor_roles.go succession.trust: k.view",
			"successor_serve.go successorServer.serves: k.view",
			"successor_replica.go Node.follows: k.view", // whether there is one
			"successor_roles.go succession.begins: view.Inherited",
			"successor_roles.go succession.opens: view.Digest",
			"successor_roles.go succession.opens: view.Succeed",
			"successor_runs.go succession.image: base().Inherited", // for the root and for the first write, which has it from no reply
			"successor_serve.go nodeReport.viewUnder: r.view",
			"successor_serve.go nodeReport.leaves: view.Digest",
			"successor_serve.go nodeReport.leaves: view.Through",
		},
		"the disk of a new node before it has an authority: the view of a snapshot set, which the operator approved, as its base": {
			"restored_install.go SuccessorFiles.InstallRestored: view.Digest",
			"restored_install.go SuccessorFiles.putBase: view.WriteBase",
		},
		"takeover-plan and the controller of a takeover: the number of the last slot of the authority before, and nothing of a file": {
			"successor_runs.go succession.began: k.view",
			"successor_runs.go succession.began: view.Began",
		},
		"what an old call was told, at a node under the successor: the old authority is over, so it can never become another answer": {
			"successor_roles.go Replication.earlierAnswer: view.Answer",
			"successor_roles.go Replication.earlierAnswer: view.RolledBack",
		},
		"the attempt of a move, as the boundary of its I6": {
			"serving_quiesce.go closure.quiesced: view.Frontiers",
		},
		"nobody: seed the successor report under Sequence": {
			"published_install.go RestartSeal.applyPublished: recovery.Coverage",
			"restart_activate.go RestartSeal.install: recovery.Coverage",
		},
		"nobody: A compares a message": {
			"answers.go closure.repeated: published.complete",
			"answers.go closure.repeated: published.has",
			"answers.go closure.repeated: published.over",
			"answers.go closure.repeated: published.resultAt",
			"inbound.go closure.durable: published.has",
			"inbound.go closure.isEvidence: published.over",
			"inbound.go closure.durable: published.resultAt",
			"inbound.go closure.isEvidence: published.PublishedAt",
			"inbound.go closure.isEvidence: view.Claims",
			"slot_holder.go closure.refuseBehind: view.AskLedger",
		},
		"goes on, and the pointer does not move": {
			"checkpoint.go checkpointEvidence.Meta: view.Cut",
			"checkpoint.go checkpointEvidence.Meta: view.Streams",
			"checkpoint.go checkpointEvidence.settled: view.CheckpointState",
		},
		"nobody: a pass, and what it retires under the right": {
			"checkpoint.go checkpointer.gated: published.Newest",
			"client_checkpoint.go checkpointer.due: published.Newest",
			"client_checkpoint_claims.go checkpointer.dueAfter: view.Ledger",
			"client_checkpoint_heal.go checkpointer.heal: published.Newest",
			"client_checkpoint_loop.go checkpointer.unproven: published.Newest",
			"client_release.go closure.releasePublished: published.complete",
			"client_retire.go checkpointer.compare: view.Retirable",
			"client_retire.go checkpointer.giveUp: published.complete",
			"client_retire.go checkpointer.giveUp: view.MarkBacking",
			"client_retire.go checkpointer.giveUp: view.Retirable",
			"client_retire.go checkpointer.giveUp: view.Retire",
			"client_retire.go checkpointer.leaving: view.Retirable",
			"client_retire.go closure.behind: published.complete",
			"client_retire.go roleState.makesRoom: published.Newest",
			"run_retire.go closure.below: published.complete",
			"run_retire.go closure.below: view.NewestAt",
			"run_retire.go closure.below: view.NamesObjects", // whether a start names one operation of each row
			"run_retire.go closure.below: view.Open",
			"run_retire.go closure.below: view.Retirable",
			"run_retire.go closure.forgetPhases: view.Selected", // from where its next stage descends, before the frames below go
			"run_retire.go closure.giveUpBelow: published.complete",
			"run_retire.go closure.giveUpBelow: view.MarkBacking",
			"run_retire.go closure.giveUpBelow: view.Retirable",
			"run_retire.go closure.giveUpBelow: view.Retire",
			"run_starts_voices.go CatchUp.dropAnswers: published.dropBelow",
			"run_starts_voices.go CatchUp.dropAnswers: view.Answers",
			"run_starts.go CatchUp.crowded: published.Newest",
			"run_starts.go CatchUp.crowded: view.HalfFull",
		},
		"not A's view: B's ordinary role names the type of what it is asked, and reads no disk there": {
			"run_partner_release.go KeptPartner.VerifyCoverage: memory.Coverage",
		},
		"not A's view": {
			"client_calls.go Client.claim: c.view",
			"client_calls.go Client.plan: c.view",
			"client_calls.go Client.readUntil: c.view",
			"lab_mount.go LabMount.open: client.view",    // the namespace view's ID, which every request names
			"lab_mount.go LabMount.resolve: client.view", // the same
			"client_release.go ownCopies.VerifyCoverage: memory.Coverage",
			"closure.go roleState.view: c.view",
			"coverage.go Replication.coverageLocked: deps.Coverage",
			"placement.go placementFrontend.demand: f.view",
			"placement_admin.go Node.AdminPlacement: exchange.view",
			"placement_admin.go placementRoundView: decision.view",
			"run_partners.go KeptPartners.For: cfg.Coverage",
		},
		"refused: a snapshot, a checkpoint": {
			"snapshot_gate.go Node.SnapshotConflict: published.Newest",
			"client_checkpoint.go cutWish.take: machine.Coverage",
			"copy_fill.go checkpointEvidence.awaitNew: machine.Coverage",  // which copies to fill
			"takeover_selected_owner.go Node.fillsLost: machine.Coverage", // the same, for the controller of a takeover
			"copy_fill.go copyFiller.fillGone: machine.Coverage",
			"client_checkpoint.go cutWish.take: published.Newest",
			"client_checkpoint.go cutWish.take: view.CheckpointState",
			"snapshot_view.go SnapshotGate.cut: machine.Coverage",
			"snapshot_view.go SnapshotGate.cut: published.Newest",
		},
		"the status, or nobody": {
			"client_ledger.go Replication.Ledger: view.Generation",
			"client_ledger.go Replication.Ledger: view.Ledger",
			"client_ledger.go closure.reserveAnswers: view.Ledger",
			"closure.go roleState.resetFor: published.wrote",
			"lab_relay.go LabRelay.sees: cl.view", // for the used bytes in nfs-status, a number without a cut
			"lab_relay.go LabRelay.sees: view.Store",
			"lab_status.go LabRelay.UsedBytes: view.Load",
			"lab_status.go LabRelay.UsedBytes: view.UsedBytes",
			"slot_holder.go Replication.AnswersFault: published.unfinished",
		},
		"refused: clients": {
			"closure.go closure.readConfig: c.published",
			"closure.go closure.readConfig: c.view",
		},
		"builds it": {
			"closure.go closure.releaseUnder: c.view",
			"closure.go closure.releaseUnder: view.Close",
			"closure.go closure.releaseUnder: view.CloseSucceeded",
			"closure.go roleState.build: s.view",
			"closure.go roleState.sequencer: c.published",
			"closure.go roleState.sequencer: c.view",
			"closure.go roleState.sequencer: m.Coverage",
			"closure.go roleState.sequencer: published.base",
			"closure.go roleState.sequencer: view.later",
			"closure.go roleState.sequencer: view.starts",
			"closure.go roleState.stream: c.published",
			"closure.go roleState.stream: published.frames",
			"run_roles.go roleState.machineWithRuns: c.published",
			"run_roles.go roleState.machineWithRuns: c.view",
		},
		"goes on: the manifest of a session": {
			"coverage.go roleState.coverage: published.Newest",
		},
	})
}

// Every place of the client path that asks somebody for a result, or completes a call (C48). A
// write can end with the answer of a read: UNLINK, RMDIR and RENAME look the names up first.
func TestWhoAnswersAClient(t *testing.T) {
	compareUses(t, uses(t, func(x, name string) bool {
		return name == "Dispatch" || name == "DispatchNumbered" || name == "Completion" ||
			x == "c" && slices.Contains([]string{"read", "readUntil", "lookup", "look", "mutateNames", "mutate", "send", "settle",
				"executeJob", "numbered", "replay", "sendID", "finishStopped", "syncCall", "syncBarrier", "admit", "dispatchFirst"}, name)
	}), map[string][]string{
		"a read of A, which hangs on SequencerGate": {
			"client.go Client.admit: c.read",
			"client_sync.go Client.syncCall: c.readUntil",
			"client_calls.go Client.read: c.readUntil",
			"client_calls.go Client.readUntil: adapter.Dispatch",
		},
		"a write, which hangs on OriginChoice": {
			"client_numbered.go Client.executeJob: c.mutate",
			"client_calls.go Client.mutate: c.send",
			"client_calls.go Client.send: c.sendID",
			"client_numbered.go Client.numbered: c.sendID",
			"client_calls.go Client.sendOnce: c.settle",
			"lab_mount_takeover.go LabMount.becameOf: c.settle", // the same write, on the next session with the same A
			"client_names.go Client.mutateNames: c.send",
		},
		"an attested barrier, after the read": {
			"client_numbered.go Client.executeJob: c.syncCall",
			"client_sync.go Client.syncCall: c.syncBarrier",
		},
		"an earlier answer under the same install, no new choice": {
			"client_numbered.go Client.executeJob: c.numbered",
			"client_numbered.go Client.numbered: c.replay",
			"client_numbered.go Client.finishStopped: c.replay",
		},
		"a write that a read of A can end": {
			"client_numbered.go Client.executeJob: c.mutateNames",
			"client_names.go Client.mutateNames: c.look",
			"client_names.go Client.look: c.lookup",
			"client_names.go Client.lookup: c.readUntil",
		},
		"hands on": {
			"client.go Client.dispatch: c.admit",
			"client.go finish: r.Completion",
			"lab_origin.go LabOrigin.run: r.Completion",
			"lab_mount.go LabMount.once: r.Completion",
			"lab_mount.go LabMount.Dispatch: r.Completion",
			"client.go Client.run: c.executeJob",
			"client.go Client.run: c.finishStopped",
			"placement.go placementFrontend.Dispatch: fs.Dispatch",
			// the service of the transactions behind a word to A's Machine
			"run_key.go askedTransactions.Cancel: fsapi.Completion",
			"run_key.go askedTransactions.Execute: fsapi.Completion",
			"run_key.go askedTransactions.RegisterSession: fsapi.Completion",
			"run_key.go askedTransactions.RetireSession: fsapi.Completion",
		},
		"no client: this node asks A with a read of its own how far A published": {
			"replica_frontier.go Replication.askPublished: q.Completion",
		},
		"no client: a successor makes its first write itself, by the way of any client's call, and drops the result": {
			"successor_first_write.go successorServer.writesFirst: c.dispatchFirst",
			"successor_first_write.go Client.dispatchFirst: c.admit",
			"successor_first_write.go successorServer.writesFirst: request.Completion",
		},
		"no client: takeover-plan reads disks for the operator, and c is no Client": {
			"takeover_discover.go closureDiscoverer.Perform: c.look",
		},
	})
}
