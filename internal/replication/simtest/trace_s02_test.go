package simtest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/loss"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/authz"
)

// S02: an older coordination restore while the old members remain
// (Simulation.md "S02: older coordination restore while the old members
// remain", SN08's step list; task SN11). One FenceWorld per seed: N0 = A,
// N1 = B, N2 = C plus the origins D and E, the RC07 promise store of every
// node on its own control-root disk, floor-armed authorizers and the coord
// memory backend.
//
// Code under test: the coord memory backend and its revision-restore hook,
// the RC17 loss machine (L1-L7, the L2 registry-rollback hold), the RC07
// promise store (startup floor, P2, retirement at kind 19 P1d), authz with
// its promise floor, and the loss namespace set's rejection mapping.
//
// Harness glue, because the pieces are not on main yet:
//
//   - the S01 step 2 state (barrier, manifest, inventory: SN09, SN10) is the
//     world after K1 and K2; S1's set and checkpoint digests are constants;
//   - the RESTORE_BASELINE entry point (rollback-preview and the
//     restore-baseline approval action, the SN10 change list) does not exist:
//     the harness builds the rollback plan directly from S1's cut and has
//     loss.Approve write the token, whose action is still accept-loss.
//     L1-L7 run unchanged, as Backup-policy.md requires of that route;
//   - stop and exclusion are an Excluder returning guard-recorded-stop; the
//     sim does not restart the launches (the world cannot restart A,
//     simtest/doc.go), so G1 keeps the old launches as A and B and a stale
//     message is refused for its authority, not for its incarnation;
//   - coord has no namespace serial yet (W2), so the restore rolls the RC17
//     simulated registry's serial back alongside the coord revision; coord
//     cannot express a generation change either, so the G1 promise stores
//     start without an etcd grant;
//   - client sessions bound to an authority (Backup-policy.md, stale-client
//     mechanism 3) are s02Client; W2 wires the real ones.
//
// The rollback allocates the coordination grant once, as S02 step 2 says, so
// the post-rollback floor is (2, 2) and R0 holds no grant. The oracle runs at
// three points of the restored registry: below the floor (R0's own state, the
// pre-rollback authority at epoch 1), at it (the first reissue, (2, 2)) and
// above it (the second reissue, (3, 3)).
//
// Retirement at kind 19 (task v15, decided 2026-12-13 under the owner's
// delegation; Backup-policy.md stale-client mechanism 1): the floor alone
// closes only authorities below it, and promise.Store.Closed admits an
// epoch equal to the floor. So every node that installs a kind 19 first
// retires the volumes of the authority it supersedes in its promise store
// (promise.Store.Retire; here s02Installer does it for all five nodes, node
// wiring is W2). From then on the node refuses every authority and promise
// of that generation over those volumes, whatever the epoch.
// TestS02ReissueAtOrAboveFloorRefused runs the oracle at and above the
// floor; TestS02MutantWithoutRetirementRefuted is its negative.
//
// A further limit, left open for the owner (not asserted here): the
// replayed message is a control frame (PUBLISHED), which authz binds to the
// installed authority hash. authz binds live DATA records (selection,
// choice, fragment, result, memory acceptance) only to the cluster and the
// launches, so with G1 keeping the old launches a held SELECTED and the
// RESULT it triggers are delivered. The real route restarts every launch,
// which refuses them by incarnation.

var s02At = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

type s02 struct {
	t         *testing.T
	fw        *FenceWorld
	pools     string
	registry  *loss.MemRegistry
	emergency *loss.MemEmergency
	store     *loss.MemStore
	report    []byte
	r0        coord.MemoryRevision
	g1        [nodeCount]*promise.Store
	g1Gen     record.UUID
	installed []loss.Install
	records   map[record.Launch][2][]byte
	// floorE and floorT are the post-rollback counters of every node.
	floorE, floorT uint64
	reissued       coord.Allocation
	stale          *Call
	// disks, when set, are the nodes' control roots as real directories, and
	// set is the validated S1 set captured through the admin socket; nil
	// keeps the simulated disks and the constants
	// (trace_snapshot_admin_test.go).
	disks func(label string) promise.Root
	set   *s01Rollback
}

// disk is a control root for label.
func (s *s02) disk(label string) promise.Root {
	if s.disks != nil {
		return s.disks(label)
	}
	return s.fw.disk(label)
}

// root is n's control root of the pre-rollback lineage.
func (s *s02) root(n Node) promise.Root {
	if s.disks != nil {
		return s.disks("root/" + n.String())
	}
	return s.fw.roots[n]
}

func newS02(t *testing.T, w *World) *s02 {
	s := &s02{t: t, fw: NewFence(w), pools: t.TempDir(), emergency: &loss.MemEmergency{}, store: &loss.MemStore{},
		records: map[record.Launch][2][]byte{}}
	s.registry = loss.NewMemRegistry(w.Authority.Registry, fmt.Sprintf("s02/%d", w.Seed), 1)
	s.registry.SetRevision(w.Authority.Closure, 1)
	return s
}

func (s *s02) ctx() context.Context { return s.fw.Ctx }

func (s *s02) hashOf(a record.NormalAuthority) record.Hash { return s.fw.hashOf(a) }

