package simtest

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/placement"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Placement harness for M01 and F05 (docs/spec/Simulation.md "Placement
// scenarios M01 and F05", EM21). Real: the placement controller
// (recovery/placement Actions over transition.Controller and its record
// store on a crashable control root), coordination (the RC10 reservation and
// activation on coord.Memory), every node's promise store, the kind-28 graph
// and its verifier, transition.InstallLocal into a floor-armed authorizer per
// node, D's staging receiver with the resync staging and delivery.Sender
// (placement_catchup_test.go), and the world's W-slot traffic and history
// until I6. Harness glue, as in RC13: participants answer through direct
// calls and persist answers on their own crashable disks; control frames go
// to a per-node placement journal instead of the node's origin stream; the
// sequencer has no quiesce hook, so the harness stops submitting while A's
// placement.Gate is closed; no in-place successor install exists in
// sequencer.Machine, so serving after V1 is the committed view at the
// boundary plus harness-applied writes checked against the installed
// authorizers; an authority that differs from the world's installed one
// (D pending, a second member volume) exists as an object in coordination,
// promise stores and authorizers only.

var errPlacementCrash = errors.New("simtest: placement controller crash")

// placementMode selects the predecessor authority of a run.
type placementMode struct {
	pendingD   bool // D is registry-pending and outside S
	twoVolumes bool // a second member volume V2 with R(V2) = {A, B, C}
}

type placementWorld struct {
	*FenceWorld
	t        *testing.T
	initial  record.Hash
	auths    map[record.Hash]record.NormalAuthority
	v2       record.UUID
	ctlRoot  *vfs.Simulator
	store    *transition.Store
	launches int
	logs     map[record.UUID]*transition.Log
	locals   [nodeCount]*simLocal
	cut      map[Node]bool
	gate     placement.Gate
	// crashAt is the next controller failpoint to crash at; hook runs at
	// every controller failpoint before it.
	crashAt  string
	hook     func(point string)
	catch    *catchUp
	epochs   map[string]string
	serving  *sim.ConcurrentView
	writes   int
	held     int
	problems []string
}

func newPlacement(t *testing.T, w *World, mode placementMode) *placementWorld {
	t.Helper()
	pw := &placementWorld{FenceWorld: NewFence(w), t: t, auths: map[record.Hash]record.NormalAuthority{}, logs: map[record.UUID]*transition.Log{},
		cut: map[Node]bool{}, epochs: map[string]string{}}
	pred := w.Authority
	if mode.pendingD {
		d := w.machines[NodeD].id
		pred.Admitted = slices.DeleteFunc(slices.Clone(pred.Admitted), func(n record.UUID) bool { return n == d })
		pw.setAdmission(NodeD, cluster.Pending)
	}
	if mode.twoVolumes {
		pw.addMember(&pred)
	}
	pw.initial = pw.hashOf(pred)
	pw.auths[pw.initial] = pred
	pw.ctlRoot = pw.disk("placement-controller")
	var err error
	if pw.store, err = transition.NewStore(pw.ctlRoot, pred.Cluster); err != nil {
		t.Fatal(err)
	}
	for n := range nodeCount {
		pw.locals[n] = &simLocal{pw: pw, n: n, disk: pw.disk("placement/" + n.String())}
	}
	pw.catch = newCatchUp(pw)
	return pw
}

// setAdmission changes D's registry admission with a real policy write.
func (pw *placementWorld) setAdmission(n Node, a cluster.Admission) {
	for i := range pw.policy.Registry.Nodes {
		if pw.policy.Registry.Nodes[i].ID == pw.machines[n].id {
			pw.policy.Registry.Nodes[i].Admission = a
		}
	}
	pw.policy.Registry.Revision++
	s, err := pw.op.PutPolicy(pw.Ctx, pw.policyRevision, pw.policy)
	if err != nil {
		pw.t.Fatalf("policy: %v", err)
	}
	pw.policyRevision = s.Revision
}

