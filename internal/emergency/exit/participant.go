package exit

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/rejoin"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// NodeState is one node's durable exit state in its control root (the store
// that keeps promise and counter floors; D7). Barred only grows.
type NodeState struct {
	Held           map[em.ObjectRef]em.PairReceipt // F receipts by checkpoint
	Barred         []em.UUID
	ModeInstall    []em.RecordRef
	NormalRequired bool
	Exit           em.UUID
	Committed      *em.ObjectRef // kind 17
	Control        *em.ObjectRef // the EXIT_COMMITTED record, kind 4
}

func (s NodeState) clone() NodeState {
	out := s
	out.Held = make(map[em.ObjectRef]em.PairReceipt, len(s.Held))
	for k, v := range s.Held {
		out.Held[k] = v
	}
	out.Barred = slices.Clone(s.Barred)
	out.ModeInstall = slices.Clone(s.ModeInstall)
	return out
}

// NodeStore keeps a node's NodeState; Save is durable when it returns.
type NodeStore interface {
	Load(ctx context.Context) (NodeState, error)
	Save(ctx context.Context, s NodeState) error
}

// MemNodeStore is the in-memory NodeStore of simulations. It survives a
// Participant restart (a new Participant over the same store).
type MemNodeStore struct {
	mu sync.Mutex
	s  NodeState
}

// Load implements NodeStore.
func (m *MemNodeStore) Load(context.Context) (NodeState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.s.clone(), nil
}

// Save implements NodeStore.
func (m *MemNodeStore) Save(_ context.Context, s NodeState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.s = s.clone()
	return nil
}

// ParticipantConfig binds one pair node's exit participant: its exact
// launch, its durable control-root store, its normal3 authorizer, and the
// fresh sequencer and verifier a successor A seeds (InstallLocal). Ready,
// when set, observes ServingReady.
type ParticipantConfig struct {
	Self      em.NodeLaunch
	Store     NodeStore
	Authz     transition.LocalAuthorizer
	Sequencer transition.ReplacedSeeder
	Verifier  transition.Truster
	Ready     func(em.NodeLaunch)
}

// Participant is the node side of exit. It answers only requests addressed
// to its exact launch; a restart is a new Participant (and launch) over the
// same store, which keeps every durable decision and drops readiness.
type Participant struct {
	cfg     ParticipantConfig
	mu      sync.Mutex
	serving bool
}

// NewParticipant validates the configuration.
func NewParticipant(cfg ParticipantConfig) (*Participant, error) {
	if cfg.Self.Validate() != nil || cfg.Store == nil || cfg.Authz == nil {
		return nil, errors.New("exit: incomplete participant configuration")
	}
	return &Participant{cfg: cfg}, nil
}

func (p *Participant) addressed(to em.NodeLaunch) error {
	if to != p.cfg.Self {
		return fmt.Errorf("%w: %x/%x is not %x/%x", ErrIncarnation, to.Node[:2], to.Incarnation[:2],
			p.cfg.Self.Node[:2], p.cfg.Self.Incarnation[:2])
	}
	return nil
}

// Hold durably stores F of one closure (the checkpoint object and the
// covered cut) and returns the receipt.
func (p *Participant) Hold(ctx context.Context, r HoldRequest) (em.PairReceipt, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.addressed(r.To); err != nil {
		return em.PairReceipt{}, err
	}
	ck, err := registry.ObjectRefOf(r.Checkpoint)
	if err != nil {
		return em.PairReceipt{}, err
	}
	if _, err := em.DecodeCheckpointObject(r.Checkpoint, minor); err != nil {
		return em.PairReceipt{}, fmt.Errorf("%w: %w", ErrReceipt, err)
	}
	s, err := p.cfg.Store.Load(ctx)
	if err != nil {
		return em.PairReceipt{}, err
	}
	if rc, ok := s.Held[ck]; ok {
		return rc, nil
	}
	if s.NormalRequired {
		return em.PairReceipt{}, fmt.Errorf("%w: no new hold after NORMAL_REQUIRED", ErrNormalRequired)
	}
	rc := em.PairReceipt{Node: p.cfg.Self, Durable: slices.Clone(r.Cut), Objects: []em.ObjectRef{ck}, Checkpoint: ck}
	if s.Held == nil {
		s.Held = map[em.ObjectRef]em.PairReceipt{}
	}
	s.Held[ck] = rc
	return rc, p.cfg.Store.Save(ctx, s)
}

