package recovery_test

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// phase is one protocol phase of a claim through remote origin O (M = A).
type phase int

const (
	phaseGrant        phase = iota + 1 // A installs the grant and sends it
	phaseStage                         // O syncs the grant fragment, sends it to M
	phasePrepared                      // M emits PREPARED_ACCEPT
	phaseChoice                        // O syncs COMMIT (or DECLINE) and sends it
	phaseChoiceAccept                  // M emits the CHOICE acceptance
	phaseSelected                      // A installs SELECTED
	phaseResult                        // O syncs the selected result
	phaseResultAccept                  // M emits RESULT_ACCEPT
	phasePublished                     // A publishes
	phaseReplied                       // O replies to the client
)

var phaseNames = []string{"", "grant", "stage", "prepared", "choice", "choice-accept", "selected", "result", "result-accept", "published", "replied"}

func (p phase) String() string { return phaseNames[p] }

// newClaim starts a claim for op; decline makes O DECLINE instead of COMMIT.
func (w *world) newClaim(op byte, decline bool) *claim {
	c := &claim{op: uid(op), decline: decline}
	return c
}

// step runs one phase of c under O's current lifetime.
func (w *world) step(c *claim, p phase) error {
	switch p {
	case phaseGrant:
		w.grant(c)
	case phaseStage:
		ref, err := w.oAppend(c.op, record.OriginFragment{GrantBytes: w.aFrames[c.grantRef]})
		if err != nil {
			return err
		}
		c.fragment = &ref
	case phasePrepared:
		ref := w.accept(c, 1, c.grantRef, 0)
		c.prepared = &ref
	case phaseChoice:
		return w.choose(c)
	case phaseChoiceAccept:
		ref := w.accept(c, 2, *c.choice, c.choice.Sequence)
		c.commitAccept = &ref
	case phaseSelected:
		ref := w.aFrame(c.op, record.SlotSelection{Grant: c.grantRef, Slot: c.grant.Slot, Predecessor: c.grant.Predecessor, Outcome: c.outcome(),
			Choice: *c.choice, Acceptance: *c.commitAccept, Volumes: []record.UUID{w.stream.Volume}})
		c.selection = &ref
	case phaseResult:
		ref, err := w.oAppend(c.op, record.NormalResult{Grant: c.grantRef, Selected: record.SelectedRef{Slot: c.grant.Slot, Certificate: *c.selection}, Value: c.value()})
		if err != nil {
			return err
		}
		c.result = &ref
	case phaseResultAccept:
		ref := w.accept(c, 3, *c.result, c.result.Sequence)
		c.resultAccept = &ref
	case phasePublished:
		c.published = true
	case phaseReplied:
		v := w.storedResult(c)
		c.replied, c.reply = true, &v
	}
	return nil
}

func (w *world) runTo(c *claim, last phase) error {
	for p := phaseGrant; p <= last; p++ {
		if err := w.step(c, p); err != nil {
			return fmt.Errorf("%v: %w", p, err)
		}
	}
	return nil
}

func (w *world) grant(c *claim) {
	serial := uint64(len(w.claims) + 1)
	g := record.NormalGrant{Authority: w.authority, Slot: w.slot(serial), Baseline: sha("verified baseline"), Origin: w.stream, OriginLaunch: w.current(),
		Recipient: w.authority.Sequencer, Operation: c.op, Document: grantDocument(c.op[0]), Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}},
		Mutation: writeMutation(), Result: record.GrantResult{AcceptedBytes: 3}, NoEffectResult: record.GrantResult{Code: 1}}
	if n := len(w.claims); n > 0 && w.claims[n-1].selection != nil {
		prev := w.claims[n-1]
		g.Predecessor = &record.SelectedRef{Slot: prev.grant.Slot, Certificate: *prev.selection}
	}
	c.grant, c.launch = g, w.current()
	c.grantRef = w.aFrame(c.op, g)
	w.claims = append(w.claims, c)
}

