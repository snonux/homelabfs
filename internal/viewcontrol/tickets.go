package viewcontrol

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/controlledvalidation"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

type request struct {
	Request guestbridge.Ticket      `json:"request"`
	Domain  guestbridge.Capability  `json:"domain"`
	Access  guestbridge.ViewAccess  `json:"access"`
	Mode    string                  `json:"mode"`
	Target  *guestbridge.ViewTarget `json:"target"`
	// Advance is VIEW_ACQUIRE's optional "advance": true (task xf4,
	// advance.go); the bridge schema refuses false and every other use.
	Advance        bool                   `json:"advance"`
	Lease          guestbridge.ViewLease  `json:"lease"`
	Description    guestbridge.Capability `json:"description"`
	Offset, Length uint64
	Number         guestbridge.ClaimNumber      `json:"claim_number"`
	Reservation    guestbridge.DirtyReservation `json:"reservation"`
	Recall, Data   string
	Claim          guestbridge.Claim
}

// ExchangeView protects every admission and its immutable initial response.
// Queries observe separately protected current outcomes; cancellation has its
// own stable reply and never rewrites the original admission lineage.
func (c *Controller) ExchangeView(ctx context.Context, scope guestbridge.Context, op string, raw json.RawMessage) (json.RawMessage, error) {
	if err := c.CheckRequest(ctx, scope, op, raw); err != nil {
		return nil, err
	}
	protocol, ok := c.scopeProtocol(scope)
	if !ok {
		return nil, fsapi.Permission
	}
	envelope, err := canonical(guestbridge.Command{Cell: 1, Context: scope, Protocol: &protocol, Op: op, Payload: raw})
	if err != nil {
		return nil, err
	}
	if _, err = guestbridge.DecodeCommandVersion(envelope, uint16(protocol.BridgeMinor)); err != nil {
		return nil, err
	}
	if !c.mu.TryLock() {
		return nil, fsapi.WouldBlock
	}
	defer c.mu.Unlock()
	if _, sealed := c.state.Terminal[scope.Session]; sealed {
		return nil, fsapi.Permission
	}
	if c.isFenced(scope.Session) {
		return nil, ErrSessionFenced // participant_fence.go
	}
	if c.closed.Load() || c.poisoned.Load() || c.state.Recovery {
		return nil, fsapi.Unavailable
	}
	if op == "VIEW_RETIRE" {
		var req retirement
		if err = json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if !c.validFamily(scope, req.Anchor, req.Nonce, "") {
			return nil, fsapi.Permission
		}
		return c.retire(ctx, scope, raw)
	}
	var r request
	if err = json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if !c.validFamily(scope, r.Request.Anchor, r.Request.Nonce, op) {
		return nil, fsapi.Permission
	}
	key, familyKey := ticketKeys(scope, r.Request)
	f := c.state.Families[familyKey]
	saved, exists := c.state.Tickets[key]
	// A number at or below the floor is retired and never admitted again:
	// numbers are monotone per family and the family is never deleted
	// (live mode drops only exited processes' families; their gate in
	// liveNewFamily refuses what a fresh row would admit).
	if r.Request.Number <= f.Floor {
		return c.retiredAnswer(op, r.Request, saved, exists, raw)
	}
	if exists {
		if !queryOrCancel(op) && (saved.Operation != op || !bytes.Equal(saved.Payload, raw)) {
			return nil, fsapi.Stale
		}
		if saved, err = c.resumeClosures(ctx, key, saved); err != nil {
			return nil, err
		}
	}
	if queryOrCancel(op) {
		if !exists {
			return nil, fsapi.Permission
		}
		return c.queryOrCancelTicket(ctx, scope, op, raw, key, saved)
	}
	if exists {
		return c.replayAdmission(ctx, scope, op, r, key, saved)
	}
	return c.admitNew(ctx, scope, op, r, raw, key, familyKey)
}

// retiredAnswer answers any op on a retired number. Its row is recycled at
// retirement (recycling.go), so retiredReply decides what a replay gets; a
// tombstone of a ledger written before task q64 still answers from its row
// until the next VIEW_RETIRE recycles it.
func (c *Controller) retiredAnswer(op string, ticket guestbridge.Ticket, saved ticketState, exists bool, raw json.RawMessage) (json.RawMessage, error) {
	if exists {
		return c.reply(saved, "RETIRED_ID", nil, nil, nil)
	}
	return c.retiredReply(op, ticket, raw)
}

// resumeClosures finishes an interrupted declined-gap or reservation closure
// of an existing ticket under its original binding and returns the ticket.
func (c *Controller) resumeClosures(ctx context.Context, key string, saved ticketState) (ticketState, error) {
	if saved.DeclinedGap != nil && status(saved.Current) != "CANCELLED" {
		if err := c.finishDeclinedGap(ctx, key, saved); err != nil {
			return saved, err
		}
		saved = c.state.Tickets[key]
	}
	for _, resource := range c.state.Reservations {
		if resource.TicketKey == key && resource.Status == "CANCELLING" {
			if err := c.closeReservation(ctx, resource); err != nil {
				return saved, err
			}
			saved = c.state.Tickets[key]
		}
	}
	return saved, nil
}

// queryOrCancelTicket answers VIEW_QUERY/VIEW_CANCEL of an existing ticket:
// it first admits a never-answered original, then CANCEL protects its
// cancellation outcome and QUERY reevaluates a PENDING outcome (a release
// query may resume its protected physical continuation).
func (c *Controller) queryOrCancelTicket(ctx context.Context, scope guestbridge.Context, op string, raw json.RawMessage, key string, saved ticketState) (json.RawMessage, error) {
	if op == "VIEW_QUERY" {
		var live atomic.Bool
		live.Store(true)
		defer live.Store(false)
		ctx = c.releaseQueryContext(ctx, scope, raw, saved.Request, saved, &live)
	}
	var err error
	if absent(saved.Initial) {
		if saved, err = c.readmit(ctx, scope, key, saved, true); err != nil {
			return nil, err
		}
	}
	if op == "VIEW_CANCEL" {
		return c.cancel(ctx, key, saved)
	}
	if status(saved.Current) == "PENDING" {
		if saved, err = c.readmit(ctx, scope, key, saved, false); err != nil {
			return nil, err
		}
	}
	return bytes.Clone(saved.Current), nil
}

