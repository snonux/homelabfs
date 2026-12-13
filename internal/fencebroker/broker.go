package fencebroker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Config is one broker process. Key must be the allowlist's attestation
// key; HostBoot is the pinned management-host boot identity and Boot this
// broker process's boot identity.
type Config struct {
	Profile    Profile
	Store      Store
	Executor   Executor
	Collateral Collateral
	Authorizer Authorizer
	Clock      Clock
	Key        ed25519.PrivateKey
	HostBoot   record.UUID
	Boot       record.UUID
	Plans      []Plan
}

// Broker is the native-vm-stop-v1 broker state machine. Every operation,
// launch check and recovery authorization is serialized under one lock, the
// launcher/inhibition lock of the policy. It is safe for concurrent use.
type Broker struct {
	mu          sync.Mutex
	cfg         Config
	allowRaw    []byte
	allowDigest record.Hash
	allow       codec.Allowlist
}

// New checks the configuration and loads the allowlist from the store. Any
// profile other than ProfileNative is refused.
func New(cfg Config) (*Broker, error) {
	if cfg.Profile != ProfileNative {
		return nil, fmt.Errorf("%w: profile %d", ErrProfile, cfg.Profile)
	}
	if cfg.Store == nil || cfg.Executor == nil || cfg.Collateral == nil || cfg.Authorizer == nil || cfg.Clock == nil ||
		len(cfg.Key) != ed25519.PrivateKeySize || !cfg.HostBoot.Valid() || !cfg.Boot.Valid() || len(cfg.Plans) == 0 {
		return nil, fmt.Errorf("%w: missing dependency, key or identity", ErrConfig)
	}
	raw, err := cfg.Store.Get(AllowlistPath)
	if err != nil {
		return nil, fmt.Errorf("%w: allowlist: %v", ErrConfig, err)
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: allowlist: %v", ErrConfig, err)
	}
	for _, t := range allow.Targets {
		if !slices.Contains(codec.EnrolledNames, t.Name) {
			return nil, fmt.Errorf("%w: target %q", ErrTarget, t.Name)
		}
	}
	if !bytes.Equal(cfg.Key.Public().(ed25519.PublicKey), allow.AttestationKey[:]) {
		return nil, fmt.Errorf("%w: key is not the allowlist attestation key", ErrConfig)
	}
	b := &Broker{cfg: cfg, allowRaw: raw, allowDigest: sha256.Sum256(raw), allow: allow}
	if err := b.checkPlans(); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *Broker) checkPlans() error {
	runs := map[record.UUID]bool{}
	for _, p := range b.cfg.Plans {
		pin := p.Form == codec.Form1 && p.PlanSHA256 != (record.Hash{}) && p.Plan == (codec.ObjectRef{}) ||
			p.Form == codec.Form2 && p.PlanSHA256 == (record.Hash{}) && p.Plan.Kind == 2
		if !p.Run.Valid() || !p.Recovery.Valid() || !pin || runs[p.Run] || len(p.Targets) == 0 {
			return fmt.Errorf("%w: plan %v", ErrConfig, p.Run)
		}
		runs[p.Run] = true
		vms := map[record.UUID]bool{}
		for _, t := range p.Targets {
			if _, ok := b.enrolled(t.VM); !ok || vms[t.VM] || !validCollateral(t.Collateral) {
				return fmt.Errorf("%w: plan %v target %v", ErrConfig, p.Run, t.VM)
			}
			vms[t.VM] = true
		}
	}
	return nil
}

func validCollateral(v []Role) bool {
	seen := map[Role]bool{}
	for _, r := range v {
		if !r.valid() || seen[r] {
			return false
		}
		seen[r] = true
	}
	return len(v) > 0
}

func (b *Broker) enrolled(vm record.UUID) (codec.EnrolledTarget, bool) {
	for _, t := range b.allow.Targets {
		if t.VM == vm {
			return t, true
		}
	}
	return codec.EnrolledTarget{}, false
}

// decodeRequest accepts a form-1 or form-2 request.
func decodeRequest(raw []byte) (codec.Request, error) {
	r, err := codec.DecodeRequest(raw, codec.Form1)
	if errors.Is(err, codec.ErrWrongForm) {
		r, err = codec.DecodeRequest(raw, codec.Form2)
	}
	return r, err
}

