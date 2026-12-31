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
	"time"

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
	// Kernel reads the machine that this process runs on, anew at each call (launchguard.ReadKernel). Without it no answer rests
	// on a restart of the host. It has to be the machine that the guests run on.
	Kernel func() (Kernel, error)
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
	started     time.Time                 // of this broker process, on the wall clock
	seen        map[record.Hash]time.Time // latest time seen in each open operation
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
	b := &Broker{cfg: cfg, allowRaw: raw, allowDigest: sha256.Sum256(raw), allow: allow, started: cfg.Clock.Now().Round(0), seen: map[record.Hash]time.Time{}}
	if err := CheckPlans(cfg.Plans, allow); err != nil {
		return nil, err
	}
	return b, nil
}

// CheckPlans says whether a broker takes these plans over this allowlist: there is one at least, each is whole and of
// a run of its own, and it names only enrolled guests.
func CheckPlans(plans []Plan, allow codec.Allowlist) error {
	if len(plans) == 0 {
		return fmt.Errorf("%w: no plan", ErrConfig)
	}
	runs := map[record.UUID]bool{}
	for _, p := range plans {
		pin := p.Form == codec.Form1 && p.PlanSHA256 != (record.Hash{}) && p.Plan == (codec.ObjectRef{}) ||
			p.Form == codec.Form2 && p.PlanSHA256 == (record.Hash{}) && p.Plan.Kind == 2
		if !p.Run.Valid() || !p.Recovery.Valid() || !pin || runs[p.Run] || len(p.Targets) == 0 {
			return fmt.Errorf("%w: plan %v", ErrConfig, p.Run)
		}
		runs[p.Run] = true
		vms := map[record.UUID]bool{}
		for _, t := range p.Targets {
			if _, ok := enrolledIn(allow, t.VM); !ok || vms[t.VM] || !validCollateral(t.Collateral) {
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
	return enrolledIn(b.allow, vm)
}

func enrolledIn(allow codec.Allowlist, vm record.UUID) (codec.EnrolledTarget, bool) {
	for _, t := range allow.Targets {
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
// repeats a completed stop. An operation that ends without positive completion
// returns Outcome Unknown with no attestation.
//
// An error comes with an empty Result and is never a proof. What it says about the guest:
//   - ErrStopped: the guest has ended and its launch is revoked, but the look before
//     the proof was refused. The same request asks again; after its time it ends UNKNOWN.
//   - ErrOpen without ErrStopped: a look before the tombstone or the first stop was refused. No
//     stop was sent, but the launch may be revoked. The same request asks again.
//   - Another refusal of a request that was never accepted leaves only an audit record. For a launch that is
//     over by a later start the same request again leaves none.
//   - Any other error, such as of the store, of its records or of ctx, says nothing about
//     the guest: a stop may have been sent. Send the same request again.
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
		pt, err := b.bind(req)
		if err != nil {
			return Result{}, err
		}
		if _, err := b.checkStore(req.Target.VM); err != nil {
			return Result{}, b.refused(err, d, req.Target.VM)
		}
		return b.resume(ctx, raw, d, req, pt)
	case !errors.Is(err, ErrNotFound):
		return Result{}, err
	}
	req, pt, err := b.admit(ctx, raw, d)
	if err != nil {
		return Result{}, b.refused(err, d, req.Target.VM)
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
	return b.resume(ctx, raw, d, req, pt)
}

// refused audits a refusal; contradictory records are an incident, unless eventOf says so.
// Nothing is written beside a record of a newer build or a damaged proof, nor for the same request about a launch that is over once more: a takeover can send
// it at each try for ever, and the broker reads all records at each call.
func (b *Broker) refused(err error, d record.Hash, vm record.UUID) error {
	if errors.Is(err, ErrDamagedProof) {
		return err
	}
	audits, newer := readAudits(b.cfg.Store)
	if errors.Is(newer, ErrNewer) {
		return errors.Join(err, newer)
	}
	ev, detail := b.eventOf(vm, err), err.Error()
	detail = detail[:min(len(detail), maxReason)]
	if errors.Is(err, errOver) && noted(audits, vm, func(a AuditRecord) bool { return a.Event == ev && a.Request == d && a.Detail == detail }) {
		return err
	}
	return errors.Join(err, b.audit(ev, d, vm, 0, detail))
}

// eventOf is the audit event of an error that was met while asking about vm. A tombstone
// write that a kill interrupted before its copy blocks the guest like every incident, until the
// write is finished by hand. But no record relies on it and none was lost, so
// it is recorded as a refusal and says nothing against the launches that ended before.
func (b *Broker) eventOf(vm record.UUID, err error) AuditEvent {
	if !errors.Is(err, ErrIncident) && !errors.Is(err, ErrCorrupt) {
		return EventRefused
	}
	s, ok := b.cfg.Store.(interface{ InspectCopy(record.UUID) error })
	if ok && errors.Is(s.InspectCopy(vm), ErrInterrupted) {
		return EventRefused
	}
	return EventIncident
}

// checkStore cross-checks the records before a stop request relies on them,
// the last ordinal included.
func (b *Broker) checkStore(vm record.UUID) (vmRecords, error) {
	v, err := checkVM(b.cfg.Store, vm)
	if err == nil {
		_, err = readOrdinal(b.cfg.Store, v.ops)
	}
	return v, err
}

// admit runs every check that precedes the first durable action.
func (b *Broker) admit(ctx context.Context, raw []byte, d record.Hash) (codec.Request, PlanTarget, error) {
	req, err := decodeRequest(raw)
	if err != nil {
		return codec.Request{}, PlanTarget{}, err
	}
	pt, err := b.bind(req)
	if err != nil {
		return req, pt, err
	}
	_, refusal := b.look(ctx, req, pt)
	v, err := b.checkStore(req.Target.VM)
	// First, also before what the look says: an inventory of the guest that runs refuses such a launch too, and with another word.
	if err == nil {
		if over := v.over(req.Target); over != nil {
			return req, pt, over
		}
	}
	if refusal != nil {
		return req, pt, refusal
	}
	if err != nil {
		return req, pt, err
	}
	if err := checkConflicts(v.ops, req, d); err != nil {
		return req, pt, err
	}
	return req, pt, nil
}

// errOver refuses a stop for good, whatever the caller does.
var errOver = errors.New("no stop of a launch that is over")

// over refuses a stop of a launch that is over by a later start: it would prove nothing, and its tombstone would revoke the permission of the launch that runs.
func (v vmRecords) over(t codec.Target) error {
	mine, by := v.overBy(t.VM, t.Launch)
	if by == nil {
		return nil
	}
	err := fmt.Errorf("%w: launch %v was started before (audit %d), and another one of the guest since (audit %d): draw new identities, and have them granted if the guest was fenced",
		ErrInhibited, t.Launch.Launch, mine, by.Sequence)
	hint := ""
	if !v.endedByStart(t) { // the later start is of an older guard
		hint = "; if no stop is recorded, only the next start of the guest in another launch, by the present launch guard, proves the end"
	}
	return fmt.Errorf("%w, ask for the recorded one: %w%s", errOver, err, hint)
}

// look asks the inventory and the Authorizer whether the target may be stopped now,
// and returns the names of the documents that say so. Without such a name nobody
// could find a wrong statement afterwards, so it refuses then too.
func (b *Broker) look(ctx context.Context, req codec.Request, pt PlanTarget) (string, error) {
	target, _ := b.enrolled(req.Target.VM)
	inventory, err := b.checkCollateral(ctx, req, target, pt)
	if err != nil {
		return "", err
	}
	authorization, err := b.cfg.Authorizer.Authorize(ctx, req)
	if err != nil {
		return "", fmt.Errorf("%w: authorization: %v", ErrBinding, err)
	}
	evidence := inventory + " " + authorization
	if inventory == "" || authorization == "" || len(evidence) > maxReason {
		return "", fmt.Errorf("%w: the inventory or the authorization names no document, or too long a one", ErrBinding)
	}
	return evidence, nil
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
	return planned(b.cfg.Plans, req)
}

// planned returns what the approved plan of the request's run says of its guest.
func planned(plans []Plan, req codec.Request) (PlanTarget, error) {
	i := slices.IndexFunc(plans, func(p Plan) bool { return p.Run == req.Run })
	if i < 0 {
		return PlanTarget{}, fmt.Errorf("%w: run %v not approved", ErrBinding, req.Run)
	}
	p := plans[i]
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
// volume and every covered view to be enumerated by the plan. It returns the evidence.
func (b *Broker) checkCollateral(ctx context.Context, req codec.Request, t codec.EnrolledTarget, pt PlanTarget) (string, error) {
	found, err := b.cfg.Collateral.Roles(ctx, b.allow, t, req)
	if err != nil {
		return "", fmt.Errorf("%w: inventory of %s: %v", ErrCollateral, t.Name, err)
	}
	planned := map[Role]bool{}
	volumes := map[record.UUID]bool{}
	for _, r := range pt.Collateral {
		planned[r] = true
		if r.Kind <= RoleReplica {
			volumes[r.Subject] = true
		}
	}
	for _, r := range found.Roles {
		if !planned[r] {
			return "", fmt.Errorf("%w: role %d/%v on %s", ErrCollateral, r.Kind, r.Subject, t.Name)
		}
	}
	for _, v := range predecessorVolumes(req) {
		if !volumes[v] {
			return "", fmt.Errorf("%w: predecessor volume %v", ErrCollateral, v)
		}
	}
	for _, v := range req.Views {
		if !planned[Role{Kind: RoleMount, Subject: v}] {
			return "", fmt.Errorf("%w: view %v", ErrCollateral, v)
		}
	}
	return found.Evidence, nil
}

// stored is one durable operation.
type stored struct {
	digest record.Hash
	req    codec.Request
	state  opState
	open   bool
}

// checkConflicts refuses a reused nonce, any request for a VM with an open
// operation and a new request for a launch that a completed stop revoked.
func checkConflicts(ops []stored, req codec.Request, d record.Hash) error {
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
	if len(detail) > maxReason {
		detail = detail[:maxReason]
	}
	return appendAudit(b.cfg.Store, AuditRecord{Event: ev, Request: d, VM: vm, Attempts: attempts, Time: wireTime(b.cfg.Clock.Now()), Detail: detail})
}

// appendAudit gives a the next number and makes it durable.
func appendAudit(s Store, a AuditRecord) error {
	names, err := auditNames(s)
	if err != nil {
		return err
	}
	a.Sequence = uint64(len(names)) + 1
	raw, err := encodeAudit(a)
	if err != nil {
		return err
	}
	return s.Put(auditPath(a.Sequence), raw)
}

// Audit returns every audit record in sequence order.
func (b *Broker) Audit() ([]AuditRecord, error) { return readAudits(b.cfg.Store) }