// readmit reruns the original admission of saved and protects the outcome as
// its current reply, and as its initial reply too when initial is set.
func (c *Controller) readmit(ctx context.Context, scope guestbridge.Context, key string, saved ticketState, initial bool) (ticketState, error) {
	var original request
	if err := json.Unmarshal(saved.Payload, &original); err != nil {
		return saved, err
	}
	outcome, err := c.admitTicket(ctx, scope, saved.Operation, original, saved)
	if err != nil {
		return saved, err
	}
	saved = c.state.Tickets[key]
	if initial {
		saved.Initial = outcome
	}
	saved.Current = outcome
	c.state.Tickets[key] = saved
	return saved, c.save()
}

// replayAdmission answers the exact retry of an existing admission: its
// byte-identical initial reply, or the first reply if none was protected.
func (c *Controller) replayAdmission(ctx context.Context, scope guestbridge.Context, op string, r request, key string, saved ticketState) (json.RawMessage, error) {
	if !absent(saved.Initial) {
		return bytes.Clone(saved.Initial), nil
	}
	reply, err := c.admitTicket(ctx, scope, op, r, saved)
	if err != nil {
		return nil, err
	}
	saved = c.state.Tickets[key]
	saved.Initial = reply
	saved.Current = reply
	c.state.Tickets[key] = saved
	if err = c.save(); err != nil {
		return nil, err
	}
	return reply, nil
}

// admitNew allocates the family's next number, charges one identity and
// protects the admission's outcome as its initial and current reply. A
// family's first ticket creates its row, which the session's family bound
// refuses first (family_bound.go, task uv4): before ticketCapacity, which
// may already bind a release credit. In live mode (task vv4,
// family_retirement.go) a new family first meets the dropped-family gate,
// and at the bound the sweep of exited processes' rows, whose drop is saved
// even when the admission is then refused.
func (c *Controller) admitNew(ctx context.Context, scope guestbridge.Context, op string, r request, raw json.RawMessage, key, familyKey string) (json.RawMessage, error) {
	f, known := c.state.Families[familyKey]
	if f.High == ^uint64(0) || r.Request.Number != f.High+1 {
		return nil, fsapi.Stale
	}
	if !known && c.liveFamilies() > 0 {
		if err := c.liveNewFamily(ctx, scope, op, r); err != nil {
			return nil, err
		}
	} else if !known && !c.familyRoom(scope.Session) {
		return nil, ErrFamilyBound
	}
	if err := c.ticketCapacity(scope, op, r); err != nil {
		return nil, err
	}
	saved := ticketState{PayloadHash: digest(map[string]any{"op": op, "payload": raw}), Scope: scope, Request: r.Request, Operation: op, Payload: bytes.Clone(raw)}
	f.High = r.Request.Number
	if f.Scope == nil {
		// The owner outlives the family's tickets, which VIEW_RETIRE recycles.
		owner := scope
		f.Scope = &owner
	}
	if !known {
		// Live mode names the row's process (task vv4); legacy writes nothing.
		f.Process = c.liveProcess(r.Request.Credentials)
	}
	c.state.Families[familyKey] = f
	c.state.Identities++
	c.state.Tickets[key] = saved
	outcome, err := c.admitTicket(ctx, scope, op, r, saved)
	if err != nil {
		// No failure is represented as no effect. Preserve the allocated ticket,
		// including cross-ledger partial reservations, for same-key reconciliation.
		if saveErr := c.save(); saveErr != nil {
			return nil, saveErr
		}
		return nil, err
	}
	saved = c.state.Tickets[key] // freeze may have updated its durable staging data.
	saved.Initial = outcome
	saved.Current = outcome
	c.state.Tickets[key] = saved
	if err = c.save(); err != nil {
		return nil, err
	}
	return bytes.Clone(outcome), nil
}

// CheckResponse verifies exact protected lineage without trusting returned hashes.
func (c *Controller) CheckResponse(ctx context.Context, scope guestbridge.Context, op string, request, response json.RawMessage) error {
	if err := c.CheckRequest(ctx, scope, op, request); err != nil {
		return err
	}
	if !c.mu.TryLock() {
		return fsapi.WouldBlock
	}
	defer c.mu.Unlock()
	if op == "VIEW_RETIRE" {
		var r retirement
		if err := json.Unmarshal(request, &r); err != nil {
			return err
		}
		if !bytes.Equal(c.retirementReply(scope, r), response) {
			return fsapi.Stale
		}
		return nil
	}
	var r struct {
		Request guestbridge.Ticket `json:"request"`
	}
	if err := json.Unmarshal(request, &r); err != nil {
		return err
	}
	if !c.validFamily(scope, r.Request.Anchor, r.Request.Nonce, op) {
		return fsapi.Permission
	}
	key, familyKey := ticketKeys(scope, r.Request)
	saved, ok := c.state.Tickets[key]
	if f, known := c.state.Families[familyKey]; known && r.Request.Number <= f.Floor {
		return c.checkRetiredResponse(op, r.Request, saved, ok, request, response)
	}
	if !ok {
		return fsapi.Permission // unknown: no reply is vouched for
	}
	var expected json.RawMessage
	switch op {
	case "VIEW_QUERY":
		expected = saved.Current
	case "VIEW_CANCEL":
		expected = saved.Cancelled
	default:
		if saved.Operation != op || !bytes.Equal(saved.Payload, request) {
			return fsapi.Stale
		}
		expected = saved.Initial
	}
	if absent(expected) || !bytes.Equal(expected, response) {
		return fsapi.Stale
	}
	return nil
}