// Submit verifies a stop request and runs or resumes its one durable
// operation. An identical request resumes the stored operation and never
// repeats a completed stop. A refused request returns an error and leaves
// only an audit record. An operation that ends without positive completion
// returns Outcome Unknown with no attestation.
func (b *Broker) Submit(ctx context.Context, raw []byte) (Result, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	d := sha256.Sum256(raw)
	stored, err := b.cfg.Store.Get(requestPath(d))
	switch {
	case err == nil:
		if !bytes.Equal(stored, raw) {
			return Result{}, fmt.Errorf("%w: stored request differs from its digest", ErrCorrupt)
		}
		req, err := decodeRequest(raw)
		if err != nil {
			return Result{}, fmt.Errorf("%w: stored request: %v", ErrCorrupt, err)
		}
		if _, err := b.bind(req); err != nil {
			return Result{}, err
		}
		return b.resume(ctx, raw, d, req)
	case !errors.Is(err, ErrNotFound):
		return Result{}, err
	}
	req, err := b.admit(ctx, raw, d)
	if err != nil {
		ev := EventRefused
		if errors.Is(err, ErrIncident) {
			ev = EventIncident
		}
		return Result{}, errors.Join(err, b.audit(ev, d, req.Target.VM, 0, err.Error()))
	}
	if err := b.cfg.Store.Put(requestPath(d), raw); err != nil {
		return Result{}, err
	}
	if _, err := b.loadState(d); err != nil {
		return Result{}, err
	}
	if err := b.audit(EventAccepted, d, req.Target.VM, 0, ""); err != nil {
		return Result{}, err
	}
	return b.resume(ctx, raw, d, req)
}

// admit runs every check that precedes the first durable action.
func (b *Broker) admit(ctx context.Context, raw []byte, d record.Hash) (codec.Request, error) {
	req, err := decodeRequest(raw)
	if err != nil {
		return codec.Request{}, err
	}
	pt, err := b.bind(req)
	if err != nil {
		return req, err
	}
	target, _ := b.enrolled(req.Target.VM)
	if err := b.checkCollateral(ctx, req, target, pt); err != nil {
		return req, err
	}
	if err := b.cfg.Authorizer.Authorize(ctx, req); err != nil {
		return req, fmt.Errorf("%w: authorization: %v", ErrBinding, err)
	}
	if err := b.checkConflicts(req, d); err != nil {
		return req, err
	}
	return req, b.guardPresent(req.Target.VM)
}

// bind checks the request against the policy, the allowlist and one
// approved plan, and returns the plan's entry for the target VM.
func (b *Broker) bind(req codec.Request) (PlanTarget, error) {
	if req.PolicySHA256 != codec.PolicyDigest() {
		return PlanTarget{}, fmt.Errorf("%w: policy digest", ErrBinding)
	}
	if req.AllowlistSHA256 != b.allowDigest {
		return PlanTarget{}, fmt.Errorf("%w: allowlist digest", ErrTarget)
	}
	t, ok := b.enrolled(req.Target.VM)
	if !ok || t.Node != req.Target.Launch.Node {
		return PlanTarget{}, fmt.Errorf("%w: VM %v node %v", ErrTarget, req.Target.VM, req.Target.Launch.Node)
	}
	i := slices.IndexFunc(b.cfg.Plans, func(p Plan) bool { return p.Run == req.Run })
	if i < 0 {
		return PlanTarget{}, fmt.Errorf("%w: run %v not approved", ErrBinding, req.Run)
	}
	p := b.cfg.Plans[i]
	if p.Recovery != req.Recovery || p.Form != req.Form || p.PlanSHA256 != req.Form1.PlanSHA256 || p.Plan != req.Form2.Plan {
		return PlanTarget{}, fmt.Errorf("%w: recovery, form or plan digest", ErrBinding)
	}
	j := slices.IndexFunc(p.Targets, func(pt PlanTarget) bool { return pt.VM == req.Target.VM })
	if j < 0 {
		return PlanTarget{}, fmt.Errorf("%w: VM %v not eligible in run %v", ErrTarget, req.Target.VM, req.Run)
	}
	return p.Targets[j], nil
}

func predecessorVolumes(req codec.Request) []record.UUID {
	var v []record.UUID
	for _, a := range req.Form1.Predecessors {
		v = append(v, a.Volume)
	}
	for _, a := range req.Form2.FencePredecessors {
		v = append(v, a.Volume)
	}
	return v
}

