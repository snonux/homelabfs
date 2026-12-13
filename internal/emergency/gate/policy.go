package gate

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// compiled is one immutable installed policy.
type compiled struct {
	mode     Mode
	registry em.UUID
	revision uint64
	control  em.ObjectRef
	current  em.NodeLaunch             // designated current launch (emergency)
	grants   map[em.UUID]em.Grant      // admitted recovery-only grants by UUID
	byNode   map[em.UUID]em.NodeLaunch // admitted grantee launches
}

// successor refuses an older Control (ErrRollback, keep prev) and another
// record at the same revision or of another registry (ErrLineage).
func (prev *compiled) successor(next *compiled) error {
	if prev.revision == 0 {
		return nil
	}
	switch {
	case next.registry != prev.registry:
		return fmt.Errorf("%w: control of another registry", ErrLineage)
	case next.revision < prev.revision:
		return fmt.Errorf("%w: control revision %d below installed %d", ErrRollback, next.revision, prev.revision)
	case next.revision == prev.revision && next.control != prev.control:
		return fmt.Errorf("%w: revision %d names another record", ErrLineage, next.revision)
	}
	return nil
}

// compile verifies the Control and its cited objects and derives the mode
// and the admitted grants (Emergency.md G5: denial wins, only the registry
// grants, and a grant also needs the etcd emergency mirror).
func compile(p Policy, local cluster.Identity) (*compiled, error) {
	c, ref, err := loadControl(BootEvidence{Control: p.Control, Minor: p.Minor})
	if err != nil {
		return nil, err
	}
	if fsapi.UUID(c.Cluster) != local.Cluster {
		return nil, fmt.Errorf("%w: control of another cluster", ErrIdentity)
	}
	out := &compiled{registry: c.Registry, revision: c.Revision, control: ref}
	if !registry.Active(c.Phase) {
		if p.Mirror == nil || p.Mirror.Mode == coord.Normal && p.Mirror.Validate() == nil {
			out.mode = NormalMode
		}
		return out, nil
	}
	out.mode = EmergencyMode
	if c.Current == nil {
		return out, nil
	}
	out.current = *c.Current
	out.grants, out.byNode, err = admitGrants(p, c)
	return out, err
}

// admitGrants decodes every cited grant and revocation and keeps the
// unrevoked recovery-only grants from the designated node that the mirror
// lists for every scope volume.
func admitGrants(p Policy, c em.Control) (map[em.UUID]em.Grant, map[em.UUID]em.NodeLaunch, error) {
	revoked := make(map[em.ObjectRef]bool, len(c.Revocations))
	for _, r := range c.Revocations {
		b, err := object(p, r)
		if err != nil {
			return nil, nil, err
		}
		v, err := em.DecodeRevocationObject(b, p.Minor)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: revocation: %w", ErrControl, err)
		}
		revoked[v.Grant] = true
	}
	grants, byNode := make(map[em.UUID]em.Grant), make(map[em.UUID]em.NodeLaunch)
	for _, r := range c.Grants {
		b, err := object(p, r)
		if err != nil {
			return nil, nil, err
		}
		g, err := em.DecodeGrantObject(b, p.Minor)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: grant: %w", ErrControl, err)
		}
		if revoked[r] || !grantBound(g, c) || !mirrored(p.Mirror, c, g) {
			continue
		}
		if _, dup := byNode[g.Launch.Node]; dup {
			return nil, nil, fmt.Errorf("%w: two current grants for one node", ErrControl)
		}
		grants[g.Grant], byNode[g.Launch.Node] = g, g.Launch
	}
	return grants, byNode, nil
}

func object(p Policy, r em.ObjectRef) ([]byte, error) {
	b, ok := p.Objects[r]
	if !ok {
		return nil, fmt.Errorf("%w: cited object missing", ErrControl)
	}
	got, err := registry.ObjectRefOf(b)
	if err != nil || got != r {
		return nil, fmt.Errorf("%w: cited object does not match its ref", ErrControl)
	}
	return b, nil
}

// grantBound: a recovery-only grant of this registry generation whose
// source is the designated node (decided 2026-12-13; see Emergency.md EM13).
func grantBound(g em.Grant, c em.Control) bool {
	return g.Role == em.GrantRecoveryOnly && g.Registry == c.Registry && g.Cluster == c.Cluster &&
		g.Generation == c.Generation && g.Source == c.Designated && g.Launch.Node != c.Designated
}

// mirrored requires the etcd emergency mirror of this generation and
// designated node to list the grantee for every volume of the grant scope.
func mirrored(m *coord.Policy, c em.Control, g em.Grant) bool {
	if m == nil || m.Mode != coord.Emergency || m.EmergencyGeneration != fsapi.UUID(c.Generation) ||
		m.ServingNode != fsapi.UUID(c.Designated) {
		return false
	}
	for _, k := range g.Scope.Closures {
		for _, v := range k.Volumes {
			if m.CheckRecovery(fsapi.UUID(g.Launch.Node), fsapi.UUID(v)) != nil {
				return false
			}
		}
	}
	return len(g.Scope.Closures) > 0
}

// paired returns the incarnation of the one peer a grant pairs local with.
func (c *compiled) paired(local cluster.Identity, peer fsapi.UUID) (fsapi.UUID, bool) {
	if c.mode != EmergencyMode || len(c.byNode) == 0 {
		return fsapi.UUID{}, false
	}
	if fsapi.UUID(c.current.Node) == local.Node {
		l, ok := c.byNode[em.UUID(peer)]
		return fsapi.UUID(l.Incarnation), ok
	}
	l, ok := c.byNode[em.UUID(local.Node)]
	if ok && fsapi.UUID(l.Incarnation) == local.Incarnation && fsapi.UUID(c.current.Node) == peer {
		return fsapi.UUID(c.current.Incarnation), true
	}
	return fsapi.UUID{}, false
}

// checkRecovery admits only a transfer from the designated current launch to
// the grantee, or a report back, bound to the grant UUID, on the session
// between exactly those two launches.
func (c *compiled) checkRecovery(local, peer cluster.Identity, f transport.Frame, d transport.Direction) error {
	g, ok := c.grants[em.UUID(f.Binding)]
	if !ok {
		return fmt.Errorf("%w: no current recovery grant binds kind %d", ErrDenied, f.Kind)
	}
	var from, to em.NodeLaunch
	switch f.Kind {
	case transport.Data, transport.ArtifactChunk:
		from, to = c.current, g.Launch
	case transport.Need, transport.Fetch, transport.Progress:
		from, to = g.Launch, c.current
	default:
		return fmt.Errorf("%w: kind %d is not a recovery transfer", ErrDenied, f.Kind)
	}
	near, far := from, to
	switch d {
	case transport.Outgoing:
	case transport.Incoming:
		near, far = to, from
	default:
		return fmt.Errorf("%w: direction %d", ErrDenied, d)
	}
	if !sameLaunch(f.Source, f.SourceIncarnation, from) || !sameLaunch(f.Destination, f.DestinationIncarnation, to) ||
		!sameLaunch(local.Node, local.Incarnation, near) || !sameLaunch(peer.Node, peer.Incarnation, far) {
		return fmt.Errorf("%w: frame outside the granted launches", ErrDenied)
	}
	return nil
}

func sameLaunch(node, inc fsapi.UUID, l em.NodeLaunch) bool {
	return node == fsapi.UUID(l.Node) && inc == fsapi.UUID(l.Incarnation)
}
