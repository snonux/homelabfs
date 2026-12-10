package viewcontrol

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"sync"

	"git.buetow.org/homelabfs/internal/controlledvalidation"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
)

type permit struct {
	nativeCommand fsapi.Command
	controller    *Controller
	source        fsservice.ControlledViewSource
	once          sync.Once
	passive       bool
	drain         *guestbridge.Binding
}

// Admit acquires recall closure before any provider execution lock. Same-domain
// dirty overlays participate exactly like every other domain. Terminal ordinary
// results are replayed by the provider before reaching this method.
func (c *Controller) Admit(ctx context.Context, b guestbridge.Binding) (controlledvalidation.Admitted, error) {
	if err := c.CheckRequest(ctx, b.Context, "CALL", b.Canonical); err != nil {
		return nil, err
	}
	if !c.mu.TryLock() {
		return nil, fsapi.WouldBlock
	}
	allowed := false
	defer func() {
		if !allowed {
			c.mu.Unlock()
		}
	}()
	if err := c.admissionBarrier(ctx, b); err != nil {
		return nil, err
	}
	drain := b.Call.Intent.Opcode == "DRAIN_WRITE"
	// The cut is captured, unpinned cuts are pruned and capacity is charged
	// only for a cut not yet retained (source_pruning.go).
	source, err := c.admitCut(ctx, !drain && readOperation(b.Call.Intent.Opcode), drain)
	if err != nil {
		return nil, err
	}
	allowed = true
	return &permit{controller: c, source: source, drain: &b}, nil
}

// admissionBarrier refuses sealed, closed or recovering controllers, waits
// for view readiness (except provider recovery bindings) and applies the
// recall barrier: a DRAIN_WRITE only in the DRAIN phase after every STOPPED;
// anything else only when the current recall does not hold it and no
// conflict starts one (WouldBlock until REOPEN). recallHoldsCall: an
// all-domain recall holds every domain; a scoped READ recall holds its own
// domain's cut-preserving reads; every recall holds each op that may change
// the cut, LOOKUP included; lock-only reductions (PROCESS_EXIT,
// DESCRIPTION_CLOSE) are never held. Authority reductions conflict only with
// their own domain's open reservations (recall_scope.go).
func (c *Controller) admissionBarrier(ctx context.Context, b guestbridge.Binding) error {
	if _, sealed := c.state.Terminal[b.Context.Session]; sealed {
		return fsapi.Permission
	}
	if c.isFenced(b.Context.Session) {
		return ErrSessionFenced // participant_fence.go
	}
	if c.closed.Load() || c.poisoned.Load() || c.state.Recovery {
		return fsapi.Unavailable
	}
	recovery, err := c.provider(b.Context).IsRecoveryBinding(ctx, b)
	if err != nil {
		return err
	}
	if !recovery {
		if err = c.viewReady(ctx); err != nil {
			return err
		}
	}
	if b.Call.Intent.Opcode == "DRAIN_WRITE" {
		if err := c.validateDrain(b); err != nil {
			return err
		}
		if c.state.Recall.Phase != "DRAIN" || !c.allAcked("STOPPED") {
			return fsapi.WouldBlock
		}
		return nil
	}
	return c.recallBarrier(ctx, b.Context, b.Call.Intent)
}

// recallBarrier is the CALL half of admissionBarrier for every op except
// DRAIN_WRITE. A conflicting op starts the all-domain recall only when none
// exists; during a scoped recall it waits for that recall to finish first.
// Reads and read-only OPENs conflict as reads (readConflict, read_open.go).
// The requester's own observation leases never conflict with its own CALLs
// (selfObservation, self_conflict.go, task vj4); a CALL admitted only
// because of that is counted (noteSelfAdmission).
func (c *Controller) recallBarrier(ctx context.Context, scope guestbridge.Context, intent guestbridge.Intent) error {
	op, session := intent.Opcode, scope.Session
	if c.recallHoldsCall(session, op) {
		return fsapi.WouldBlock
	}
	trigger := recallTrigger{Kind: TriggerCallConflict, Opcode: op, Domain: session}
	if authorityReduction(op) {
		if !c.ownReservationOpen(session) {
			return nil
		}
		trigger.Kind = TriggerAuthority
	} else if read := readConflict(intent); !c.conflicts(scope, read) {
		c.noteSelfAdmission(scope, read)
		return nil
	}
	if err := c.startRecall(ctx, trigger); err != nil {
		return err
	}
	return fsapi.WouldBlock
}

