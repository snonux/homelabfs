//go:build linux || freebsd

package controlledruntime

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"git.buetow.org/homelabfs/internal/controlledvalidation"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"git.buetow.org/homelabfs/internal/viewcontrol"
)

// Facts binds installed guest observations, actual native callbacks and complete
// retained controller/service sources. It supplies no recovery or VM fence.
//
// retirement holds the operator public key the enrollment was signed with
// and the enrollment hash, with which these Facts verify a retired fence's
// signature themselves (task fh4) instead of trusting the tombstone.
type Facts struct {
	service    *fsservice.Service
	enrollment viewcontrol.Enrollment
	admissions []*Admission
	restart    *Restart
	retirement retirementAuthority
}

// retirementAuthority verifies retirement tombstones (task fh4).
type retirementAuthority struct {
	operator       ed25519.PublicKey
	enrollmentHash string
}

// factsFence is one Fenced row. Retired is the tombstone of an operator
// retirement (viewcontrol fenced_retirement.go, task fh4); a missing or
// null Retired is an unretired fence, as for the controller.
type factsFence struct {
	Recall, Phase string
	Sequence      uint64
	Fence         uint64
	Retired       *struct{ Signature []byte }
	// Revoked lists the observation leases an unstopped fence deactivated
	// (viewcontrol unstopped_fence.go, task w35).
	Revoked []string
}

// factsLease is one ledger lease revision. Targeted (viewcontrol
// leaseState, task je4) marks a lease every holder of which acquired it as
// an observation: of a view installed at its target, or (task xf4) of a
// cacheless view granted the target by advance, which serves nothing under
// the lease until it adopts it. Either way the lease owns no PTE.
type factsLease struct {
	Lease    guestbridge.ViewLease
	Active   bool
	Targeted bool
}

// factsLedger decodes the protected viewcontrol ledger (schema
// viewcontrol.LedgerSchema, or viewcontrol.LedgerSchemaFenced when it
// holds a fenced session; viewcontrol.ValidLedgerSchema). Fences holds per-domain fences; read them only
// through viewcontrol.DomainFence, since a domain without an entry is at 1.
type factsLedger struct {
	Recovery bool
	Schema   int
	Fences   map[string]uint64
	// Cuts names the retained source cuts (task c45): since the cut store
	// the ledger value holds only their references, and
	// viewcontrol.VerifyRetainedSources checks them against the
	// controller's own cuts. Only their number is read here.
	Cuts    map[string]json.RawMessage
	Domains map[string]struct {
		Domain   guestbridge.Capability
		Sequence uint64
	}
	Leases       map[string]factsLease
	Reservations map[string]struct {
		Reservation               guestbridge.DirtyReservation
		Status, Recall, TicketKey string
		Call                      *guestbridge.Call
		Entry                     json.RawMessage
	}
	Tickets map[string]struct {
		Scope                     guestbridge.Context
		Request                   guestbridge.Ticket
		Operation                 string
		Payload, Current, Initial json.RawMessage
	}
	// Recall.Domain is empty for an all-domain recall and names the one
	// participating session of a domain-scoped READ recall (viewcontrol
	// recall_scope.go).
	Recall *struct {
		ID, Phase, Inventory, Closure, Domain string
		Events, Acks, Manifests               map[string]json.RawMessage
	}
	// Fenced names the sessions the controller fenced as stalled recall
	// participants (viewcontrol participant_fence.go, task 0a4). They were
	// dropped from the recall and get no event again. validFenced checks
	// every entry against AckArchive and Fences before the participant
	// check may leave the session out; a retired entry (factsFence) is
	// verified against the operator signature and the rows it left.
	Fenced     map[string]factsFence
	AckArchive map[string]string
}

type physicalACK struct {
	Domain    guestbridge.Capability  `json:"domain"`
	Sequence  uint64                  `json:"sequence"`
	Recall    string                  `json:"recall"`
	Phase     string                  `json:"phase"`
	Authority string                  `json:"authority_hash"`
	Closure   string                  `json:"closure_hash"`
	Inventory string                  `json:"inventory_hash"`
	Session   string                  `json:"session"`
	Manifest  json.RawMessage         `json:"manifest"`
	Target    *guestbridge.ViewTarget `json:"target"`
}

