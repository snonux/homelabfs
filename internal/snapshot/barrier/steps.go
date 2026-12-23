package barrier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// Refusal reasons. The first six are Backup-policy.md's; allowlist-refused
// (a request whose closure, plan, allowlist digest, schema or coverage does
// not match), unknown-set, no-barrier and malformed-document (a request or
// hold-ack that does not decode canonically) are decided 2026-12-13 under the
// owner's delegation.
const (
	RefuseNotSequencer     = "not-sequencer"
	RefuseAuthorityChanged = "authority-changed"
	RefuseBusy             = "barrier-busy"
	RefuseConflict         = "barrier-conflict"
	RefuseRetentionLimit   = "retention-limit"
	RefuseDeadlineCap      = "deadline-cap"
	RefuseSetReused        = "set-reused"
	RefuseAllowlist        = "allowlist-refused"
	RefuseAckRefused       = "ack-refused"
	RefuseAborted          = "barrier-aborted"
	RefuseReleased         = "barrier-released"
	RefuseNotHeld          = "not-held"
	RefuseUnknownSet       = "unknown-set"
	RefuseNoBarrier        = "no-barrier"
	RefuseMalformed        = "malformed-document"
	// RefuseNoRoom: A's own stream has no room for all records of the set
	// (task hc5). Nothing changed.
	RefuseNoRoom = "no-room"
	// RefuseStepRunning is the Service's: a step held the machine for the
	// whole call, or the service is closed; nothing changed.
	RefuseStepRunning = "step-running"
)

// MaxPauseMS caps the whole barrier pause (gate + cut + hold).
const MaxPauseMS = 180_000

// Refusal is a refused operation; it has no effect unless Reason is
// ack-refused, which aborts the barrier.
type Refusal struct {
	Reason string
	Detail string
}

func (r *Refusal) Error() string { return "snapshot barrier: " + r.Reason + ": " + r.Detail }

// SnapshotRefusal names the reason to the admin server.
func (r *Refusal) SnapshotRefusal() string { return r.Reason }

func refuse(reason, format string, args ...any) error {
	return &Refusal{Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// Request runs B0: it validates the canonical request and its allowlist and
// writes kind 24 REQUESTED. A repeat with the same set and digest returns
// the barrier's state and starts nothing.
func (m *Machine) Request(ctx context.Context, reqBytes, allowBytes []byte) (admin.SnapshotBarrierStatus, error) {
	req, err := admin.DecodeSnapshotBarrierRequest(reqBytes)
	if err != nil {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseMalformed, "request: %v", err)
	}
	digest := sha256.Sum256(reqBytes)
	set, _ := fsapi.ParseUUID(req.Set) // the codec checked the spelling
	if st := m.sets[set]; st != nil {
		if st.requested.Request != digest {
			return admin.SnapshotBarrierStatus{}, refuse(RefuseSetReused, "set %s", req.Set)
		}
		return m.Status(set)
	}
	allow, entries, err := m.admit(ctx, req, allowBytes)
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	b := snapshot.Barrier{Closure: m.cfg.Authority.Closure, Set: set, Phase: snapshot.PhaseRequested, Request: digest,
		Allowlist: sha256.Sum256(allowBytes), Authority: m.authHash,
		GateMS: req.Deadlines.GateMS, CutMS: req.Deadlines.CutMS, HoldMS: req.Deadlines.HoldMS}
	b.Plan = hashOf(req.PlanSHA256)
	if _, err := m.append(ctx, b); errors.Is(err, ErrNoSetRoom) {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseNoRoom, "%v; a trim, or the DISCARD or RETIRE of an earlier set, makes room", err)
	} else if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	if m.crash(PointRequested) {
		return admin.SnapshotBarrierStatus{}, ErrCrash
	}
	m.active = &active{set: set, st: m.sets[set], allow: allow, entries: entries, start: m.cfg.Now()}
	return m.Status(set)
}

