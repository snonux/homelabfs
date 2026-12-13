package loss

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fullrestart"
)

var ctx = context.Background()

// R08 steps 1-6: the survey blocks with old A MISSING and no equivalent
// possible; C is not promoted; K3 is neither aborted nor dropped silently;
// the report offers WAIT and ACCEPT_LOSS with cut K2; and nothing moves for
// a bounded virtual time without an approved plan.
func TestR08BlocksWithNoAutomaticRoute(t *testing.T) {
	w := newR08(t)
	s := w.evaluate()
	if s.State != fullrestart.Blocked || s.WaitReason != evidence.MissingReport || !slices.Equal(s.Missing, []record.Launch{oldLaunch(n0)}) {
		t.Fatalf("survey %s/%s missing %v", s.State, s.WaitReason, s.Missing)
	}
	if len(s.Unexcluded) != 0 {
		t.Fatalf("exclusion blocks: %v", s.Unexcluded)
	}
	w.offer()
	rep, err := admin.DecodeRecoveryEvidence(w.report)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.UnknownOutcomes || len(rep.Slots) != 0 {
		t.Fatalf("K3 must stay an unknown outcome, never a decided slot: %+v", rep.Slots)
	}
	var actions []string
	for _, c := range rep.Choices {
		actions = append(actions, c.Action)
		if c.Action == "ACCEPT_LOSS" && (len(c.AcceptLoss.Cuts) != 1 || c.AcceptLoss.Cuts[0].Serial != "2" || !c.AcceptLoss.UnknownOutcomes ||
			len(c.AcceptLoss.Suffixes) != 1 || c.AcceptLoss.Suffixes[0].After != "4") {
			t.Fatalf("offer %+v", c.AcceptLoss)
		}
	}
	if !slices.Contains(actions, "WAIT") || actions[len(actions)-1] != "ACCEPT_LOSS" {
		t.Fatalf("choices %v", actions)
	}
	for _, o := range rep.Origins {
		if o.Launch.Node == nodeID(n0).String() && o.Report != "MISSING" {
			t.Fatalf("old A reported %s", o.Report)
		}
	}
	plan := w.plan(1, 0)
	for tick := 0; tick < 1000; tick++ {
		if st := w.evaluate(); st.State != fullrestart.Blocked {
			t.Fatalf("tick %d: %s, C promoted or the cut selected without approval", tick, st.State)
		}
		if r := w.cmd.Handle(ctx, operator, w.request(admin.OpLossStatus, plan, nil, "")); r.Reached != nil {
			t.Fatal("an attempt exists without an approval")
		}
	}
	w.untouched()
	if len(w.audit) != 0 {
		t.Fatalf("read-level requests were audited: %v", w.events())
	}
}

// R08 step 7, before L2: every refusal changes nothing.
type negative struct {
	name string
	run  func(w *r08, plan, approval []byte) Reply
	want []string
}

