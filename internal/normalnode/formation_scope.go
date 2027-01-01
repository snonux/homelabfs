package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// The first formation of an authority by the exchange directory (ad5, before T10; Replication-protocol-W1-config.md,
// "Ordered first launch"). It needs less than the return of C, which shares its code: with the mesh of
// all_origin_retention the nodes have more sessions, and a formation counts only those with A (FormationLinks). The
// return stays without a mesh, as only its listener relies on that.

// notInScope says in words why a formation waits. It is an ErrNotReady.
func notInScope(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrNotReady, fmt.Sprintf(format, args...))
}

// threeCopies: a is over one volume with a copy at each of three nodes, A and B among them. One more node may be admitted: it takes
// writes and keeps no copy (docs/design/Fourth-node.md), so it says what it is as the third node does, and nobody asks it for a copy.
func threeCopies(a *record.NormalAuthority) bool {
	if len(a.Volumes) != 1 {
		return false
	}
	of := a.Volumes[0].Replicas
	return len(of) == 3 && (len(a.Admitted) == 3 || len(a.Admitted) == 4) && slices.Contains(of, a.Sequencer.Node) && slices.Contains(of, a.OwnerPartner.Node) &&
		!slices.ContainsFunc(of, func(n record.UUID) bool { return !slices.Contains(a.Admitted, n) })
}

// formationScopeLocked: one authority was installed, once in this launch, over one volume with a copy at each of three
// nodes, and it gives this node its right.
func (r *Replication) formationScopeLocked() error {
	a := r.authority
	switch {
	case r.closed:
		return notInScope("this node ends")
	case a == nil:
		return notInScope("no authority is installed")
	case r.generation != 1:
		return notInScope("the authority was installed %d times in this launch", r.generation)
	case !threeCopies(a):
		return notInScope("the authority has to be over one volume with a copy at each of three nodes, and at most one node more")
	case r.auth.Permitted(r.local) == 0:
		return notInScope("the authority gives this launch no right: it names another one, or this node promised to end it")
	}
	return nil
}

// FormationCandidate is a private copy of the authority to form, for the check against etcd. The error says what is missing.
func (s RestartSessions) FormationCandidate() (record.NormalAuthority, record.Hash, error) {
	r := s.Node.repl
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.formationScopeLocked(); err != nil {
		return record.NormalAuthority{}, record.Hash{}, err
	}
	if s.Node.takeover != nil && len(r.authority.Admitted) != 3 {
		return record.NormalAuthority{}, record.Hash{}, notInScope("no takeover knows a fourth node yet, and this daemon has all_origin_takeover")
	}
	return r.authorityCopyLocked()
}

// authorityCopyLocked needs an installed authority.
func (r *Replication) authorityCopyLocked() (record.NormalAuthority, record.Hash, error) {
	raw, err := record.EncodeNormalAuthority(*r.authority)
	if err != nil {
		return record.NormalAuthority{}, record.Hash{}, err
	}
	copied, err := record.DecodeNormalAuthority(raw)
	return copied, r.hash, err
}

// reservationReader is the part of a coord.Client that tells of an attempt which has reserved a volume.
type reservationReader interface {
	GetReservation(context.Context, record.UUID) (coord.ReservationRecord, error)
}

// CheckFormation refuses each step of a formation unless etcd names this very authority for its volume and this node's
// floor is at exactly its grant, without a promise. A node that can be taken over also refuses it once an attempt has
// reserved the volume, and never takes a reader that cannot say all of this: the authority may be closed any time then,
// and nobody may tell that it serves.
func (s RestartSessions) CheckFormation(ctx context.Context, reader ActivationReader, hash record.Hash, origin record.UUID) error {
	a, h, err := s.FormationCandidate()
	if err != nil {
		return err
	}
	if h != hash || reader == nil || recovery.ScopeOf(a, origin).Path != recovery.Restart {
		return ErrNotReady
	}
	if err := s.checkPointer(ctx, reader, a, h, origin); err != nil {
		return err
	}
	if s.Node.takeover != nil {
		if err := unreserved(ctx, reader, a); err != nil {
			return err
		}
	}
	if _, now, err := s.FormationCandidate(); err != nil || now != h {
		return errors.Join(ErrNotReady, err)
	}
	return errors.Join(s.Node.notPromised(a), ctx.Err())
}

func unreserved(ctx context.Context, reader ActivationReader, a record.NormalAuthority) error {
	attempts, ok := reader.(reservationReader)
	if !ok {
		return notInScope("this reader does not tell of attempts")
	}
	volume := a.Volumes[0].Volume
	r, err := attempts.GetReservation(ctx, volume)
	if errors.Is(err, coord.ErrNotFound) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read the reservation of %v: %w", volume, err)
	}
	active, err := reader.GetActivation(ctx, volume)
	if err != nil {
		return fmt.Errorf("read the activation of %v: %w", volume, err)
	}
	if r.Reservation.Attempt != active.Activation.Attempt {
		return notInScope("the attempt %v has reserved the volume", r.Reservation.Attempt)
	}
	return nil
}

// notPromised: nothing in the control root of this node closes a. It reads no disk and asks nobody.
func (n *Node) notPromised(a record.NormalAuthority) error {
	if n.promises == nil {
		return nil
	}
	if err := n.promises.Shut(a); err != nil {
		return fmt.Errorf("%w: this node promised to end the authority, or cannot say: %w", ErrNotReady, err)
	}
	return nil
}

// recordOrdered is recordCommitted for the votes of links. A promise that came since CheckFormation, or while the record
// was written, keeps the node from telling that it serves.
func (n *Node) recordOrdered(ctx context.Context, m FormationManifest, a record.NormalAuthority, links FormationLinks) error {
	if current, ok := (RestartSessions{Node: n}).FormationLinks(m); !ok || current != links {
		return ErrNotReady
	}
	if err := n.notPromised(a); err != nil {
		return err
	}
	if err := n.recordCommitted(ctx, m); err != nil {
		return err
	}
	return n.notPromised(a)
}