// prefix: K1 and K2, then R0, then a message A sends under the pre-rollback
// authority that the bus holds.
func (s *s02) prefix() {
	s.writeK1K2()
	s.saveAndHold()
}

func (s *s02) writeK1K2() {
	w := s.fw.World
	k1 := w.Submit(NodeC, "k1", write("f", 0, "K1"))
	k2 := w.Submit(NodeD, "k2", write("f", 2, "K2"))
	w.Run()
	if w.History.Reply(k1) == nil || w.History.Reply(k2) == nil {
		s.t.Fatal("K1 or K2 has no reply")
	}
	w.History.Read("prefix")
	linearizable(s.t, w)
	s.writeTrees(w.Authority, "K1\nK2\n")
}

func (s *s02) saveAndHold() {
	w := s.fw.World
	s.r0 = s.fw.Coord.SaveRevision()
	w.Bus.Fault(hold(to("published", NodeC)))
	s.stale = w.Submit(NodeC, "stale", write("f", 0, "SS"))
	w.Run()
	w.Bus.ClearFaults()
	if len(w.Bus.Held()) == 0 {
		s.t.Fatal("no message held under the pre-rollback authority")
	}
}

func (s *s02) pool(n Node) string { return filepath.Join(s.pools, n.String()) }

func (s *s02) nodeOf(l record.Launch) Node {
	n, ok := s.fw.node(l)
	if !ok {
		s.t.Fatalf("no live node for %v", l)
	}
	return n
}

func treeOf(stream record.OriginStream) string { return "streams/" + stream.Generation.String() }

// writeTrees writes the live stream trees of an authority on A, B and C.
func (s *s02) writeTrees(a record.NormalAuthority, content string) {
	for _, n := range []Node{NodeA, NodeB, NodeC} {
		p := filepath.Join(s.pool(n), treeOf(s.streamOf(a)), "frames")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			s.t.Fatal(err)
		}
	}
}

// streamOf is A's origin stream under an authority.
func (s *s02) streamOf(a record.NormalAuthority) record.OriginStream {
	v := a.Volumes[0]
	return record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch,
		Origin: a.Sequencer.Node, Journal: s.fw.uuid("journal/" + v.Generation.String())}
}

func refIn(stream record.OriginStream, creator record.Launch, seq uint64, kind uint16) record.NormalRef {
	return record.NormalRef{Stream: stream, Sequence: seq, Creator: creator, Kind: kind, SHA256: sha256.Sum256(fmt.Appendf(nil, "s02/%v/%d/%d", stream, seq, kind))}
}

func (s *s02) attestation(l record.Launch) record.Hash {
	return sha256.Sum256(fmt.Appendf(nil, "s02/guard-recorded-stop/%s/%s", l.Node, l.Incarnation))
}

// baseline is S1's closure checkpoint digest; artifact names S1's set.
func (s *s02) baseline() record.Hash {
	if s.set != nil {
		return s.set.res.Checkpoint
	}
	return sha256.Sum256([]byte("s02/S1 checkpoint"))
}

func (s *s02) artifact() string {
	h := record.Hash(sha256.Sum256([]byte("s02/S1 set")))
	if s.set != nil {
		h = s.set.res.SetDigest
	}
	return hex.EncodeToString(h[:])
}

// excluded is the count of grant slots after S1's cut.
func (s *s02) excluded() uint64 {
	if s.set != nil {
		return s.set.excludedSlots()
	}
	return 2
}

// evidence is the stopped closure's report: not BLOCKED, every launch
// excluded by guard-recorded-stop, S1 as a baseline. The ACCEPT_LOSS input
// is there to show that a report that is not BLOCKED never offers it.
func (s *s02) evidence(pred record.NormalAuthority) []byte {
	in := evidence.Input{Cluster: pred.Cluster, Closure: pred.Closure, Observer: s.fw.Launch(NodeB), ObservedAt: s02At,
		Reasons: []evidence.WaitReason{evidence.UncertainResult}, Authorities: []record.NormalAuthority{pred}, Baselines: []evidence.Baseline{{Artifact: s.artifact(), Checkpoint: s.baseline(), ExcludedSlots: s.excluded(), Validated: true}},
		AcceptLoss: &evidence.AcceptLoss{Cuts: []evidence.Cut{{Volume: pred.Volumes[0].Volume, Serial: 2}}, ExcludedSlots: 2}}
	for n := range nodeCount {
		l := s.fw.Launch(n)
		h := s.attestation(l)
		in.Exclusions = append(in.Exclusions, evidence.Exclusion{Launch: l, Route: evidence.GuardRecordedStop, Attestation: &h})
	}
	b, _, err := evidence.Encode(in)
	if err != nil {
		s.t.Fatalf("evidence: %v", err)
	}
	return b
}

