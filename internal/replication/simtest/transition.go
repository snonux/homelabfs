package simtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// RC13 harness: the R10 transition driver (Takeover.md "Transition step list
// (R10)" and its failpoints; Simulation.md "Transition crash scenario R10
// (RC13)"). One R09 world runs a workload with interleaved origins whose last
// slot is left in one of the six seeded boundary classes of the
// AllOriginRecovery* graphs, then A crashes (RAM lost, disks intact). The
// real RC09 controller (transition.Controller on a crashable control root)
// runs one SEQUENCER or COLD attempt to the successor A' = B, B' = C. Real
// parts besides the controller: the RC10 closure reservation and activation
// on the coord memory backend (D2, I4), RC11 selection.Select over the exact
// frames on A's surveyed ledger and the origins' disks (L2), and every
// participant's answer persisted on its own crashable vfs.Simulator disk.
//
// Glue the harness supplies, because the pieces are not wired yet (W1):
//
//   - participants are in-process: a per-participant step persists one
//     answer per idempotency key (attempt, code, instance) and acknowledges
//     it; a resend is answered from the persisted answer, never re-applied.
//     Evidence digests are derived from that answer, not from real frames,
//     acknowledgements or attestations (Verify re-reads the answer);
//   - closing an origin's rights (C2) stops all bus traffic to it; A's
//     domains are closed by a simulated broker stop of the already crashed A
//     (C3), and its attestation is the S3 evidence;
//   - the survey reads A's durable ledger frames (its intact disk) and each
//     origin's durable frames directly; the sealed close reports are built
//     from them (COMPLETE with every choice, IssuedThrough = its last grant);
//   - the successor serves the selected cut applied to the baseline by the
//     harness (the write-only workload), once B's V1 answer is persisted;
//   - the promise, gate, authz and materialized bytes of RC07, RC08 and RC12
//     are not exercised here; their own tests cover them.
//
// PARTNER (SN04, RC02b of Takeover.md): the same workload, but B crashes
// (RAM lost, disk intact) while A stays continuous, and the controller runs
// the 23 RC02b steps to the successor A' = A, B' = C. Its glue: C2 at A
// revokes the old B launch (all traffic from B is held); I6 marks A
// quiesced; I7 runs at W, the origin of an unpublished head slot, through
// the second route (W's sealed report from its durable frames, which the
// survey's selection then resolves), and with no unpublished head it has no
// instance and completes from A's I6 answer; I8 marks the promise persisted
// at A and C; I9 seals A's report over its durable ledger; I10 marks both
// recoveries written. V1 at A opens serving only after every one of those
// effects (the RC02b serving gate as an ordering check), and the successor is
// read at A. L2 has no owner-origin head to resolve (every slot is a W slot).

// SeedClasses are the six seeded boundary classes, in the order of the
// AllOriginRecovery* graphs' seeds (recovery.Class names).
var SeedClasses = []string{"staged", "decline", "pending", "result", "published", "replied"}

// TransitionBackoff is the controller's backoff in every run.
var TransitionBackoff = transition.Backoff{Initial: time.Second, Max: 4 * time.Second, Retries: 8}

// Transition errors.
var (
	errControllerCrash  = errors.New("simtest: controller crashed at a failpoint")
	errParticipantCrash = errors.New("simtest: participant crashed before acknowledging")
)

// TransitionWorld is one fence-armed R09 world with the R10 driver.
type TransitionWorld struct {
	*FenceWorld
	Class    string
	Trigger  transition.Trigger
	Last     *Call
	Calls    []*Call
	Attempt  record.UUID
	ctlRoot  *vfs.Simulator
	log      *transition.Log
	store    *transition.Store
	Ctrl     *transition.Controller
	launches int
	parts    map[Node]*participant
	closed   map[Node]bool
	// LastOrigin is the origin W of the last (head) slot.
	LastOrigin Node
	// PARTNER effects (RC02b), set by the participants' first persist.
	revoked, quiesced, sealed bool
	promised, recovered       map[Node]bool

	// CrashAt is the next controller failpoint to crash at; CrashPart is
	// the next participant failpoint ("<ID>.participant-after-persist/<n>").
	CrashAt, CrashPart string
	// TearAt is a controller failpoint at which the controller crashes
	// inside its next record write: the file and its directory entry are
	// synced, the body is torn.
	TearAt string
	// RePersist is the assume-rollback bug: participants ignore their
	// persisted answers and apply a resent request again. BlindActivate is
	// the no-query bug: one resent I4 calls Activate again without reading
	// activations/<volume> first (the knob clears after that call).
	RePersist, BlindActivate bool

	Restarts, Waits int
	Reserves        int
	// Activates counts Activate calls (attempts); Activated counts the
	// ones coordination committed.
	Activates, Activated int
	Stops, Servings      int
	ParticipantCrashes   int
	Problems             []string
	clockNow             time.Time
	serving              bool
}

// NewTransition seeds the workload for class, crashes A and prepares the
// controller's attempt (not yet created). Interleaving rotates with the seed.
func NewTransition(w *World, class string, trigger transition.Trigger) *TransitionWorld {
	tw := &TransitionWorld{FenceWorld: NewFence(w), Class: class, Trigger: trigger, Attempt: w.uuid("attempt/rc13"),
		parts: map[Node]*participant{}, closed: map[Node]bool{}, promised: map[Node]bool{}, recovered: map[Node]bool{},
		clockNow: time.Unix(1_700_000_000, 0)}
	tw.seedWorkload()
	tw.History.Read("before-crash")
	if trigger == transition.TriggerPartner {
		w.Crash(NodeB) // the partner is lost; A stays continuous
	} else {
		w.Crash(NodeA)
	}
	tw.ctlRoot = tw.disk("controller-root")
	for n := range nodeCount {
		tw.parts[n] = &participant{tw: tw, node: n, disk: tw.disk("answers/" + n.String()), persists: map[string]int{}}
	}
	return tw
}