// checkRetiredResponse vouches for the one reply a retired number gets: a
// legacy tombstone's RETIRED_ID, or for a recycled number the rights-free
// RETIRED_ID of exactly these request bytes (retiredReply), which proves
// nothing about the earlier admission. A recycled QUERY/CANCEL target has
// no reply to vouch for (Permission).
func (c *Controller) checkRetiredResponse(op string, ticket guestbridge.Ticket, saved ticketState, exists bool, request, response json.RawMessage) error {
	var expected json.RawMessage
	var err error
	switch {
	case exists:
		expected, err = c.reply(saved, "RETIRED_ID", nil, nil, nil)
	case queryOrCancel(op):
		return fsapi.Permission
	default:
		expected, err = c.retiredReply(op, ticket, request)
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(expected, response) {
		return fsapi.Stale
	}
	return nil
}

func (c *Controller) admitTicket(ctx context.Context, scope guestbridge.Context, op string, r request, t ticketState) (json.RawMessage, error) {
	switch op {
	case "VIEW_ACQUIRE":
		return c.acquire(ctx, scope, r, t)
	case "VIEW_RENEW", "VIEW_RELEASE":
		return c.changeLease(ctx, scope, op, r, t)
	case "DIRTY_RESERVE":
		return c.reserve(ctx, scope, r, t)
	case "DIRTY_FREEZE":
		return c.freeze(ctx, scope, r, t)
	default:
		return nil, fsapi.Unsupported
	}
}

func (c *Controller) acquire(ctx context.Context, scope guestbridge.Context, r request, t ticketState) (json.RawMessage, error) {
	d := c.state.Domains[scope.Session]
	if d.Domain.Token != "" && !equal(d.Domain, r.Domain) {
		return nil, fsapi.Stale
	}
	// A recall closes acquisition for its participants and for every
	// EXCLUSIVE_DIRTY request; a READ acquisition from a domain outside a
	// scoped recall proceeds against the stable current cut (recall_scope.go).
	if c.recallHoldsLease(scope.Session, r.Mode) {
		return c.reply(t, "PENDING", nil, nil, nil)
	}
	d.Domain = r.Domain
	c.state.Domains[scope.Session] = d
	if err := c.viewReady(ctx); err != nil {
		return c.reply(t, "PENDING", nil, nil, nil)
	}
	for _, l := range c.state.Leases {
		if l.Active && accessConflict(l.Lease.Access, l.Lease.Mode, r.Access, r.Mode) {
			if err := c.startRecall(ctx, recallTrigger{TriggerAcquireConflict, "VIEW_ACQUIRE", scope.Session}); err != nil {
				return nil, err
			}
			return c.reply(t, "PENDING", nil, nil, nil)
		}
	}
	source, err := c.capture(ctx)
	if err != nil {
		return nil, err
	}
	target := c.target(scope, source)
	stale := r.Target != nil && !equal(*r.Target, target)
	if stale && !c.advanceGrantable(scope, r, t, source, target) {
		return c.expectedMismatch(ctx, scope, r, t, source)
	}
	if err = c.rememberKeyed(keyWith(source, target.Cut.StateHash), source); err != nil {
		return c.blocked(scope, t, BlockedCapacity, BoundSources)
	}
	reply, err := c.grantLease(scope, r, t, target)
	if err == nil && stale && status(reply) == "GRANTED" {
		c.history.advances++ // an advance grant (task xf4), reported in OBSERVE
	}
	return reply, err
}

// expectedMismatch answers an acquisition whose expected target is not the
// current cut and that advanceGrantable does not grant on the current cut
// (task xf4, advance.go): the first time it starts the recall that installs
// the current cut and answers PENDING, and once that recall ran it answers
// BLOCKED for the old expectation. The recall is scoped to the requesting
// domain when mismatchRecallScope proves the peers need nothing from it (no
// open reservation, and every active peer lease Targeted on an observably
// current cut or no peer lease at all; tasks e84 and wf4) and all-domain
// otherwise. While any recall is in progress no recall can start yet, so it
// stays PENDING without spending that one recall; its retry reclassifies
// against the cut it then captures. The BLOCKED is recorded with reason
// BlockedExpectedMismatch in the recall history (task 2h4).
func (c *Controller) expectedMismatch(ctx context.Context, scope guestbridge.Context, r request, t ticketState, current fsservice.ControlledViewSource) (json.RawMessage, error) {
	if t.ExpectedMismatch {
		return c.blocked(scope, t, BlockedExpectedMismatch, "")
	}
	if c.state.Recall != nil {
		return c.reply(t, "PENDING", nil, nil, nil)
	}
	key, _ := ticketKeys(scope, t.Request)
	t.ExpectedMismatch = true
	c.state.Tickets[key] = t
	trigger := recallTrigger{TriggerExpectedTarget, "VIEW_ACQUIRE", scope.Session}
	if err := c.beginRecall(ctx, c.mismatchRecallScope(scope, r, current), trigger); err != nil {
		return nil, err
	}
	return c.reply(t, "PENDING", nil, nil, nil)
}

// grantLease shares the active lease of the same lineage with this ticket as
// one more holder (shareLease, lease_holders.go), or issues the next revision
// of a new lease on target. Both reserve the new holder's release credit
// within the identity and control bounds. acquire grants only when r.Target
// is nil or equals target, or by advance (task xf4, advance.go), so a
// non-nil r.Target marks the holder as an observation of a view installed at
// target (leaseState.Targeted, task je4) or of a cacheless view that adopts
// target. A Targeted DOMAIN READ holder that requested advance marks an
// advancing observation; the lease is Advance while every holder is one
// (leaseState.Advance, ANDed by shareLease). The bridge schema allows
// advance only on such requests; the check here keeps a direct caller from
// marking any other lease Advance.
// A new lineage is BLOCKED once Revisions holds Bounds.Identities lineages
// (lineageCapacity): reopen refuses a ledger beyond that bound. grantFits is
// the single capacity gate for both paths (advance condition 6 calls it too),
// so the bounds checked here and by advanceGrantable cannot drift apart.
// A BLOCKED is recorded with reason BlockedCapacity and the bound grantBound
// names (task 2h4).
func (c *Controller) grantLease(scope guestbridge.Context, r request, t ticketState, target guestbridge.ViewTarget) (json.RawMessage, error) {
	lease := c.leaseFor(scope, r, target)
	targeted := r.Target != nil
	advance := r.Advance && targeted && r.Access.Kind == "DOMAIN" && r.Mode == "READ"
	if bound := c.grantBound(lease); bound != "" {
		return c.blocked(scope, t, BlockedCapacity, bound)
	}
	for id, existing := range c.state.Leases {
		if existing.Active && sameLineage(existing.Lease, lease) {
			return c.shareLease(scope, id, existing, t, targeted, advance)
		}
	}
	lineage := lineageID(lease)
	high := c.state.Revisions[lineage]
	lease.Revision = high + 1
	c.state.Revisions[lineage] = lease.Revision
	c.state.LineageFences[lineage] = lineageFence{Session: scope.Session, Fence: lease.Fence}
	lease.ID = objectID(lease)
	c.state.Leases[lease.ID] = leaseState{Lease: lease, Active: true, ReleaseCredit: true, Targeted: targeted, Advance: advance, Process: c.liveProcess(r.Request.Credentials)}
	return c.reply(t, "GRANTED", &lease, nil, nil)
}

// leaseFor is the lease (revision 1, no ID yet) that grantLease issues or
// shares for request r of scope on target.
func (c *Controller) leaseFor(scope guestbridge.Context, r request, target guestbridge.ViewTarget) guestbridge.ViewLease {
	return guestbridge.ViewLease{Scope: scope, Domain: r.Domain, Access: r.Access, CredentialHash: digest(r.Request.Credentials), Mode: r.Mode, Target: target, Fence: c.fence(scope.Session), Revision: 1}
}

// grantFits reports, without side effects, whether grantLease has the
// capacity to grant lease: one more holder's release credit within the
// control and identity bounds for a shared active lineage; for a new
// revision also room in the lease table, an unexhausted revision counter
// and, for a new lineage, room in Revisions (lineageCapacity). grantLease
// answers BLOCKED exactly when it does not fit; advanceGrantable consults it
// first so a full bound sends a stale advance request to the recall path
// instead (task xf4, advance.go).
func (c *Controller) grantFits(lease guestbridge.ViewLease) bool { return c.grantBound(lease) == "" }

// grantBound is grantFits naming the first bound that does not fit (Bound*,
// blocked_reasons.go), or "" when the grant fits; the order of the checks is
// the order grantFits always had, and it has no side effects.
func (c *Controller) grantBound(lease guestbridge.ViewLease) string {
	if !c.controlCapacity(1) {
		return BoundControl
	}
	if !c.identityCapacity(1) {
		return BoundIdentity
	}
	for _, existing := range c.state.Leases {
		if existing.Active && sameLineage(existing.Lease, lease) {
			return ""
		}
	}
	high, known := c.state.Revisions[lineageID(lease)]
	switch {
	case len(c.state.Leases) >= c.config.Authorization.Enrollment.Bounds.Identities:
		return BoundLeases
	case high == ^uint64(0):
		return BoundRevisions
	case !known && !c.lineageCapacity():
		return BoundLineages
	}
	return ""
}

func (c *Controller) changeLease(ctx context.Context, scope guestbridge.Context, op string, r request, t ticketState) (json.RawMessage, error) {
	old, ok := c.state.Leases[r.Lease.ID]
	if !ok || !equal(old.Lease, r.Lease) || old.Lease.Scope != scope || old.Lease.CredentialHash != digest(r.Request.Credentials) {
		return nil, fsapi.Permission
	}
	if op == "VIEW_RENEW" {
		return c.renewLease(r, t, old)
	}
	return c.releaseLease(ctx, scope, op, r, t, old)
}

// renewLease issues the next revision of an active lease. A recall blocks it
// for its participants and for EXCLUSIVE_DIRTY leases; a READ lease of a
// domain outside a scoped recall renews unchanged (same target and fence).
// The new revision is never Targeted: a renewal carries no expected target,
// so its release keeps the recall (the guest never renews). It keeps the old
// revision's Process (live mode, task vv4): changeLease admitted the renewal
// only for the same credentials.
func (c *Controller) renewLease(r request, t ticketState, old leaseState) (json.RawMessage, error) {
	if !old.Active || c.recallHoldsLease(old.Lease.Scope.Session, old.Lease.Mode) {
		return c.reply(t, "BLOCKED", nil, nil, nil)
	}
	if old.Lease.Revision == ^uint64(0) || len(c.state.Leases) >= c.config.Authorization.Enrollment.Bounds.Identities || !c.controlCapacity(1) || !c.identityCapacity(1) {
		return c.reply(t, "BLOCKED", nil, nil, nil)
	}
	next := old.Lease
	next.Revision++
	c.state.Revisions[lineageID(next)] = next.Revision
	c.state.LineageFences[lineageID(next)] = lineageFence{Session: next.Scope.Session, Fence: next.Fence}
	next.ID = objectID(next)
	old.Active = false
	c.state.Leases[r.Lease.ID] = old
	c.state.Leases[next.ID] = leaseState{Lease: next, Active: true, ReleaseCredit: true, Process: old.Process}
	return c.reply(t, "GRANTED", &next, nil, nil)
}

// releaseLease answers a preowned VIEW_RELEASE. A non-last holder of a
// shared DOMAIN lease only returns its reference (releaseHolder,
// lease_holders.go). Every other release is PENDING while any recall runs.
// The last holder's release of a clean observation lease is RELEASED at once
// without a recall when releaseSkipsRecall allows it (task je4,
// observation_release.go). Any other release is PENDING while the lineage
// still needs a recall, and RELEASED once the lineage is inactive, its
// reservations closed and the physical closure verified; for a non-last
// holder of a shared PAGE or OBJECT lease that RELEASED also only returns its
// reference and its credit.
func (c *Controller) releaseLease(ctx context.Context, scope guestbridge.Context, op string, r request, t ticketState, old leaseState) (json.RawMessage, error) {
	if old.Sharers > 0 && old.Lease.Access.Kind == "DOMAIN" {
		return c.releaseHolder(scope, r, t, old)
	}
	if c.state.Recall != nil {
		return c.reply(t, "PENDING", nil, nil, nil)
	}
	if c.releaseSkipsRecall(ctx, old) {
		return c.releaseWithoutRecall(ctx, scope, op, r, t, old)
	}
	if pending, err := c.releaseNeedsRecall(ctx, r.Lease, recallTrigger{Opcode: op, Domain: scope.Session}); pending || err != nil {
		if err != nil {
			return nil, err
		}
		return c.reply(t, "PENDING", nil, nil, nil)
	}
	ledger, err := c.rawState()
	if err != nil {
		return nil, err
	}
	if err = c.config.Facts.CheckPhysical(c.factsContext(ctx), scope, op, t.Payload, ledger); err != nil {
		return nil, err
	}
	if old.Sharers > 0 {
		// Certified closure of a shared PAGE/OBJECT lease: the remaining
		// holders' releases still come and keep their reserved credits.
		return c.releaseHolder(scope, r, t, old)
	}
	old.Active = false
	old.ReleaseCredit = false
	c.state.Leases[r.Lease.ID] = old
	return c.reply(t, "RELEASED", nil, nil, nil)
}

// releaseNeedsRecall starts the recall a release of lease still needs and
// reports whether it did. A clean ACTIVE lease may still own readable PTEs.
// Its preowned release must start a physical recall; CheckPhysical cannot
// certify a live mapping as already closed. (A guest observation lease owns
// none; releaseLease answers its release before this, observation_release.go.)
// A clean READ lease of a domain without dirty or exclusive state recalls
// only that domain (startReleaseRecall); any other lease uses the all-domain
// recall of dirty pressure. Include active renewed siblings so an old immutable lineage
// release cannot wait without progress. An open reservation of the lineage
// needs the all-domain recall that freezes and drains it. trigger names the
// release's opcode and domain for the recall history; its Kind is set here.
func (c *Controller) releaseNeedsRecall(ctx context.Context, lease guestbridge.ViewLease, trigger recallTrigger) (bool, error) {
	for _, l := range c.state.Leases {
		if l.Active && sameLineage(l.Lease, lease) {
			trigger.Kind = TriggerRelease
			return true, c.startReleaseRecall(ctx, lease, trigger)
		}
	}
	for _, reservation := range c.state.Reservations {
		if sameLineage(c.state.Leases[reservation.Reservation.LeaseID].Lease, lease) && reservation.Status != "CLOSED" {
			trigger.Kind = TriggerReleaseReservation
			return true, c.startRecall(ctx, trigger)
		}
	}
	return false, nil
}

func (c *Controller) reserve(ctx context.Context, scope guestbridge.Context, r request, t ticketState) (json.RawMessage, error) {
	key, _ := ticketKeys(scope, t.Request)
	for _, existing := range c.state.Reservations {
		if existing.TicketKey == key {
			return c.finishReserve(ctx, existing, t)
		}
	}
	lease, ok := c.state.Leases[r.Lease.ID]
	if !ok || !lease.Active || !equal(lease.Lease, r.Lease) || c.state.Recall != nil {
		return c.reply(t, "BLOCKED", nil, nil, nil)
	}
	for _, existing := range c.state.Reservations {
		ancestor := c.state.Leases[existing.Reservation.LeaseID]
		if existing.Status != "CLOSED" && sameLineage(ancestor.Lease, r.Lease) {
			return c.reply(t, "BLOCKED", nil, nil, nil)
		}
	}
	// Outside a recall (checked above) unpinned cuts can go first. The active
	// lease pins its own cut: no observable mutation is admitted while it
	// lives (only authority reductions, which change no observation).
	// Every reply below, BLOCKED included, is saved by the ticket path in the
	// same write as the pruned set (ExchangeView saves after admitTicket).
	c.pruneSources("")
	if len(c.state.Reservations) >= c.config.Authorization.Enrollment.Bounds.Reservations || !c.controlCapacity(1) || !c.identityCapacity(1) || !c.manifestCapacity(r) || !c.sourceCapacity(ctx, 1) {
		return c.reply(t, "BLOCKED", nil, nil, nil)
	}
	if err := c.reserveSourceBytes(ctx, r); err != nil {
		if errors.Is(err, fsapi.NoSpace) {
			return c.reply(t, "BLOCKED", nil, nil, nil)
		}
		return nil, err
	}
	provenance, err := c.newUUID()
	if err != nil {
		return nil, err
	}
	reservation := guestbridge.DirtyReservation{Scope: scope, LeaseID: r.Lease.ID, Description: r.Description, Credentials: r.Request.Credentials, Offset: r.Offset, Length: r.Length, ClaimNumber: r.Number, Provenance: provenance, DrainCredit: hash([]byte(provenance + "reserved-control-drain"))}
	reservation.ID = objectID(reservation)
	pending := reservationState{TicketKey: key, Reservation: reservation, Status: "RESERVING"}
	c.state.Reservations[reservation.ID] = pending
	if err = c.save(); err != nil {
		return nil, err
	}
	return c.finishReserve(ctx, pending, t)
}

func (c *Controller) finishReserve(ctx context.Context, s reservationState, t ticketState) (json.RawMessage, error) {
	r := s.Reservation
	if s.Status == "RESERVING" {
		if err := c.config.Providers[r.Scope.Session].EarmarkNumber(ctx, controlledvalidation.Earmark{Scope: r.Scope, Number: r.ClaimNumber, Credentials: r.Credentials, Description: r.Description, Reservation: r.ID, Offset: r.Offset, Length: r.Length}); err != nil {
			return nil, err
		}
		if err := c.fail("earmark-protected"); err != nil {
			return nil, err
		}
		s.Status = "RESERVED"
		c.state.Reservations[r.ID] = s
	}
	if s.Status != "RESERVED" {
		return nil, fsapi.Stale
	}
	return c.reply(t, "GRANTED", nil, &r, nil)
}

func (c *Controller) freeze(ctx context.Context, scope guestbridge.Context, r request, t ticketState) (json.RawMessage, error) {
	key, _ := ticketKeys(scope, t.Request)
	s, ok := c.state.Reservations[r.Reservation.ID]
	// Only a participant of the recall may freeze into it: drained() skips a
	// non-participant's reservations, so finishRecall would otherwise close
	// a reservation whose bytes never drained.
	if !ok || !equal(s.Reservation, r.Reservation) || scope != s.Reservation.Scope || c.state.Recall == nil || c.state.Recall.ID != r.Recall || !c.state.Recall.covers(scope.Session) {
		return nil, fsapi.Stale
	}
	entry, call, err := frozen(r)
	if err != nil {
		return nil, err
	}
	if s.Call != nil {
		if s.Recall != r.Recall || !equal(*s.Call, call) || !bytes.Equal(s.Entry, entry) {
			return nil, fsapi.Stale
		}
	} else {
		if s.Status != "RESERVED" {
			return nil, fsapi.Stale
		}
		s.Call = &call
		s.Entry = entry
		s.Recall = r.Recall
		s.Status = "FROZEN_PENDING"
		c.state.Reservations[r.Reservation.ID] = s
		if err = c.save(); err != nil {
			return nil, err
		}
	}
	if err = c.config.Providers[scope.Session].BindFrozen(ctx, scope, r.Reservation.ID, call); err != nil {
		return nil, err
	}
	if err = c.fail("frozen-claim-protected"); err != nil {
		return nil, err
	}
	s.Status = "FROZEN"
	c.state.Reservations[r.Reservation.ID] = s
	outcome, err := c.reply(t, "FROZEN", nil, nil, entry)
	if err != nil {
		return nil, err
	}
	t.Initial = outcome
	t.Current = outcome
	c.state.Tickets[key] = t
	return outcome, nil
}

// cancel answers VIEW_CANCEL: the protected cancellation replays; a declined
// DIRTY_RESERVE closes its earmarked gap; a pending release stays BLOCKED; a
// never-granted ticket is cancelled outright; a grant goes to cancelGranted.
func (c *Controller) cancel(ctx context.Context, key string, t ticketState) (json.RawMessage, error) {
	if !absent(t.Cancelled) {
		return bytes.Clone(t.Cancelled), nil
	}
	if t.Operation == "DIRTY_RESERVE" && status(t.Current) == "BLOCKED" {
		ledger, err := c.rawState()
		if err != nil {
			return nil, err
		}
		if err = c.config.Facts.CheckPhysical(c.factsContext(ctx), t.Scope, "VIEW_CANCEL", t.Payload, ledger); err != nil {
			return nil, err
		}
		if err = c.finishDeclinedGap(ctx, key, t); err != nil {
			return nil, err
		}
		return bytes.Clone(c.state.Tickets[key].Cancelled), nil
	}
	if status(t.Current) == "PENDING" && t.Operation == "VIEW_RELEASE" {
		return c.blockedCancel(key, t)
	}
	if status(t.Current) == "PENDING" || status(t.Current) == "BLOCKED" {
		// Admission was never a physical grant; recall obligations are retained.
		return c.protectCancelled(key, t)
	}
	return c.cancelGranted(ctx, key, t)
}

// protectCancelled records and saves the CANCELLED outcome of a ticket.
func (c *Controller) protectCancelled(key string, t ticketState) (json.RawMessage, error) {
	reply, err := c.reply(t, "CANCELLED", nil, nil, nil)
	if err != nil {
		return nil, err
	}
	t.Cancelled = reply
	t.Current = reply
	c.state.Tickets[key] = t
	if err = c.save(); err != nil {
		return nil, err
	}
	return reply, nil
}

// cancelGranted cancels a granted lease or reservation after the physical
// cancel fact: it closes an unfrozen reservation and deactivates its lineage,
// or answers BLOCKED while a frozen entry or open reservation remains.
func (c *Controller) cancelGranted(ctx context.Context, key string, t ticketState) (json.RawMessage, error) {
	ledger, err := c.rawState()
	if err != nil {
		return nil, err
	}
	if err = c.config.Facts.CheckPhysical(c.factsContext(ctx), t.Scope, "VIEW_CANCEL", t.Payload, ledger); err != nil {
		return nil, err
	}
	var granted struct {
		Lease       *guestbridge.ViewLease
		Reservation *guestbridge.DirtyReservation
		Entry       json.RawMessage
	}
	if err = json.Unmarshal(t.Current, &granted); err != nil {
		return nil, err
	}
	if granted.Reservation != nil {
		if blocked, err := c.cancelReservation(ctx, t, *granted.Reservation); blocked || err != nil {
			if err != nil {
				return nil, err
			}
			return c.blockedCancel(key, t)
		}
	}
	if len(granted.Entry) > 0 && string(granted.Entry) != "null" {
		return c.blockedCancel(key, t)
	}
	// A cancelled holder of a shared lease drops only its own reference.
	if granted.Lease != nil && !c.cancelHolder(*granted.Lease) && !c.cancelLease(*granted.Lease) {
		return c.blockedCancel(key, t)
	}
	return c.protectCancelled(key, t)
}

// cancelReservation closes a granted, never frozen reservation and
// deactivates its lease lineage; it reports blocked when the reservation was
// frozen or its domain's recall already moved past RECALL or adopted it.
func (c *Controller) cancelReservation(ctx context.Context, t ticketState, reservation guestbridge.DirtyReservation) (bool, error) {
	s := c.state.Reservations[reservation.ID]
	if s.Call != nil || (s.Status != "RESERVED" && s.Status != "RESERVING" && s.Status != "CANCELLING" && s.Status != "CLOSED") {
		return true, nil
	}
	// A recall the reservation's domain does not participate in (another
	// domain's scoped recall) never freezes it, so it cannot block the cancel.
	if r := c.state.Recall; r != nil && r.covers(t.Scope.Session) && (r.Phase != "RECALL" || !absent(r.Manifests[t.Scope.Session])) {
		return true, nil
	}
	if err := c.closeReservation(ctx, s); err != nil {
		return false, err
	}
	s = c.state.Reservations[s.Reservation.ID]
	ancestor := c.state.Leases[s.Reservation.LeaseID].Lease
	for id, l := range c.state.Leases {
		if sameLineage(l.Lease, ancestor) {
			l.Active = false
			c.state.Leases[id] = l
		}
	}
	return false, nil
}

// cancelLease deactivates a granted lease lineage and drops its release
// credit; it reports false (blocked) while the lineage has an open
// reservation.
func (c *Controller) cancelLease(lease guestbridge.ViewLease) bool {
	for _, r := range c.state.Reservations {
		if sameLineage(c.state.Leases[r.Reservation.LeaseID].Lease, lease) && r.Status != "CLOSED" {
			return false
		}
	}
	for id, l := range c.state.Leases {
		if sameLineage(l.Lease, lease) {
			l.Active = false
			// A record that other holders still hold keeps its credits for
			// their releases (only a renewed sibling can get here with
			// Sharers; cancelHolder took the cancelled lease's own holders).
			l.ReleaseCredit = l.Sharers > 0
			c.state.Leases[id] = l
		}
	}
	return true
}

func (c *Controller) reply(t ticketState, status string, lease *guestbridge.ViewLease, reservation *guestbridge.DirtyReservation, entry json.RawMessage) (json.RawMessage, error) {
	if len(entry) == 0 {
		entry = json.RawMessage("null")
	}
	response := map[string]any{"status": status, "request": t.Request, "operation": t.Operation, "request_hash": t.PayloadHash, "lease": lease, "reservation": reservation, "entry": entry}
	response["id"] = digest(response)
	return canonical(response)
}

// ticketCapacity admits one new ticket within the bounds. A VIEW_RELEASE
// spends its lease's reserved credit instead: the unbound main credit, or
// else one sharer credit while another holder remains (lease_holders.go).
func (c *Controller) ticketCapacity(scope guestbridge.Context, op string, r request) error {
	b := c.config.Authorization.Enrollment.Bounds
	ordinary, control := 0, 0
	for _, t := range c.state.Tickets {
		if c.retired(t) {
			continue
		}
		if controlTicket(t.Operation) {
			control++
		} else {
			ordinary++
		}
	}
	if c.state.Identities >= b.Identities || (!controlTicket(op) && (ordinary >= b.Tickets || !c.identityCapacity(1))) {
		return fsapi.NoSpace
	}
	if !controlTicket(op) {
		return nil
	}
	if control >= b.ControlTickets {
		return fsapi.NoSpace
	}
	if op == "DIRTY_FREEZE" {
		s, ok := c.state.Reservations[r.Reservation.ID]
		if ok && s.Status == "RESERVED" && equal(s.Reservation, r.Reservation) && c.state.Recall != nil && c.state.Recall.ID == r.Recall {
			return nil
		}
	}
	if op == "VIEW_RELEASE" {
		l, ok := c.state.Leases[r.Lease.ID]
		if ok && l.ReleaseCredit && l.ReleaseTicket == "" && equal(l.Lease, r.Lease) {
			key, _ := ticketKeys(r.Lease.Scope, r.Request)
			l.ReleaseTicket = key
			c.state.Leases[r.Lease.ID] = l
			return nil
		}
		if ok && sharerReleaseAdmissible(scope, l, r) {
			return nil // releaseHolder gives back the sharer credit
		}
	}
	if !c.controlCapacity(1) || !c.identityCapacity(1) {
		return fsapi.NoSpace
	}
	return nil
}

func controlTicket(op string) bool { return op == "DIRTY_FREEZE" || op == "VIEW_RELEASE" }

func ticketKeys(scope guestbridge.Context, ticket guestbridge.Ticket) (string, string) {
	familyKey := digest(struct {
		Scope         guestbridge.Context
		Credentials   guestbridge.Credentials
		Anchor, Nonce string
	}{scope, ticket.Credentials, ticket.Anchor, ticket.Nonce})
	return familyKey + "/" + strconv.FormatUint(ticket.Number, 10), familyKey
}

func objectID(value any) string {
	raw, _ := canonical(value)
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	_ = decoder.Decode(&object)
	delete(object, "id")
	return digest(object)
}

func status(raw json.RawMessage) string {
	var v struct{ Status string }
	_ = json.Unmarshal(raw, &v)
	return v.Status
}

func accessConflict(a guestbridge.ViewAccess, am string, b guestbridge.ViewAccess, bm string) bool {
	if am == "READ" && bm == "READ" {
		return false
	}
	if a.Kind == "DOMAIN" || b.Kind == "DOMAIN" {
		return true
	}
	object := func(a guestbridge.ViewAccess) (string, string) {
		if a.Object != nil {
			return a.Object.Home, a.Object.Allocation
		}
		if a.Description != nil {
			return a.Description.Home, a.Description.Allocation
		}
		return "", ""
	}
	ah, aa := object(a)
	bh, ba := object(b)
	if ah != bh || aa != ba {
		return false
	}
	if a.Kind != "PAGE" || b.Kind != "PAGE" {
		return true
	}
	return *a.Offset == *b.Offset
}

func frozen(r request) (json.RawMessage, guestbridge.Call, error) {
	data, err := hex.DecodeString(r.Data)
	if err != nil {
		return nil, guestbridge.Call{}, err
	}
	entry := map[string]any{"description": r.Reservation.Description, "offset": r.Reservation.Offset, "length": len(data), "payload_hash": hash(data), "reservation": r.Reservation.ID}
	entry["id"] = digest(entry)
	entry["claim"] = r.Claim
	args, err := canonical(map[string]any{"description": r.Reservation.Description, "offset": r.Reservation.Offset, "data": r.Data, "recall": r.Recall, "dirty_entry": entry["id"], "reservation": r.Reservation.ID})
	if err != nil {
		return nil, guestbridge.Call{}, err
	}
	call := guestbridge.Call{Claim: r.Claim, Credentials: r.Reservation.Credentials, Intent: guestbridge.Intent{Opcode: "DRAIN_WRITE", Args: args}}
	if call.Claim.OriginalHash != digest(call.Intent) {
		return nil, guestbridge.Call{}, fsapi.Invalid
	}
	raw, err := canonical(entry)
	return raw, call, err
}

func sameLineage(a, b guestbridge.ViewLease) bool {
	a.ID = ""
	a.Revision = 0
	b.ID = ""
	b.Revision = 0
	return equal(a, b)
}

// controlCapacity reports whether extra more control charges still fit
// Bounds.ControlTickets (see controlCharge).
func (c *Controller) controlCapacity(extra int) bool {
	return c.controlCharge()+extra <= c.config.Authorization.Enrollment.Bounds.ControlTickets
}

// controlCharge counts what Bounds.ControlTickets is charged for now: every
// unretired control ticket (an answered VIEW_RELEASE stays charged until a
// VIEW_RETIRE floor passes it), every lease's reserved but unbound release
// credit, one reserved release per further holder of a shared lease (each
// holder owns one preowned release, lease_holders.go) and every open
// reservation's future DIRTY_FREEZE.
func (c *Controller) controlCharge() int {
	used := 0
	for _, t := range c.state.Tickets {
		if c.retired(t) {
			continue
		}
		if controlTicket(t.Operation) {
			used++
		}
	}
	for _, l := range c.state.Leases {
		if l.ReleaseCredit && l.ReleaseTicket == "" {
			used++
		}
		used += l.Sharers // each further holder's reserved release
	}
	for _, r := range c.state.Reservations {
		if r.Status == "RESERVED" || r.Status == "RESERVING" {
			used++
		}
	}
	return used
}

func (c *Controller) manifestCapacity(request request) bool {
	// Account a complete maximum-length future entry without binding an unknown
	// OriginalHash. Only sizing uses fixed-width hash text, never a Claim record.
	size := func(description guestbridge.Capability, n guestbridge.ClaimNumber) int {
		raw, _ := canonical(map[string]any{"id": string(make([]byte, 64)), "description": description, "offset": uint64(1<<63 - 1), "length": 4096, "payload_hash": string(make([]byte, 64)), "reservation": string(make([]byte, 64)), "claim_number": n})
		return len(raw) + 256
	}
	total := size(request.Description, request.Number) + 65536
	for _, r := range c.state.Reservations {
		if r.Status != "CLOSED" {
			total += size(r.Reservation.Description, r.Reservation.ClaimNumber)
		}
	}
	return total <= guestbridge.BodyBytes
}

func (c *Controller) retired(t ticketState) bool {
	_, family := ticketKeys(t.Scope, t.Request)
	return t.Request.Number <= c.state.Families[family].Floor
}

// sourceCapacity charges retained cuts, the caller's extra, sourceReserve and
// one future cut per reservation whose drain result is not yet frozen. The
// accounting and the floor it implies are in source_floor.go.
func (c *Controller) sourceCapacity(ctx context.Context, extra int) bool {
	used := len(c.state.Sources) + extra + sourceReserve
	for _, r := range c.state.Reservations {
		if r.Status == "CLOSED" {
			continue
		}
		if r.Call != nil && c.config.Providers[r.Reservation.Scope.Session].CheckFrozenResult(ctx, r.Reservation.Scope, *r.Call) == nil {
			continue
		}
		used++
	}
	return used <= c.config.Authorization.Enrollment.Bounds.Sources
}

func absent(raw json.RawMessage) bool { return len(raw) == 0 || bytes.Equal(raw, []byte("null")) }

func (c *Controller) identityCapacity(extra int) bool {
	used := c.state.Identities + extra
	for _, l := range c.state.Leases {
		if l.ReleaseCredit && l.ReleaseTicket == "" {
			used++
		}
		used += l.Sharers // each further holder's reserved release
	}
	for _, r := range c.state.Reservations {
		if r.Status == "RESERVED" || r.Status == "RESERVING" {
			used++
		}
	}
	return used <= c.config.Authorization.Enrollment.Bounds.Identities
}

func (c *Controller) blockedCancel(key string, t ticketState) (json.RawMessage, error) {
	reply, err := c.reply(t, "BLOCKED", nil, nil, nil)
	if err != nil {
		return nil, err
	}
	t.Cancelled = reply
	c.state.Tickets[key] = t
	if err = c.save(); err != nil {
		return nil, err
	}
	return reply, nil
}

func (c *Controller) validFamily(scope guestbridge.Context, anchor, nonce, op string) bool {
	for i, domain := range c.config.Authorization.Enrollment.Domains {
		if domain.Scope != scope {
			continue
		}
		f := c.config.Authorization.Enrollment.TicketFamilies[i]
		actual := TicketFamily{anchor, nonce}
		if op == "VIEW_QUERY" || op == "VIEW_CANCEL" || op == "" {
			return actual == f.Acquisition || actual == f.Control
		}
		if controlTicket(op) {
			return actual == f.Control
		}
		return actual == f.Acquisition
	}
	return false
}

func lineageID(lease guestbridge.ViewLease) string {
	lease.ID = ""
	lease.Revision = 0
	return digest(lease)
}