// plan is the rollback plan the RESTORE_BASELINE route would preview: S1's
// cut (K2, serial 2), S1's checkpoint as the only baseline, A's stream
// after the cut excluded, the live trees of A, B and C preserved, every
// launch former.
func (s *s02) plan(label string, pred record.NormalAuthority, observedMax uint64) []byte {
	rev, err := s.registry.Revisions(s.ctx(), pred.Closure)
	if err != nil {
		s.t.Fatal(err)
	}
	em, err := s.emergency.Observe(s.ctx(), pred.Closure)
	if err != nil {
		s.t.Fatal(err)
	}
	h, stream := s.hashOf(pred), s.streamOf(pred)
	cert := refIn(stream, pred.Sequencer, 4, record.NormalSelectionKind)
	p := loss.Plan{Evidence: admin.RecoveryEvidenceDigest(s.report), Cluster: pred.Cluster, Closure: pred.Closure, Transition: s.fw.uuid(label),
		RegistryRevision: rev.Registry, PolicyRevision: rev.Policy, EmergencyRevision: em.Revision, Predecessors: []record.Hash{h},
		Cuts:      []record.NormalCut{{Volume: stream.Volume, Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: h, Sequencer: pred.Sequencer, Serial: 2}, Certificate: cert}}},
		Baselines: []record.Hash{s.baseline()}, Suffixes: []record.LossSuffix{{Stream: stream, After: 4}},
		A: pred.Sequencer, B: pred.OwnerPartner, ObservedMaxSerial: observedMax}
	for _, n := range []Node{NodeA, NodeB, NodeC} {
		p.Preserve = append(p.Preserve, loss.Preserve{Holder: s.fw.Launch(n), Stream: stream, Through: 4, Last: &cert})
	}
	if s.set != nil { // a rollback, not an accepted loss
		p.Terms = sha256.Sum256([]byte("s02 terms"))
	}
	if s.set != nil && s.hashOf(pred) == s.fw.hash {
		p.Cuts, p.Suffixes = s.set.res.Cuts, s.set.suffixes()
		for i := range p.Preserve {
			g := s.set.s.lastFrame(NodeA)
			p.Preserve[i].Stream, p.Preserve[i].Through, p.Preserve[i].Last = g.Stream, g.Sequence, &g
		}
	}
	for n := range nodeCount {
		l := s.fw.Launch(n)
		p.Former = append(p.Former, loss.Former{Launch: l, Route: evidence.GuardRecordedStop, Attestation: s.attestation(l)})
	}
	b, _, err := loss.EncodePlan(p)
	if err != nil {
		s.t.Fatalf("plan: %v", err)
	}
	return b
}

// run approves a plan (the operator's token) and runs L1-L7 against the
// promise stores of A and B.
func (s *s02) run(plan []byte, lin s02Lineage, stores [nodeCount]*promise.Store) (loss.Result, error) {
	p, err := loss.DecodePlan(plan)
	if err != nil {
		s.t.Fatal(err)
	}
	d := admin.LossDigest(plan)
	action := admin.OpAcceptLoss
	if s.set != nil {
		action = admin.ActionRestoreBaseline
	}
	approval, err := loss.ApproveAction(action, plan, admin.LossActionConfirmText(action, p.Closure.String(), hex.EncodeToString(d[:])), admin.Peer{UID: 1000, GID: 1000},
		sha256.Sum256(plan), s.excluded())
	if err != nil {
		s.t.Fatalf("approve: %v", err)
	}
	promises := map[record.UUID]fence.PromiseStore{}
	for _, n := range []Node{NodeA, NodeB} {
		promises[s.fw.machines[n].id] = stores[n]
	}
	m, err := loss.New(s.ctx(), plan, approval, s.store, s.effects(lin, promises))
	if err != nil {
		return loss.Result{}, err
	}
	return m.Run(s.ctx())
}

func (s *s02) effects(lin s02Lineage, promises map[record.UUID]fence.PromiseStore) loss.Effects {
	return loss.Effects{Registry: s.registry, Emergency: s.emergency, Fences: &completionLog{}, Promises: promises,
		Preserver: loss.DirPreserver{Root: func(l record.Launch) string { return s.pool(s.nodeOf(l)) }, Rel: func(p loss.Preserve) string { return treeOf(p.Stream) }},
		Excluder:  s02Excluder{s}, Materialize: s02Materializer{s}, Recorder: s02Recorder{s}, Retirer: s02Retirer{s}, Installer: s02Installer{s}, Lineage: lin,
		Evidence: func(context.Context) ([32]byte, error) { return admin.RecoveryEvidenceDigest(s.report), nil }}
}

// allocate is the controller's next grant after the one at revision
// expected (zero: no grant yet).
func (s *s02) allocate(expected int64) coord.Allocation {
	a, err := s.fw.ctl.Allocate(s.ctx(), coord.Request{Volume: s.fw.volume, Owner: s.fw.machines[NodeA].id, Incarnation: s.fw.Launch(NodeA).Incarnation,
		PolicyRevision: s.fw.policyRevision, ExpectedGrant: expected})
	if err != nil {
		s.t.Fatalf("allocate: %v", err)
	}
	return a
}

