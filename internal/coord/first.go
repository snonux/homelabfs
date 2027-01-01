package coord

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// The first authority of a volume in etcd (ad5, T17; Coordination.md, "The first
// authority"). No attempt made it, so neither Allocate nor Activate can write it, and
// without it a takeover has no predecessor to name. What is here only creates: what is there
// is never replaced, and exactly the same again is no error.

var (
	// ErrOtherAuthority means that the store has another authority, a grant or an attempt
	// for the volume. Nothing of the volume was written: only a transition changes these.
	ErrOtherAuthority = errors.New("coordination already has another history for this volume")
	// ErrOtherPolicy means that the stored policy does not hold this registry and volume.
	ErrOtherPolicy = errors.New("the stored coordination policy is another one")
)

// First is the first authority of one volume, as the installed file has it. History is that
// of the file: it is recorded, not allocated.
type First struct {
	Volume             fsapi.UUID
	History            cluster.History
	Authority          string // lowercase hex of the authority's hash
	Lineage            []string
	Sequencer, Partner Launch
}

// RegisterFirst writes f and, if there is none, the policy p. First it looks: exactly f there
// already is success and writes nothing, anything else of the volume is ErrOtherAuthority. Then
// the policy, as the grant names its revision, and last the grant and the activation in one
// transaction. Between the two etcd has a policy and no authority; the same call goes on from
// there. After an uncertain answer it looks once more. An error that is neither ErrOther... nor
// a refusal of the arguments leaves the outcome open, and the same call may be made again.
func RegisterFirst(ctx context.Context, operator, controller *Client, p Policy, f First) (Observation, error) {
	if err := errors.Join(operator.check(), controller.check()); err != nil {
		return Observation{}, err
	}
	if operator.capability != Operator || controller.capability != Controller || operator.cluster != controller.cluster || p.Mode != Normal || p.LossHold != nil {
		return Observation{}, ErrDenied
	}
	g, a, err := controller.firstRecords(p, f)
	if err != nil {
		return Observation{}, err
	}
	if o, err := controller.first(ctx, g, a); !errors.Is(err, ErrNotFound) {
		if err == nil && len(p.Registry.Volumes) > 1 { // it is there, but the caller also asks for a policy with others
			s, failed := operator.GetPolicy(ctx)
			if _, err = covering(s, failed, p); err != nil {
				return Observation{}, err
			}
		}
		return o, err
	}
	s, err := operator.ensurePolicy(ctx, p)
	if err != nil {
		return Observation{}, err
	}
	g.PolicyRevision = s.Revision
	written := controller.writeFirst(ctx, g, a)
	o, err := controller.first(ctx, g, a)
	if err != nil {
		return Observation{}, errors.Join(err, written)
	}
	return o, nil
}

// ensurePolicy creates p, or accepts a stored normal policy with the same registry revision,
// nodes and volumes of p; it may hold more volumes. It changes no stored policy.
func (c *Client) ensurePolicy(ctx context.Context, p Policy) (Snapshot, error) {
	s, err := c.GetPolicy(ctx)
	if !errors.Is(err, ErrNotFound) {
		return covering(s, err, p)
	}
	s, put := c.PutPolicy(ctx, 0, p)
	if put == nil {
		return s, nil
	}
	// Somebody was first, or the answer was lost.
	if s, err = c.GetPolicy(ctx); err != nil {
		return Snapshot{}, errors.Join(put, err)
	}
	return covering(s, nil, p)
}

func covering(s Snapshot, err error, p Policy) (Snapshot, error) {
	if err != nil {
		return Snapshot{}, err
	}
	have, want := s.Policy.Registry, p.Registry
	for _, v := range want.Volumes { // one with a hold has an authority, so this is only for an etcd that somebody edited
		if err := s.Policy.held(v.ID); err != nil {
			return Snapshot{}, err
		}
	}
	if s.Policy.Mode != Normal {
		return Snapshot{}, fmt.Errorf("%w: its mode is %q", ErrOtherPolicy, s.Policy.Mode)
	}
	if have.Revision != want.Revision {
		return Snapshot{}, fmt.Errorf("%w: registry revision %d, not %d", ErrOtherPolicy, have.Revision, want.Revision)
	}
	if !reflect.DeepEqual(orderedNodes(have.Nodes), orderedNodes(want.Nodes)) {
		return Snapshot{}, fmt.Errorf("%w: other nodes, addresses or admissions", ErrOtherPolicy)
	}
	for _, v := range want.Volumes {
		i := slices.IndexFunc(have.Volumes, func(x cluster.Volume) bool { return x.ID == v.ID })
		if i < 0 {
			return Snapshot{}, fmt.Errorf("%w: it has no volume %s", ErrOtherPolicy, v.ID)
		}
		x := have.Volumes[i]
		if x.History != v.History || !reflect.DeepEqual(orderedMembers(x.Members), orderedMembers(v.Members)) {
			return Snapshot{}, fmt.Errorf("%w: another history or other members for volume %s", ErrOtherPolicy, v.ID)
		}
	}
	return s, nil
}