// originsFor rotates the three origins with the seed: the interleaving of
// the prefix and the origin of the last slot change per seed.
func (tw *TransitionWorld) originsFor() [3]Node {
	o := [3]Node{NodeC, NodeD, NodeE}
	k := int(tw.Seed % 3)
	return [3]Node{o[k], o[(k+1)%3], o[(k+2)%3]}
}

// seedWorkload runs a replied, a published-reply-lost and a replied slot
// from three different origins, then the last slot left in tw.Class.
func (tw *TransitionWorld) seedWorkload() {
	o := tw.originsFor()
	tw.slot("w1", o[0], 0, nil, nil, false)
	tw.slot("w2", o[1], 2, []string{"published"}, nil, false)
	tw.slot("w3", o[2], 4, nil, nil, false)
	last := o[tw.Seed%2]
	tw.LastOrigin = last
	var toO, fromO []string
	cancel := false
	switch tw.Class {
	case "staged":
		toO = []string{"PREPARED_ACCEPT"}
	case "decline":
		toO, cancel = []string{"PREPARED_ACCEPT", "selected"}, true
	case "pending":
		toO = []string{"COMMIT_ACCEPT", "selected"}
	case "result":
		fromO = []string{"result"}
	case "published":
		toO = []string{"published"}
	case "b1": // R02 b1: O's durable COMMIT never reaches M = A
		fromO = []string{"choice"}
	case "replied":
	default:
		tw.fatal("simtest: unknown class %q", tw.Class)
	}
	tw.Last = tw.slot("last", last, 6, toO, fromO, cancel)
	tw.requireSeeded()
}

// slot submits one 2-byte write and runs the bus with the given messages to
// (toO) and from (fromO) its origin held; held messages stay held.
func (tw *TransitionWorld) slot(attempt string, n Node, offset int64, toO, fromO []string, cancel bool) *Call {
	for _, l := range toO {
		tw.Bus.Fault(holding(func(m *Message) bool { return m.Label == l && m.To == n }))
	}
	for _, l := range fromO {
		tw.Bus.Fault(holding(func(m *Message) bool { return m.Label == l && m.From == n }))
	}
	data := fmt.Appendf(nil, "%c%d", 'P'+rune(len(tw.Calls)), len(tw.Calls))
	c := tw.Submit(n, attempt, Intent{Kind: "write", Name: "f", Offset: offset, Data: data})
	tw.Run()
	if cancel {
		tw.History.Abort(c)
		if _, err := tw.O[n].Origin.Cancel(tw.Ctx, c.ID); err != nil {
			tw.fatal("cancel: %v", err)
		}
		tw.Run()
	}
	tw.Bus.ClearFaults()
	tw.Calls = append(tw.Calls, c)
	return c
}

// holding parks every message matching match.
func holding(match func(*Message) bool) Fault {
	return func(m *Message) Action {
		if match(m) {
			return Hold
		}
		return Deliver
	}
}

// requireSeeded checks that the last slot reached exactly its class before
// the crash: the origin's state and whether A published it.
func (tw *TransitionWorld) requireSeeded() {
	st := tw.Status(tw.Last).State
	published := slices.ContainsFunc(tw.A.Published, func(p PublishedSlot) bool { return p.Operation == tw.Last.ID })
	want := map[string]origin.State{"staged": origin.Staged, "decline": origin.Declined, "pending": origin.Committed,
		"result": origin.Resulted, "published": origin.Resulted, "replied": origin.Replied, "b1": origin.Committed}[tw.Class]
	wantPublished := tw.Class == "published" || tw.Class == "replied"
	if st != want || published != wantPublished || len(tw.A.Errors) != 0 {
		tw.fatal("simtest: class %s seeded as state %v published %v (errors %v)", tw.Class, st, published, tw.A.Errors)
	}
}

// header is the attempt header of the closure: one member volume, the
// installed authority as its only predecessor.
func (tw *TransitionWorld) header() transition.AttemptHeader {
	return transition.AttemptHeader{Trigger: tw.Trigger, Members: []record.UUID{tw.volume}, Predecessors: []record.Hash{tw.hash}}
}

// controllerLaunch is the controller's current launch on the successor A's
// node; every restart is a new incarnation.
func (tw *TransitionWorld) controllerLaunch() record.Launch {
	return record.Launch{Node: tw.machines[tw.reader()].id, Incarnation: tw.uuid(fmt.Sprintf("controller/%d", tw.launches))}
}

// partner reports a PARTNER attempt.
func (tw *TransitionWorld) partner() bool { return tw.Trigger == transition.TriggerPartner }

// successorPair is (A', B'): (B, C) after A's loss, (A, C) after B's loss.
func (tw *TransitionWorld) successorPair() (Node, Node) {
	if tw.partner() {
		return NodeA, NodeC
	}
	return NodeB, NodeC
}

// reader is the node that serves the successor and where reads are taken.
func (tw *TransitionWorld) reader() Node {
	a, _ := tw.successorPair()
	return a
}

// HeadUnpublished reports whether the head slot is a W slot A has not
// published: then PARTNER's I7 runs at its origin.
func (tw *TransitionWorld) HeadUnpublished() bool {
	return !slices.ContainsFunc(tw.A.Published, func(p PublishedSlot) bool { return p.Operation == tw.Last.ID })
}

// WantStops is the number of broker stops of the trigger: one for the
// crashed A (C3), none for PARTNER, which stops no guest.
func (tw *TransitionWorld) WantStops() int {
	if tw.partner() {
		return 0
	}
	return 1
}

func (tw *TransitionWorld) config(log *transition.Log) transition.Config {
	d := transitionDriver{tw}
	tw.log = log
	return transition.Config{Log: log, Discoverer: d, Closer: d, Surveyor: d, Selector: d, Materializer: d, Installer: d,
		Clock: skipClock{tw}, Backoff: TransitionBackoff,
		Failpoint: func(p string) error {
			switch p {
			case tw.CrashAt:
				tw.CrashAt = ""
				return errControllerCrash
			case tw.TearAt:
				tw.TearAt = ""
				tw.tear()
				return errControllerCrash
			}
			return nil
		}}
}