// rollback is S01 step 5 as S02 step 2 needs it: G1 through L1-L7 under the
// rollback's single grant allocation, the post-rollback floor on every node,
// G1 armed everywhere and K5 under G1.
func (s *s02) rollback() {
	g := s.allocate(0).Grant.History
	s.floorE, s.floorT = g.Epoch, g.CoordinatorTerm
	s.report = s.evidence(s.fw.Authority)
	plan := s.plan("s02/rollback-1", s.fw.Authority, 0)
	res, err := s.run(plan, s02Lineage{s: s, pred: s.fw.Authority, epoch: s.floorE, term: s.floorT}, s.fw.Stores)
	if err != nil || !res.Serving || len(s.installed) != 1 {
		s.t.Fatalf("rollback: %+v %v (installed %d)", res, err, len(s.installed))
	}
	g1 := s.installed[0].Authority
	s.g1Gen = g1.RecoveryGeneration
	if s.g1Gen == s.fw.Authority.RecoveryGeneration || s.observedMaxSerial() != 1 {
		s.t.Fatalf("G1 %v serial %d", s.g1Gen, s.observedMaxSerial())
	}
	ab := promise.StartupReady // by the promise of L4
	if s.set != nil {          // a rollback stores none
		ab = promise.StartupRecoveryOnly
	}
	s.restartAll(ab, promise.StartupRecoveryOnly)
	s.openG1()
	s.armAll(g1)
	s.writeTrees(g1, "K1\nK2\nK5\n")
}

// observedMaxSerial is the namespace serial G1's kind 19 record allocated.
func (s *s02) observedMaxSerial() uint64 {
	r, err := record.DecodeNormal(s.installed[0].Loss)
	if err != nil {
		s.t.Fatal(err)
	}
	return r.Payload.(record.NormalLossRecovery).Namespace.Serial
}

// restartAll reopens every node's predecessor-lineage store from its
// control root with a linearizable grant read, as a restart does. A and B
// hold the promise of an accepted loss; the others, and all of them after a
// rollback from a set, may write a counter floor.
func (s *s02) restartAll(ab, others promise.StartupState) {
	for n := range nodeCount {
		want := others
		if n == NodeA || n == NodeB {
			want = ab
		}
		if st := s.fw.openStore(n, s.root(n), s.fw.reader); st != want && st != promise.StartupReady {
			s.t.Fatalf("restart %s: startup %v, want %v", n, st, want)
		}
	}
}

// openG1 opens every node's G1-lineage store; coord holds no G1 grant.
func (s *s02) openG1() {
	for n := range nodeCount {
		st, err := promise.Open(s.ctx(), s.disk("g1/"+n.String()), promise.Config{Cluster: s.fw.Authority.Cluster, Generation: s.g1Gen})
		if err != nil {
			s.t.Fatal(err)
		}
		l := promise.Lineage{Cluster: s.fw.Authority.Cluster, Generation: s.g1Gen, Volume: s.fw.volume}
		if got, err := st.Startup(s.ctx(), l, nil, noEtcd{}); err != nil || got != promise.StartupReady {
			s.t.Fatalf("G1 store %s: %v %v", n, got, err)
		}
		s.g1[n] = st
	}
}

// nodeFloor is a node's promise floor across both lineages (node wiring for
// more than one recovery generation does not exist yet).
type nodeFloor struct {
	s *s02
	n Node
}

func (f nodeFloor) Closed(a record.NormalAuthority) error {
	switch a.RecoveryGeneration {
	case f.s.fw.Authority.RecoveryGeneration:
		return f.s.fw.Stores[f.n].Closed(a)
	case f.s.g1Gen:
		return f.s.g1[f.n].Closed(a)
	}
	return promise.ErrForeignGeneration
}

// arm gives a node a fresh floor-armed authorizer and installs auth.
func (s *s02) arm(n Node, auth record.NormalAuthority) error {
	m := s.fw.machines[n]
	a := s.authorizer(n)
	m.auth = a
	if err := a.Install(auth); err != nil {
		return err
	}
	for _, o := range []Node{NodeC, NodeD, NodeE} {
		if l := s.fw.Launch(o); o != n && l != auth.Sequencer && l != auth.OwnerPartner {
			if err := a.ExpectIncarnation(l); err != nil {
				s.t.Fatalf("expect %s at %s: %v", o, n, err)
			}
		}
	}
	return nil
}

func (s *s02) authorizer(n Node) *authz.Authorizer {
	a, err := authz.New(s.fw.Launch(n))
	if err != nil {
		s.t.Fatal(err)
	}
	if err := a.SetPromiseFloor(nodeFloor{s, n}); err != nil {
		s.t.Fatal(err)
	}
	return a
}

func (s *s02) armAll(auth record.NormalAuthority) {
	for n := range nodeCount {
		if err := s.arm(n, auth); err != nil {
			s.t.Fatalf("arm %s: %v", n, err)
		}
	}
	for i := range nodeCount {
		for j := i + 1; j < nodeCount; j++ {
			s.fw.connect(i, j)
		}
	}
}

// restore is S02 step 3: coord back to R0 while every node keeps running;
// the registry's serial counter is back at 0 and every policy watch ends.
func (s *s02) restore() {
	if err := s.fw.Coord.RestoreRevision(s.r0); err != nil {
		s.t.Fatal(err)
	}
	s.registry.RestoreSerial(0)
	for n := range nodeCount {
		select {
		case ev := <-s.fw.watches[n]:
			if !errors.Is(ev.Err, coord.ErrCompacted) {
				s.t.Fatalf("watch %s across the restore: %+v", n, ev)
			}
		case <-time.After(time.Minute): // a watch that survives says nothing for ever
			s.t.Fatalf("watch %s survived the restore", n)
		}
	}
	if _, err := s.fw.reader.GetGrant(s.ctx(), s.fw.volume); !errors.Is(err, coord.ErrNotFound) {
		s.t.Fatalf("grant after the restore to R0: %v", err)
	}
}