// addMember adds V2 to the closure: in the policy, in pred and in every
// node's promise lineages.
func (pw *placementWorld) addMember(pred *record.NormalAuthority) {
	pw.v2 = pw.uuid("volume/v2")
	cfg := pw.uuid("configuration/v2")
	pw.addVolume(pw.v2, cfg, NodeA, NodeB, NodeC)
	v := pred.Volumes[0]
	pred.Volumes = append(slices.Clone(pred.Volumes), record.NormalVolume{Volume: pw.v2, Generation: v.Generation, Configuration: cfg, Epoch: 1, Replicas: slices.Clone(v.Replicas)})
	slices.SortFunc(pred.Volumes, func(a, b record.NormalVolume) int { return bytes.Compare(a.Volume[:], b.Volume[:]) })
	l := promise.Lineage{Cluster: pred.Cluster, Generation: pred.RecoveryGeneration, Volume: pw.v2}
	for n := range nodeCount {
		if st, err := pw.Stores[n].Startup(pw.Ctx, l, nil, pw.reader); err != nil || st != promise.StartupReady {
			pw.t.Fatalf("startup V2 at %s: %v %v", n, st, err)
		}
	}
}

func (pw *placementWorld) id(n Node) record.UUID { return pw.machines[n].id }

func (pw *placementWorld) problem(format string, args ...any) {
	pw.problems = append(pw.problems, fmt.Sprintf(format, args...))
}

// activated is the authority coordination's activation names, else the
// initial one.
func (pw *placementWorld) activated() (record.NormalAuthority, record.Hash) {
	act, err := pw.ctl.GetActivation(pw.Ctx, pw.volume)
	if err != nil {
		return pw.auths[pw.initial], pw.initial
	}
	for h, a := range pw.auths {
		if hexHash(h) == act.Activation.Authority {
			return a, h
		}
	}
	pw.t.Fatalf("activation names an authority nobody holds: %s", act.Activation.Authority)
	return record.NormalAuthority{}, record.Hash{}
}

func (pw *placementWorld) up(n Node) bool { return !pw.machines[n].down && !pw.cut[n] }

func (pw *placementWorld) view(context.Context) (placement.View, error) {
	a, _ := pw.activated()
	snap, err := pw.reader.c.GetPolicy(pw.Ctx)
	if err != nil {
		return placement.View{}, err
	}
	v := placement.View{Authority: a, RegistryRevision: snap.Policy.Registry.Revision}
	// A harness value, as the cuts of simLocal.Quiesce are: every member counts
	// as written under the activated authority. The rule itself is tested in
	// internal/recovery/placement.
	for _, m := range a.Volumes {
		v.Published = append(v.Published, m.Volume)
	}
	for _, n := range snap.Policy.Registry.Nodes {
		if n.Admission == cluster.Admitted {
			v.Admitted = append(v.Admitted, n.ID)
		}
	}
	for n := range nodeCount {
		if pw.up(n) {
			v.Alive = append(v.Alive, pw.Launch(n))
		}
	}
	owner, owned, err := pw.store.Owner(pw.Ctx, a.Volumes[0].Volume)
	if err != nil {
		return v, err
	}
	for id, log := range pw.logs {
		v.Superseded = append(v.Superseded, placement.Superseded(log)...)
		if placement.Ended(log) {
			v.Ended = append(v.Ended, id)
		}
		if owned && owner == id {
			v.Live = append(v.Live, placement.Live{Attempt: id, Trigger: log.Header().Trigger, Quiesced: placement.PastQuiesce(log)})
		}
	}
	return v, nil
}

func (pw *placementWorld) authority(_ context.Context, h record.Hash) (record.NormalAuthority, error) {
	a, ok := pw.auths[h]
	if !ok {
		return a, errors.New("simtest: unknown authority")
	}
	return a, nil
}

func (pw *placementWorld) controllerLaunch() record.Launch {
	return record.Launch{Node: pw.id(NodeA), Incarnation: pw.uuid(fmt.Sprintf("placement-controller/%d", pw.launches))}
}

func (pw *placementWorld) config(p placement.Plan) placement.Config {
	return placement.Config{Plan: p, Controller: pw.controllerLaunch(), PolicyRevision: pw.policyRevision, Coord: pw.ctl,
		Nodes: placementNodes{pw}, View: pw.view, Authority: pw.authority, Reserve: 1 << 20}
}