func negatives() []negative {
	return []negative{
		{"read-level peer", func(w *r08, plan, approval []byte) Reply {
			return w.cmd.Handle(ctx, reader, w.request(admin.OpAcceptLoss, plan, approval, ""))
		}, []string{"accept-loss:denied"}},
		{"unknown operation", func(w *r08, plan, approval []byte) Reply {
			return w.cmd.Handle(ctx, operator, w.request("loss-force", plan, approval, ""))
		}, []string{"loss-force:denied"}},
		{"apply without approval", func(w *r08, plan, _ []byte) Reply {
			return w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, nil, ""))
		}, []string{"accept-loss:requested", "accept-loss:rejected"}},
		{"approval for another plan digest", func(w *r08, plan, _ []byte) Reply {
			other := w.approve(w.plan(2, 0))
			w.audit = nil
			return w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, other, ""))
		}, []string{"accept-loss:requested", "accept-loss:rejected"}},
		{"approval for a changed plan of the same transition", func(w *r08, plan, _ []byte) Reply {
			other := w.approve(w.plan(1, 1))
			w.audit = nil
			return w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, other, ""))
		}, []string{"accept-loss:requested", "accept-loss:rejected"}},
		{"evidence changed since the plan", func(w *r08, plan, approval []byte) Reply {
			w.survey.OfferLoss(Offer([]record.NormalCut{w.cut()}, []record.LossSuffix{w.suffix()}, 1))
			w.evaluate()
			return w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
		}, []string{"accept-loss:requested", "accept-loss:rejected"}},
		{"wrong confirm text", func(w *r08, plan, _ []byte) Reply {
			return w.cmd.Handle(ctx, operator, w.request(admin.OpLossApprove, plan, nil, "accept-loss "+closureID.String()))
		}, []string{"loss-approve:requested", "loss-approve:rejected"}},
		{"generic approved-run", func(w *r08, plan, _ []byte) Reply {
			return w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, []byte("--approved-run"), "--approved-run"))
		}, []string{"accept-loss:requested", "accept-loss:rejected"}},
		{"stale registry revision", func(w *r08, plan, approval []byte) Reply {
			w.registry.Bump(closureID)
			return w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
		}, []string{"accept-loss:requested", "accept-loss:rejected"}},
		{"emergency intent before L1", func(w *r08, plan, approval []byte) Reply {
			w.emergency.Register()
			return w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
		}, []string{"accept-loss:requested", "accept-loss:rejected"}},
		{"resume of an unknown attempt", func(w *r08, plan, approval []byte) Reply {
			return w.cmd.Handle(ctx, operator, w.request(admin.OpLossResume, plan, approval, ""))
		}, []string{"loss-resume:requested", "loss-resume:rejected"}},
	}
}

func TestR08NegativesChangeNothing(t *testing.T) {
	for _, test := range negatives() {
		t.Run(test.name, func(t *testing.T) {
			w := newR08(t)
			w.offer()
			plan := w.plan(1, 0)
			approval := w.approve(plan)
			w.audit = nil
			r := test.run(w, plan, approval)
			if r.Error == "" || r.Approval != nil {
				t.Fatalf("refusal expected, got %+v", r)
			}
			if got := w.events(); !slices.Equal(got, test.want) {
				t.Fatalf("audit %v, want %v", got, test.want)
			}
			w.untouched()
			if entries, _ := w.store.Load(ctx, record.UUID{0: 0x7A, 15: 1}); len(entries) != 0 {
				t.Fatalf("step store written: %+v", entries)
			}
		})
	}
}

// R08 step 7, after L2: holds keep the reservation and the loss_hold and do
// no preservation, fence, record or install.
func TestR08HoldsAfterL2(t *testing.T) {
	t.Run("emergency intent after L2", holdEmergencyAfterL2)
	t.Run("registry rollback reissues a serial", holdRegistryRollback)
	t.Run("emergency member at an unchanged revision", refuseEmergencyMember)
	t.Run("emergency registry unreadable waits", holdEmergencyUnreadable)
}

func holdEmergencyAfterL2(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.audit = nil
	w.store.Crash = func(e Entry) bool {
		if e.Step == L2Reserved && e.Complete {
			w.emergency.Register()
		}
		return false
	}
	r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
	if r.Result == nil || r.Result.Hold != HoldEmergencyActive || r.Result.At != L3Preserved {
		t.Fatalf("result %+v", r.Result)
	}
	w.heldAfterL2(t, []string{"accept-loss:requested", "accept-loss:rejected:L3"})
	// The hold ended the attempt: resuming under the same plan is refused
	// while the emergency runs (and after it ends, see
	// TestR08EmergencyHoldIsTerminal).
	w.audit = nil
	r = w.cmd.Handle(ctx, operator, w.request(admin.OpLossResume, plan, approval, ""))
	if r.Error == "" || r.Result != nil {
		t.Fatalf("resume %+v", r.Result)
	}
	w.heldAfterL2(t, []string{"loss-resume:requested", "loss-resume:rejected"})
}