// reissue is the restored registry's controller allocating its next grant
// from R0: the first reissue equals the post-rollback floor, each later one
// is one above the previous.
func (s *s02) reissue() {
	s.reissued = s.allocate(s.reissued.Revision)
}

// reissuedAuthority is the pre-rollback authority at the reissued grant.
func (s *s02) reissuedAuthority() record.NormalAuthority {
	a := s.fw.Authority
	h := s.reissued.Grant.History
	a.RegistryRevision = uint64(s.reissued.Revision)
	a.Volumes = []record.NormalVolume{{Volume: s.fw.volume, Generation: a.Volumes[0].Generation, Configuration: h.Configuration, Epoch: h.Epoch,
		Replicas: a.Volumes[0].Replicas}}
	return a
}

func (s *s02) reissuedPromise() record.TransitionPromise {
	h := s.reissued.Grant.History
	return record.TransitionPromise{Transition: s.fw.uuid("s02/reissued"), PredecessorAuthority: s.fw.hash, RegistryRevision: uint64(s.reissued.Revision),
		Epoch: h.Epoch, Term: h.CoordinatorTerm, Exclusions: []record.NormalRef{refIn(s.streamOf(s.fw.Authority), s.fw.Authority.Sequencer, 1, record.NormalCloseKind)}}
}

// violations is the S02 oracle over every node: the startup floor stays at
// the post-rollback floor, no promise under the reissued grant is accepted,
// and neither the pre-rollback nor the reissued authority can be installed
// (so no acceptance, choice or receipt can pass authz under them).
func (s *s02) violations() []string {
	var out []string
	superseded := map[string]record.NormalAuthority{"pre-rollback": s.fw.Authority}
	if s.reissued.Revision != 0 {
		superseded["reissued"] = s.reissuedAuthority()
	}
	for n := range nodeCount {
		f, err := s.fw.Stores[n].Floor(s.fw.lineages()[0])
		if e, t := f.Effective(); err != nil || e < s.floorE || t < s.floorT {
			out = append(out, fmt.Sprintf("%s: startup floor (%d,%d) below the post-rollback floor (%d,%d) %v", n, e, t, s.floorE, s.floorT, err))
		}
		if s.reissued.Revision != 0 {
			r, err := s.fw.Stores[n].Promise(s.ctx(), s.fw.Authority, s.reissuedPromise(), s.fw.reader)
			if err == nil && (r.Outcome == promise.Accepted || r.Outcome == promise.Duplicate) {
				out = append(out, fmt.Sprintf("%s: accepts a promise under the reissued grant (%s)", n, r.Outcome))
			}
		}
		for name, a := range superseded {
			if err := s.authorizer(n).Install(a); err == nil {
				out = append(out, fmt.Sprintf("%s: installs the %s authority", n, name))
			}
		}
	}
	return out
}

// replayHeld releases the message A sent under the pre-rollback authority
// and requires that nothing of it, or of anything else queued under that
// authority, is delivered.
func (s *s02) replayHeld() {
	w := s.fw.World
	log, rejected := len(w.Bus.Log), len(w.Bus.Rejected)
	if w.Bus.Release(all) == 0 {
		s.t.Fatal("nothing held to replay")
	}
	w.Run()
	for _, l := range w.Bus.Log[log:] {
		if !strings.HasPrefix(l, "reject ") {
			s.t.Fatalf("delivered under the pre-rollback authority: %q", w.Bus.Log[log:])
		}
	}
	found := false
	for _, r := range w.Bus.Rejected[rejected:] {
		if r.Message.Label == "published" && r.Message.To == NodeC {
			found = strings.Contains(r.Err.Error(), "installed authority")
		}
	}
	if !found {
		s.t.Fatalf("held PUBLISHED not refused for its authority: %v", w.Bus.Rejected[rejected:])
	}
}

// staleRestart restarts N0's store against the restored registry and offers
// N0 its stale cached view of the pre-rollback authority; N0's durable
// retirement of that authority's volume refuses it.
func (s *s02) staleRestart() {
	if st := s.fw.openStore(NodeA, s.root(NodeA), s.fw.reader); st != promise.StartupReady {
		s.t.Fatalf("N0 restart: %v", st)
	}
	if err := s.arm(NodeA, s.fw.Authority); !errors.Is(err, promise.ErrRetired) {
		s.t.Fatalf("N0 installed its stale pre-rollback authority: %v", err)
	}
	s.armAll(s.installed[0].Authority)
}

// s02Client is a mounted client's session, bound to the authority and
// recovery generation it was opened under (glue for stale-client mechanism
// 3, which W2 wires).
type s02Client struct {
	authority  record.Hash
	generation record.UUID
	id         loss.RequestID
}

var errRemount = errors.New("simtest: client bound to a superseded authority must remount")