func (pw *placementWorld) plan(label string, profile uint8) placement.Plan {
	a, h := pw.activated()
	v, _ := pw.view(pw.Ctx)
	return placement.Plan{Attempt: pw.uuid("attempt/" + label), Profile: profile, Closure: a.Closure, Authority: h, RegistryRevision: v.RegistryRevision}
}

func (pw *placementWorld) move(label string, volume record.UUID, leaving, target Node) placement.Plan {
	p := pw.plan(label, record.PlacementMove)
	p.Volume, p.Leaving, p.Target = volume, pw.id(leaving), pw.id(target)
	return p
}

func (pw *placementWorld) admit(label string, target Node) placement.Plan {
	p := pw.plan(label, record.PlacementAdmit)
	p.Target = pw.id(target)
	return p
}

func (pw *placementWorld) reinstall(label string, stuck record.UUID) placement.Plan {
	p := pw.plan(label, record.PlacementReinstall)
	p.Supersedes = []record.UUID{stuck}
	return p
}

// begin checks the plan and creates the attempt; a refusal writes nothing.
func (pw *placementWorld) begin(p placement.Plan) (*transition.Controller, error) {
	cfg := pw.config(p)
	log, err := placement.Begin(pw.Ctx, pw.store, cfg)
	if err != nil {
		return nil, err
	}
	return pw.controller(cfg, log), nil
}

func (pw *placementWorld) mustBegin(p placement.Plan) *transition.Controller {
	pw.t.Helper()
	c, err := pw.begin(p)
	if err != nil {
		pw.t.Fatalf("begin: %v", err)
	}
	return c
}

func (pw *placementWorld) controller(cfg placement.Config, log *transition.Log) *transition.Controller {
	pw.logs[cfg.Plan.Attempt] = log
	cfg.Log = log
	a, err := placement.New(cfg)
	if err != nil {
		pw.t.Fatal(err)
	}
	tc := a.Controller(log, skipClock{&TransitionWorld{FenceWorld: pw.FenceWorld}}, transition.Backoff{Initial: 1, Max: 1, Retries: 2})
	tc.Failpoint = func(point string) error {
		pw.oracle(point)
		if pw.hook != nil {
			pw.hook(point)
		}
		if point == pw.crashAt {
			pw.crashAt = ""
			return errPlacementCrash
		}
		return nil
	}
	c, err := transition.New(tc)
	if err != nil {
		pw.t.Fatal(err)
	}
	return c
}

// restart crashes the controller's control root and reloads the attempt
// under a new controller launch.
func (pw *placementWorld) restart(p placement.Plan) *transition.Controller {
	pw.t.Helper()
	pw.ctlRoot.Crash()
	pw.launches++
	var err error
	if pw.store, err = transition.NewStore(pw.ctlRoot, pw.Authority.Cluster); err != nil {
		pw.t.Fatal(err)
	}
	cfg := pw.config(p)
	log, err := pw.store.Load(pw.Ctx, p.Attempt, cfg.Controller)
	if err != nil {
		pw.t.Fatalf("reload: %v", err)
	}
	return pw.controller(cfg, log)
}

// drive runs the attempt, restarting the controller after every injected
// crash.
func (pw *placementWorld) drive(p placement.Plan, c *transition.Controller) (*transition.Controller, transition.Status, error) {
	for range 8 {
		s, err := c.Run(pw.Ctx)
		pw.oracle("run")
		if !errors.Is(err, errPlacementCrash) {
			return c, s, err
		}
		c = pw.restart(p)
	}
	pw.t.Fatal("no end after 8 runs")
	return nil, transition.Status{}, nil
}

func (pw *placementWorld) serve(p placement.Plan, c *transition.Controller) *transition.Controller {
	pw.t.Helper()
	c, s, err := pw.drive(p, c)
	if err != nil || s.State != "SERVING" {
		pw.t.Fatalf("run: %+v %+v %v", s, s.Transition, err)
	}
	return c
}