func holdRegistryRollback(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 3) // storage evidence holds serial 3
	approval := w.approve(plan)
	w.audit = nil
	w.registry.RestoreSerial(0)
	r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
	if r.Result == nil || r.Result.Hold != HoldRegistryRollback || r.Result.At != L2Reserved {
		t.Fatalf("result %+v", r.Result)
	}
	w.heldAfterL2(t, []string{"accept-loss:requested", "accept-loss:rejected:L2"})
	// A resume re-runs the same L2 transaction: same reservation, no
	// second allocation, still held.
	w.audit = nil
	r = w.cmd.Handle(ctx, operator, w.request(admin.OpLossResume, plan, approval, ""))
	if r.Result == nil || r.Result.Hold != HoldRegistryRollback {
		t.Fatalf("resume %+v", r.Result)
	}
	w.heldAfterL2(t, []string{"loss-resume:requested", "loss-resume:rejected:L2"})
}

func refuseEmergencyMember(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	fx := w.effects()
	fx.Emergency = staticEmergency{EmergencyState{Revision: 0, Member: true}}
	m, err := New(ctx, plan, approval, w.store, fx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(ctx); !errors.Is(err, ErrRefused) {
		t.Fatalf("L1 with an emergency member: %v", err)
	}
	w.untouched()
}

func holdEmergencyUnreadable(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.store.Crash = func(e Entry) bool {
		if e.Step == L2Reserved && e.Complete {
			w.emergency.SetUnreadable(true)
		}
		return false
	}
	w.audit = nil
	r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
	if r.Result == nil || r.Result.Hold != HoldEmergencyUnread {
		t.Fatalf("result %+v", r.Result)
	}
	w.heldAfterL2(t, []string{"accept-loss:requested", "accept-loss:rejected:L3"})
	w.store.Crash, w.audit = nil, nil
	w.emergency.SetUnreadable(false)
	r = w.cmd.Handle(ctx, operator, w.request(admin.OpLossResume, plan, approval, ""))
	if r.Result == nil || !r.Result.Serving || w.registry.Generations != 1 {
		t.Fatalf("resume after the registry is readable again: %+v %s", r.Result, r.Error)
	}
}

func (w *r08) heldAfterL2(t *testing.T, want []string) {
	t.Helper()
	if got := w.events(); !slices.Equal(got, want) {
		t.Fatalf("audit %v, want %v", got, want)
	}
	if w.registry.Generations != 1 || w.registry.Serials != 1 {
		t.Fatalf("allocations %d/%d", w.registry.Generations, w.registry.Serials)
	}
	if hold, ok := w.registry.Hold(closureID); !ok || hold != (record.UUID{0: 0x7A, 15: 1}) {
		t.Fatal("loss_hold not kept")
	}
	w.noEffectsAfterL2()
}

// R08 step 8: the controller crashes after each step's intent and after its
// completion; the resumed machine finishes the same transition, never
// allocates a second generation or serial, and writes byte-identical
// results.
func TestR08CrashAtEveryStep(t *testing.T) {
	baseline := runToServing(t, nil)
	for step := L1Approved; step <= L7Installed; step++ {
		for _, complete := range []bool{false, true} {
			t.Run(step.String()+map[bool]string{false: "-intent", true: "-complete"}[complete], func(t *testing.T) {
				crashed := false
				got := runToServing(t, func(e Entry) bool {
					if !crashed && e.Step == step && e.Complete == complete {
						crashed = true
						return true
					}
					return false
				})
				if !crashed {
					t.Fatal("crash point never reached")
				}
				if !bytes.Equal(got, baseline) {
					t.Fatal("resumed attempt wrote a different kind-19 record")
				}
			})
		}
	}
}

// runToServing approves the K2 plan, runs the machine (crashing where crash
// says), resumes it and returns new A's kind-19 bytes.
func runToServing(t *testing.T, crash func(Entry) bool) []byte {
	t.Helper()
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.store.Crash = crash
	m, err := New(ctx, plan, approval, w.store, w.effects())
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.Run(ctx)
	if crash != nil {
		if !errors.Is(err, ErrCrash) {
			t.Fatalf("expected a crash, got %+v %v", res, err)
		}
		w.store.Crash = nil
		m, err = New(ctx, plan, approval, w.store, w.effects())
		if err != nil {
			t.Fatal(err)
		}
		res, err = m.Run(ctx)
	}
	if err != nil || !res.Serving {
		t.Fatalf("not serving: %+v %v", res, err)
	}
	if w.registry.Generations != 1 || w.registry.Serials != 1 {
		t.Fatalf("double allocation: %d generations, %d serials", w.registry.Generations, w.registry.Serials)
	}
	if _, ok := w.registry.Hold(closureID); ok {
		t.Fatal("loss_hold left after L7")
	}
	_, loss, err := recorder{w}.Read(ctx, newLaunch(n0))
	if err != nil {
		t.Fatal(err)
	}
	return loss
}

// R08 steps 9 and 10, through the command: applied at L7.
func TestR08AcceptedLoss(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.audit = nil
	r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
	if r.Error != "" || r.Result == nil || !r.Result.Serving {
		t.Fatalf("accept-loss: %s %+v", r.Error, r.Result)
	}
	if got := w.events(); !slices.Equal(got, []string{"accept-loss:requested", "accept-loss:applied:L7"}) {
		t.Fatalf("audit %v", got)
	}
	if st := w.cmd.Handle(ctx, reader, w.request(admin.OpLossStatus, plan, nil, "")); st.Reached == nil || *st.Reached != L7Installed {
		t.Fatalf("status %+v", st)
	}
	w.checkPreserved(t, r.Result.Transition())
	loss := w.checkRecorded(t, *r.Result.Reservation)
	w.checkIdentities(t, *r.Result.Reservation)
	// History oracle: K1, K2 in the new generation, K3 reported excluded,
	// never aborted.
	for _, l := range []record.Launch{newLaunch(n0), newLaunch(n1)} {
		b, err := os.ReadFile(filepath.Join(w.pool(int(l.Node[15])-1), "private-"+r.Result.Reservation.Generation.String(), "view"))
		if err != nil || !bytes.Equal(b, k1k2) {
			t.Fatalf("new generation view on %s: %q %v", l.Node, b, err)
		}
	}
	if !record.LossExcludes(loss, k3Grant) || record.LossExcludes(loss, k2Selection) || loss.UnknownOutcomes != 1 {
		t.Fatal("K3 not reported as excluded, or K2 excluded")
	}
	// Variant: old A's disk reappears after L7. It is a returning former
	// member and none of its excluded suffix is imported.
	p, _ := DecodePlan(plan)
	if err := CheckReturning(loss, p, oldLaunch(n0), []record.NormalRef{refA(1, record.NormalGrantKind), k3Grant}); !errors.Is(err, ErrQuarantined) {
		t.Fatalf("returning old A: %v", err)
	}
	if err := CheckReturning(loss, p, oldLaunch(n1), []record.NormalRef{refA(1, record.NormalGrantKind), k2Selection}); err != nil {
		t.Fatalf("history inside the cut refused: %v", err)
	}
}

// checkPreserved: every preserved copy is byte-identical to its pre-loss
// bytes, and nothing was left behind or deleted.
func (w *r08) checkPreserved(t *testing.T, transition record.UUID) {
	t.Helper()
	for _, n := range []int{n1, n2} {
		for _, rel := range []string{"streams/a/frames", "streams/a/control/root"} {
			want := w.original["N"+string(rune('0'+n))+"/"+rel]
			got, err := os.ReadFile(filepath.Join(w.pool(n), PreservedDir, transition.String(), rel))
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("N%d %s preserved as %q: %v", n, rel, got, err)
			}
		}
		if _, err := os.Stat(filepath.Join(w.pool(n), "streams/a")); err == nil {
			t.Fatalf("N%d old copy still live beside the preserved one", n)
		}
	}
}

