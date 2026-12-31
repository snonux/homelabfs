package rollback

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/loss"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

var (
	// errWaits: the step has its orders written, and an answer is missing.
	errWaits = errors.New("rollback: a node has not answered yet")
	// ErrBeginAgain: this transition can never be committed. The way on is a new plan that names it as superseded, with three new daemons.
	ErrBeginAgain = errors.New("rollback: this rollback cannot go on; begin again with a plan that supersedes it")
	// ErrAnswer: an answer is not one to an order of this rollback, or says that something else was read back.
	ErrAnswer = errors.New("rollback: not an answer to an order of this rollback")
)

// Etcd is what a run needs of it (coord.Client, with the rights of the operator and the controller).
type Etcd interface {
	GetPolicy(context.Context) (coord.Snapshot, error)
	GetRollback(context.Context, fsapi.UUID) (coord.Rollback, error)
	BeginRollback(context.Context, coord.RollbackRequest) (coord.Rollback, error)
	CommitRollback(context.Context, coord.RollbackCommit) (coord.Rollback, error)
}

// Approved is a plan with all that belongs to it, as the operator approved it.
type Approved struct {
	Planned
	Approval []byte
	View     *nextview.View
}

// Wait is an order that nobody has answered.
type Wait struct {
	Step  Step
	Node  record.UUID
	Order string // the file to carry to that node
	// Statement is the digest of the statement of the old directory, for an order to one; else zero. A node can have several.
	Statement record.Hash
}

// Progress is how far a call of Go came.
type Progress struct {
	Transition record.UUID
	Reached    loss.Step
	Waits      []Wait
	Hold       loss.Hold
	Authority  record.Hash // of the new authority
	Committed  bool        // etcd names it: the new daemons form
}

// Run is one call for one rollback. dir is its private directory.
type Run struct {
	*bound
	dir      *folder
	log      *Log
	etcd     Etcd
	approved Approved
	waits    []Wait
}

// Open takes the directory dir for the rollback of a, and makes it if it is not there. One that has another plan, other terms or another approval is
// refused, and so is a log that is damaged.
func Open(ctx context.Context, dir string, a Approved, etcd Etcd) (*Run, error) {
	return open(ctx, dir, a, etcd, nil)
}

func open(ctx context.Context, dir string, a Approved, etcd Etcd, at func(string) error) (_ *Run, retErr error) {
	b, err := bind(a.Plan, a.Terms, a.View)
	if err != nil {
		return nil, err
	}
	if b.plan.Evidence != admin.RecoveryEvidenceDigest(a.Evidence) {
		return nil, fmt.Errorf("rollback: %w: the plan is for another evidence report", fsapi.Stale)
	}
	if err := loss.CheckApproval(a.Plan, a.Approval); err != nil { // before it lies in the directory, which takes no other one
		return nil, err
	}
	f, err := openFolder(ctx, dir, true)
	if err != nil {
		return nil, err
	}
	if at != nil {
		f.at = at
	}
	r := &Run{bound: b, dir: f, log: &Log{in: f}, etcd: etcd, approved: a}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, f.close())
		}
	}()
	for _, x := range []struct {
		name string
		raw  []byte
	}{{PlanFile, a.Plan}, {TermsFile, a.Terms}, {EvidenceFile, a.Evidence}, {ApprovalFile, a.Approval}} {
		if err := f.put(ctx, x.name, x.raw); err != nil {
			return nil, err
		}
	}
	return r, r.log.read()
}

// The names of the files of a plan, in the directory of the plan and in that of the run.
const (
	PlanFile     = "plan.json"
	TermsFile    = "terms"
	EvidenceFile = "evidence.json"
	ApprovalFile = "approval.json"
	startFile    = "start"
)

// Close gives the directory free. Everything that Go did is durable.
func (r *Run) Close() error { return r.dir.close() }

// Go takes the answers and goes as far as it can. It can be called again at any time, also after a call that died, and with the same answers.
func (r *Run) Go(ctx context.Context, answers ...[]byte) (Progress, error) {
	m, err := loss.New(ctx, r.approved.Plan, r.approved.Approval, r.log, r.effects())
	if err != nil {
		return Progress{Transition: r.Terms.Transition, Authority: r.hash}, err
	}
	p := Progress{Transition: r.Terms.Transition, Reached: m.Reached(), Authority: r.hash}
	if m.Reached() >= loss.L2Reserved {
		committed, err := r.still(ctx)
		if err != nil {
			return p, err
		}
		if p.Committed = committed; committed { // all that comes before the commit is done
			p.Reached = loss.L7Installed
			return p, nil
		}
	}
	for _, raw := range answers {
		if err := r.take(ctx, raw); err != nil {
			return p, err
		}
	}
	r.waits = nil
	res, err := m.Run(ctx)
	p.Reached, p.Hold, p.Waits, p.Committed = res.Reached, res.Hold, r.waits, res.Serving
	if errors.Is(err, errWaits) {
		return p, nil
	}
	if errors.Is(err, coord.ErrRollbackSuperseded) || errors.Is(err, coord.ErrNotFound) {
		err = fmt.Errorf("%w: %w", ErrBeginAgain, err)
	}
	return p, err
}