// AdmitNative applies the same all-domain barrier to actual native commands.
// Advisory lock operations hold no cache/data authority, so their bounded async
// waiters use a passive permit rechecked on every retry without monopolizing
// the controller admission lane or resources required by dirty drains.
func (c *Controller) AdmitNative(ctx context.Context, cred fsapi.Cred, command fsapi.Command) (fsservice.ControlledPermit, error) {
	scope := c.config.Authorization.Enrollment.Domains[0].Scope
	raw, err := nativeAuthorization(cred, command)
	if err != nil {
		return nil, err
	}
	if err = c.CheckRequest(ctx, scope, "NATIVE", raw); err != nil {
		return nil, err
	}
	if command.Operation >= fsapi.TryLock && command.Operation <= fsapi.CancelLock {
		return &permit{controller: c, passive: true}, nil
	}
	if !c.mu.TryLock() {
		return nil, fsapi.WouldBlock
	}
	source, err := c.nativeBarrier(ctx, scope, command)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	return &permit{controller: c, source: source, nativeCommand: command}, nil
}

// nativeBarrier runs under the admission lane: it refuses sealed, closed or
// recovering controllers, keeps the global recall barrier (a native command
// belongs to no guest domain a scoped recall could exempt), waits for view
// readiness, starts a recall on conflict and finally admits the cut.
func (c *Controller) nativeBarrier(ctx context.Context, scope guestbridge.Context, command fsapi.Command) (fsservice.ControlledViewSource, error) {
	var none fsservice.ControlledViewSource
	if _, sealed := c.state.Terminal[scope.Session]; sealed {
		return none, fsapi.Permission
	}
	if c.closed.Load() || c.poisoned.Load() || c.state.Recovery {
		return none, fsapi.Unavailable
	}
	if c.state.Recall != nil {
		return none, fsapi.WouldBlock
	}
	if err := c.viewReady(ctx); err != nil {
		return none, err
	}
	read := nativeRead(command.Operation)
	if c.nativeConflicts(command.Operation, read) {
		// A native command belongs to no guest domain: the history names
		// only its fsapi.Operation code.
		trigger := recallTrigger{Kind: TriggerNativeConflict, Opcode: "NATIVE_" + strconv.Itoa(int(command.Operation))}
		if err := c.startRecall(ctx, trigger); err != nil {
			return none, err
		}
		return none, fsapi.WouldBlock
	}
	return c.admitCut(ctx, read, false)
}

// nativeRead reports the native read operations.
func nativeRead(op fsapi.Operation) bool {
	switch op {
	case fsapi.Read, fsapi.Getattr, fsapi.Lookup, fsapi.Readlink, fsapi.Readdir, fsapi.Statfs:
		return true
	}
	return false
}

// nativeConflicts: native authority reductions conflict with no lease, as
// for CALLs, but with any open reservation, because a native command belongs
// to no guest domain and so no reservation can be shown to be another
// domain's. Every other native op uses conflicts with the zero Context, which
// no lease's Scope equals, so no lease is exempt (selfObservation).
func (c *Controller) nativeConflicts(op fsapi.Operation, read bool) bool {
	if op == fsapi.ProcessExit || op == fsapi.DescriptorClose || op == fsapi.Forget || op == fsapi.Release {
		return c.anyReservationOpen()
	}
	return c.conflicts(guestbridge.Context{}, read)
}

// nativeAuthorization is the canonical request a native command is
// authorized as: names travel hex-encoded beside the cleared command.
func nativeAuthorization(cred fsapi.Cred, command fsapi.Command) (json.RawMessage, error) {
	authorization := command.Clone()
	authorization.Name = ""
	authorization.NewName = ""
	authorization.After = ""
	return canonical(struct {
		Credentials                   fsapi.Cred
		Command                       fsapi.Command
		NameHex, NewNameHex, AfterHex string
	}{cred, authorization, hex.EncodeToString([]byte(command.Name)), hex.EncodeToString([]byte(command.NewName)), hex.EncodeToString([]byte(command.After))})
}

// Check verifies the exact admitted durable/state cut on the worker. No fresh
// capability lookup, recall wait, physical token or controller lock is acquired.
func (p *permit) Check(ctx context.Context, cut *fsservice.ControlledCut) error {
	c := p.controller
	if p.passive {
		if !c.mu.TryLock() {
			return fsapi.WouldBlock
		}
		defer c.mu.Unlock()
		if c.closed.Load() || c.poisoned.Load() || c.state.Recovery {
			return fsapi.Unavailable
		}
		return c.config.Facts.CheckEnrollment(ctx, c.config.Authorization.Enrollment)
	}
	if c.closed.Load() || c.poisoned.Load() || c.state.Recovery {
		return fsapi.Unavailable
	}
	source, err := cut.ViewSource(ctx, c.config.Authorization.Enrollment.Bounds.SourceBytes)
	if err != nil {
		return err
	}
	if !sameSource(source, p.source) {
		return fsapi.Stale
	}
	return c.config.Facts.CheckEnrollment(ctx, c.config.Authorization.Enrollment)
}