var _ controlledvalidation.Facts = (*Facts)(nil)
var _ viewcontrol.Facts = (*Facts)(nil)

// NewFacts requires a measured, still-live complete inventory for every domain.
// No callback or claimed JSON can stand in for ObserveAdmission's private owner.
// operator is the public key the enrollment's operator signature verifies
// with; it is also the only key a fenced-session retirement is accepted from.
// The caller must pass the same key as viewcontrol.Config.Operator (Assemble
// and Restart do): NewFacts cannot check it, and a different key fails closed
// (every physical check after a retirement would refuse the ledger).
func NewFacts(ctx context.Context, service *fsservice.Service, enrollment viewcontrol.Enrollment, operator ed25519.PublicKey, admissions []*Admission) (*Facts, error) {
	if service == nil || len(admissions) == 0 || len(admissions) > 64 || len(enrollment.Domains) == 0 || len(operator) != ed25519.PublicKeySize {
		return nil, fsapi.Invalid
	}
	raw, err := json.Marshal(enrollment)
	if err != nil {
		return nil, err
	}
	var owned viewcontrol.Enrollment
	if err = json.Unmarshal(raw, &owned); err != nil {
		return nil, err
	}
	for _, domain := range owned.Domains {
		if domain.Protocol == nil || !runtimeProtocol(*domain.Protocol) || !domain.Profile.Disposable {
			return nil, fsapi.Permission
		}
	}
	f := &Facts{service: service, enrollment: owned, admissions: append([]*Admission(nil), admissions...), retirement: retirementAuthority{operator: bytes.Clone(operator), enrollmentHash: hashBytes(raw)}}
	if err = f.CheckEnrollment(ctx, enrollment); err != nil {
		return nil, err
	}
	return f, nil
}

// Check rechecks the exact original provider scope and actual sealed service.
func (f *Facts) Check(ctx context.Context, e controlledvalidation.Enrollment) error {
	for _, expected := range f.enrollment.Domains {
		if sameJSON(expected, e) {
			if err := f.checkScope(ctx, e.Scope); err != nil {
				return err
			}
			journal, err := f.service.ControlledJournalInfo(ctx, e.Profile)
			if err != nil {
				return err
			}
			if journal != e.Journal || f.service.FrontendInfo().Generation != e.ServingGeneration {
				return fsapi.Stale
			}
			return nil
		}
	}
	return fsapi.Permission
}

// CheckEnrollment checks all original domains, including old stopped owners.
func (f *Facts) CheckEnrollment(ctx context.Context, enrollment viewcontrol.Enrollment) error {
	if !sameJSON(enrollment, f.enrollment) || f.service.State() != fsservice.Serving {
		return fsapi.Permission
	}
	count := 0
	seen := map[string]bool{}
	for _, admission := range f.admissions {
		if admission == nil {
			return fsapi.Permission
		}
		admission.mu.Lock()
		domains := append([]guestbridge.Context(nil), admission.installed.Admission.Domains...)
		admission.mu.Unlock()
		for _, scope := range domains {
			if seen[scope.Session] {
				return fsapi.Permission
			}
			seen[scope.Session] = true
			count++
			found := false
			for _, expected := range enrollment.Domains {
				if expected.Scope == scope {
					found = true
				}
			}
			if !found || admission.check(scope) != nil {
				return fsapi.Permission
			}
			expected, ok := f.protocol(scope)
			admission.mu.Lock()
			actual := admission.installed.Admission.Protocols[scope.Session]
			admission.mu.Unlock()
			if !ok || expected != actual {
				return fsapi.Permission
			}
		}
	}
	if count != len(enrollment.Domains) {
		return fsapi.Permission
	}
	for _, domain := range enrollment.Domains {
		if err := f.Check(ctx, domain); err != nil {
			return err
		}
	}
	return nil
}