// still asks etcd before each call whether it has what L2 wrote. Else each order would shut or install something for nothing.
func (r *Run) still(ctx context.Context) (committed bool, _ error) {
	x, err := r.etcd.GetRollback(ctx, r.Terms.Transition)
	switch {
	case errors.Is(err, coord.ErrNotFound):
		return false, fmt.Errorf("%w: etcd has nothing of it. It was put back to a state from before L2: %w", ErrBeginAgain, err)
	case err != nil:
		return false, err
	case x.State == coord.RollbackSuperseded:
		return false, fmt.Errorf("%w: %w", ErrBeginAgain, coord.ErrRollbackSuperseded)
	case x.Loss.Plan != hexOf(r.digest):
		return false, fmt.Errorf("rollback: %w: etcd has this transition with another plan", fsapi.Stale)
	}
	return x.State == coord.RollbackCommitted, nil
}

// orderOf is the name of an order without its first word. The answer to it has the same one behind another.
func orderOf(o Order) string {
	name := string(o.Step) + "-" + o.Node.String()
	if o.Statement != (record.Hash{}) {
		name += "-" + hexOf(o.Statement)[:16]
	}
	return name
}

const (
	orderPrefix  = "order-"
	answerPrefix = "answer-"
)

// take puts an answer beside its order. It is held to it once more when the step reads it.
func (r *Run) take(ctx context.Context, raw []byte) error {
	a, err := DecodeAnswer(raw)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(r.dir.path)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name, ok := strings.CutPrefix(e.Name(), orderPrefix)
		if !ok {
			continue
		}
		order, _, err := r.dir.get(e.Name())
		if err != nil {
			return err
		}
		if sum(order) != a.Order {
			continue
		}
		o, err := DecodeOrder(order)
		if err != nil {
			return err
		}
		if err := r.answers(o, order, a); err != nil {
			return err
		}
		return r.dir.put(ctx, answerPrefix+name, raw)
	}
	return fmt.Errorf("%w: step %s of node %s", ErrAnswer, a.Step, a.Node)
}

// answers holds a to its order o, whose bytes are order.
func (r *Run) answers(o Order, order []byte, a Answer) error {
	bad := func(what string) error {
		return fmt.Errorf("%w: step %s of node %s: %s", ErrAnswer, o.Step, o.Node, what)
	}
	if a.Order != sum(order) || a.Step != o.Step || a.Node != o.Node {
		return bad("it is for another order")
	}
	old := o.Step == StepShut || o.Step == StepRetire
	if a.By != o.Transition && (!old || !slices.Contains(o.Supersedes, a.By)) {
		return bad("it is by transition " + a.By.String())
	}
	want := a.What // of a mark and a retirement only the node knows the bytes
	switch o.Step {
	case StepView:
		h := sha256.New()
		if err := r.view.WriteBase(h, r.hash); err != nil {
			return err
		}
		want = record.Hash(h.Sum(nil))
	case StepRecord:
		want = sum(o.Start)
	case StepAuthority:
		want = sum(o.Authority)
	}
	if a.What == (record.Hash{}) || a.What != want {
		return bad("something else was read back there than was ordered")
	}
	return nil
}

// asks writes the orders of one step, and gives the SHA-256 of the answer to each. Without all of them it is errWaits.
func (r *Run) asks(ctx context.Context, orders ...Order) ([]record.Hash, error) {
	proofs, waits := make([]record.Hash, len(orders)), []Wait(nil)
	for i, o := range orders {
		o.Transition, o.Plan, o.Terms, o.Supersedes = r.Terms.Transition, r.digest, r.terms, r.Supersedes
		raw, err := o.Encode()
		if err != nil {
			return nil, err
		}
		if err := r.dir.put(ctx, orderPrefix+orderOf(o), raw); err != nil {
			return nil, err
		}
		answer, ok, err := r.dir.get(answerPrefix + orderOf(o))
		if err != nil {
			return nil, err
		}
		if !ok {
			waits = append(waits, Wait{Step: o.Step, Node: o.Node, Order: filepath.Join(r.dir.path, orderPrefix+orderOf(o)), Statement: o.Statement})
			continue
		}
		a, err := DecodeAnswer(answer)
		if err != nil {
			return nil, err
		}
		if err := r.answers(o, raw, a); err != nil {
			return nil, err
		}
		proofs[i] = sum(answer)
	}
	if r.waits = waits; len(waits) > 0 {
		return nil, errWaits
	}
	return proofs, nil
}