// Install installs the successor authorities: it persists the exclusion
// set, installs every authority through transition.InstallLocal (behind
// the exclusion set), writes (A) or copies (B) the MODE_INSTALL vector and
// persists NORMAL_REQUIRED, then answers one receipt per held checkpoint.
func (p *Participant) Install(ctx context.Context, r InstallRequest) (InstallAnswer, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.addressed(r.To); err != nil {
		return InstallAnswer{}, err
	}
	prep, auths, err := checkInstall(r)
	if err != nil {
		return InstallAnswer{}, err
	}
	s, err := p.cfg.Store.Load(ctx)
	if err != nil {
		return InstallAnswer{}, err
	}
	if s.NormalRequired && s.Exit != r.Exit {
		return InstallAnswer{}, fmt.Errorf("%w: NORMAL_REQUIRED of exit %x is installed", ErrInstall, s.Exit[:4])
	}
	s.Barred = unionUUIDs(s.Barred, prep.Barred)
	if err := p.cfg.Store.Save(ctx, s); err != nil {
		return InstallAnswer{}, err
	}
	if err := p.installAuthorities(r, s.Barred, auths); err != nil {
		return InstallAnswer{}, err
	}
	vector, err := p.modeInstall(r, s, auths)
	if err != nil {
		return InstallAnswer{}, err
	}
	if s.NormalRequired && !reflect.DeepEqual(s.ModeInstall, vector) {
		return InstallAnswer{}, fmt.Errorf("%w: another MODE_INSTALL vector is installed", ErrInstall)
	}
	s.ModeInstall, s.NormalRequired, s.Exit = vector, true, r.Exit
	if err := p.cfg.Store.Save(ctx, s); err != nil {
		return InstallAnswer{}, err
	}
	return p.answer(s), nil
}

// checkInstall decodes the ExitPrepare and requires the authority objects
// to be exactly its tag-3 successors.
func checkInstall(r InstallRequest) (em.ExitPrepare, []record.NormalAuthority, error) {
	prep, err := em.DecodeExitPrepareObject(r.Prepare, minor)
	if err != nil {
		return em.ExitPrepare{}, nil, fmt.Errorf("%w: %w", ErrInstall, err)
	}
	refs, err := successorRefs(r.Authorities)
	if err != nil {
		return em.ExitPrepare{}, nil, err
	}
	if prep.Exit != r.Exit || !reflect.DeepEqual(refs, prep.Successors) {
		return em.ExitPrepare{}, nil, fmt.Errorf("%w: authorities are not the ExitPrepare successors", ErrInstall)
	}
	var out []record.NormalAuthority
	for _, b := range r.Authorities {
		a, err := record.DecodeNormalAuthority(b)
		if err != nil {
			return em.ExitPrepare{}, nil, fmt.Errorf("%w: %w", ErrInstall, err)
		}
		out = append(out, a)
	}
	return prep, out, nil
}

// barredAuthz refuses every expected launch of a barred node.
type barredAuthz struct {
	transition.LocalAuthorizer
	barred []em.UUID
}

func (b barredAuthz) ExpectIncarnation(l record.Launch) error {
	if slices.Contains(b.barred, em.UUID(l.Node)) {
		return fmt.Errorf("%w: %x", ErrBarred, l.Node[:4])
	}
	return b.LocalAuthorizer.ExpectIncarnation(l)
}