// oracle is the per-step check of the common oracle: one activated
// authority per epoch, one reserving attempt for the whole closure, the
// activated pair in R of every member, and no serving view without this
// closure's activation.
func (pw *placementWorld) oracle(at string) {
	a, h := pw.activated()
	if err := placement.CheckPair(a, a.Sequencer.Node, a.OwnerPartner.Node); err != nil {
		pw.problem("%s: activated pair outside R: %v", at, err)
	}
	var reserving []record.UUID
	for _, v := range a.Volumes {
		key := fmt.Sprintf("%s/%d", v.Volume, v.Epoch)
		if prev, ok := pw.epochs[key]; ok && prev != hexHash(h) {
			pw.problem("%s: two activated authorities at %s", at, key)
		}
		pw.epochs[key] = hexHash(h)
		if res, err := pw.ctl.GetReservation(pw.Ctx, v.Volume); err == nil {
			reserving = append(reserving, res.Reservation.Attempt)
		}
		if act, err := pw.ctl.GetActivation(pw.Ctx, v.Volume); err == nil && act.Activation.Authority != hexHash(h) {
			pw.problem("%s: members activated under two authorities", at)
		}
	}
	if len(slices.Compact(reserving)) > 1 {
		pw.problem("%s: closure reserved by %d attempts", at, len(slices.Compact(reserving)))
	}
	if h == pw.initial && pw.serving != nil {
		pw.problem("%s: successor serves without an activation", at)
	}
	if d := pw.id(NodeD); slices.Contains(placement.RecoverySources(a, pw.volume), d) && !pw.locals[NodeD].replica {
		pw.problem("%s: D is a recovery source without an installed move", at)
	}
}

func (pw *placementWorld) clean() {
	pw.t.Helper()
	pw.oracle("end")
	if len(pw.problems) != 0 {
		pw.t.Fatalf("oracle: %v", pw.problems)
	}
	linearizable(pw.t, pw.World)
}

// write is one remote write from n. While A's gate is closed no grant is
// issued: the call is held (not submitted). Before V1 the world serves it;
// after V1 the successor does (harness glue), which requires the activation
// and A's installed authorizer to permit n as an origin.
func (pw *placementWorld) write(n Node) bool {
	pw.writes++
	label := fmt.Sprintf("%c%c-%d", 'a'+byte(pw.writes%26), 'A'+byte(n), pw.writes)
	in := Intent{Kind: "write", Name: "f", Offset: 1, Data: []byte(label[:2])}
	if pw.gate.Closed() {
		pw.held++
		return false
	}
	if pw.serving == nil {
		c := pw.Submit(n, label, in)
		pw.Run()
		return pw.History.Reply(c) != nil
	}
	a, h := pw.activated()
	auth := pw.locals[NodeA].auth
	if auth == nil || !slices.Contains(pw.locals[NodeA].installed, h) || auth.Permitted(pw.Launch(n))&authz.Origin == 0 || !slices.Contains(a.Admitted, pw.id(n)) {
		return false
	}
	c := pw.History.invoke(label, pw.uuid("op/"+label), n, in)
	applyWrite(pw.serving, pw.File(), in)
	pw.serving.Cut = append(pw.serving.Cut, identity(c.ID))
	tc := &pw.History.Trace.Calls[c.index]
	tc.Reply = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tc.Origin, Object: pw.File(), Offset: in.Offset, Count: int64(len(in.Data))}
	tc.Returned = pw.History.next()
	return true
}

// read is an owner read at A: A keeps serving reads while quiesced.
func (pw *placementWorld) read(id string) sim.ConcurrentView {
	if pw.serving != nil {
		return pw.record(NodeA, id, cloneView(*pw.serving))
	}
	return pw.History.Read(id)
}

// crashNode crashes n with its participant disk; D also loses its staging
// receiver's unsynced bytes, A its volatile gate.
func (pw *placementWorld) crashNode(n Node) {
	pw.Crash(n)
	pw.locals[n].disk.Crash()
	pw.locals[n].auth = nil
	if n == NodeD {
		pw.catch.crash()
	}
	if n == NodeA {
		pw.gate = placement.Gate{}
	}
}

// restartNode restarts n as a new incarnation.
func (pw *placementWorld) restartNode(n Node) {
	pw.Restart(n)
	pw.openStore(n, pw.roots[n], pw.reader)
}

// placementNodes routes participant requests to live nodes.
type placementNodes struct{ pw *placementWorld }

func (x placementNodes) Send(ctx context.Context, k transition.Key, to record.Launch, r placement.Request) (placement.Answer, error) {
	n, ok := x.pw.node(to)
	if !ok || !x.pw.up(n) {
		return placement.Answer{}, placement.ErrUnreachable
	}
	return (&placement.Participant{Local: x.pw.locals[n]}).Handle(ctx, k, to, r)
}