// Close releases only the acquisition lane; physical grants, sources and dirty
// obligations remain in the durable ledger until exact verified closure.
func (p *permit) Close() {
	p.once.Do(func() {
		if !p.passive {
			p.controller.mu.Unlock()
		}
	})
}

// Disconnect retains all physical rights and source/claim obligations while
// invalidating learned acknowledgements. Recover must verify complete ledgers.
func (c *Controller) Disconnect(ctx context.Context, scope guestbridge.Context) error {
	if err := c.check(ctx, scope); err != nil {
		return err
	}
	if !c.mu.TryLock() {
		return fsapi.WouldBlock
	}
	defer c.mu.Unlock()
	// A fenced session (participant_fence.go) has no live connection whose
	// loss could put the whole controller into recovery.
	if c.isFenced(scope.Session) {
		return ErrSessionFenced
	}
	c.state.Recovery = true
	if c.state.Recall != nil {
		c.state.Recall.Acks = map[string]json.RawMessage{}
	}
	// Learned ACKs are invalidated, so the in-memory BLOCKED bound must restart
	// too: a resent ACK after Recover gets a fresh BlockedACKBound window. The
	// stall clock restarts as well: the guests resend after RESUME, so no
	// participant is fenced for the time recovery took (participant_fence.go).
	c.blockedACKs = nil
	c.resetLiveness()
	return c.save()
}

// Recover requires live reconstructed full-ledger continuity/positive exclusion;
// a new UUID, timer, disconnect or hash-only inventory can never reopen access.
func (c *Controller) Recover(ctx context.Context) error {
	if !c.mu.TryLock() {
		return fsapi.WouldBlock
	}
	defer c.mu.Unlock()
	raw, err := c.rawState()
	if err != nil {
		return err
	}
	if err = c.config.Facts.CheckRecovery(ctx, c.config.Authorization.Enrollment, raw); err != nil {
		return err
	}
	source, err := c.capture(ctx)
	if err != nil {
		return err
	}
	if err = c.remember(source); err != nil {
		return err
	}
	c.state.Recovery = false
	// Fresh ACKs follow a reconciled RESUME; no BLOCKED window or stall clock
	// carries over.
	c.blockedACKs = nil
	c.resetLiveness()
	return c.save()
}

// CheckDrain authenticates the exact original positional mmap write before the
// shared service skips append offset selection. It grants no general bypass.
func (p *permit) CheckDrain(ctx context.Context, command fsapi.Command) error {
	if p.drain == nil || p.drain.Call.Intent.Opcode != "DRAIN_WRITE" || command.Operation != fsapi.Write {
		return fsapi.Permission
	}
	if err := p.controller.validateDrain(*p.drain); err != nil {
		return err
	}
	var a struct {
		Description guestbridge.Capability
		Offset      uint64
		Data        string
	}
	if err := json.Unmarshal(p.drain.Call.Intent.Args, &a); err != nil {
		return err
	}
	data, err := hex.DecodeString(a.Data)
	if err != nil {
		return err
	}
	if command.Object.Home.String() != a.Description.Home || command.Object.Allocation.String() != a.Description.Allocation || command.Offset < 0 || uint64(command.Offset) != a.Offset || !bytes.Equal(command.Data, data) {
		return fsapi.Stale
	}
	return ctx.Err()
}

// conflicts reports whether admitting an op of the requesting context scope
// must first recall: a non-read op conflicts with every active lease, whose
// cached observations it may change, except scope's own observation leases
// (selfObservation, task vj4: they authorize no PTE, so the recall would
// only wait for a release the guest already queued); a read (readConflict:
// a read opcode or a read-only OPEN) conflicts only with an active
// EXCLUSIVE_DIRTY lease; and every op conflicts with an open reservation.
// Callers exempt authority reductions (authorityReduction) before asking:
// they change no observation, at most lifetime state, so a lease's target
// stays a correct view of the namespace and data even when such an op moves
// the journal past it. They conflict only with their own domain's open
// reservations (ownReservationOpen).
func (c *Controller) conflicts(scope guestbridge.Context, read bool) bool {
	for _, l := range c.state.Leases {
		if l.Active && (!read || l.Lease.Mode == "EXCLUSIVE_DIRTY") && !c.exemptSelf(l, scope) {
			return true
		}
	}
	return c.anyReservationOpen()
}