func (w *world) choose(c *claim) error {
	ch := record.OriginChoice{Grant: c.grantRef, Slot: c.grant.Slot, Choice: 1, Prepared: c.prepared, Fragment: []record.NormalRef{*c.fragment}}
	if c.decline {
		ch.Choice, ch.Prepared = 2, nil
	}
	ref, err := w.oAppend(c.op, ch)
	if err != nil {
		return err
	}
	c.choice, c.choiceSeen = &ref, true
	return nil
}

func (c *claim) outcome() uint8 {
	if c.declined() {
		return 2
	}
	return 1
}

func (c *claim) declined() bool { return c.decline || c.choice != nil && c.choice.Creator != c.launch }

func (c *claim) value() record.GrantResult {
	if c.declined() {
		return c.grant.NoEffectResult
	}
	return c.grant.Result
}

// storedResult is the claim's single durable result in O's stream.
func (w *world) storedResult(c *claim) record.GrantResult {
	w.t.Helper()
	var out []record.GrantResult
	for _, f := range w.oFrames() {
		if r, ok := f.Record.Payload.(record.NormalResult); ok && r.Grant == c.grantRef {
			out = append(out, r.Value)
		}
	}
	if len(out) != 1 {
		w.t.Fatalf("claim %v has %d durable results", c.op, len(out))
	}
	return out[0]
}

// finish completes c under the successor lifetime from A's verdict: the
// origin runtime's work after SERVING, modelled with the same frames.
func (w *world) finish(c *claim, m *recovery.Machine) error {
	v, ok := w.verdicts[c.grantRef]
	if !ok {
		return errors.New("no verdict for the claim")
	}
	switch v.Treatment {
	case recovery.TreatDecline, recovery.TreatStage:
		if err := w.adoptDecline(c); err != nil {
			return err
		}
	case recovery.TreatNoEffect:
		if c.choice == nil { // a later launch's DECLINE that A never received
			if err := w.adoptDecline(c); err != nil {
				return err
			}
		}
		if c.commitAccept == nil { // M=A holds the DECLINE it received and retains it now
			ref := w.accept(c, 2, *c.choice, c.choice.Sequence)
			c.commitAccept = &ref
		}
	case recovery.TreatReaccept:
		if err := w.checkResend(c, m.Resend()); err != nil {
			return err
		}
		ref := w.accept(c, 2, *c.choice, c.choice.Sequence) // M accepts again over the successor's session
		c.commitAccept = &ref
	}
	for p := phaseSelected; p <= phaseReplied; p++ {
		if !w.done(c, p) {
			if err := w.step(c, p); err != nil {
				return fmt.Errorf("%v: %w", p, err)
			}
		}
	}
	return nil
}

// adoptDecline finds a successor lifetime's DECLINE and has M retain it.
func (w *world) adoptDecline(c *claim) error {
	for _, f := range w.oFrames() {
		if ch, ok := f.Record.Payload.(record.OriginChoice); ok && ch.Grant == c.grantRef {
			if f.Ref.Creator == c.launch || ch.Choice != 2 {
				return fmt.Errorf("choice %v is not the successor's DECLINE", f.Ref)
			}
			ref := f.Ref
			c.choice, c.choiceSeen = &ref, true
			acc := w.accept(c, 2, ref, ref.Sequence)
			c.commitAccept = &acc
			return nil
		}
	}
	return errors.New("successor appended no DECLINE")
}

func (w *world) checkResend(c *claim, frames [][]byte) error {
	want := map[record.NormalRef]bool{*c.fragment: true, *c.choice: true}
	for _, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err != nil || !want[ref] {
			return fmt.Errorf("resent frame %v is not the claim's fragment or COMMIT", ref)
		}
		delete(want, ref)
	}
	if len(want) != 0 {
		return fmt.Errorf("fragment or COMMIT not resent: %v", want)
	}
	return nil
}