// Authorize requires Service.Execute's private observation and independently
// rechecks its actual native process/controller. Credential/grant Unix policy
// remains in the bridge/service; source/physical facts remain separate below.
// The checked operation and payload must be the observed request's, except
// for the inner CALL of a claim resumed under the guest's outer QUERY: that
// one needs the provider's QUERY continuation for exactly that claim's
// never-prepared original (controlledvalidation/query_continuation.go, any
// opcode since task o84; before it only cleanup opcodes, which parked every
// other WouldBlock-admitted claim until the guest's QUERY window ended).
func (f *Facts) Authorize(ctx context.Context, scope guestbridge.Context, op string, raw json.RawMessage) error {
	observed, ok := guestbridge.VerifiedRequest(ctx)
	if !ok || observed.Scope != scope || observed.Protocol == nil || !f.matchesProtocol(scope, *observed.Protocol) {
		return fsapi.Permission
	}
	if observed.Operation != op || observed.PayloadHash != hashBytes(raw) {
		if controlledvalidation.VerifyQueryContinuation(ctx, f.service, f, scope, op, raw) != nil {
			return fsapi.Permission
		}
	}
	return f.authorizeNative(ctx, scope, observed)
}

// CheckPhysical accepts ACKs only when the fixed read-only observer measured the
// same admitted kernel's completed exact phase before this dispatch. All source
// bytes and all ledger obligations are checked synchronously without source RPC.
func (f *Facts) CheckPhysical(ctx context.Context, scope guestbridge.Context, op string, raw, ledger json.RawMessage) error {
	if op != "VIEW_CANCEL" {
		if err := f.Authorize(ctx, scope, op, raw); err != nil {
			// A query may resume only the exact protected release selected by
			// this controller. The actual outer/native observation stays intact.
			if viewcontrol.VerifyPhysicalContinuation(ctx, f.service, f, scope, op, raw) != nil {
				return err
			}
			observed, _ := guestbridge.VerifiedRequest(ctx)
			if err := f.authorizeNative(ctx, scope, observed); err != nil {
				return err
			}
		}
	}
	l, err := f.ledger(ctx, ledger)
	if err != nil {
		return err
	}
	if err = l.refuseFenced(scope); err != nil {
		return err
	}
	if op == "VIEW_ACK" {
		return f.checkACK(ctx, scope, raw, l)
	}
	if op == "VIEW_CANCEL" {
		return f.checkCancellation(ctx, scope, raw, l)
	}
	if op == "VIEW_RELEASE" {
		return l.checkRelease(scope, raw)
	}
	if op != "VIEW_RETIRE" {
		return fsapi.Unsupported
	}
	return l.checkRetire(scope, raw)
}