// admit applies the refusals that precede any effect.
func (m *Machine) admit(ctx context.Context, req admin.SnapshotBarrierRequest, allowBytes []byte) (admin.SnapshotAllowlist, map[ackKey]admin.SnapshotAllowlistEntry, error) {
	if m.cfg.Creator != m.cfg.Authority.Sequencer {
		return admin.SnapshotAllowlist{}, nil, refuse(RefuseNotSequencer, "this node is not the closure's sequencer")
	}
	if err := m.current(); err != nil {
		return admin.SnapshotAllowlist{}, nil, refuse(RefuseAuthorityChanged, "%v", err)
	}
	if err := m.reopenGate(ctx); err != nil {
		return admin.SnapshotAllowlist{}, nil, refuse(RefuseBusy, "admission reopen pending: %v", err)
	}
	allow, entries, err := m.checkAllowlist(req, allowBytes)
	if err != nil {
		return admin.SnapshotAllowlist{}, nil, err
	}
	if req.ExpectedAuthoritySHA256 != hex.EncodeToString(m.authHash[:]) {
		return admin.SnapshotAllowlist{}, nil, refuse(RefuseAuthorityChanged, "installed authority differs")
	}
	for set, st := range m.sets {
		if st.terminal == nil {
			return admin.SnapshotAllowlist{}, nil, refuse(RefuseBusy, "set %s is not terminal", set)
		}
	}
	if m.cfg.Conflict != nil {
		if err := m.cfg.Conflict(); err != nil {
			return admin.SnapshotAllowlist{}, nil, refuse(RefuseConflict, "%v", err)
		}
	}
	if pinned := m.pinnedSets(); len(pinned) >= 2 {
		return admin.SnapshotAllowlist{}, nil, refuse(RefuseRetentionLimit, "two completed sets are pinned, and a REPLACE keeps a set pinned: %s", strings.Join(pinned, "; "))
	}
	d := req.Deadlines
	if d.GateMS > snapshot.MaxGateMS || d.CutMS > snapshot.MaxCutMS || d.HoldMS > snapshot.MaxHoldMS ||
		uint64(d.GateMS)+uint64(d.CutMS)+uint64(d.HoldMS) > MaxPauseMS {
		return admin.SnapshotAllowlist{}, nil, refuse(RefuseDeadlineCap, "deadline above its cap")
	}
	return allow, entries, nil
}

func hashOf(s string) record.Hash {
	var h record.Hash
	_, _ = hex.Decode(h[:], []byte(s))
	return h
}

// expired reports whether more than limit milliseconds passed since start.
func (m *Machine) expired(start time.Duration, limit uint32) bool {
	return m.cfg.Now()-start > time.Duration(limit)*time.Millisecond
}

// Advance runs the active barrier's steps as far as they go: B1 gate, B2
// capture and CUT, B3 pins, then B4 waits for hold-acks or the hold deadline.
// An error from the gate, the capture or the pinner leaves the step to be
// retried; its deadline then aborts the barrier.
func (m *Machine) Advance(ctx context.Context) (admin.SnapshotBarrierStatus, error) {
	if err := m.reopenGate(ctx); err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	a := m.active
	if a == nil {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseNoBarrier, "no barrier is running")
	}
	for {
		done, err := m.step(ctx, a)
		if m.stepped != nil {
			m.stepped()
		}
		if err != nil || done {
			if err != nil {
				return admin.SnapshotBarrierStatus{}, err
			}
			return m.Status(a.set)
		}
	}
}

// step runs one step; done means the barrier ended or is held.
func (m *Machine) step(ctx context.Context, a *active) (bool, error) {
	req := a.st.requested
	if a.end != nil {
		return true, m.finish(ctx, a)
	}
	if m.current() != nil {
		return true, m.abort(ctx, a.st, snapshot.ReasonTransition)
	}
	if a.st.step != stepHeld { // no effect before B holds what led to it; release settles by itself
		if err := m.log.Settle(ctx); err != nil {
			if limit, reason := phaseLimit(a.st); m.expired(a.start, limit) {
				return true, m.abort(ctx, a.st, reason)
			}
			return true, partner(err)
		}
	}
	switch a.st.step {
	case stepRequested:
		if m.expired(a.start, req.GateMS) {
			return true, m.abort(ctx, a.st, snapshot.ReasonGateTimeout)
		}
		// A Close that fails may already have stopped admission: from here on
		// an abort reopens the gate.
		a.gated = true
		if err := m.cfg.Gate.Close(ctx, req.Closure); err != nil {
			return true, err
		}
		a.st.step, a.start = stepGated, m.cfg.Now()
		if m.crash(PointGated) {
			return true, ErrCrash
		}
	case stepGated:
		return m.cut(ctx, a)
	case stepPinned:
		if err := m.installPins(a.set); err != nil {
			if m.expired(a.start, req.CutMS) {
				return true, m.abort(ctx, a.st, snapshot.ReasonCutTimeout)
			}
			return true, err
		}
		if m.crash(PointPinned) {
			return true, ErrCrash
		}
		a.st.step, a.start = stepHeld, m.cfg.Now()
	case stepHeld:
		if len(a.st.acks) == len(a.entries) {
			return true, m.release(ctx, a)
		}
		if m.expired(a.start, req.HoldMS) {
			return true, m.abort(ctx, a.st, snapshot.ReasonHoldTimeout)
		}
		return true, nil
	default:
		return true, errors.New("barrier: unexpected step")
	}
	return false, nil
}