// atOld are the orders of one step at all old directories that are there.
func (r *Run) atOld(step Step, start []byte) (all []Order) {
	for _, d := range r.Directories {
		if d.gone() {
			continue
		}
		all = append(all, Order{Step: step, Node: d.Node, Statement: d.Statement, Start: start})
	}
	return all
}

// atNew are those at the first n new daemons.
func (r *Run) atNew(step Step, n int, start []byte) ([]Order, error) {
	raw, err := record.EncodeNormalAuthority(r.next)
	if err != nil {
		return nil, err
	}
	var all []Order
	for _, l := range r.Terms.Launches[:n] {
		all = append(all, Order{Step: step, Node: l.Node, Incarnation: l.Incarnation, Authority: raw, Start: start, View: r.Terms.View})
	}
	return all, nil
}

// effects are what the machine does through this run.
func (r *Run) effects() loss.Effects {
	return loss.Effects{Registry: r, Emergency: r, Preserver: r, Excluder: r, Fences: inMemory{}, Retirer: r, Materialize: r, Recorder: r, Installer: r, Lineage: lineage{r.bound},
		Evidence: func(context.Context) ([32]byte, error) { return admin.RecoveryEvidenceDigest(r.approved.Evidence), nil }}
}

// inMemory: the fence of a rollback is built again at each call out of the answers, which are on the disk.
type inMemory struct{}

func (inMemory) AppendCompletion(context.Context, fence.Completion) error { return nil }

// Revisions are those that the plan names (L1). The other three L2 compares itself.
func (r *Run) Revisions(ctx context.Context, _ record.UUID) (loss.Revisions, error) {
	s, err := r.etcd.GetPolicy(ctx)
	return loss.Revisions{Registry: s.Policy.Registry.Revision, Policy: uint64(s.Revision)}, err //nolint:gosec // not negative
}

// Observe is for a rollback the mode of etcd's policy, as no node has a record of an emergency (MakePlan).
func (r *Run) Observe(ctx context.Context, _ record.UUID) (loss.EmergencyState, error) {
	s, err := r.etcd.GetPolicy(ctx)
	return loss.EmergencyState{Member: s.Policy.Mode != coord.Normal}, err
}

// Reserve is L2. It can be made again: etcd finds what an earlier call wrote.
func (r *Run) Reserve(ctx context.Context, _ loss.ReserveRequest) (loss.Reservation, error) {
	if err := r.dir.at("L2 before"); err != nil {
		return loss.Reservation{}, err
	}
	x, err := r.etcd.BeginRollback(ctx, r.request())
	if err != nil {
		return loss.Reservation{}, fmt.Errorf("rollback: L2: %w", err)
	}
	if err := r.dir.at("L2 behind"); err != nil {
		return loss.Reservation{}, err
	}
	raw, err := seal("HOMELABFS-ROLLBACK-RESERVATION/1\n", x.Loss)
	if err != nil {
		return loss.Reservation{}, err
	}
	v := r.next.Volumes[0]
	return loss.Reservation{Revision: uint64(x.Revision), Digest: sum(raw), Generation: v.Generation, //nolint:gosec // above 0
		Namespace: record.NormalNamespace{Registry: r.next.Registry, Generation: v.Generation, Serial: x.Loss.Serial}}, nil
}

// ReleaseHold is the commit of L7. The hold leaves the policy with it.
func (r *Run) ReleaseHold(ctx context.Context, _, _ record.UUID) error {
	if err := r.dir.at("L7 before"); err != nil {
		return err
	}
	if _, err := r.etcd.CommitRollback(ctx, r.commit()); err != nil {
		return fmt.Errorf("rollback: L7: %w", err)
	}
	return r.dir.at("L7 behind")
}

// Preserve is L3: each old directory is shut where it is. What stands for a manifest is the digest of all its files in the statement, as the shut
// begins only if that is still the digest.
func (r *Run) Preserve(ctx context.Context, _ record.UUID, p loss.Preserve) (record.Hash, error) {
	if _, err := r.asks(ctx, r.atOld(StepShut, nil)...); err != nil {
		return record.Hash{}, err
	}
	for _, d := range r.Directories {
		if !d.gone() && d.Node == p.Holder.Node && slices.Contains(d.Launches, p.Holder.Incarnation) {
			return d.Files, nil
		}
	}
	return record.Hash{}, fmt.Errorf("rollback: %w: no directory of launch %s", fsapi.NotFound, p.Holder.Incarnation)
}