// checkRetire: retirement cannot clear an active physical or dirty owner.
// The controller's actual STOP/install/reopen loop closes these first. A
// refused retirement only leaves the guest's protected ticket floor where it
// is.
//
// The refusal is viewcontrol.ErrRetirementHeld, which the controller answers
// BLOCKED (task km4). It was a bare WouldBlock, which the transport retried
// without ever answering the cell; but the guest waits for the reply (up to
// its 30 s exchange deadline, holding session->retirement and its cleanup
// worker), so in zq3-r22 (R22-1) one child's VIEW_RETIRE beside another
// process's active observation lease blocked m0.
//
// gn4 (zq3-r24 R24-1): an active lease refused only the retirement of its
// own credentials' families. Until gn4 any active lease of the domain
// refused every retirement. In r24 the 1024-group access child held its own
// observation lease while its next release ticket was charged, so the
// released tickets of the T1 process and children 1 and 2 (12 VIEW_RELEASE
// tickets, about 321 MB of m0's 512 MiB guest control lane) could not be
// retired and the charge failed ENOSPC.
//
// hp4 (zq3-r25 R25-1): the lease rule is per ticket, as the controller's
// retirementBlocked: only a retired-range ticket that is a GRANTED
// acquisition (viewcontrol.GrantedLeaseID) of a still active lease refuses.
// Those are the tickets a holder may still use; a shared lease stays active
// until its last holder released it. An inactive lease never refused, before
// hp4 either. In r25 the per-credential rule still refused every
// VIEW_RETIRE of the busy T1 process: the guest releases an observation's
// lease asynchronously, often only after the process's next observation
// has acquired its own, so a lease of T1's credentials was active whenever
// they arrived, and its 13 answered VIEW_RELEASE tickets filled m0's
// control lane.
//
// The checked range is every ledger ticket of the retired family (scope,
// anchor, nonce, credentials) numbered up to through; tickets at or below
// the floor were checked when the floor moved. An open dirty reservation
// still refuses domain-wide.
func (l factsLedger) checkRetire(scope guestbridge.Context, raw json.RawMessage) error {
	var r struct {
		Anchor, Nonce string
		Credentials   guestbridge.Credentials
		Through       uint64
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	credentials := viewcontrol.CredentialDigest(r.Credentials)
	for _, t := range l.Tickets {
		if t.Scope != scope || t.Request.Anchor != r.Anchor || t.Request.Nonce != r.Nonce ||
			t.Request.Number > r.Through || viewcontrol.CredentialDigest(t.Request.Credentials) != credentials {
			continue
		}
		id := viewcontrol.GrantedLeaseID(t.Current)
		if lease, ok := l.Leases[id]; id != "" && ok && lease.Active {
			return viewcontrol.ErrRetirementHeld
		}
	}
	for _, reservation := range l.Reservations {
		if reservation.Reservation.Scope == scope && reservation.Status != "CLOSED" {
			return viewcontrol.ErrRetirementHeld
		}
	}
	return nil
}

// checkRelease certifies the physical closure of exactly the lease a
// VIEW_RELEASE names (raw is its original payload), not of its whole domain.
//
// A release asserts that this lease owns no PTE, mapping or dirty byte any
// more. That is proven per lease: its lineage (every revision; a renewal keeps
// the old revision's mappings under the new one) is inactive, its lineage
// holds no open reservation, and a recall of its domain completed after the
// grant (lease fence below the domain fence). The fence alone shows that: a
// lease's fence is the domain fence at its grant, and a recall covering this
// domain admits no acquisition or renewal from it (viewcontrol
// recallHoldsLease, pinned by TestScopedRecallHoldsOwnDomain), so no lease of
// the domain is granted between its STOPPED and its fence advance. Leases deactivate only through a recall's observed
// STOPPED (quiesceParticipants), the release itself, or a renewal (whose
// active sibling the lineage check catches); cancelling a grant is refused by
// checkCancellation. The advanced fence proves the fixed observer measured
// this domain's STOPPED and REOPENED after the grant, and the guest never
// republishes under a lease of a stale fence.
// The guest also independently refuses a RELEASED lease it still publishes
// (hfs_lease_release_locked).
//
// One kind of lease needs no recall since the grant (task je4, viewcontrol
// observation_release.go): a Targeted DOMAIN READ lease, i.e. a guest
// observation lease. A DOMAIN lease never authorizes a PTE or mapping (guest
// mappings fault under PAGE leases), a READ lease owns no dirty byte, and the
// guest revokes the observation's lease object under view->lock before it
// queues the release (hfs_mmap_end), so there is no physical state for a
// recall to close; the reservation and lineage checks below still apply.
// The host already accepts that guest guarantee for every non-last holder of
// a DOMAIN lease (task q84). An untargeted (target:null discovery) or
// renewed DOMAIN lease, and every PAGE, OBJECT or EXCLUSIVE_DIRTY lease,
// still needs the advanced fence. A lease granted by guest-requested advance
// (task xf4, viewcontrol advance.go; its ledger row also carries Advance) is
// such a Targeted DOMAIN READ lease too. The controller releases it without
// a recall even when the cut moved past its target, and nothing here
// compares the target with the current cut: the argument above holds for a
// DOMAIN lease on any cut, so it needs no separate field or check.
//
// Newer leases of the same domain are deliberately not consulted (task g84):
// each holds its own authority, keeps it after this release, and still needs
// its own recall before its own release. Refusing while any lease of the
// domain was active deadlocked the guest, which serializes a mount's releases
// on one cleanup worker: the older release waited for the newer lease, whose
// release was queued behind it, until the 30 s exchange timeout failed the
// mount's view control.
func (l factsLedger) checkRelease(scope guestbridge.Context, raw json.RawMessage) error {
	var r struct {
		Lease guestbridge.ViewLease `json:"lease"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return fsapi.Invalid
	}
	saved, ok := l.Leases[r.Lease.ID]
	if !ok || saved.Lease.Scope != scope || !sameJSON(saved.Lease, r.Lease) {
		return fsapi.Stale
	}
	if saved.Lease.Fence >= viewcontrol.DomainFence(l.Fences, scope.Session) && !observationLease(saved) {
		return fsapi.WouldBlock // no completed recall since the grant
	}
	for _, lease := range l.Leases {
		if lease.Active && sameLineage(lease.Lease, r.Lease) {
			return fsapi.WouldBlock
		}
	}
	for _, reservation := range l.Reservations {
		owner, known := l.Leases[reservation.Reservation.LeaseID]
		// An open reservation of an unknown lease could be this lineage's.
		if reservation.Status != "CLOSED" && (!known || sameLineage(owner.Lease, r.Lease)) {
			return fsapi.WouldBlock
		}
	}
	return nil
}

// observationLease reports whether l is a guest observation lease, whose
// release is certified without a recall since its grant (task je4): DOMAIN
// access, READ mode, and every holder acquired it with its own target as the
// expected target.
func observationLease(l factsLease) bool {
	return l.Targeted && l.Lease.Access.Kind == "DOMAIN" && l.Lease.Mode == "READ"
}

// sameLineage mirrors viewcontrol's lineage: a lease and all its renewals
// differ only in ID and revision.
func sameLineage(a, b guestbridge.ViewLease) bool {
	a.ID, a.Revision = "", 0
	b.ID, b.Revision = "", 0
	return sameJSON(a, b)
}

// CheckRecovery only permits a genuinely initial empty controller. Live seals
// disappear on persistent reopen; full C9 reconstruction/exclusion is mandatory
// for every existing physical owner. Nothing here fabricates a positive fence.
func (f *Facts) CheckRecovery(ctx context.Context, enrollment viewcontrol.Enrollment, raw json.RawMessage) error {
	if err := f.CheckEnrollment(ctx, enrollment); err != nil {
		return err
	}
	l, err := f.ledger(ctx, raw)
	if err != nil {
		return err
	}
	if f.restart != nil {
		if err := f.restart.checkPhysical(ctx); err != nil {
			return err
		}
		if err := f.restart.checkIdlePhysical(l); err != nil {
			return err
		}
		return f.restart.controller.CheckCut(raw)
	}
	if !l.initialEmpty() {
		return fsapi.Unavailable
	}
	return nil
}

// initialEmpty reports whether l is an empty initial controller ledger, the
// only one a crash reopen without a barriered restart may recover: no
// fences, retained cuts, domains, leases, reservations, tickets or recall.
func (l factsLedger) initialEmpty() bool {
	return len(l.Fences) == 0 && len(l.Cuts)+len(l.Domains)+len(l.Leases)+len(l.Reservations)+len(l.Tickets) == 0 && l.Recall == nil
}

// CheckUnadopted checks the complete universal exclusion set against actual
// retained reservations and the measured admitted kernel STOP/adoption barrier.
func (f *Facts) CheckUnadopted(ctx context.Context, u viewcontrol.Unadopted) error {
	if !sameJSON(u.Enrollment, f.enrollment) {
		return fsapi.Permission
	}
	if err := f.Authorize(ctx, u.Scope, "VIEW_ACK", u.Acknowledgement); err != nil {
		return err
	}
	l, err := f.ledger(ctx, u.Ledger)
	if err != nil {
		return err
	}
	if viewcontrol.DomainFence(l.Fences, u.Scope.Session) != u.OldFence || l.Recall == nil || hashBytes(l.Recall.Events[u.Scope.Session]) != hashBytes(u.Event) {
		return fsapi.Stale
	}
	if err = f.checkACK(ctx, u.Scope, u.Acknowledgement, l); err != nil {
		return err
	}
	var ack physicalACK
	if json.Unmarshal(u.Acknowledgement, &ack) != nil || ack.Phase != "STOPPED" {
		return fsapi.Permission
	}
	var manifest struct{ Entries []json.RawMessage }
	if json.Unmarshal(ack.Manifest, &manifest) != nil {
		return fsapi.Invalid
	}
	included := map[string]bool{}
	for _, entry := range manifest.Entries {
		var r struct{ Reservation string }
		if json.Unmarshal(entry, &r) != nil || included[r.Reservation] {
			return fsapi.Stale
		}
		saved, ok := l.Reservations[r.Reservation]
		if !ok || saved.Reservation.Scope != u.Scope || saved.Call == nil || saved.Status != "FROZEN" || saved.Recall != ack.Recall || !sameJSON(saved.Entry, entry) {
			return fsapi.Stale
		}
		included[r.Reservation] = true
	}
	omitted := map[string]guestbridge.DirtyReservation{}
	for _, r := range l.Reservations {
		if r.Reservation.Scope != u.Scope || r.Status == "CLOSED" || included[r.Reservation.ID] {
			continue
		}
		if r.Call != nil || r.Status != "RESERVED" && r.Status != "RESERVING" && r.Status != "CANCELLING" {
			return fsapi.Stale
		}
		omitted[r.Reservation.ID] = r.Reservation
	}
	if len(omitted) != len(u.Omitted) {
		return fsapi.Stale
	}
	for _, r := range u.Omitted {
		saved, ok := omitted[r.ID]
		if !ok || !sameJSON(saved, r) {
			return fsapi.Stale
		}
		delete(omitted, r.ID)
	}
	return nil
}

func (f *Facts) authorizeNative(ctx context.Context, scope guestbridge.Context, observed guestbridge.CommandObservation) error {
	if observed.Scope != scope || observed.Protocol == nil || !f.matchesProtocol(scope, *observed.Protocol) {
		return fsapi.Permission
	}
	if err := f.checkScope(ctx, scope); err != nil {
		return err
	}
	a := f.admission(scope)
	if a == nil || observed.Native.Endpoint != a.endpoint {
		return fsapi.Permission
	}
	return a.supervisor.Verify(ctx, observed.Native, observed.Controller)
}

func (f *Facts) checkScope(ctx context.Context, scope guestbridge.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a := f.admission(scope)
	if a == nil {
		return fsapi.Permission
	}
	return a.check(scope)
}
func (f *Facts) admission(scope guestbridge.Context) *Admission {
	for _, a := range f.admissions {
		if a == nil {
			continue
		}
		a.mu.Lock()
		found := false
		for _, enrolled := range a.installed.Admission.Domains {
			if enrolled == scope {
				found = true
			}
		}
		a.mu.Unlock()
		if found {
			return a
		}
	}
	return nil
}
func (f *Facts) ledger(ctx context.Context, raw json.RawMessage) (factsLedger, error) {
	var l factsLedger
	if err := f.CheckEnrollment(ctx, f.enrollment); err != nil {
		return l, err
	}
	if len(raw) > f.enrollment.Bounds.LedgerBytes || json.Unmarshal(raw, &l) != nil || !viewcontrol.ValidLedgerSchema(l.Schema, len(l.Fenced)) || l.Fences == nil || !l.validFenced(raw, f.retirement) {
		return l, fsapi.Invalid
	}
	if err := viewcontrol.VerifyRetainedSources(ctx, f.service, raw); err != nil {
		return l, err
	}
	for session, domain := range l.Domains {
		if domain.Domain.Scope.Session != session || f.admission(domain.Domain.Scope) == nil {
			return l, fsapi.Stale
		}
	}
	for _, lease := range l.Leases {
		if !sameJSON(l.Domains[lease.Lease.Scope.Session].Domain, lease.Lease.Domain) {
			return l, fsapi.Stale
		}
	}
	for _, r := range l.Reservations {
		if f.admission(r.Reservation.Scope) == nil || l.Domains[r.Reservation.Scope.Session].Domain.Token == "" {
			return l, fsapi.Stale
		}
	}
	if l.Recall != nil && !l.recallParticipantsComplete() {
		return l, fsapi.Stale
	}
	return l, nil
}

// validFenced verifies every fence instead of trusting the entry, so a bad
// ledger row cannot make these Facts certify a recall that silently leaves
// out a live domain: the session is registered, its STOPPED of the recall it
// was fenced in is in the AckArchive (the controller fences only after that
// physically certified STOPPED), its fence is still the one recorded at the
// fence (a fenced domain never completes a recall again), and the current
// recall issued it no event. A retired fence (task fh4) no longer has its
// archived STOPPED; it must instead carry the operator's signature over its
// exact row for this enrollment and leave no row of its scope behind
// (validRetired), so a tombstone can never hide a live session's state.
func (l factsLedger) validFenced(raw json.RawMessage, a retirementAuthority) bool {
	for session, f := range l.Fenced {
		d, ok := l.Domains[session]
		if !ok || f.Recall == "" || viewcontrol.DomainFence(l.Fences, session) != f.Fence {
			return false
		}
		if f.Retired == nil && !viewcontrol.ArchivedStopped(l.AckArchive, d.Domain.Scope, f.Recall) && !l.validUnstopped(session, f) {
			return false
		}
		if f.Retired != nil && !validRetired(raw, session, f, d.Domain.Scope, a) {
			return false
		}
		if l.Recall != nil && len(l.Recall.Events[session]) != 0 {
			return false
		}
	}
	return true
}

// validUnstopped accepts an unretired fence without an archived STOPPED
// (viewcontrol unstopped_fence.go, task w35, zq3-r38 R38-3): the controller
// fences a participant silent in RECALL only when all it held were
// observation leases, which it revokes in the same write. The Facts check
// that independently: the fence was made in RECALL, the session has no
// open reservation, and every revoked lease still in the ledger is an
// inactive observation lease (Targeted DOMAIN READ) of that session. A
// fenced session's every later request is refused (refuseFenced), so
// nothing is certified for it again.
func (l factsLedger) validUnstopped(session string, f factsFence) bool {
	if f.Phase != "RECALL" {
		return false
	}
	for _, r := range l.Reservations {
		if r.Status != "CLOSED" && r.Reservation.Scope.Session == session {
			return false
		}
	}
	for _, id := range f.Revoked {
		lease, ok := l.Leases[id]
		if ok && (lease.Active || lease.Lease.Scope.Session != session || !viewcontrol.ObservationLease(lease.Lease, lease.Targeted)) {
			return false
		}
	}
	return true
}

// validRetired verifies a retirement tombstone independently of the
// controller: the operator's signature over the statement viewcontrol
// builds for this exact row and enrollment, and the rows it must have
// released, by the same check the controller applies
// (viewcontrol.RetiredScopeClean on the same raw ledger).
func validRetired(raw json.RawMessage, session string, f factsFence, scope guestbridge.Context, a retirementAuthority) bool {
	statement := viewcontrol.NewFencedRetirement(a.enrollmentHash, session, f.Recall, f.Phase, f.Sequence, f.Fence)
	return statement.Verify(a.operator, f.Retired.Signature) && viewcontrol.RetiredScopeClean(raw, scope)
}

// refuseFenced refuses every physical check for a fenced session, retired
// (task fh4) or not. The controller refuses such a session before it gets
// here (viewcontrol participant_fence.go); these Facts refuse it on their
// own too, so nothing of a fenced scope is ever certified again.
func (l factsLedger) refuseFenced(scope guestbridge.Context) error {
	if _, fenced := l.Fenced[scope.Session]; fenced {
		return viewcontrol.ErrSessionFenced
	}
	return nil
}

// recallParticipantsComplete requires an event for exactly the recall's
// participants: every registered domain for an all-domain recall, and only
// the named registered domain for a scoped one, minus the fenced sessions
// (task 0a4): the controller drops a stalled participant only after its
// observed STOPPED and with nothing undrained, and never issues it an event
// again. A fenced session's ACKs are refused by the controller before they
// reach these Facts.
func (l factsLedger) recallParticipantsComplete() bool {
	participants := map[string]bool{}
	for session := range l.Domains {
		if _, fenced := l.Fenced[session]; fenced {
			continue
		}
		if l.Recall.Domain == "" || session == l.Recall.Domain {
			participants[session] = true
		}
	}
	if (l.Recall.Domain != "" && len(participants) == 0) || len(l.Recall.Events) != len(participants) {
		return false
	}
	for session := range participants {
		if len(l.Recall.Events[session]) == 0 {
			return false
		}
	}
	return true
}
func (f *Facts) checkACK(_ context.Context, scope guestbridge.Context, raw json.RawMessage, l factsLedger) error {
	var ack physicalACK
	if json.Unmarshal(raw, &ack) != nil || l.Recall == nil || ack.Session != scope.Session || ack.Recall != l.Recall.ID || ack.Inventory != l.Recall.Inventory || ack.Closure != l.Recall.Closure || ack.Authority != scope.AuthorityHash || ack.Domain.Scope != scope {
		return fsapi.Stale
	}
	var event struct {
		Sequence uint64
		Domain   guestbridge.Capability
		Phase    string
		Target   *guestbridge.ViewTarget
	}
	issued := l.Recall.Events[scope.Session]
	if json.Unmarshal(issued, &event) != nil || event.Sequence != ack.Sequence || !sameJSON(event.Domain, ack.Domain) {
		return fsapi.Stale
	}
	phase := map[string]string{"STOPPED": "RECALL", "INSTALLED_DRAIN": "INSTALL_DRAIN", "DRAINED": "INSTALL_DRAIN", "INSTALLED_FINAL": "INSTALL_FINAL", "REOPENED": "REOPEN"}[ack.Phase]
	if phase == "" || event.Phase != phase || !sameJSON(event.Target, ack.Target) {
		return fsapi.Stale
	}
	// The installed observation is either the probe Producer.Prepare ran for
	// this ACK or a recent one that already recorded these exact ACK bytes
	// (Admission.measuredACK). mu is never held across a probe, so this only
	// waits for in-memory work.
	a := f.admission(scope)
	if a == nil {
		return fsapi.Permission
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, observation := range a.installed.Admission.Observations {
		if observation.Scope == scope && observation.Fence == viewcontrol.DomainFence(l.Fences, scope.Session) && observation.Phase == ack.Phase && observation.EventHash == hashBytes(issued) && observation.AcknowledgementHash == hashBytes(raw) {
			return nil
		}
	}
	// The fixed observer has not measured this exact phase (yet). The
	// controller answers BLOCKED, bounded, rather than a permanent refusal.
	return viewcontrol.ErrNotObserved
}
func (f *Facts) checkCancellation(ctx context.Context, scope guestbridge.Context, original json.RawMessage, l factsLedger) error {
	var r struct {
		Request guestbridge.Ticket `json:"request"`
	}
	if json.Unmarshal(original, &r) != nil {
		return fsapi.Invalid
	}
	actual, err := canonicalJSON(map[string]any{"request": r.Request})
	if err != nil {
		return err
	}
	if err = f.Authorize(ctx, scope, "VIEW_CANCEL", actual); err != nil {
		return err
	}
	for _, ticket := range l.Tickets {
		if ticket.Scope != scope || !sameJSON(ticket.Request, r.Request) || !sameJSON(ticket.Payload, original) {
			continue
		}
		var reply struct {
			Status      string
			Lease       *guestbridge.ViewLease
			Reservation *guestbridge.DirtyReservation
		}
		if json.Unmarshal(ticket.Current, &reply) != nil {
			return fsapi.Invalid
		}
		if reply.Status == "BLOCKED" || reply.Status == "PENDING" {
			return nil
		}
		// A previously granted owner needs separately observed stopped exclusion;
		// a plain CANCEL request carries no physical acknowledgement.
		return fsapi.WouldBlock
	}
	return fsapi.Stale
}

func (f *Facts) protocol(scope guestbridge.Context) (guestbridge.Protocol, bool) {
	for _, domain := range f.enrollment.Domains {
		if domain.Scope == scope && domain.Protocol != nil {
			return *domain.Protocol, true
		}
	}
	return guestbridge.Protocol{}, false
}
func (f *Facts) matchesProtocol(scope guestbridge.Context, p guestbridge.Protocol) bool {
	expected, ok := f.protocol(scope)
	return ok && expected == p
}
func runtimeProtocol(p guestbridge.Protocol) bool {
	return guestbridge.IsControlledProtocol(p)
}