// Begin creates the attempt on the controller's control root.
func (tw *TransitionWorld) Begin() {
	var err error
	if tw.store, err = transition.NewStore(tw.ctlRoot, tw.Authority.Cluster); err != nil {
		tw.fatal("store: %v", err)
	}
	log, err := tw.store.Create(tw.Ctx, tw.Attempt, tw.controllerLaunch(), tw.header())
	if err != nil {
		tw.fatal("create attempt: %v", err)
	}
	if tw.Ctrl, err = transition.New(tw.config(log)); err != nil {
		tw.fatal("controller: %v", err)
	}
}

// tear writes the next record file of the attempts log with a torn body
// and syncs it and its directory entry, as a crash inside the write would
// leave it (Takeover.md, "RC09 implementation decisions", torn tail).
func (tw *TransitionWorld) tear() {
	dir := "transition-v1/" + tw.Authority.Cluster.String() + "/attempts/" + tw.Attempt.String()
	name := fmt.Sprintf("%s/r%020d.hfsntrx", dir, len(tw.log.Records())+1)
	f, err := tw.ctlRoot.Open(tw.Ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		tw.fatal("tear: %v", err)
	}
	if _, err := f.WriteAt(tw.Ctx, []byte("HFSNTRX\x00torn"), 0); err != nil {
		tw.fatal("tear: %v", err)
	}
	if err := errors.Join(f.Sync(tw.Ctx), f.Close(), tw.ctlRoot.SyncDir(tw.Ctx, dir)); err != nil {
		tw.fatal("tear: %v", err)
	}
}

// restart crashes the controller's process and control root (unsynced bytes
// lost) and loads the attempt under a new controller launch. A log that does
// not load fails closed: the error is returned and nothing runs.
func (tw *TransitionWorld) restart() error {
	tw.ctlRoot.Crash()
	tw.Restarts++
	tw.launches++
	tw.gatedRead(fmt.Sprintf("restart-%d", tw.Restarts))
	var err error
	if tw.store, err = transition.NewStore(tw.ctlRoot, tw.Authority.Cluster); err != nil {
		return err
	}
	log, err := tw.store.Load(tw.Ctx, tw.Attempt, tw.controllerLaunch())
	if err != nil {
		tw.Ctrl = nil
		return err
	}
	tw.Ctrl, err = transition.New(tw.config(log))
	return err
}

// Drive runs the attempt, restarting the controller after each injected
// crash, for at most maxRuns runs. A participant crash is not a controller
// restart: the controller resends the identical request.
func (tw *TransitionWorld) Drive(maxRuns int) (transition.Status, error) {
	for range maxRuns {
		s, err := tw.Ctrl.Run(tw.Ctx)
		if !errors.Is(err, errControllerCrash) {
			return s, err
		}
		if err := tw.restart(); err != nil {
			return transition.Status{State: "BLOCKED", WaitReason: "controller-log"}, err
		}
	}
	return tw.Ctrl.Status(), fmt.Errorf("simtest: no end after %d runs", maxRuns)
}

// gatedRead records an explicitly unavailable client read at B while no
// successor serves.
func (tw *TransitionWorld) gatedRead(id string) {
	if !tw.serving {
		tw.unavailable(tw.reader(), id, "RECOVERING")
	}
}

// SuccessorRead records a read at B: the successor's view once it serves,
// otherwise an unavailable read.
func (tw *TransitionWorld) SuccessorRead(id string) (sim.ConcurrentView, bool) {
	if !tw.serving {
		tw.gatedRead(id)
		return sim.ConcurrentView{}, false
	}
	return tw.record(tw.reader(), id, tw.successorView()), true
}

func (tw *TransitionWorld) problem(format string, args ...any) {
	tw.Problems = append(tw.Problems, fmt.Sprintf(format, args...))
}

// skipClock is the controller's backoff clock: virtual time jumps to every
// timer at once, and each wait is counted for the restart bound.
type skipClock struct{ tw *TransitionWorld }

type firedTimer struct{ c chan time.Time }

func (t firedTimer) C() <-chan time.Time { return t.c }
func (firedTimer) Stop() bool            { return false }

func (c skipClock) Now() time.Time { return c.tw.clockNow }

func (c skipClock) NewTimer(d time.Duration) transport.Timer {
	c.tw.Waits++
	c.tw.clockNow = c.tw.clockNow.Add(d)
	t := firedTimer{make(chan time.Time, 1)}
	t.c <- c.tw.clockNow
	return t
}

func (c skipClock) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}

// instances are the required instances of each per-participant step: old S
// is {A..E} with A crashed, R = {A, B, C}, and the successor pair is A' = B,
// B' = C. The fence broker answers C3 for the crashed A; S1 at A is the
// report from A's intact disk.
func instances(id string) []Node {
	switch id {
	case "D3", "C1", "C2", "I3":
		return []Node{NodeB, NodeC, NodeD, NodeE}
	case "D4", "M2", "I5":
		return []Node{NodeB}
	case "C3":
		return []Node{NodeA, NodeB, NodeC, NodeD, NodeE}
	case "S1":
		return []Node{NodeA, NodeB, NodeC, NodeD, NodeE}
	case "S2", "M4", "I2", "V1":
		return []Node{NodeB, NodeC}
	case "M3":
		return []Node{NodeC}
	}
	return nil
}