// Verify says nothing new: Preserve has read the answers.
func (r *Run) Verify(context.Context, record.UUID, loss.Preserve, record.Hash) error { return nil }

// Exclude is L4: the answer of the shut is for the statement, and the statement is of these launches. Of one that is fenced or gone the plan has all
// that there is.
func (r *Run) Exclude(ctx context.Context, l record.Launch) evidence.Exclusion {
	none := evidence.Exclusion{Launch: l, Route: evidence.RouteNone}
	proofs, err := r.asks(ctx, r.atOld(StepShut, nil)...)
	if err != nil {
		return none
	}
	if slices.Contains(r.Fenced, l) {
		return lifetime(l, r.Active)
	}
	for _, d := range r.Directories {
		has := d.Node == l.Node && slices.Contains(d.Launches, l.Incarnation)
		switch {
		case has && d.gone():
			return lifetime(l, d.Gone)
		case has:
			return lifetime(l, proofs[0])
		case !d.gone():
			proofs = proofs[1:] // one for each order, as in atOld
		}
	}
	return none
}

// Materialize is L5.
func (r *Run) Materialize(ctx context.Context, _ loss.Plan, _ loss.Reservation) (got [2]record.Hash, err error) {
	orders, err := r.atNew(StepView, 2, nil)
	if err != nil {
		return got, err
	}
	proofs, err := r.asks(ctx, orders...)
	if err == nil {
		copy(got[:], proofs)
	}
	return got, err
}

// Write is L6, for both holders at once.
func (r *Run) Write(ctx context.Context, _ record.Launch, open, frame []byte) error {
	s := Start{Open: open, Loss: frame, Predecessors: r.Predecessors}
	if _, err := s.Verify(r.next, r.view); err != nil { // no node would install it
		return err
	}
	raw, err := s.Encode()
	if err != nil {
		return err
	}
	if err := r.dir.put(ctx, startFile, raw); err != nil {
		return err
	}
	orders, err := r.atNew(StepRecord, 2, raw)
	if err != nil {
		return err
	}
	_, err = r.asks(ctx, orders...)
	return err
}

// Read gives what both holders have read back. Write has held their answers to it.
func (r *Run) Read(context.Context, record.Launch) (open, frame []byte, err error) {
	s, _, err := r.start()
	return s.Open, s.Loss, err
}

func (r *Run) start() (Start, []byte, error) {
	raw, ok, err := r.dir.get(startFile)
	if err != nil || !ok {
		return Start{}, nil, errors.Join(err, fmt.Errorf("%w: the record of L6 is not in the directory of the run", ErrStart))
	}
	s, err := DecodeStart(raw)
	return s, raw, err
}

// Retire is the first part of L7.
func (r *Run) Retire(ctx context.Context, frame []byte) error {
	s, raw, err := r.start()
	if err == nil && !bytes.Equal(s.Loss, frame) {
		err = fmt.Errorf("%w: the record in the directory of the run is another one", ErrStart)
	}
	if err != nil {
		return err
	}
	_, err = r.asks(ctx, r.atOld(StepRetire, raw)...)
	return err
}

// Install is the second part of L7, at all three.
func (r *Run) Install(ctx context.Context, in loss.Install) error {
	if h, err := record.NormalAuthorityHash(in.Authority); err != nil || h != r.hash {
		return errors.Join(err, fmt.Errorf("rollback: %w: the machine installs another authority", fsapi.Stale))
	}
	_, raw, err := r.start()
	if err != nil {
		return err
	}
	orders, err := r.atNew(StepAuthority, 3, raw)
	if err != nil {
		return err
	}
	_, err = r.asks(ctx, orders...)
	return err
}

// lineage is what the plan does not carry, and the terms do (loss.Lineage).
type lineage struct{ of *bound }

func (l lineage) Predecessors() []record.NormalAuthority { return l.of.before }

// Successor is the approved one, whatever was reserved: L2 reserves what the terms say.
func (l lineage) Successor(loss.Reservation) record.NormalAuthority { return l.of.next }

func (l lineage) Stream(loss.Reservation) record.OriginStream { return l.of.stream() }

// Promise is never stored. What it needs an exclusion for is the certificate of the cut: the proofs of the launches go into kind 19.
func (l lineage) Promise(old record.NormalAuthority, t record.UUID, res loss.Reservation) record.TransitionPromise {
	h, _ := record.NormalAuthorityHash(old) // bind has made it
	return record.TransitionPromise{Transition: t, PredecessorAuthority: h, RegistryRevision: res.Revision, Epoch: l.of.Terms.Epoch, Term: 1,
		Exclusions: []record.NormalRef{l.of.plan.Cuts[0].Selected.Certificate}}
}