func (x placementNodes) Answer(ctx context.Context, k transition.Key, node record.UUID) (placement.Answer, bool, error) {
	for n := range nodeCount {
		if x.pw.id(n) == node {
			return x.pw.locals[n].Load(ctx, k)
		}
	}
	return placement.Answer{}, false, nil
}

// simLocal is one node's participant side.
type simLocal struct {
	pw        *placementWorld
	n         Node
	disk      *vfs.Simulator
	auth      *authz.Authorizer
	installed []record.Hash
	// replica: the node installed an authority that names it in R(V).
	replica bool
	effects map[transition.Key]int
}

func (l *simLocal) Launch() record.Launch { return l.pw.Launch(l.n) }

func answerName(k transition.Key) string {
	return fmt.Sprintf("answer-%s-%d-%s", k.Attempt, k.Code, k.Instance)
}

// readAnswer decodes one answer file. A missing or torn file (crash inside
// the write) is no answer.
func (l *simLocal) readAnswer(ctx context.Context, name string) (placement.Answer, bool, error) {
	var a placement.Answer
	info, err := l.disk.Stat(ctx, name)
	if errors.Is(err, fs.ErrNotExist) {
		return a, false, nil
	}
	if err != nil {
		return a, false, err
	}
	f, err := l.disk.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return a, false, err
	}
	b := make([]byte, info.Size)
	_, rerr := f.ReadAt(ctx, b, 0)
	if err := f.Close(); err != nil {
		return a, false, err
	}
	if rerr != nil || gob.NewDecoder(bytes.NewReader(b)).Decode(&a) != nil {
		return placement.Answer{}, false, nil
	}
	return a, true, nil
}

func (l *simLocal) Load(ctx context.Context, k transition.Key) (placement.Answer, bool, error) {
	return l.readAnswer(ctx, answerName(k))
}