// checkCollateral requires every role found on the VM, every predecessor
// volume and every covered view to be enumerated by the plan.
func (b *Broker) checkCollateral(ctx context.Context, req codec.Request, t codec.EnrolledTarget, pt PlanTarget) error {
	roles, err := b.cfg.Collateral.Roles(ctx, t)
	if err != nil {
		return fmt.Errorf("%w: inventory of %s: %v", ErrCollateral, t.Name, err)
	}
	planned := map[Role]bool{}
	volumes := map[record.UUID]bool{}
	for _, r := range pt.Collateral {
		planned[r] = true
		if r.Kind <= RoleReplica {
			volumes[r.Subject] = true
		}
	}
	for _, r := range roles {
		if !planned[r] {
			return fmt.Errorf("%w: role %d/%v on %s", ErrCollateral, r.Kind, r.Subject, t.Name)
		}
	}
	for _, v := range predecessorVolumes(req) {
		if !volumes[v] {
			return fmt.Errorf("%w: predecessor volume %v", ErrCollateral, v)
		}
	}
	for _, v := range req.Views {
		if !planned[Role{Kind: RoleMount, Subject: v}] {
			return fmt.Errorf("%w: view %v", ErrCollateral, v)
		}
	}
	return nil
}

// stored is one durable operation.
type stored struct {
	digest record.Hash
	req    codec.Request
	state  opState
	open   bool
}

// operations lists every durable operation. A request without a state
// record is open (crash between the two writes).
func (b *Broker) operations() ([]stored, error) {
	names, err := b.cfg.Store.List("ops/")
	if err != nil {
		return nil, err
	}
	var out []stored
	for _, name := range names {
		d, ok := requestDigestOf(name)
		if !isRequestPath(name) || !ok {
			continue
		}
		raw, err := b.cfg.Store.Get(name)
		if err != nil {
			return nil, err
		}
		req, err := decodeRequest(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, name, err)
		}
		op := stored{digest: d, req: req, open: true}
		if sb, err := b.cfg.Store.Get(statePath(d)); err == nil {
			if op.state, err = decodeState(sb); err != nil {
				return nil, err
			}
			op.open = !op.state.Step.terminal()
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		out = append(out, op)
	}
	return out, nil
}

// checkConflicts refuses a reused nonce, any request for a VM with an open
// operation and a new request for a launch that a completed stop revoked.
func (b *Broker) checkConflicts(req codec.Request, d record.Hash) error {
	ops, err := b.operations()
	if err != nil {
		return err
	}
	for _, op := range ops {
		switch {
		case op.digest == d:
		case op.req.Nonce == req.Nonce:
			return fmt.Errorf("%w: nonce reused by request %x", ErrConflict, op.digest[:8])
		case op.req.Target.VM != req.Target.VM:
		case op.open:
			return fmt.Errorf("%w: VM has open operation %x", ErrConflict, op.digest[:8])
		case op.state.Step == StepCompleted && op.req.Target.Launch == req.Target.Launch:
			return fmt.Errorf("%w: launch already stopped by %x", ErrConflict, op.digest[:8])
		}
	}
	return nil
}

func (b *Broker) audit(ev AuditEvent, d record.Hash, vm record.UUID, attempts uint8, detail string) error {
	names, err := b.cfg.Store.List("audit/")
	if err != nil {
		return err
	}
	if len(detail) > maxReason {
		detail = detail[:maxReason]
	}
	seq := uint64(len(names)) + 1
	a, err := encodeAudit(AuditRecord{Sequence: seq, Event: ev, Request: d, VM: vm, Attempts: attempts, Time: wireTime(b.cfg.Clock.Now()), Detail: detail})
	if err != nil {
		return err
	}
	return b.cfg.Store.Put(auditPath(seq), a)
}

// Audit returns every audit record in sequence order.
func (b *Broker) Audit() ([]AuditRecord, error) {
	names, err := b.cfg.Store.List("audit/")
	if err != nil {
		return nil, err
	}
	out := make([]AuditRecord, 0, len(names))
	for _, n := range names {
		raw, err := b.cfg.Store.Get(n)
		if err != nil {
			return nil, err
		}
		a, err := decodeAudit(raw)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}