// partnerInstances are the RC02b instances of a PARTNER attempt: A
// continuous, old B lost, A' = A and B' = C. D3, D4, C2, M2, I6 and I9 are
// A alone; M4 is B' alone (A does not rebuild); I8, I10, I2 and V1 are A and
// B'; I3 is every reachable node of the new S (the lost B installs later
// through its own restart). I7 is the head slot's origin W, labelled "W" in
// failpoint names, or none (instancesOf).
func partnerInstances(id string) []Node {
	switch id {
	case "D3", "D4", "C2", "M2", "I6", "I9":
		return []Node{NodeA}
	case "M3", "M4":
		return []Node{NodeC}
	case "I8", "I10", "I2", "V1":
		return []Node{NodeA, NodeC}
	case "I3":
		return []Node{NodeA, NodeC, NodeD, NodeE}
	}
	return nil
}

// instancesOf is the world's instances of a step for its trigger.
func (tw *TransitionWorld) instancesOf(id string) []Node {
	switch {
	case !tw.partner():
		return instances(id)
	case id == "I7" && tw.HeadUnpublished():
		return []Node{tw.LastOrigin}
	}
	return partnerInstances(id)
}

// ParticipantPoints lists the two participant failpoints of every instance
// of every SEQUENCER/COLD per-participant step, in step order.
func ParticipantPoints() []string { return participantPoints(transition.Steps, instances) }

// PartnerParticipantPoints lists them for PARTNER; I7's instance is "W".
func PartnerParticipantPoints() []string {
	return participantPoints(transition.PartnerSteps, partnerInstances)
}

// headW labels the I7 instance in failpoint names: the head slot's origin.
const headW = "W"

func participantPoints(steps []transition.Step, of func(string) []Node) []string {
	var out []string
	for _, s := range steps {
		labels := []string{}
		for _, n := range of(s.ID) {
			labels = append(labels, n.String())
		}
		if s.ID == "I7" { // only PARTNER runs I7; its instance is the head's W
			labels = []string{headW}
		}
		for _, l := range labels {
			out = append(out, s.ID+".participant-after-persist/"+l, s.ID+".participant-after-ack/"+l)
		}
	}
	return out
}

func (tw *TransitionWorld) nodeOf(id record.UUID) (Node, bool) {
	for i, m := range tw.machines {
		if m.id == id {
			return Node(i), true
		}
	}
	return 0, false
}

// participant is one node's answering side on its own crashable disk.
type participant struct {
	tw       *TransitionWorld
	node     Node
	disk     *vfs.Simulator
	persists map[string]int
}

func answerKey(r transition.Request) string {
	k := fmt.Sprintf("%x-%d", r.Attempt[:], r.Step.Code)
	if r.Instance != nil {
		k += fmt.Sprintf("-%x", r.Instance[:])
	}
	return k
}

// read returns the persisted answer for a key, if any.
func (p *participant) read(key string) ([]byte, bool) {
	f, err := p.disk.Open(p.tw.Ctx, "answers/"+key, os.O_RDONLY, 0)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, sha256.Size)
	if n, _ := f.ReadAt(p.tw.Ctx, b, 0); n != len(b) {
		return nil, false
	}
	return b, true
}