func (p *Participant) installAuthorities(r InstallRequest, barred []em.UUID, auths []record.NormalAuthority) error {
	self := rlaunch(p.cfg.Self)
	roles := transition.Roles{Local: self, Authz: barredAuthz{p.cfg.Authz, barred}, Sequencer: p.cfg.Sequencer, Verifier: p.cfg.Verifier}
	if len(r.Promises) != len(auths) {
		return fmt.Errorf("%w: %d promises for %d authorities", ErrInstall, len(r.Promises), len(auths))
	}
	for i, a := range auths {
		if a.Sequencer != self && a.OwnerPartner != self {
			return fmt.Errorf("%w: successor does not name this launch", ErrInstall)
		}
		inst := transition.Installation{Attempt: record.UUID(r.Exit), Authority: a, Promise: r.Promises[i],
			Expected: []record.Launch{a.Sequencer, a.OwnerPartner}}
		if _, err := transition.InstallLocal(roles, inst); err != nil {
			return fmt.Errorf("%w: %w", ErrInstall, err)
		}
	}
	return nil
}

// modeInstall is the vector of one MODE_INSTALL frame per successor volume,
// the next frame of the volume's emergency stream after F. A writes it; B
// copies it, so B's vector must be the identical one. The frame bytes are
// the EW1 journal writer's; here the frame identity is a digest of the
// exit and the position.
func (p *Participant) modeInstall(r InstallRequest, s NodeState, auths []record.NormalAuthority) ([]em.RecordRef, error) {
	var out []em.RecordRef
	for _, a := range auths {
		for _, v := range a.Volumes {
			pos, ok := heldPosition(s, em.UUID(v.Volume))
			if !ok {
				return nil, fmt.Errorf("%w: F of volume %x is not held here", ErrInstall, v.Volume[:4])
			}
			pos.Sequence++
			h := sha256.Sum256(fmt.Appendf(nil, "hfs-em16-mode-install\x00%x%x%d", r.Exit, pos.Volume, pos.Sequence))
			out = append(out, em.RecordRef{Encoding: em.EncodingV2, Protection: em.ProtectionEmergency,
				Frame: em.FrameRefV1{StreamKind: em.StreamOwner, Position: pos, SHA256: h}})
		}
	}
	slices.SortFunc(out, func(a, b em.RecordRef) int { return compareUUID(a.Frame.Position.Volume, b.Frame.Position.Volume) })
	isA := slices.ContainsFunc(auths, func(a record.NormalAuthority) bool { return a.Sequencer == rlaunch(p.cfg.Self) })
	if r.ModeInstall == nil && !isA {
		return nil, fmt.Errorf("%w: B copies A's MODE_INSTALL vector", ErrInstall)
	}
	if r.ModeInstall != nil && !reflect.DeepEqual(r.ModeInstall, out) {
		return nil, fmt.Errorf("%w: MODE_INSTALL vector is not a byte-exact copy", ErrInstall)
	}
	return out, nil
}

func heldPosition(s NodeState, v em.UUID) (em.Position, bool) {
	for _, rc := range s.Held {
		for _, d := range rc.Durable {
			if d.Volume == v {
				return d, true
			}
		}
	}
	return em.Position{}, false
}

// answer is one receipt per held checkpoint proving the vector durable.
func (p *Participant) answer(s NodeState) InstallAnswer {
	ans := InstallAnswer{ModeInstall: slices.Clone(s.ModeInstall)}
	var durable []em.Position
	for _, r := range s.ModeInstall {
		durable = append(durable, r.Frame.Position)
	}
	var cks []em.ObjectRef
	for ck := range s.Held {
		cks = append(cks, ck)
	}
	cks = addRefs(nil, cks...)
	for _, ck := range cks {
		ans.Receipts = append(ans.Receipts, em.PairReceipt{Node: p.cfg.Self, Durable: durable,
			Records: slices.Clone(s.ModeInstall), Objects: []em.ObjectRef{ck}, Checkpoint: ck})
	}
	return ans
}

// Protect is the emergency local-only completion check: refused once the
// node persisted NORMAL_REQUIRED (l.667), whatever happens to the exit.
func (p *Participant) Protect(ctx context.Context) error {
	s, err := p.cfg.Store.Load(ctx)
	if err != nil {
		return err
	}
	if s.NormalRequired {
		return ErrNormalRequired
	}
	return nil
}