// The order of a list in a cluster file or a policy says nothing.
func orderedNodes(in []cluster.Node) []cluster.Node {
	out := slices.Clone(in)
	for i := range out {
		out[i].Addresses = slices.SortedFunc(slices.Values(out[i].Addresses), netip.Addr.Compare)
	}
	slices.SortFunc(out, func(a, b cluster.Node) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out
}

func orderedMembers(in []cluster.Member) []cluster.Member {
	return slices.SortedFunc(slices.Values(in), func(a, b cluster.Member) int { return bytes.Compare(a.Node[:], b.Node[:]) })
}

// firstRecords are the two values of f. The same f always makes the same activation, so a
// repeat can tell its own from another. There was no attempt and is no manifest: both names
// are derived from the authority, and transitions/ has no such attempt.
// The grant has no policy revision yet.
func (c *Client) firstRecords(p Policy, f First) (Grant, Activation, error) {
	if !f.Volume.Valid() || !validHistory(f.History) || !validHash(f.Authority) {
		return Grant{}, Activation{}, ErrDenied
	}
	if err := admitsFirst(p, f); err != nil {
		return Grant{}, Activation{}, err
	}
	attempt := sha256.Sum256([]byte("HOMELABFS-FIRST-ATTEMPT/1 " + f.Authority))
	manifest := sha256.Sum256([]byte("HOMELABFS-FIRST-MANIFEST/1 " + f.Authority))
	id := fsapi.UUID(attempt[:16])
	id[6], id[8] = id[6]&0x0f|0x80, id[8]&0x3f|0x80 // version 8: made of a hash
	a := Activation{Format: 1, Cluster: c.cluster, Volume: f.Volume, Attempt: id, Authority: f.Authority, Manifest: hex.EncodeToString(manifest[:]),
		Sequencer: f.Sequencer, Partner: f.Partner, Lineage: slices.Clone(f.Lineage)}
	if err := a.validateRoles(); err != nil {
		return Grant{}, Activation{}, err
	}
	if err := validHashes(a.Lineage, MaxClosureMembers); err != nil {
		return Grant{}, Activation{}, err
	}
	g := Grant{Format: 1, Cluster: c.cluster, Volume: f.Volume, Owner: f.Sequencer.Node, Incarnation: f.Sequencer.Incarnation, History: f.History}
	return g, a, nil
}

// first is what the store has, if it is g and a. ErrNotFound: it has nothing at all.
func (c *Client) first(ctx context.Context, g Grant, a Activation) (Observation, error) {
	values, err := c.store.read(ctx, false, c.grantKey(a.Volume), c.activationKey(a.Volume), c.reservationKey(a.Volume))
	if err != nil {
		return Observation{}, err
	}
	if values[2].revision != 0 {
		return Observation{}, fmt.Errorf("%w: an attempt of a takeover has reserved it", ErrOtherAuthority)
	}
	if values[0].revision == 0 && values[1].revision == 0 {
		return Observation{}, ErrNotFound
	}
	if values[0].revision != values[1].revision {
		return Observation{}, fmt.Errorf("%w: its grant and its activation are not of one write", ErrOtherAuthority)
	}
	grant, err := c.allocation(values[0], a.Volume)
	if err != nil {
		return Observation{}, err
	}
	active, err := c.activation(values[1], a.Volume)
	if err != nil {
		return Observation{}, err
	}
	g.PolicyRevision = grant.Grant.PolicyRevision // a later policy does not unmake it
	want, err := encode(a)
	if err != nil {
		return Observation{}, err
	}
	if grant.Grant != g || !bytes.Equal(values[1].bytes, want) {
		return Observation{}, fmt.Errorf("%w: authority %s at epoch %d", ErrOtherAuthority, active.Activation.Authority, grant.Grant.History.Epoch)
	}
	return Observation{Store: values[0].cluster, Grant: &grant, Activation: &active}, nil
}

// admitsFirst holds f against its policy, as Allocate holds a candidate.
func admitsFirst(p Policy, f First) error {
	if err := p.Validate(); err != nil {
		return err
	}
	v, err := p.candidate(Request{Volume: f.Volume, Owner: f.Sequencer.Node})
	if err != nil {
		return err
	}
	if v.History != f.History || !slices.ContainsFunc(v.Members, func(m cluster.Member) bool { return m.Node == f.Partner.Node }) {
		return fmt.Errorf("the policy has another history for volume %s, or not its partner as a member", f.Volume)
	}
	return nil
}

// writeFirst takes the configuration as Allocate does: no later history may use it again.
func (c *Client) writeFirst(ctx context.Context, g Grant, a Activation) error {
	grant, err := encode(g)
	if err != nil {
		return err
	}
	active, err := encodeBounded(a, maxClosureKeyBytes)
	if err != nil {
		return err
	}
	configuration := c.configurationKey(g.History.Configuration)
	checks := []condition{{c.prefix + "policy", g.PolicyRevision}, {c.grantKey(g.Volume), 0}, {c.activationKey(g.Volume), 0}, {c.reservationKey(g.Volume), 0}, {configuration, 0}}
	if _, err = c.store.commit(ctx, checks, []update{{c.grantKey(g.Volume), grant}, {c.activationKey(g.Volume), active}, {configuration, grant}}); errors.Is(err, ErrConflict) {
		return fmt.Errorf("the policy changed, or configuration %s was used before: %w", g.History.Configuration, err)
	}
	return err
}