func (w *world) done(c *claim, p phase) bool {
	switch p {
	case phaseSelected:
		return c.selection != nil
	case phaseResult:
		return c.result != nil
	case phaseResultAccept:
		return c.resultAccept != nil
	case phasePublished:
		return c.published
	case phaseReplied:
		return c.replied
	}
	return true
}

// harness holds the machine's ports for one restart.
type harness struct {
	w       *world
	excl    *excluder
	disc    *discovery
	disk    *diskPort
	seq     *seqPort
	machine *recovery.Machine
}

func (w *world) harness(hints recovery.Hints) *harness {
	w.t.Helper()
	h := &harness{w: w, excl: &excluder{w: w, reach: map[record.UUID]record.Launch{nodeA: w.authority.Sequencer, nodeB: w.authority.OwnerPartner, nodeC: {Node: nodeC, Incarnation: uid(0x89)}}, local: true},
		disc: &discovery{w: w, authority: w.authority, reachable: true, continuous: true}, disk: &diskPort{w: w, limit: -1}, seq: &seqPort{w: w}}
	m, err := recovery.New(recovery.Config{Cluster: w.authority.Cluster, Closure: w.authority.Closure, Previous: w.previous(), Successor: w.current(),
		Attempt: uid(byte(0xd0 + len(w.launches))), Streams: []record.OriginStream{w.stream}, Admitted: w.authority.Admitted, Hints: hints,
		Observed: func() record.Time { return record.Time{Seconds: 3} }, Excluder: h.excl, Discovery: h.disc, Disk: h.disk,
		Sequencer: h.seq, Frontend: frontend{w}, Store: store{w}, PriorOrder: w.priorOrder()})
	if err != nil {
		w.t.Fatal(err)
	}
	h.machine = m
	return h
}

// priorOrder is the order of the earlier launches in a world with stage-then-DECLINE.
func (w *world) priorOrder() map[record.Launch]int {
	if !w.firstReturn {
		return nil
	}
	out := map[record.Launch]int{}
	for i, l := range w.launches[:len(w.launches)-1] {
		out[l] = i + 1
	}
	return out
}

// pointer is the etcd hint naming the installed authority and its A and B.
func (w *world) pointer() *recovery.Pointer {
	return &recovery.Pointer{Authority: w.hash, Sequencer: nodeA, Partner: nodeB}
}

func (w *world) recover() (*harness, recovery.Status) {
	w.t.Helper()
	h := w.harness(recovery.Hints{Pointer: w.pointer()})
	s, err := h.machine.Run(w.ctx)
	if err != nil {
		w.t.Fatalf("recovery: %v", err)
	}
	return h, s
}

type excluder struct {
	w     *world
	reach map[record.UUID]record.Launch
	local bool
	asked [][]record.UUID
}

func (e *excluder) Revoke(_ context.Context, nodes []record.UUID) ([]record.Launch, error) {
	e.w.log = append(e.w.log, "revoke")
	e.asked = append(e.asked, nodes)
	var out []record.Launch
	for _, n := range nodes {
		if l, ok := e.reach[n]; ok {
			out = append(out, l)
		}
	}
	return out, nil
}

func (e *excluder) Local(context.Context) (recovery.LocalFacts, bool, error) {
	return recovery.LocalFacts{Boot: uid(0xb5), LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone}, e.local, nil
}

type discovery struct {
	w                     *world
	authority             record.NormalAuthority
	reachable, continuous bool
}

func (d *discovery) Discover(context.Context) (recovery.Discovered, error) {
	d.w.log = append(d.w.log, "discover")
	return recovery.Discovered{Authority: d.authority, Pointer: d.w.pointer(), Reachable: d.reachable, Continuous: d.continuous}, nil
}

// diskPort is O's real stream on the simulated disk. limit, when not
// negative, fails appends after that many, as a crash during INSTALLING.
type diskPort struct {
	w     *world
	limit int
}