// checkRecorded: kind 19 is durable on new A and B and passes the graph
// rules; the new generation differs from the old.
func (w *r08) checkRecorded(t *testing.T, res Reservation) record.NormalLossRecovery {
	t.Helper()
	if res.Generation == oldGen {
		t.Fatal("new generation equals the old")
	}
	var first []byte
	var out record.NormalLossRecovery
	for _, l := range []record.Launch{newLaunch(n0), newLaunch(n1)} {
		open, loss, err := recorder{w}.Read(ctx, l)
		if err != nil {
			t.Fatal(err)
		}
		if first != nil && !bytes.Equal(first, loss) {
			t.Fatal("B's copy differs from A's record")
		}
		first = loss
		out, err = record.VerifyNormalLoss(open, loss, lineage{}.Successor(res), lineage{}.Predecessors())
		if err != nil {
			t.Fatal(err)
		}
	}
	if out.NewGeneration != res.Generation || out.Namespace != res.Namespace || len(out.Preserved) != 2 || len(out.Exclusions) != 3 {
		t.Fatalf("kind 19 %+v", out)
	}
	return out
}

// checkIdentities: K3's old tag-1 request ID is barred before path
// resolution; a tag-2 ID under the new namespace runs; the same serial
// under another generation is barred.
func (w *r08) checkIdentities(t *testing.T, res Reservation) {
	t.Helper()
	if len(w.installed) != 1 {
		t.Fatalf("installs %d", len(w.installed))
	}
	set := w.installed[0].Namespaces
	if err := set.Admit(RequestID{Tag: TagUntyped, ID: k3Request}); !errors.Is(err, ErrBarred) {
		t.Fatalf("K3 tag-1 identity: %v", err)
	}
	if err := set.Admit(RequestID{Tag: TagTyped, Cluster: clusterID, Namespace: res.Namespace, ID: k3Request}); err != nil {
		t.Fatalf("new namespace refused: %v", err)
	}
	forged := res.Namespace
	forged.Generation = oldGen
	if err := set.Admit(RequestID{Tag: TagTyped, Cluster: clusterID, Namespace: forged, ID: k3Request}); !errors.Is(err, ErrBarred) {
		t.Fatalf("same serial, other generation: %v", err)
	}
	if !slices.Equal(w.installed[0].Rejected, []record.LossSuffix{w.suffix()}) {
		t.Fatal("rejection mapping not installed")
	}
}