// Commit durably records the published EXIT_COMMITTED record and its
// ExitCommitted object after checking that they carry this node's vector
// and receipt.
func (p *Participant) Commit(ctx context.Context, r CommitRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.addressed(r.To); err != nil {
		return err
	}
	s, err := p.cfg.Store.Load(ctx)
	if err != nil {
		return err
	}
	ctl, ec, ctlRef, ecRef, err := decodeCommit(r)
	if err != nil {
		return err
	}
	if !s.NormalRequired || s.Exit != r.Exit || ec.Exit != r.Exit ||
		!reflect.DeepEqual(ec.NormalRequired, s.ModeInstall) || !reflect.DeepEqual(ctl.NormalRequired, s.ModeInstall) ||
		!slices.ContainsFunc(ec.Receipts, func(rc em.PairReceipt) bool { return rc.Node == p.cfg.Self }) {
		return fmt.Errorf("%w: EXIT_COMMITTED does not carry this node's NORMAL_REQUIRED", ErrGated)
	}
	s.Committed, s.Control = &ecRef, &ctlRef
	return p.cfg.Store.Save(ctx, s)
}

func decodeCommit(r CommitRequest) (em.Control, em.ExitCommitted, em.ObjectRef, em.ObjectRef, error) {
	fail := func(err error) (em.Control, em.ExitCommitted, em.ObjectRef, em.ObjectRef, error) {
		return em.Control{}, em.ExitCommitted{}, em.ObjectRef{}, em.ObjectRef{}, fmt.Errorf("%w: %w", ErrGated, err)
	}
	ctl, err := em.DecodeControlObject(r.Control, minor)
	if err != nil {
		return fail(err)
	}
	ec, err := em.DecodeExitCommittedObject(r.Committed, minor)
	if err != nil {
		return fail(err)
	}
	ctlRef, err := registry.ObjectRefOf(r.Control)
	if err != nil {
		return fail(err)
	}
	ecRef, err := registry.ObjectRefOf(r.Committed)
	if err != nil {
		return fail(err)
	}
	if ctl.Phase != em.PhaseExitCommitted || ctl.Exit == nil || *ctl.Exit != ecRef {
		return fail(errors.New("record is not this EXIT_COMMITTED"))
	}
	return ctl, ec, ctlRef, ecRef, nil
}

// Release opens this node's workload gates (ServingReady) only when it
// durably holds NORMAL_REQUIRED and EXIT_COMMITTED of this exit.
func (p *Participant) Release(ctx context.Context, to em.NodeLaunch, exit em.UUID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.addressed(to); err != nil {
		return err
	}
	s, err := p.cfg.Store.Load(ctx)
	if err != nil {
		return err
	}
	if !s.NormalRequired || s.Committed == nil || s.Exit != exit {
		return fmt.Errorf("%w: EXIT_COMMITTED is not durable at this node", ErrGated)
	}
	if !p.serving && p.cfg.Ready != nil {
		p.cfg.Ready(p.cfg.Self)
	}
	p.serving = true
	return nil
}

// Serving reports ServingReady of this launch.
func (p *Participant) Serving() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.serving
}

// Admit is the exclusion check every launch passes before any session data,
// in every role: a node of the durable exclusion set is refused, whatever
// authority, epoch, coordination state or credential it presents.
func (p *Participant) Admit(ctx context.Context, l record.Launch) error {
	s, err := p.cfg.Store.Load(ctx)
	if err != nil {
		return err
	}
	if slices.Contains(s.Barred, em.UUID(l.Node)) {
		return fmt.Errorf("%w: %x", ErrBarred, l.Node[:4])
	}
	return nil
}

// Rejoin starts the RC15 rejoin machine for a returning known member after
// exit (M02). A barred node is refused before the machine starts; only a
// later explicit membership transition can clear it.
func (p *Participant) Rejoin(ctx context.Context, e rejoin.Entry) (*rejoin.Rejoin, error) {
	if err := p.Admit(ctx, e.Self); err != nil {
		return nil, err
	}
	return rejoin.Begin(e)
}

func unionUUIDs(a, b []em.UUID) []em.UUID {
	out := slices.Clone(a)
	for _, u := range b {
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, compareUUID)
	return out
}