// phaseLimit is the deadline of a phase before HELD and the reason it aborts
// with.
func phaseLimit(st *setState) (uint32, snapshot.Reason) {
	if st.step == stepRequested {
		return st.requested.GateMS, snapshot.ReasonGateTimeout
	}
	return st.requested.CutMS, snapshot.ReasonCutTimeout
}

// cut runs B2: capture under the gate, check it, write CUT.
func (m *Machine) cut(ctx context.Context, a *active) (bool, error) {
	req := a.st.requested
	if m.expired(a.start, req.CutMS) {
		return true, m.abort(ctx, a.st, snapshot.ReasonCutTimeout)
	}
	c, err := m.cfg.Capture.Capture(ctx, req.Closure)
	if err != nil {
		return true, fmt.Errorf("barrier: capture: %w", err)
	}
	if m.crash(PointCaptured) {
		return true, ErrCrash
	}
	if m.expired(a.start, req.CutMS) {
		return true, m.abort(ctx, a.st, snapshot.ReasonCutTimeout)
	}
	if c.Authority != m.authHash {
		return true, errors.New("barrier: capture under another authority")
	}
	if m.current() != nil { // the capture may have taken long
		return true, m.abort(ctx, a.st, snapshot.ReasonTransition)
	}
	cuts, floors := append([]record.NormalCut(nil), c.Cuts...), append([]snapshot.Floor(nil), c.Floors...)
	snapshot.SortCuts(cuts)
	snapshot.SortFloors(floors)
	b := req
	b.Phase, b.Previous = snapshot.PhaseCut, ptrTo(a.st.last)
	b.Checkpoint, b.Cuts, b.Floors = ptrTo(c.Checkpoint), cuts, floors
	if _, err := m.append(ctx, b); err != nil {
		return true, err
	}
	if m.crash(PointCut) {
		return true, ErrCrash
	}
	return false, nil
}

// current reports why the configured authority no longer holds, or nil.
func (m *Machine) current() error {
	if m.cfg.Current == nil {
		return nil
	}
	return m.cfg.Current()
}

// release runs B5: the set ends RELEASED. The records settle before A chooses
// that end, so that hold_ms can still abort the set while B is away.
func (m *Machine) release(ctx context.Context, a *active) error {
	if m.current() != nil {
		return m.abort(ctx, a.st, snapshot.ReasonTransition)
	}
	if err := m.log.Settle(ctx); err != nil {
		if m.expired(a.start, a.st.requested.HoldMS) {
			return m.abort(ctx, a.st, snapshot.ReasonHoldTimeout)
		}
		return partner(err)
	}
	b := m.terminal(a.st, snapshot.PhaseReleased)
	for _, s := range a.st.acks {
		b.Acks = append(b.Acks, s.ref)
	}
	snapshot.SortRefs(b.Acks)
	a.end = &b
	return m.finish(ctx, a)
}

