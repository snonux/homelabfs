package controlledvalidation

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// QUERY continuation (task 614, generalised to every opcode by task o84).
//
// A claim whose first Admit failed uncertainly (WouldBlock behind a recall,
// a lost TryLock, ...) stays RESERVED/UNPREPARED and is answered ADMITTED.
// The guest then only QUERYs it; guestbridge resumes it under that outer
// QUERY (recoverValidation -> ResumeValidation -> Admit -> CheckRequest ->
// Facts.Authorize). Facts.Authorize binds every check to the actual
// authenticated request, whose operation and payload are the QUERY's, not the
// original CALL's, so the inner CALL check needs this token.
//
// What the token proves, together with the checks Facts keeps on the outer
// observation (protocol, scope, actual native process and controller):
//
//   - the guest session that owns the claim is asking about exactly that
//     claim now: a verified outer QUERY of the claim's own scope in the
//     enrolled terminal protocol, whose payload is exactly {claim};
//   - the binding being authorized is the provider's own exact original
//     RESERVED/UNPREPARED entry, whose canonical bytes (intent, credentials,
//     claim) already passed Facts.Authorize as an actual guest CALL before
//     Reserve, and which has no protected plan, outcome or effect. A
//     DRAIN_WRITE has no ALLOCATE original: its original is the call its
//     open dirty earmark bound from the controller's frozen reservation
//     (boundDrainUnprepared, task ou4);
//   - the token lives only for this one execute invocation of this provider,
//     service and Facts, and authorizes nothing but that exact CALL.
//
// Why every opcode may resume (614 had restricted it to DESCRIPTION_RELEASE
// and FORGET only because its dirty-session closure needed no more; no
// per-opcode hazard was recorded, and zq3-r8/r9 parked a PROCESS_EXIT and a
// GETATTR behind exactly that restriction):
//
//   - a repeated identical CALL already resumes the same entry for every
//     opcode (guestbridge call -> recoverValidation), because its outer
//     observation is that CALL; the QUERY path executes nothing a repeated
//     CALL could not;
//   - someone else's claim cannot be named: claims resolve per scope, the
//     outer scope must equal the binding's, reconciled bindings never resume
//     (recoverValidation) and the QUERY payload hash binds the full claim;
//   - a claim of an exited issuer, or whose credential revision now has
//     different bytes, is not replayed blindly: the bridge's preparer re-runs
//     the credential check (attestor, exact bytes per revision, exit) and the
//     service's Unix policy against the current state, so such a resume
//     protects a TERMINAL failure (STALE) instead of an effect. An older but
//     byte-identical credential revision is still accepted, exactly as for a
//     repeated CALL: credentials are sampled when the guest issued the
//     syscall (POSIX). Only the cleanup opcodes and DRAIN_WRITE tolerate an
//     exited issuer, exactly as on first dispatch;
//   - Admit itself runs again in full (terminal seal, readiness, recall
//     barrier, drain validation, source floor), so a resumed op meets the
//     same admission as a first one; a definite refusal (j64) still becomes
//     TERMINAL and anything uncertain stays RESERVED for the next QUERY.
//
// Cost: every parked claim re-runs Admit, including the controller's
// c.mu.TryLock, on each guest QUERY (about 100 Hz per claim while a recall
// holds it). Watch that contention in the next lab run.
//
// Older protocols keep their unchanged behaviour: only the terminal protocol
// (the one the controlled runtime enrolls) mints the token.
type queryContinuationKey struct{}
type queryContinuation struct {
	provider *Provider
	outer    guestbridge.CommandObservation
	binding  guestbridge.Binding
	live     *atomic.Bool
}

// VerifyQueryContinuation accepts only a synchronous retry borrowed from the
// actual provider's exact never-planned entry. The outer QUERY observation
// remains unchanged; this grants no source or physical authority.
func VerifyQueryContinuation(ctx context.Context, service *fsservice.Service, facts Facts, scope guestbridge.Context, operation string, raw json.RawMessage) error {
	owned, ok := ctx.Value(queryContinuationKey{}).(queryContinuation)
	outer, observed := guestbridge.VerifiedRequest(ctx)
	if !ok || !observed || owned.live == nil || !owned.live.Load() || owned.provider == nil ||
		!owned.provider.UsesService(service) || !owned.provider.UsesFacts(facts) ||
		operation != "CALL" || scope != owned.binding.Context || !bytes.Equal(raw, owned.binding.Canonical) ||
		!reflect.DeepEqual(outer, owned.outer) || outer.Scope != scope || outer.Operation != "QUERY" {
		return fsapi.Permission
	}
	return nil
}