// write persists an answer durably: file, then directory.
func (p *participant) write(key string, answer []byte) error {
	ctx := p.tw.Ctx
	if err := p.disk.Mkdir(ctx, "answers", 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := p.disk.SyncDir(ctx, "."); err != nil {
		return err
	}
	f, err := p.disk.Open(ctx, "answers/"+key, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteAt(ctx, answer, 0); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		return err
	}
	return p.disk.SyncDir(ctx, "answers")
}

// handle answers one request: from the persisted answer when one exists
// (the participant failpoints' resume rule), otherwise by persisting a new
// answer and applying the step's effect exactly once.
func (p *participant) handle(r transition.Request) ([]byte, error) {
	tw, key := p.tw, answerKey(r)
	if b, ok := p.read(key); ok && !tw.RePersist {
		return b, nil
	}
	if p.persists[key]++; p.persists[key] > 1 {
		tw.problem("repeated side effect %s at %s", r.Step.ID, p.node)
	}
	answer := sha256.Sum256(fmt.Appendf(nil, "rc13/%s/%s/%x", key, p.node, tw.effect(p.node, r.Step.ID)))
	if err := p.write(key, answer[:]); err != nil && (!tw.RePersist || !errors.Is(err, fs.ErrExist)) {
		return nil, err
	}
	label := p.node.String()
	if r.Step.ID == "I7" {
		label = headW
	}
	point := r.Step.ID + ".participant-after-%s/" + label
	switch tw.CrashPart {
	case fmt.Sprintf(point, "persist"):
		tw.CrashPart = ""
		p.crash()
		return nil, errParticipantCrash
	case fmt.Sprintf(point, "ack"):
		tw.CrashPart = ""
		defer p.crash() // the acknowledgement is delivered, then RAM is lost
	}
	return answer[:], nil
}

func (p *participant) crash() {
	p.disk.Crash()
	p.tw.ParticipantCrashes++
}

// effect applies a step's participant-side effect on first persist and
// returns the bytes its answer binds.
func (tw *TransitionWorld) effect(n Node, id string) []byte {
	if tw.partner() {
		return tw.partnerEffect(n, id)
	}
	switch {
	case id == "C2" && n != NodeB:
		tw.closed[n] = true // the origin's old rights are closed: nothing reaches it
		tw.Bus.Fault(holding(func(m *Message) bool { return tw.closed[m.To] }))
	case id == "C3" && n == NodeA:
		tw.Stops++
	case id == "S1" && n != NodeA && n != NodeB:
		return tw.report(n)
	case id == "M2" || id == "M3" || id == "M4":
		return tw.cutDigest()
	case id == "V1" && n == NodeB:
		tw.openServing()
	}
	return nil
}

// partnerEffect is the RC02b participant effect of a PARTNER step. Each
// effect checks the RC02b order of the effects it depends on.
func (tw *TransitionWorld) partnerEffect(n Node, id string) []byte {
	switch id {
	case "C2": // A refuses every partner-role message of the old B launch
		tw.revoked = true
		tw.Bus.Fault(holding(func(m *Message) bool { return m.From == NodeB }))
	case "I6":
		tw.quiesced = true
	case "I7": // second route: W's sealed report under the attempt's promise
		return tw.report(n)
	case "I8":
		if !tw.quiesced {
			tw.problem("promise persisted at %s before A quiesced", n)
		}
		tw.promised[n] = true
	case "I9":
		if !tw.promised[NodeA] {
			tw.problem("A sealed its report before persisting the promise")
		}
		tw.sealed = true
		return tw.ledgerDigest()
	case "I10":
		if !tw.sealed {
			tw.problem("recovery written at %s before A's sealed report", n)
		}
		tw.recovered[n] = true
		return tw.cutDigest()
	case "M2", "M3", "M4":
		return tw.cutDigest()
	case "V1":
		if n == NodeA {
			tw.openServing()
		}
	}
	return nil
}

// ledgerDigest binds A's durable ledger frames (its sealed owner-origin
// report under the predecessor).
func (tw *TransitionWorld) ledgerDigest() []byte {
	h := sha256.New()
	for _, raw := range tw.A.Ledger.Frames()[:tw.A.Ledger.Durable()] {
		h.Write(raw)
	}
	return h.Sum(nil)
}

// partnerGate is the RC02b serving gate as an ordering check: the old B
// launch revoked, A quiesced, the promise persisted and the recovery
// written at A and B'.
func (tw *TransitionWorld) partnerGate() []string {
	var miss []string
	for name, ok := range map[string]bool{"C2 revocation": tw.revoked, "I6 quiesce": tw.quiesced, "I9 seal": tw.sealed,
		"I8 at A": tw.promised[NodeA], "I8 at B'": tw.promised[NodeC], "I10 at A": tw.recovered[NodeA], "I10 at B'": tw.recovered[NodeC]} {
		if !ok {
			miss = append(miss, name)
		}
	}
	slices.Sort(miss)
	return miss
}

// openServing is the successor A's V1 effect. Serving needs this attempt's
// activation in coordination (and, for PARTNER, the RC02b serving gate); it
// is opened once.
func (tw *TransitionWorld) openServing() {
	if a, err := tw.ctl.GetActivation(tw.Ctx, tw.volume); err != nil || a.Activation.Attempt != tw.Attempt {
		tw.problem("serving opened without this attempt's activation: %v", err)
	}
	if miss := tw.partnerGate(); tw.partner() && len(miss) > 0 {
		tw.problem("serving opened before the RC02b gate: missing %v", miss)
	}
	tw.Servings++
	tw.serving = true
}

// transitionDriver implements every phase action of the controller.
type transitionDriver struct{ tw *TransitionWorld }

func (d transitionDriver) Participants(_ context.Context, r transition.Request) ([]record.UUID, error) {
	var out []record.UUID
	for _, n := range d.tw.instancesOf(r.Step.ID) {
		out = append(out, d.tw.machines[n].id)
	}
	return out, nil
}

func (d transitionDriver) Perform(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	if r.Instance == nil { // a central step, or I7 without an instance
		return d.tw.central(ctx, r, true)
	}
	n, ok := d.tw.nodeOf(*r.Instance)
	if !ok {
		return transition.Outcome{}, fmt.Errorf("simtest: unknown instance %v", r.Instance)
	}
	answer, err := d.tw.parts[n].handle(r)
	if err != nil {
		return transition.Outcome{}, err
	}
	return transition.Outcome{Evidence: participantEvidence(r.Step, n, answer)}, nil
}

func (d transitionDriver) Verify(ctx context.Context, r transition.Request, ev []transition.Evidence) (bool, error) {
	var want []transition.Evidence
	if r.Instance != nil {
		n, _ := d.tw.nodeOf(*r.Instance)
		answer, ok := d.tw.parts[n].read(answerKey(r))
		if !ok {
			return false, nil // a missing answer never verifies
		}
		want = participantEvidence(r.Step, n, answer)
	} else {
		out, err := d.tw.central(ctx, r, false)
		if err != nil || out.Hold != transition.Running {
			return false, err
		}
		want = out.Evidence
	}
	return slices.EqualFunc(transition.SortEvidence(want), transition.SortEvidence(ev), sameEvidence), nil
}

func sameEvidence(a, b transition.Evidence) bool {
	return a.Class == b.Class && a.Digest == b.Digest && bytes.Equal(a.Locator, b.Locator)
}

// participantEvidence derives one item per evidence group of the step from
// the persisted answer. C3 at the crashed A is the broker's fence
// attestation; every other group uses its first class.
func participantEvidence(st transition.Step, n Node, answer []byte) []transition.Evidence {
	var out []transition.Evidence
	for i, g := range st.Classes {
		class := g[0]
		if st.ID == "C3" && n == NodeA {
			class = transition.ClassFence
		}
		out = append(out, item(class, answer, i, nil))
	}
	return out
}

// item builds an evidence item whose locator has its class's shape.
func item(class uint8, answer []byte, i int, key []byte) transition.Evidence {
	d := sha256.Sum256(append(slices.Clone(answer), byte(i)))
	e := transition.Evidence{Class: class, Digest: d}
	switch class {
	case transition.ClassFrame:
		e.Locator = []byte("rc13")
	case transition.ClassFence:
		e.Locator = d[:16]
	case transition.ClassEtcd:
		e.Locator = key
	case transition.ClassAcknowledge:
		e.Locator = d[:]
	}
	return e
}

// central performs (effect) or re-reads (!effect) a step without a
// participant side.
func (tw *TransitionWorld) central(ctx context.Context, r transition.Request, effect bool) (transition.Outcome, error) {
	if tw.partner() {
		if out, ok := tw.partnerCentral(r); ok {
			return out, nil
		}
	}
	out := transition.Outcome{Members: tw.header().Members}
	switch r.Step.ID {
	case "D1", "D5":
		out.Evidence = []transition.Evidence{{Class: transition.ClassAuthority, Digest: tw.hash}}
	case "D2":
		return tw.reserve(ctx, effect)
	case "S3":
		answer, ok := tw.parts[NodeA].read(answerKey(transition.Request{Attempt: r.Attempt, Step: mustStep("C3"), Instance: &tw.machines[NodeA].id}))
		if !ok {
			return transition.Outcome{Hold: transition.Waiting, Reason: "exclusion:A"}, nil
		}
		out.Evidence = []transition.Evidence{item(transition.ClassFence, answer, 0, nil)}
	case "L2":
		return tw.resolve()
	case "M1":
		pair := sha256.Sum256(fmt.Appendf(nil, "%v/%v", tw.Launch(NodeB), tw.Launch(NodeC)))
		out.Evidence = []transition.Evidence{item(transition.ClassAcknowledge, pair[:], 0, nil)}
	case "I1":
		return tw.successorAuthority(ctx)
	case "I4":
		return tw.activate(ctx, effect)
	}
	return out, nil
}

// partnerCentral answers the PARTNER steps whose central evidence differs
// from SEQUENCER's (RC02b): S3 is A's C2 acknowledgement, L2 the empty
// owner-origin head resolution, M1 the pair (A, C) with the boundary cut,
// and I7 without an instance A's I6 acknowledgement. A missing answer waits.
func (tw *TransitionWorld) partnerCentral(r transition.Request) (transition.Outcome, bool) {
	ack := func(step string, i int) transition.Outcome {
		a := tw.machines[NodeA].id
		answer, ok := tw.parts[NodeA].read(answerKey(transition.Request{Attempt: r.Attempt, Step: mustStep(step), Instance: &a}))
		if !ok {
			return transition.Outcome{Hold: transition.Waiting, Reason: "answer:" + step}
		}
		return transition.Outcome{Evidence: []transition.Evidence{item(transition.ClassAcknowledge, answer, i, nil)}}
	}
	switch r.Step.ID {
	case "S3":
		return ack("C2", 0), true
	case "I7":
		return ack("I6", 1), true
	case "L2":
		empty := sha256.Sum256([]byte("rc02b: no owner-origin head slot"))
		return transition.Outcome{Evidence: []transition.Evidence{item(transition.ClassAcknowledge, empty[:], 0, nil)}}, true
	case "M1":
		pair := sha256.Sum256(fmt.Appendf(nil, "%v/%v/%x", tw.Launch(NodeA), tw.Launch(NodeC), tw.cutDigest()))
		return transition.Outcome{Evidence: []transition.Evidence{item(transition.ClassAcknowledge, pair[:], 0, nil)}}, true
	}
	return transition.Outcome{}, false
}

func mustStep(id string) transition.Step {
	if id == "I6" || id == "I7" || id == "I8" || id == "I9" || id == "I10" {
		for _, s := range transition.PartnerSteps {
			if s.ID == id {
				return s
			}
		}
	}
	for _, s := range transition.Steps {
		if s.ID == id {
			return s
		}
	}
	panic("simtest: no step " + id)
}

func etcdLocator(key string, revision int64) []byte {
	return binary.BigEndian.AppendUint64([]byte(key), uint64(revision))
}

func hexHash(h record.Hash) string { return hex.EncodeToString(h[:]) }

func coordTrigger(t transition.Trigger) coord.Trigger {
	switch t {
	case transition.TriggerCold:
		return coord.TriggerCold
	case transition.TriggerPartner:
		return coord.TriggerPartner
	}
	return coord.TriggerSequencer
}

// reserve is D2: a linearizable read of transitions/<attempt> first, so a
// resend after an uncertain outcome never reserves twice.
func (tw *TransitionWorld) reserve(ctx context.Context, effect bool) (transition.Outcome, error) {
	rec, err := tw.ctl.GetAttempt(ctx, tw.Attempt)
	if errors.Is(err, coord.ErrNotFound) && effect {
		l := tw.controllerLaunch()
		tw.Reserves++
		rec, err = tw.ctl.Reserve(ctx, coord.ReserveRequest{Attempt: tw.Attempt, Controller: coord.Launch{Node: l.Node, Incarnation: l.Incarnation},
			Trigger: coordTrigger(tw.Trigger), Members: []coord.MemberRevision{{Volume: tw.volume}}, Predecessors: []string{hexHash(tw.hash)},
			PolicyRevision: tw.policyRevision})
	}
	if errors.Is(err, coord.ErrNotFound) {
		return transition.Outcome{Hold: transition.Waiting, Reason: "reservation"}, nil
	}
	if err != nil {
		return transition.Outcome{}, err
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "%+v", rec))
	return transition.Outcome{Evidence: []transition.Evidence{item(transition.ClassEtcd, digest[:], 0, etcdLocator("transitions/"+tw.Attempt.String(), rec.Revision))}}, nil
}