// finish ends the set with a.end: B and A record the decision, A writes the
// terminal record, keeps the pins and reopens admission. A alone cannot know
// that no other sequencer took over, so B decides (Records.Decide). Without
// B's answer A asks again, always for the same end, and if none ever comes the
// next sequencer ends the set. Until then neither end is written or reported,
// but the pause does not wait for it (endPause).
//
// Pins that cannot be installed do not keep the pause: the end is durable, and
// the error (errPins) has the caller retry them.
func (m *Machine) finish(ctx context.Context, a *active) error {
	err := m.log.Settle(ctx) // B decides only over records it holds
	if err != nil {
		err = partner(err)
	} else {
		err = m.decide(ctx, *a.end)
	}
	if errors.Is(err, errPartner) {
		m.endPause(ctx, a)
	}
	if err != nil {
		return err
	}
	if _, err := m.append(ctx, *a.end); err != nil {
		return err
	}
	if m.crash(map[snapshot.Phase]Point{snapshot.PhaseReleased: PointReleased, snapshot.PhaseAborted: PointAborted}[a.end.Phase]) {
		return ErrCrash
	}
	m.active = nil
	var pins error
	if a.end.Phase == snapshot.PhaseAborted {
		pins = m.installPins(a.set)
	}
	if a.gated {
		m.reopen = true
		_ = m.reopenGate(ctx) // a failure stays pending and is retried
	}
	if pins != nil {
		return fmt.Errorf("%w: %w", errPins, pins)
	}
	return nil
}

// endPause reopens admission for a set whose end waits for B. That is safe for
// ABORTED at once: A asks for no RELEASED any more, and a later sequencer
// writes one only if somebody asked. It is safe for RELEASED too, since every
// hold is in hand; there the pause lasts to hold_ms, because B normally
// answers sooner.
func (m *Machine) endPause(ctx context.Context, a *active) {
	if !a.gated || a.end.Phase == snapshot.PhaseReleased && !m.expired(a.start, a.st.requested.HoldMS) {
		return
	}
	_ = m.installPins(a.set) // finish tries again and reports
	a.gated, m.reopen = false, true
	_ = m.reopenGate(ctx)
}

// errEnding refuses to change or report the end of a set that waits for B.
func errEnding(a *active) error {
	return refuse(RefuseStepRunning, "set %s: B has not confirmed yet that it ends %s; retry", a.set, a.end.Phase)
}

// errPins marks an abort that is durable although its pins could not be
// installed.
var errPins = errors.New("barrier: the set is aborted, but its pins are not installed")

// abort ends the running barrier with ABORTED, unless A chose an end before.
func (m *Machine) abort(ctx context.Context, st *setState, reason snapshot.Reason) error {
	a := m.active
	if a == nil || a.st != st {
		return fmt.Errorf("barrier: set %s is not the running one", st.requested.Set)
	}
	if a.end == nil {
		b := m.terminal(st, snapshot.PhaseAborted)
		b.Reason = reason
		a.end = &b
	}
	if a.end.Phase != snapshot.PhaseAborted {
		return errEnding(a)
	}
	return m.finish(ctx, a)
}

// reopenGate reopens admission after a terminal record. A failed Open stays
// pending: Request, Advance, HoldAck and Abort retry it first, so the pause
// never waits for a client and never outlives the barrier.
func (m *Machine) reopenGate(ctx context.Context) error {
	if !m.reopen {
		return nil
	}
	if err := m.cfg.Gate.Open(ctx, m.cfg.Authority.Closure); err != nil {
		return fmt.Errorf("barrier: reopen admission: %w", err)
	}
	m.reopen = false
	return nil
}

// ReopenPending reports whether admission is still closed after a terminal
// record because Gate.Open failed.
func (m *Machine) ReopenPending() bool { return m.reopen }

// Abort ends a barrier that is not yet terminal (snapshot-barrier-release
// --abort, or a promotion/transition/loss/membership/emergency action). A
// terminal set only reports its state.
func (m *Machine) Abort(ctx context.Context, set record.UUID, reason snapshot.Reason) (admin.SnapshotBarrierStatus, error) {
	if reason != snapshot.ReasonOperator && reason != snapshot.ReasonTransition {
		return admin.SnapshotBarrierStatus{}, errors.New("barrier: Abort takes operator or transition")
	}
	if err := m.reopenGate(ctx); err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	st := m.sets[set]
	if st == nil {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseUnknownSet, "set %s", set)
	}
	if st.terminal == nil {
		err := m.abort(ctx, st, reason)
		if errors.Is(err, errPartner) {
			err = errEnding(m.active) // the driver asks B again
		}
		if err != nil {
			return admin.SnapshotBarrierStatus{}, err
		}
	}
	return m.Status(set)
}