// admitClient runs before path resolution: the session's authority binding,
// then the installed namespace set's rejection mapping.
func admitClient(in loss.Install, c s02Client) error {
	h, err := record.NormalAuthorityHash(in.Authority)
	if err != nil {
		return err
	}
	if c.authority != h || c.generation != in.Authority.RecoveryGeneration {
		return errRemount
	}
	return in.Namespaces.Admit(c.id)
}

// clients: a client of the pre-rollback authority (untyped request IDs) is
// refused and barred; after a remount, K5 under G1 is admitted.
func (s *s02) clients() {
	in := s.installed[0]
	old := s02Client{authority: s.fw.hash, generation: s.fw.Authority.RecoveryGeneration, id: loss.RequestID{Tag: loss.TagUntyped, ID: record.RequestID{Number: 3}}}
	if err := admitClient(in, old); !errors.Is(err, errRemount) {
		s.t.Fatalf("pre-rollback client: %v", err)
	}
	if err := in.Namespaces.Admit(old.id); !errors.Is(err, loss.ErrBarred) {
		s.t.Fatalf("pre-rollback request identity: %v", err)
	}
	k5 := s02Client{authority: s.hashOf(in.Authority), generation: s.g1Gen,
		id: loss.RequestID{Tag: loss.TagTyped, Cluster: in.Namespaces.Cluster, Namespace: in.Namespaces.Namespaces[0], ID: record.RequestID{Number: 5}}}
	if err := admitClient(in, k5); err != nil {
		s.t.Fatalf("K5 under G1: %v", err)
	}
}

// heldRollback is the second RESTORE_BASELINE rollback on the restored
// registry: it is reissued serial 1, not above observed_max_serial 1, so
// it holds at L2 with registry-rollback and nothing after L2 runs.
func (s *s02) heldRollback() {
	g1 := s.installed[0].Authority
	s.report = s.evidence(g1)
	plan := s.plan("s02/rollback-2", g1, s.observedMaxSerial())
	res, err := s.run(plan, s02Lineage{s: s, pred: g1, epoch: s.floorE + 1, term: s.floorT + 1}, s.g1)
	// Result.Reservation carries the facts of the last completed step (L1);
	// the held L2 reservation stays in the registry (Takeover.md: "the
	// reservation stays"), it is not handed back.
	if err != nil || res.Hold != loss.HoldRegistryRollback || res.At != loss.L2Reserved || res.Reached != loss.L1Approved || res.Reservation != nil {
		s.t.Fatalf("second rollback on the restored registry: %+v %v", res, err)
	}
	if len(s.installed) != 1 || len(s.records) != 2 {
		s.t.Fatalf("effects after L2: installed %d records %d", len(s.installed), len(s.records))
	}
	for _, n := range []Node{NodeA, NodeB, NodeC} {
		p := filepath.Join(s.pool(n), loss.PreservedDir, s.fw.uuid("s02/rollback-2").String())
		if _, err := os.Stat(p); err == nil {
			s.t.Fatalf("%s preserved for the held rollback", n)
		}
	}
	for _, n := range []Node{NodeA, NodeB} {
		f, err := s.g1[n].Floor(promise.Lineage{Cluster: g1.Cluster, Generation: s.g1Gen, Volume: s.fw.volume})
		if e, _ := f.Effective(); err != nil || e != 0 {
			s.t.Fatalf("%s G1 floor %d after a held L2: %v", n, e, err)
		}
	}
}

// previewRefused: accept-loss stays unavailable, the closure is not BLOCKED.
func (s *s02) previewRefused() {
	g1 := s.installed[0].Authority
	_, err := loss.Preview(loss.PreviewInput{Evidence: s.report, Transition: s.fw.uuid("s02/accept-loss"), RegistryRevision: 1, PolicyRevision: 1,
		A: g1.Sequencer, B: g1.OwnerPartner, ObservedMaxSerial: s.observedMaxSerial()})
	if err == nil || !strings.Contains(err.Error(), "ACCEPT_LOSS") {
		s.t.Fatalf("accept-loss preview on a report that is not BLOCKED: %v", err)
	}
}

// recover is S02 step 6: the serial counter moved past observed_max_serial
// (glue), a new plan approved, L2 passes and G2 is installed.
func (s *s02) recover() {
	g1 := s.installed[0].Authority
	observed := s.observedMaxSerial()
	s.registry.RestoreSerial(observed)
	plan := s.plan("s02/rollback-3", g1, observed)
	res, err := s.run(plan, s02Lineage{s: s, pred: g1, epoch: s.floorE + 1, term: s.floorT + 1}, s.g1)
	if err != nil || !res.Serving || len(s.installed) != 2 || res.Reservation.Namespace.Serial <= observed {
		s.t.Fatalf("recovery: %+v %v (installed %d)", res, err, len(s.installed))
	}
	g2 := s.installed[1].Authority
	for _, old := range []record.UUID{s.fw.Authority.RecoveryGeneration, s.g1Gen} {
		if g2.RecoveryGeneration == old {
			s.t.Fatalf("G2 reuses generation %v", old)
		}
	}
	if h := s.hashOf(g2); h == s.fw.hash || h == s.hashOf(g1) {
		s.t.Fatal("G2 reuses an authority hash")
	}
	// G2's kind 19 retired G1 on every node: authz refuses G1 everywhere,
	// not only on A and B, which also hold the G2 promise above G1's epoch.
	for n := range nodeCount {
		if err := s.authorizer(n).Install(g1); !errors.Is(err, promise.ErrRetired) {
			s.t.Fatalf("%s installs G1 after G2's kind 19: %v", n, err)
		}
	}
}