// successorAuthorityObject is Auth2 at the reserved history with the
// successor pair: A' = B, B' = C, or for PARTNER A' = A (same launch), B' = C.
func (tw *TransitionWorld) successorAuthorityObject(ctx context.Context) (record.NormalAuthority, error) {
	rec, err := tw.ctl.GetAttempt(ctx, tw.Attempt)
	if err != nil {
		return record.NormalAuthority{}, err
	}
	a := tw.Authority
	sa, sb := tw.successorPair()
	a.Sequencer, a.OwnerPartner = tw.Launch(sa), tw.Launch(sb)
	a.Volumes = slices.Clone(a.Volumes)
	h := rec.Attempt.Reserved[0].History
	a.Volumes[0].Epoch, a.Volumes[0].Configuration = h.Epoch, h.Configuration
	return a, nil
}

func (tw *TransitionWorld) successorAuthority(ctx context.Context) (transition.Outcome, error) {
	a, err := tw.successorAuthorityObject(ctx)
	if err != nil {
		return transition.Outcome{}, err
	}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		return transition.Outcome{Hold: transition.NeedsOperator, Reason: "successor-authority"}, nil
	}
	return transition.Outcome{Evidence: []transition.Evidence{{Class: transition.ClassAuthority, Digest: h}}}, nil
}