func readOperation(op string) bool {
	switch op {
	case "ROOT", "LOOKUP", "GETATTR", "READ", "READLINK", "READDIR", "STATFS":
		return true
	}
	return false
}

func (c *Controller) viewReady(ctx context.Context) error {
	for _, p := range c.config.Providers {
		if err := p.CheckViewReady(ctx); err != nil {
			return err
		}
	}
	return nil
}

// CheckSource reserves the complete representable post-effect source before any
// journal append/apply; outstanding dirty growth remains charged cumulatively.
//
// Bounds.SourceBytes is a lifetime budget and the catalog never shrinks, so
// the limit is met for good, and it must be met cleanly (task mv4). The
// preflight therefore also keeps room for one release receipt per pin that
// is still active (ControlledCut.SourceBytesAfter): a mutation that would
// eat into that room is refused NoSpace, while the FORGET or RELEASE that
// lets a pin go, whose effects are that release alone, is checked against
// the plain limit and so always fits. The reserve is exact, not a guess:
// active pins times the widest receipt, and a release adds nothing else.
//
// A plan without effects changes nothing and takes none of that room, so it
// too is checked against the plain limit (task sv4): on a catalog whose
// reserve is short (filled before mv4, or its bound lowered) a LOOKUP of an
// already pinned object and cleanup that drops no last reference still work.
func (p *permit) CheckSource(ctx context.Context, cut *fsservice.ControlledCut, effects []fsservice.ControlledEffect) error {
	if p.passive && len(effects) > 0 {
		return fsapi.Permission
	}
	bound := p.controller.config.Authorization.Enrollment.Bounds.SourceBytes
	exclude := ""
	if p.drain != nil && p.drain.Call.Intent.Opcode == "DRAIN_WRITE" {
		var args struct{ Reservation string }
		if err := json.Unmarshal(p.drain.Call.Intent.Args, &args); err != nil {
			return err
		}
		exclude = args.Reservation
	}
	future := p.controller.futureWrites(ctx, exclude)
	if len(effects) == 0 {
		_, err := cut.SourceBytesUnchanged(ctx, future, bound)
		return err
	}
	extraPins := 0
	switch p.nativeCommand.Operation {
	case fsapi.Create, fsapi.Mkdir, fsapi.SymlinkOp, fsapi.Open:
		mutation, pin := false, false
		for _, effect := range effects {
			switch effect.Payload.(type) {
			case record.Mutation:
				mutation = true
			case record.HandlePin:
				pin = true
			}
		}
		if mutation && !pin {
			extraPins = 1
		}
	}
	_, err := cut.SourceBytesAfter(ctx, effects, future, extraPins, bound)
	return err
}
func (c *Controller) futureWrites(ctx context.Context, exclude string) []storage.FutureWrite {
	future := []storage.FutureWrite{}
	for id, r := range c.state.Reservations {
		if id == exclude || r.Status == "CLOSED" {
			continue
		}
		if r.Call != nil && c.config.Providers[r.Reservation.Scope.Session].CheckFrozenResult(ctx, r.Reservation.Scope, *r.Call) == nil {
			continue
		}
		home, _ := fsapi.ParseUUID(r.Reservation.Description.Home)
		allocation, _ := fsapi.ParseUUID(r.Reservation.Description.Allocation)
		future = append(future, storage.FutureWrite{Object: fsapi.ObjectID{Home: home, Allocation: allocation}, End: int64(r.Reservation.Offset + r.Reservation.Length)})
	}
	return future
}
func (c *Controller) reserveSourceBytes(ctx context.Context, r request) error {
	future := c.futureWrites(ctx, "")
	home, _ := fsapi.ParseUUID(r.Description.Home)
	allocation, _ := fsapi.ParseUUID(r.Description.Allocation)
	future = append(future, storage.FutureWrite{Object: fsapi.ObjectID{Home: home, Allocation: allocation}, End: int64(r.Offset + r.Length)})
	return c.config.Service.Controlled(ctx, c.config.Authorization.Enrollment.Domains[0].Profile, func(ctx context.Context, cut *fsservice.ControlledCut) error {
		_, err := cut.SourceBytesAfter(ctx, nil, future, 0, c.config.Authorization.Enrollment.Bounds.SourceBytes)
		return err
	})
}