func (l *simLocal) Store(ctx context.Context, k transition.Key, a placement.Answer) error {
	if l.effects == nil {
		l.effects = map[transition.Key]int{}
	}
	l.effects[k]++
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(a); err != nil {
		return err
	}
	f, err := l.disk.Open(ctx, answerName(k), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteAt(ctx, b.Bytes(), 0)
	return errors.Join(werr, f.Sync(ctx), f.Close(), l.disk.SyncDir(ctx, "."))
}

// frames counts the node's durable framed answers: the placement journal's
// length.
func (l *simLocal) frames(ctx context.Context) (uint64, error) {
	d, err := l.disk.OpenDir(ctx, ".")
	if err != nil {
		return 0, err
	}
	var names []vfs.Entry
	for {
		entries, err := d.ReadDir(ctx, 64)
		names = append(names, entries...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, errors.Join(err, d.Close())
		}
	}
	if err := d.Close(); err != nil {
		return 0, err
	}
	var n uint64
	for _, name := range names {
		a, ok, err := l.readAnswer(ctx, name.Name)
		if err != nil {
			return 0, err
		}
		if ok && len(a.Frame) != 0 {
			n++
		}
	}
	return n, nil
}

// Append encodes one record at the next position of the node's placement
// journal. The frame becomes durable with the answer that carries it.
func (l *simLocal) Append(ctx context.Context, op record.UUID, payload any) ([]byte, error) {
	n, err := l.frames(ctx)
	if err != nil {
		return nil, err
	}
	s := l.pw.Stream(l.n)
	s.Journal = l.pw.uuid("journal/placement/" + l.n.String())
	return record.EncodeNormal(record.NormalRecord{Stream: s, Sequence: n + 1, Operation: op, Creator: l.Launch(), Payload: payload})
}

func (l *simLocal) Promise(ctx context.Context, pred record.NormalAuthority, p record.TransitionPromise) error {
	res, err := l.pw.Stores[l.n].Promise(ctx, pred, p, l.pw.reader)
	if err != nil {
		return err
	}
	switch res.Outcome {
	case promise.Accepted, promise.Duplicate:
		return nil
	case promise.Superseded:
		return placement.ErrSuperseded
	}
	return fmt.Errorf("simtest: promise at %s: outcome %v", l.n, res.Outcome)
}

// Quiesce closes A's gate, lets every issued slot publish and returns the
// selected cut per member. The cut of a member without simulated slots (V2)
// and the authority hash of a cut under an object-only predecessor are
// harness values.
func (l *simLocal) Quiesce(_ context.Context, q placement.Quiesce) (placement.Quiesced, error) {
	pw := l.pw
	if err := pw.gate.Quiesce(q.Attempt, q.Epoch); err != nil {
		return placement.Quiesced{}, err
	}
	pw.Run()
	sel := pw.A.Store.Frontiers().Selected
	if sel == nil {
		return placement.Quiesced{}, errors.New("simtest: nothing selected")
	}
	out := placement.Quiesced{IssuedThrough: sel.Slot.Serial}
	for _, v := range pw.auths[q.Predecessor].Volumes {
		c := *sel
		c.Slot.Authority = q.Predecessor
		if v.Volume != pw.volume {
			c.Certificate.Stream.Volume = v.Volume
		}
		out.Boundary = append(out.Boundary, record.NormalCut{Volume: v.Volume, Selected: c})
	}
	return out, nil
}

func (l *simLocal) CloseOrigin(context.Context, placement.OriginClose) (record.NormalRef, []record.NormalCut, bool, error) {
	return record.NormalRef{}, nil, false, errors.New("simtest: no unpublished head slot in this harness")
}

func (l *simLocal) Catchup(ctx context.Context, c placement.Catchup) (placement.Receipt, bool, error) {
	return l.pw.catch.catchup(ctx, c)
}

func (l *simLocal) Readiness(ctx context.Context, r placement.ReadinessRequest) (record.PlacementReadiness, bool, error) {
	return l.pw.catch.readiness(ctx, r)
}

// authorizer is the node's floor-armed authorizer for its current launch.
func (l *simLocal) authorizer() (*authz.Authorizer, error) {
	if l.auth != nil {
		return l.auth, nil
	}
	a, err := authz.New(l.Launch())
	if err != nil {
		return nil, err
	}
	if err := a.SetPromiseFloor(l.pw.Stores[l.n]); err != nil {
		return nil, err
	}
	l.auth = a
	return a, nil
}

func (l *simLocal) Install(in placement.Install) (record.Hash, error) {
	if _, err := placement.VerifyInstall(in); err != nil {
		return record.Hash{}, err
	}
	a, err := l.authorizer()
	if err != nil {
		return record.Hash{}, err
	}
	d, err := transition.InstallLocal(transition.Roles{Local: l.Launch(), Authz: a}, in.Installation)
	if err != nil {
		return d, err
	}
	h := l.pw.hashOf(in.Installation.Authority)
	l.installed = append(l.installed, h)
	l.replica = l.replica || slices.Contains(placement.RecoverySources(in.Installation.Authority, l.pw.volume), l.pw.id(l.n))
	l.pw.auths[h] = in.Installation.Authority
	return d, nil
}

func (l *simLocal) Reverify(_ context.Context, successor record.Hash) error {
	if !slices.Contains(l.installed, successor) {
		return fmt.Errorf("simtest: %s did not install the successor", l.n)
	}
	return nil
}

// Serve is V1. At A it reopens grants: the successor's view starts at the
// boundary, and only under this attempt's activation.
func (l *simLocal) Serve(ctx context.Context, attempt record.UUID, _ record.NormalRef) error {
	pw := l.pw
	if act, err := pw.ctl.GetActivation(ctx, pw.volume); err != nil || act.Activation.Attempt != attempt {
		pw.problem("V1 at %s without this attempt's activation: %v", l.n, err)
	}
	if l.n != NodeA {
		return nil
	}
	if err := pw.gate.Open(attempt); err != nil {
		return err
	}
	if pw.serving == nil {
		v := cloneView(pw.A.view(pw.History.names))
		pw.serving = &v
	}
	return nil
}

// crashPath models a crash-path or PARTNER attempt (RC13 runs the real
// ones) as far as the placement rules see it: a real closure reservation
// that supersedes whatever reserves, a higher promise at the reachable
// replicas, and an activation of pair from the old R with S and R unchanged.
// It returns the attempt and its reserved epoch.
func (pw *placementWorld) crashPath(label string, trigger coord.Trigger, pair [2]Node, promisers ...Node) (record.UUID, uint64) {
	pw.t.Helper()
	pred, ph := pw.activated()
	if err := placement.CheckPair(pred, pw.id(pair[0]), pw.id(pair[1])); err != nil {
		pw.t.Fatalf("%s pair: %v", label, err)
	}
	rec := pw.reserveOver(label, trigger, pair[0])
	var reserved []placement.Reserved
	for _, m := range rec.Attempt.Reserved {
		reserved = append(reserved, placement.Reserved{Volume: m.Volume, Epoch: m.History.Epoch, Configuration: m.History.Configuration})
	}
	succ, err := placement.Successor(pred, placement.Plan{Profile: record.PlacementReinstall}, reserved)
	if err != nil {
		pw.t.Fatal(err)
	}
	succ.Sequencer, succ.OwnerPartner = pw.Launch(pair[0]), pw.Launch(pair[1])
	h := rec.Attempt.Reserved[0].History
	pr := pw.promise(ph, h.Epoch, h.CoordinatorTerm)
	pr.Transition = rec.Attempt.Attempt
	for _, n := range promisers {
		if res, err := pw.Stores[n].Promise(pw.Ctx, pred, pr, pw.reader); err != nil || res.Outcome != promise.Accepted {
			pw.t.Fatalf("%s promise at %s: %v %v", label, n, res.Outcome, err)
		}
	}
	pw.activateOver(label, rec.Attempt.Attempt, pred, succ)
	pw.oracle(label)
	return rec.Attempt.Attempt, h.Epoch
}

// reserveOver reserves the activated closure for a new attempt, superseding
// every attempt that reserves a member.
func (pw *placementWorld) reserveOver(label string, trigger coord.Trigger, controller Node) coord.AttemptRecord {
	pw.t.Helper()
	pred, ph := pw.activated()
	req := coord.ReserveRequest{Attempt: pw.uuid("attempt/" + label), Controller: coord.Launch{Node: pw.id(controller), Incarnation: pw.uuid("controller/" + label)},
		Trigger: trigger, Predecessors: []string{hexHash(ph)}, PolicyRevision: pw.policyRevision}
	for _, v := range pred.Volumes {
		g, err := pw.ctl.GetGrant(pw.Ctx, v.Volume)
		if err != nil && !errors.Is(err, coord.ErrNotFound) {
			pw.t.Fatal(err)
		}
		req.Members = append(req.Members, coord.MemberRevision{Volume: v.Volume, Revision: g.Revision})
		if res, err := pw.ctl.GetReservation(pw.Ctx, v.Volume); err == nil && !slices.Contains(req.Supersedes, res.Reservation.Attempt) {
			req.Supersedes = append(req.Supersedes, res.Reservation.Attempt)
		}
	}
	rec, err := pw.ctl.Reserve(pw.Ctx, req)
	if err != nil {
		pw.t.Fatalf("%s reserve: %v", label, err)
	}
	return rec
}

// activateOver activates succ for attempt over pred's members.
func (pw *placementWorld) activateOver(label string, attempt record.UUID, pred, succ record.NormalAuthority) {
	pw.t.Helper()
	sh := pw.hashOf(succ)
	pw.auths[sh] = succ
	act := coord.ActivateRequest{Attempt: attempt, Authority: hexHash(sh), Manifest: hexHash(sh),
		Sequencer: coord.Launch{Node: succ.Sequencer.Node, Incarnation: succ.Sequencer.Incarnation},
		Partner:   coord.Launch{Node: succ.OwnerPartner.Node, Incarnation: succ.OwnerPartner.Incarnation}}
	for _, v := range pred.Volumes {
		cur, err := pw.ctl.GetActivation(pw.Ctx, v.Volume)
		if err != nil && !errors.Is(err, coord.ErrNotFound) {
			pw.t.Fatal(err)
		}
		act.Activations = append(act.Activations, coord.MemberRevision{Volume: v.Volume, Revision: cur.Revision})
	}
	if _, err := pw.ctl.Activate(pw.Ctx, act); err != nil {
		pw.t.Fatalf("%s activate: %v", label, err)
	}
}