// activate is I4: read activations/<volume> first; activate only when this
// attempt has not activated yet. A second activation is a problem.
func (tw *TransitionWorld) activate(ctx context.Context, effect bool) (transition.Outcome, error) {
	act, err := tw.ctl.GetActivation(ctx, tw.volume)
	blind := err == nil && act.Activation.Attempt == tw.Attempt && tw.BlindActivate
	if (errors.Is(err, coord.ErrNotFound) || err == nil && act.Activation.Attempt != tw.Attempt || blind) && effect {
		if blind {
			tw.BlindActivate = false
		}
		if err = tw.activateOnce(ctx, act.Revision); err == nil {
			act, err = tw.ctl.GetActivation(ctx, tw.volume)
		}
	}
	if errors.Is(err, coord.ErrNotFound) || err == nil && act.Activation.Attempt != tw.Attempt {
		return transition.Outcome{Hold: transition.Waiting, Reason: "activation"}, nil
	}
	if err != nil {
		return transition.Outcome{}, err
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "%+v", act))
	return transition.Outcome{Evidence: []transition.Evidence{item(transition.ClassEtcd, digest[:], 0, etcdLocator("activations/"+tw.volume.String(), act.Revision))}}, nil
}

func (tw *TransitionWorld) activateOnce(ctx context.Context, revision int64) error {
	a, err := tw.successorAuthorityObject(ctx)
	if err != nil {
		return err
	}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	if tw.Activates++; tw.Activates > 1 {
		tw.problem("second activation attempted for attempt %v", tw.Attempt)
	}
	manifest := sha256.Sum256(fmt.Appendf(nil, "rc13 manifest/%x", tw.Attempt[:]))
	sa, sb := tw.successorPair()
	b, c := tw.Launch(sa), tw.Launch(sb)
	_, err = tw.ctl.Activate(ctx, coord.ActivateRequest{Attempt: tw.Attempt, Authority: hexHash(h), Manifest: hexHash(manifest),
		Sequencer: coord.Launch{Node: b.Node, Incarnation: b.Incarnation}, Partner: coord.Launch{Node: c.Node, Incarnation: c.Incarnation},
		Activations: []coord.MemberRevision{{Volume: tw.volume, Revision: revision}}})
	if err == nil {
		tw.Activated++
	}
	return err
}

// resolve is L2: RC11 selection over the survey. A contradiction is
// QUARANTINED; any other block keeps the step WAITING.
func (tw *TransitionWorld) resolve() (transition.Outcome, error) {
	d, err := tw.Select()
	if err != nil {
		return transition.Outcome{}, err
	}
	switch {
	case d.Quarantined():
		return transition.Outcome{Hold: transition.Quarantined, Reason: "contradiction"}, nil
	case !d.Ready():
		return transition.Outcome{Hold: transition.Waiting, Reason: "select:" + string(d.Blocks[0].Reason)}, nil
	}
	cut := tw.cutDigest()
	return transition.Outcome{Evidence: []transition.Evidence{item(transition.ClassAcknowledge, cut, 0, nil)}}, nil
}

// cutDigest binds the selected cut (serial, grant, outcome).
func (tw *TransitionWorld) cutDigest() []byte {
	d, err := tw.Select()
	if err != nil || !d.Ready() {
		return nil
	}
	h := sha256.New()
	for _, s := range d.Cut {
		_, _ = fmt.Fprintf(h, "%d/%x/%d;", s.Serial, s.Grant.SHA256[:], s.Outcome) // hash.Hash writes never fail
	}
	return h.Sum(nil)
}

// rawFrames returns an origin's durable frames with their refs.
func (tw *TransitionWorld) rawFrames(n Node) ([][]byte, []record.NormalRef, error) {
	cursor, err := tw.O[n].Source.Cursor(tw.Ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	var raws [][]byte
	var refs []record.NormalRef
	for {
		raw, _, err := cursor.Next(tw.Ctx)
		if errors.Is(err, io.EOF) {
			return raws, refs, nil
		}
		if err != nil {
			return nil, nil, err
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return nil, nil, err
		}
		raws, refs = append(raws, slices.Clone(raw)), append(refs, ref)
	}
}

// report is an origin's sealed close-report content: its durable frames.
func (tw *TransitionWorld) report(n Node) []byte {
	_, refs, err := tw.rawFrames(n)
	if err != nil {
		tw.fatal("report %s: %v", n, err)
	}
	h := sha256.New()
	for _, r := range refs {
		h.Write(r.SHA256[:])
	}
	return h.Sum(nil)
}

// sealedDisk is what n's sealed disk says of its own journals, whose frames are refs.
func sealedDisk(n record.Launch, refs []record.NormalRef) selection.Disk {
	d := selection.Disk{Node: n.Node}
	for _, r := range refs {
		i := slices.IndexFunc(d.Ends, func(e selection.End) bool { return e.Stream == r.Stream })
		if i < 0 {
			i = len(d.Ends)
			d.Ends = append(d.Ends, selection.End{Stream: r.Stream, First: r.Sequence, Frames: map[uint64]record.NormalRef{}})
		}
		d.Ends[i].Through, d.Ends[i].Frames[r.Sequence] = max(d.Ends[i].Through, r.Sequence), r
	}
	return d
}

// ledgerDisk is the sealed disk of A, whose journal is its synced ledger.
func (w *World) ledgerDisk(a record.Launch) selection.Disk {
	var refs []record.NormalRef
	for _, raw := range w.A.Ledger.Frames()[:w.A.Ledger.Durable()] {
		ref, err := record.NormalReference(raw)
		if err != nil {
			w.fatal("ledger: %v", err)
		}
		refs = append(refs, ref)
	}
	return sealedDisk(a, refs)
}

// Select builds the verified survey from A's durable ledger and the
// origins' durable frames and runs RC11 selection.
func (tw *TransitionWorld) Select() (selection.Decision, error) {
	in := selection.Input{Frontier: selection.Frontier{Basis: selection.FrontierSurvey}, Admitted: tw.Authority.Admitted}
	in.Disks = []selection.Disk{tw.ledgerDisk(tw.Launch(NodeA)), sealedDisk(tw.Launch(NodeB), nil)}
	if err := tw.surveyLedger(&in); err != nil {
		return selection.Decision{}, err
	}
	for _, n := range []Node{NodeC, NodeD, NodeE} {
		if err := tw.surveyOrigin(&in, n); err != nil {
			return selection.Decision{}, err
		}
	}
	return selection.Select(in), nil
}

// surveyLedger adds A's synced grants and the coverage of A's stream.
func (tw *TransitionWorld) surveyLedger(in *selection.Input) error {
	frames := tw.A.Ledger.Frames()[:tw.A.Ledger.Durable()]
	for _, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return err
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return err
		}
		if g, ok := r.Payload.(record.NormalGrant); ok {
			in.Grants = append(in.Grants, selection.GrantOf(ref, g))
			in.Frontier.Through = max(in.Frontier.Through, g.Slot.Serial)
		}
		if len(in.Sources) == 0 || ref.Sequence > in.Sources[0].Through {
			in.Sources = append(in.Sources[:0], record.SourceCoverage{Stream: ref.Stream, Holder: tw.Launch(NodeA), Through: ref.Sequence, Last: ref})
		}
	}
	return nil
}

