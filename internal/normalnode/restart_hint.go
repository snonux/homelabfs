package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// ActivationReader reads the registration once per member per pass.
type ActivationReader interface {
	GetActivation(context.Context, record.UUID) (coord.ActivationRecord, error)
}

// coordinatedDiscovery supplies the missing STARTING pointer. A peer can
// attest continuity and supply authority bytes, never speak for coordination.
// The machine separately verifies the hash, lineage, inventory and revocation.
type coordinatedDiscovery struct {
	reader    ActivationReader
	candidate record.NormalAuthority
	self      record.UUID
	peer      recovery.Discovery
}

func (d coordinatedDiscovery) Discover(ctx context.Context) (recovery.Discovered, error) {
	p, err := restartPointer(ctx, d.reader, d.candidate, d.self)
	if err != nil || p == nil {
		return recovery.Discovered{}, err
	}
	found, err := d.peer.Discover(ctx)
	if err != nil || ctx.Err() != nil {
		return recovery.Discovered{}, errors.Join(err, ctx.Err())
	}
	found.Pointer = p
	return found, nil
}

// All members must have been written by the same transaction. An
// unreachable first read leaves discovery responsible for finding a
// pointer. A partial vector is never used, even as a hint.
func restartPointer(ctx context.Context, r ActivationReader, a record.NormalAuthority, self record.UUID) (*recovery.Pointer, error) {
	if len(a.Volumes) == 0 || len(a.Volumes) > coord.MaxClosureMembers {
		return nil, coord.ErrClosureTooLarge
	}
	var first coord.ActivationRecord
	for i, v := range a.Volumes {
		got, err := r.GetActivation(ctx, v.Volume)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if i == 0 && errors.Is(err, coord.ErrUnavailable) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read activation of %v: %w", v.Volume, err)
		}
		if got.Revision <= 0 || !got.Activation.ValidFor(a.Cluster, v.Volume) {
			return nil, errors.New("normalnode: invalid restart activation")
		}
		if i == 0 {
			first = got
			first.Activation.Lineage = slices.Clone(got.Activation.Lineage)
		} else if !sameVector(first, got) {
			return nil, errors.New("normalnode: mixed restart activations")
		}
	}
	return activationHint(first.Activation, a, self)
}

func sameVector(first, next coord.ActivationRecord) bool {
	x, y := first.Activation, next.Activation
	return first.Revision == next.Revision && x.Attempt == y.Attempt && x.Authority == y.Authority &&
		x.Manifest == y.Manifest && x.Sequencer == y.Sequencer && x.Partner == y.Partner && slices.Equal(x.Lineage, y.Lineage)
}

func activationHint(x coord.Activation, a record.NormalAuthority, self record.UUID) (*recovery.Pointer, error) {
	var h record.Hash
	if _, err := hex.Decode(h[:], []byte(x.Authority)); err != nil {
		return nil, err
	}
	installed, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	for _, role := range []coord.Launch{x.Sequencer, x.Partner} {
		if role.Node == self || !slices.Contains(a.Admitted, role.Node) {
			return nil, errors.New("normalnode: activated roles outside plain restart scope")
		}
	}
	if h == (record.Hash{}) || h == installed && (record.Launch(x.Sequencer) != a.Sequencer || record.Launch(x.Partner) != a.OwnerPartner) {
		return nil, errors.New("normalnode: inconsistent activation authority or launches")
	}
	return &recovery.Pointer{Authority: h, Sequencer: x.Sequencer.Node, Partner: x.Partner.Node}, nil
}
