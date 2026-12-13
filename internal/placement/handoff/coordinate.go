package handoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
)

// RC10 closure reservation and activation for a cooperative handoff.
//
// Decided 2026-12-13 under the owner's delegation; the owner may override:
// a handoff reserves through the unchanged RC02/RC10 closure reservation
// (Coordination.md, "Closure reservation (RC02 addendum)") with
// ReserveTrigger. Reserve serializes the closure against its exact
// predecessor grant revisions and allocates the higher epoch/term; Activate
// writes the successor grant (owner A') and activations/<volume>. Both are
// what phases 1 and 4 need. The etcd value names no placement trigger and no
// target pair: the control-root ATTEMPT header binds the exact value's
// SHA-256 (Reservation) and names A'/B', and the activation names them.
// Adding a placement trigger and Target/TargetPartner to the etcd attempt
// value is left to a task that owns internal/coord.

// ReserveTrigger is the coord trigger a handoff reservation carries. The
// trigger is diagnostic in coord (it is never serving authority); any later
// crash transition supersedes the reservation by naming it.
const ReserveTrigger = coord.TriggerSequencer

// ErrReservation reports an etcd attempt record under this attempt ID that is
// not this request (another controller, closure or predecessor).
var ErrReservation = errors.New("handoff: etcd attempt does not match the request")

// Coordinator is the coordination surface the handoff uses.
type Coordinator interface {
	coord.ClosureAllocator
	GetAttempt(context.Context, UUID) (coord.AttemptRecord, error)
	GetActivation(context.Context, UUID) (coord.ActivationRecord, error)
}

// ReserveRequest builds the handoff's closure reservation request.
func ReserveRequest(attempt UUID, ctrl Launch, members []coord.MemberRevision, predecessor Hash, supersedes []UUID, policyRevision int64) coord.ReserveRequest {
	return coord.ReserveRequest{Attempt: attempt, Controller: coord.Launch{Node: ctrl.Node, Incarnation: ctrl.Incarnation}, Trigger: ReserveTrigger,
		Members: slices.Clone(members), Predecessors: []string{HexHash(predecessor)}, Supersedes: slices.Clone(supersedes), PolicyRevision: policyRevision}
}

// ReserveClosure reserves under the attempt ID with a linearizable read
// first, so a resend after a crash or a lost reply never reserves twice. A
// lost commit reply is resolved by reading again, never by assuming either
// outcome.
func ReserveClosure(ctx context.Context, c Coordinator, req coord.ReserveRequest) (coord.AttemptRecord, error) {
	rec, err := c.GetAttempt(ctx, req.Attempt)
	if errors.Is(err, coord.ErrNotFound) {
		_, rerr := c.Reserve(ctx, req)
		if rec, err = c.GetAttempt(ctx, req.Attempt); err != nil {
			return coord.AttemptRecord{}, errors.Join(rerr, err)
		}
	}
	if err != nil {
		return coord.AttemptRecord{}, err
	}
	if !matches(rec.Attempt, req) {
		return coord.AttemptRecord{}, ErrReservation
	}
	return rec, nil
}

func matches(a coord.Attempt, req coord.ReserveRequest) bool {
	if a.Controller != req.Controller || a.Trigger != req.Trigger || !slices.Equal(a.Predecessors, req.Predecessors) || len(a.Members) != len(req.Members) {
		return false
	}
	for i, m := range req.Members {
		if a.Members[i] != m.Volume {
			return false
		}
	}
	return true
}

// ReservationHash is the SHA-256 of the etcd attempt value (coord stores
// values as their JSON encoding).
func ReservationHash(a coord.Attempt) (Hash, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return Hash{}, err
	}
	return sha256.Sum256(b), nil
}

// HexHash is the lowercase hex form coord uses for hashes.
func HexHash(h Hash) string { return hex.EncodeToString(h[:]) }

// ActivateClosure activates every member for the attempt, reading each
// member's activations/<volume> first: when all already name this attempt
// nothing is written (a resend); when none does, one Activate covers all; a
// mix, or another attempt's activation after a lost reply, is an error. The
// request's Activations are filled from the reads.
func ActivateClosure(ctx context.Context, c Coordinator, members []UUID, req coord.ActivateRequest) ([]coord.ActivationRecord, error) {
	acts, mine, err := readActivations(ctx, c, members, req.Attempt)
	if err != nil {
		return nil, err
	}
	switch mine {
	case len(members):
		return acts, nil
	case 0:
	default:
		return nil, fmt.Errorf("handoff: %d of %d members activated", mine, len(members))
	}
	req.Activations = nil
	for i, m := range members {
		req.Activations = append(req.Activations, coord.MemberRevision{Volume: m, Revision: acts[i].Revision})
	}
	_, aerr := c.Activate(ctx, req)
	acts, mine, err = readActivations(ctx, c, members, req.Attempt)
	if err != nil {
		return nil, errors.Join(aerr, err)
	}
	if mine != len(members) {
		return nil, errors.Join(aerr, fmt.Errorf("handoff: activation not committed (%d of %d)", mine, len(members)))
	}
	return acts, nil
}

// readActivations reads each member's activation (a zero record when
// absent) and counts those naming the attempt.
func readActivations(ctx context.Context, c Coordinator, members []UUID, attempt UUID) ([]coord.ActivationRecord, int, error) {
	var out []coord.ActivationRecord
	mine := 0
	for _, m := range members {
		a, err := c.GetActivation(ctx, m)
		if errors.Is(err, coord.ErrNotFound) {
			a, err = coord.ActivationRecord{}, nil
		}
		if err != nil {
			return nil, 0, err
		}
		if a.Revision != 0 && a.Activation.Attempt == attempt {
			mine++
		}
		out = append(out, a)
	}
	return out, mine, nil
}