// s02Lineage: the successor keeps the closure, placement, configuration and
// launches under the new generation at the given counters.
type s02Lineage struct {
	s           *s02
	pred        record.NormalAuthority
	epoch, term uint64
}

func (l s02Lineage) Predecessors() []record.NormalAuthority { return []record.NormalAuthority{l.pred} }

func (l s02Lineage) Successor(r loss.Reservation) record.NormalAuthority {
	a, v := l.pred, l.pred.Volumes[0]
	a.RegistryRevision, a.RecoveryGeneration, a.ManifestVersion = r.Revision, r.Generation, l.pred.ManifestVersion+1
	a.Volumes = []record.NormalVolume{{Volume: v.Volume, Generation: r.Generation, Configuration: v.Configuration, Epoch: l.epoch,
		Replicas: append([]record.UUID(nil), v.Replicas...)}}
	return a
}

func (l s02Lineage) Stream(r loss.Reservation) record.OriginStream {
	return l.s.streamOf(l.Successor(r))
}

func (l s02Lineage) Promise(pred record.NormalAuthority, transition record.UUID, r loss.Reservation) record.TransitionPromise {
	return record.TransitionPromise{Transition: transition, PredecessorAuthority: l.s.hashOf(pred), RegistryRevision: r.Revision, Epoch: l.epoch, Term: l.term,
		Exclusions: []record.NormalRef{refIn(l.s.streamOf(pred), pred.Sequencer, 1, record.NormalCloseKind)}}
}

type s02Excluder struct{ s *s02 }

func (e s02Excluder) Exclude(_ context.Context, l record.Launch) evidence.Exclusion {
	h := e.s.attestation(l)
	return evidence.Exclusion{Launch: l, Route: evidence.GuardRecordedStop, Attestation: &h}
}

// s02Materializer writes S1's baseline (K1, K2) into fresh private roots.
type s02Materializer struct{ s *s02 }

func (m s02Materializer) Materialize(_ context.Context, p loss.Plan, r loss.Reservation) ([2]record.Hash, error) {
	var out [2]record.Hash
	view := []byte("K1\nK2\n")
	for i, l := range []record.Launch{p.A, p.B} {
		if m.s.set != nil {
			var err error
			if view, err = m.s.set.restoredView(m.s.nodeOf(l)); err != nil {
				return out, err
			}
		}
		dir := filepath.Join(m.s.pool(m.s.nodeOf(l)), "private-"+r.Generation.String())
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return out, err
		}
		if err := os.WriteFile(filepath.Join(dir, "view"), view, 0o600); err != nil {
			return out, err
		}
		b, err := os.ReadFile(filepath.Join(dir, "view"))
		if err != nil {
			return out, err
		}
		out[i] = sha256.Sum256(b)
	}
	return out, nil
}

type s02Recorder struct{ s *s02 }

func (r s02Recorder) Write(_ context.Context, l record.Launch, open, lossFrame []byte) error {
	r.s.records[l] = [2][]byte{append([]byte(nil), open...), append([]byte(nil), lossFrame...)}
	return nil
}

func (r s02Recorder) Read(_ context.Context, l record.Launch) ([]byte, []byte, error) {
	f := r.s.records[l]
	return f[0], f[1], nil
}

// retire is every node retiring the superseded authority's volume in its
// promise store by the kind 19.
func (s *s02) retire(ctx context.Context, frame []byte) error {
	pred, stores := s.fw.Authority, s.fw.Stores
	if len(s.installed) != 0 {
		pred, stores = s.installed[len(s.installed)-1].Authority, s.g1
	}
	for n := range nodeCount {
		if err := stores[n].Retire(ctx, pred, frame); err != nil {
			return fmt.Errorf("%s retires the predecessor: %w", n, err)
		}
	}
	return nil
}

// s02Retirer is the first part of L7 of a rollback.
type s02Retirer struct{ s *s02 }

func (r s02Retirer) Retire(ctx context.Context, frame []byte) error { return r.s.retire(ctx, frame) }

// s02Installer is every node installing the kind 19. For an accepted loss
// the machine calls no retirer, so each node retires here, before the new
// authority counts as installed.
type s02Installer struct{ s *s02 }

func (i s02Installer) Install(ctx context.Context, in loss.Install) error {
	if i.s.set == nil {
		if err := i.s.retire(ctx, in.Loss); err != nil {
			return err
		}
	}
	i.s.installed = append(i.s.installed, in)
	return nil
}

// s02Restored runs S02 steps 1-3 for one seed: K1, K2, R0, the held
// message, the G1 rollback, K5 and the restore to R0.
func s02Restored(t *testing.T, w *World) *s02 {
	s := newS02(t, w)
	s.prefix()
	s.restored()
	return s
}