// queryContinuationContext attaches the token for one resume. It is called
// only after execute's locked exact-entry/UNPREPARED checks. No public
// constructor can attach this token, and it expires with that one invocation.
// When any check fails it returns ctx unchanged, so the inner CALL check
// refuses as before.
func (p *Provider) queryContinuationContext(ctx context.Context, b guestbridge.Binding, saved entry, live *atomic.Bool) context.Context {
	outer, ok := guestbridge.VerifiedRequest(ctx)
	if !ok || !p.mintsFor(outer, b, saved) {
		return ctx
	}
	return context.WithValue(ctx, queryContinuationKey{}, queryContinuation{p, outer, b, live})
}

// mintsFor is the mint's whole decision on an authenticated outer
// observation: a terminal-protocol QUERY of b's own scope whose payload is
// exactly {claim} of b's claim, for the exact never-prepared original.
func (p *Provider) mintsFor(outer guestbridge.CommandObservation, b guestbridge.Binding, saved entry) bool {
	if !p.terminalQuery(outer, b) || (!exactUnprepared(saved, b) && !p.boundDrainUnprepared(saved, b)) {
		return false
	}
	query, err := canonicalJSON(struct {
		Claim guestbridge.Claim `json:"claim"`
	}{b.Call.Claim})
	return err == nil && outer.PayloadHash == hash(query)
}

// terminalQuery: the outer request is a QUERY of the binding's own scope in
// the enrolled terminal protocol.
func (p *Provider) terminalQuery(outer guestbridge.CommandObservation, b guestbridge.Binding) bool {
	selected := p.config.Authorization.Enrollment.Protocol
	return selected != nil && *selected == guestbridge.TerminalProtocol() &&
		outer.Protocol != nil && *outer.Protocol == *selected && outer.Scope == b.Context && outer.Operation == "QUERY"
}

// exactUnprepared: saved is the exact original binding b, still RESERVED and
// never prepared.
func exactUnprepared(saved entry, b guestbridge.Binding) bool {
	return saved.Original != nil && sameBinding(*saved.Original, b) && saved.Status == "RESERVED" &&
		saved.PreparationStage == "UNPREPARED" && sameExact(saved.Binding, b)
}

// boundDrainUnprepared is the mint's entry half for the one claim that has
// no Original: a DRAIN_WRITE whose number a dirty earmark spent
// (EarmarkNumber) and whose exact call BindFrozen bound after the view
// controller's CheckFrozenBinding. Its original is the earmark's Bound call,
// derived by the controller from the guest's authorized DIRTY_FREEZE, so it
// is at least as fixed as an ALLOCATE original. saved must be that exact
// binding, still RESERVED, never prepared and not a gap, and the earmark
// must be open in b's scope with exactly b's call bound.
//
// Without it (task ou4, zq3-r29 R29-4) a DRAIN_WRITE could only be admitted
// on its first CALL. The guest sends that CALL as soon as its own STOPPED is
// ACCEPTED (patch 0004 hfs_mmap_drains), so in an all-domain recall it
// usually arrives before the peer's STOPPED, Admit answers WouldBlock, and
// every later QUERY resume was refused PERMISSION: the recall stayed in
// DRAIN for that frozen result until the guest's 30 s window ended.
//
// The opcode check is defence in depth (task ev4): BindFrozen only ever binds
// a DRAIN_WRITE into an earmark, so no state this provider writes reaches the
// check with another opcode. It keeps this exception to "an entry needs its
// Original" limited to DRAIN_WRITE even if a later change, or a damaged
// ledger, binds an earmark to another call.
// TestQueryContinuationBoundNonDrainRefused writes such an earmark (bound to
// a GETATTR) directly into the ledger and fails when the check is removed.
func (p *Provider) boundDrainUnprepared(saved entry, b guestbridge.Binding) bool {
	if saved.Original != nil || saved.Gap || b.Call.Intent.Opcode != "DRAIN_WRITE" || saved.Status != "RESERVED" ||
		saved.PreparationStage != "UNPREPARED" || !sameExact(saved.Binding, b) {
		return false
	}
	bound := false
	_ = p.db.View(func(tx *bolt.Tx) error {
		raw := p.bucket(tx, "earmarks").Get(claimKey(b.Call.Claim))
		var e Earmark
		if raw == nil || json.Unmarshal(raw, &e) != nil {
			return nil
		}
		bound = !e.Closed && e.Scope == b.Context && e.Bound != nil && equalJSON(*e.Bound, b.Call)
		return nil
	})
	return bound
}