func (d *diskPort) Scan(ctx context.Context, s record.OriginStream) (recovery.Scan, error) {
	d.w.log = append(d.w.log, "scan")
	return recovery.ScanStream(ctx, d.w.disk, s, segment.OriginLimits{})
}

func (d *diskPort) Release(ctx context.Context, s record.OriginStream, torn record.TornTail) error {
	d.w.log = append(d.w.log, "release")
	src, err := segment.ReleaseOriginTornTail(ctx, d.w.disk, s, segment.TornRelease{Sealed: torn, Authorize: func(context.Context, record.TornTail) error { return nil }})
	if err != nil {
		return err
	}
	d.w.src = src
	return nil
}

func (d *diskPort) Append(ctx context.Context, s record.OriginStream, frame []byte) (record.NormalRef, error) {
	d.w.log = append(d.w.log, "append")
	if d.limit == 0 {
		return record.NormalRef{}, errors.New("injected crash during INSTALLING")
	}
	d.limit--
	if d.w.src == nil {
		d.w.open()
	}
	ref, err := d.w.src.Append(ctx, frame)
	if err == nil {
		d.w.oNext = max(d.w.oNext, ref.Sequence+1)
	}
	return ref, err
}

// seqPort is A: Reconcile against the continuous ledger, append the seal to
// A's stream (durable), install the successor explicitly, answer. Its seals
// are A's durable seal history, shared across restarts. A non-nil tamper
// makes A answer with a forged durable seal instead (nothing is appended or
// installed), to test the successor's checks of A's reply.
type seqPort struct {
	w      *world
	tamper func(*record.LifetimeSeal)
	reply  func(*recovery.Sealed)
}

func (p *seqPort) Reconcile(_ context.Context, s recovery.Submission) (recovery.Sealed, error) {
	w := p.w
	w.log = append(w.log, "reconcile")
	rec := recovery.Reconcile(w.ledger(s.Old), s)
	if rec.Hold != recovery.Running {
		return recovery.Sealed{Hold: rec.Hold, Reason: rec.Reason}, nil
	}
	if p.tamper != nil {
		p.tamper(&rec.Seal)
		raw, _, err := recovery.SealFrame(rec.Seal, w.aStream, w.aNext, w.authority.Sequencer, record.Time{Seconds: 1})
		return recovery.Sealed{Seal: raw, Durable: true, Resend: rec.Resend}, err
	}
	raw, ref, err := recovery.SealFrame(rec.Seal, w.aStream, w.aNext, w.authority.Sequencer, record.Time{Seconds: 1})
	if err != nil {
		return recovery.Sealed{}, err
	}
	w.aFrames[ref], w.aNext = raw, w.aNext+1
	w.seals = append(w.seals, rec.Seal)
	var attempt []record.LifetimeSeal
	for _, x := range w.seals {
		if x.Attempt == rec.Seal.Attempt {
			attempt = append(attempt, x)
		}
	}
	if err := recovery.Install(w.auth, attempt, s.Attestation, true); err != nil {
		return recovery.Sealed{}, err
	}
	for g, v := range rec.Verdicts {
		w.verdicts[g] = v
	}
	out := recovery.Sealed{Seal: w.aFrames[ref], Durable: true, Resend: rec.Resend}
	for g, v := range rec.Verdicts {
		if v.Treatment == recovery.TreatStage {
			out.Grant = w.aFrames[g]
		}
	}
	if p.reply != nil {
		p.reply(&out)
	}
	return out, nil
}

type frontend struct{ w *world }

func (f frontend) Register(context.Context, record.Launch) error {
	f.w.log = append(f.w.log, "register")
	return nil
}

type store struct{ w *world }

func (s store) Intent(_ context.Context, _ record.UUID, p recovery.Phase) error {
	s.w.log = append(s.w.log, "intent:"+p.String())
	return nil
}