type staticEmergency struct{ s EmergencyState }

func (e staticEmergency) Observe(context.Context, record.UUID) (EmergencyState, error) {
	return e.s, nil
}

// A guard registry restored from an older copy after L3 proves no
// exclusion: L4 holds with exclusion-unproven before any promise, record or
// install, and accept-loss cannot approve that away. Once the guard is
// continuous again, the same attempt resumes.
func TestR08ExclusionLostBeforeL4Holds(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.store.Crash = func(e Entry) bool {
		if e.Step == L3Preserved && e.Complete {
			w.guard.Continuous = false
		}
		return false
	}
	w.audit = nil
	r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
	if r.Result == nil || r.Result.Hold != HoldExclusionUnproven || r.Result.At != L4Fenced || r.Result.Reached != L3Preserved {
		t.Fatalf("result %+v", r.Result)
	}
	if got := w.events(); !slices.Equal(got, []string{"accept-loss:requested", "accept-loss:rejected:L4"}) {
		t.Fatalf("audit %v", got)
	}
	for n := range nodeCount {
		if len(w.promises[nodeID(n)].seen) > 0 {
			t.Fatal("promise persisted without exclusion")
		}
	}
	if len(w.fences.records) > 0 || len(w.installed) > 0 {
		t.Fatal("fenced or installed without exclusion")
	}
	w.store.Crash = nil
	w.guard.Continuous = true
	r = w.cmd.Handle(ctx, operator, w.request(admin.OpLossResume, plan, approval, ""))
	if r.Result == nil || !r.Result.Serving || w.registry.Generations != 1 {
		t.Fatalf("resume: %+v %s", r.Result, r.Error)
	}
	if len(w.fences.records) != 5 {
		t.Fatalf("former domains closed: %d, want 5 (3 origin, A gate, B memory)", len(w.fences.records))
	}
}