// surveyOrigin adds one origin's choices, results, coverage and sealed
// report (COMPLETE when it chose anything; issued through its last grant).
func (tw *TransitionWorld) surveyOrigin(in *selection.Input, n Node) error {
	raws, refs, err := tw.rawFrames(n)
	if err != nil {
		return err
	}
	l := tw.Launch(n)
	in.Disks = append(in.Disks, sealedDisk(l, refs))
	state := uint8(2)
	for i, raw := range raws {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return err
		}
		switch p := r.Payload.(type) {
		case record.OriginChoice:
			in.Choices, state = append(in.Choices, selection.ChoiceOf(refs[i], p)), 3
		case record.NormalResult:
			in.Results = append(in.Results, selection.ResultOf(refs[i], p))
		}
	}
	var issued uint64
	for _, g := range in.Grants {
		if g.Origin == l {
			issued = max(issued, g.Serial)
		}
	}
	if issued == 0 {
		return nil
	}
	in.Origins = append(in.Origins, l)
	in.Reports = append(in.Reports, selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: l, Reporter: l, State: state, IssuedThrough: issued}})
	if len(refs) > 0 {
		last := refs[len(refs)-1]
		in.Sources = append(in.Sources, record.SourceCoverage{Stream: last.Stream, Holder: l, Through: last.Sequence, Last: last})
	}
	return nil
}

// callOf maps a grant to the workload call it was issued for.
func (tw *TransitionWorld) callOf(grant record.NormalRef) *Call {
	op, ok := tw.A.grants[grant]
	if !ok {
		return nil
	}
	for _, c := range tw.Calls {
		if c.ID == op {
			return c
		}
	}
	return nil
}

// successorView is the baseline with every committed slot of the selected
// cut applied in serial order (the harness applies the write-only workload).
func (tw *TransitionWorld) successorView() sim.ConcurrentView {
	v := cloneView(tw.baselineView())
	d, err := tw.Select()
	if err != nil || !d.Ready() {
		tw.fatal("simtest: successor without a cut: %v %+v", err, d.Blocks)
	}
	for _, s := range d.Cut {
		c := tw.callOf(s.Grant)
		if c == nil {
			tw.fatal("simtest: cut slot %d names no call", s.Serial)
		}
		if s.Outcome != selection.OutcomeCommit {
			continue
		}
		applyWrite(&v, tw.File(), c.Intent)
		v.Cut = append(v.Cut, identity(c.ID))
	}
	return v
}

func applyWrite(v *sim.ConcurrentView, file fsapi.ObjectID, in Intent) {
	for i := range v.Objects {
		if o := &v.Objects[i]; o.ID == file {
			end := int(in.Offset) + len(in.Data)
			if end > len(o.Data) {
				o.Data = append(o.Data, make([]byte, end-len(o.Data))...)
			}
			copy(o.Data[in.Offset:], in.Data)
			o.Size = int64(len(o.Data))
		}
	}
}

// HistoryCheck is the no-lost-history check against the seeded state: a
// slot whose origin holds a durable COMMIT is committed in the cut, every
// other slot is NO_EFFECT, and every slot is in the cut exactly once.
func (tw *TransitionWorld) HistoryCheck() []string {
	d, err := tw.Select()
	if err != nil || !d.Ready() {
		return []string{fmt.Sprintf("no cut: %v %+v", err, d.Blocks)}
	}
	var out []string
	seen := map[record.UUID]int{}
	for _, s := range d.Cut {
		c := tw.callOf(s.Grant)
		if c == nil {
			out = append(out, fmt.Sprintf("slot %d names no call", s.Serial))
			continue
		}
		seen[c.ID]++
		committed := tw.Status(c).State >= origin.Committed && tw.Status(c).State != origin.Declined && !tw.Status(c).NoEffect
		if committed != (s.Outcome == selection.OutcomeCommit) {
			out = append(out, fmt.Sprintf("%s (%v) resolved as %d", c.Attempt, tw.Status(c).State, s.Outcome))
		}
	}
	for _, c := range tw.Calls {
		if seen[c.ID] != 1 {
			out = append(out, fmt.Sprintf("%s in the cut %d times", c.Attempt, seen[c.ID]))
		}
	}
	return out
}