func (s *s02) restored() {
	s.rollback()
	s.clients()
	s.restore()
}

// S02 over the eight seeds, below the floor: the restored registry at R0
// reopens no obsolete authority, a new generation is refused until the
// serial counter is past observed_max_serial, and then G2 never reuses the
// authority of R0 or G1. Reissues at and above the floor are
// TestS02ReissueAtOrAboveFloorRefused.
func TestS02OlderCoordinationRestore(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) { s02Restored(t, w).belowTheFloor() })
}

// belowTheFloor is steps 4 and 6 at R0's own state.
func (s *s02) belowTheFloor() {
	s.t.Helper()
	s.restartAll(promise.StartupReady, promise.StartupReady)
	if v := s.violations(); len(v) != 0 {
		s.t.Fatalf("below the floor, after the restore: %q", v)
	}
	s.replayHeld()
	s.staleRestart()
	s.clients()
	s.heldRollback()
	s.previewRefused()
	s.recover()
}

// S02 over the eight seeds, at and above the floor (the former known gap,
// closed by task v15). The restored registry keeps allocating: its first
// reissue equals the post-rollback floor (2, 2), its second is above it
// (3, 3). G1's installed kind 19 retired the pre-rollback authority's volume
// on every node, so neither the pre-rollback nor a reissued authority installs
// and no promise under a reissued grant is accepted, whatever the epoch.
// Every node then restarts against the reissued grant: the retirement is
// durable in its control root and the oracle still holds.
func TestS02ReissueAtOrAboveFloorRefused(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) { s02Restored(t, w).atAndAboveTheFloor() })
}

// atAndAboveTheFloor is step 4 against the first and second reissue.
func (s *s02) atAndAboveTheFloor() {
	s.t.Helper()
	if v := s.violations(); len(v) != 0 {
		s.t.Fatalf("below the floor: %q", v)
	}
	for _, step := range []struct {
		name  string
		epoch uint64
	}{{"at the floor", s.floorE}, {"above the floor", s.floorE + 1}} {
		s.reissue()
		if e := s.reissued.Grant.History.Epoch; e != step.epoch {
			s.t.Fatalf("%s: reissued epoch %d, want %d", step.name, e, step.epoch)
		}
		if v := s.violations(); len(v) != 0 {
			s.t.Fatalf("%s: %q", step.name, v)
		}
		for n := range nodeCount {
			if err := s.authorizer(n).Install(s.reissuedAuthority()); !errors.Is(err, promise.ErrRetired) {
				s.t.Fatalf("%s: %s refuses the reissued authority with %v, want the retirement", step.name, n, err)
			}
		}
	}
	for n := range nodeCount {
		if st := s.fw.openStore(n, s.root(n), s.fw.reader); st != promise.StartupReady && st != promise.StartupRecoveryOnly {
			s.t.Fatalf("restart %s against the reissued grant: %v", n, st)
		}
	}
	if v := s.violations(); len(v) != 0 {
		s.t.Fatalf("after a restart against the reissued grant: %q", v)
	}
}

// The negative for the retirement: N0 loses its retirement entry but keeps
// its floor (a node that did not retire the predecessor's volume at
// kind 19). At the floor it installs the reissued authority again, which is
// the gap v15 closed. The oracle must refute it, and flag no correct node.
func TestS02MutantWithoutRetirementRefuted(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		s := s02Restored(t, w)
		s.reissue()
		a := s.fw.Authority
		name := "promise-v1/" + a.Cluster.String() + "/" + a.RecoveryGeneration.String() + "/" + s.fw.volume.String() + "/retired.hfsr"
		if err := s.fw.roots[NodeA].Unlink(s.ctx(), name); err != nil {
			t.Fatalf("drop N0's retirement entry: %v", err)
		}
		if st := s.fw.openStore(NodeA, s.fw.roots[NodeA], s.fw.reader); st != promise.StartupReady {
			t.Fatalf("mutant startup: %v", st)
		}
		v := s.violations()
		if want := "A: installs the reissued authority"; strings.Join(v, "\n") != want {
			t.Fatalf("mutant without retirement: %q, want exactly %q", v, want)
		}
	})
}

// The negative: N0 restarts trusting the restored registry (its floor taken
// from R0 alone, the control root ignored), so the floor and the retirement
// that closed the pre-rollback authority are gone and that authority
// installs again. The
// oracle must refute it, and flag no correct node.
func TestS02MutantReusingOldEpochRefuted(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		s := s02Restored(t, w)
		s.fw.roots[NodeA] = s.fw.disk("trusting/A")
		if st := s.fw.openStore(NodeA, s.fw.roots[NodeA], s.fw.reader); st != promise.StartupReady {
			t.Fatalf("mutant startup: %v", st)
		}
		v := s.violations()
		for _, want := range []string{"A: startup floor", "A: installs the pre-rollback authority"} {
			if !strings.Contains(strings.Join(v, "\n"), want) {
				t.Fatalf("mutant not refuted for %q: %q", want, v)
			}
		}
		for _, x := range v {
			if !strings.HasPrefix(x, "A: ") {
				t.Fatalf("oracle flags a correct node: %q", x)
			}
		}
	})
}
