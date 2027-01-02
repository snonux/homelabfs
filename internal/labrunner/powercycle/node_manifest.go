package powercycle

import (
	"fmt"
	"slices"
)

// hasForOne is has for the maintenance of one node.
func (m Manifest) hasForOne(t Target) (must, may []string, err error) {
	must = []string{Observe}
	here := t.Node == m.Maintain
	switch t.Kind {
	case Client:
		if !m.moves(t) {
			return must, nil, nil
		}
		return append(must, Stop, Start), []string{Verify}, nil
	case Coordination:
	case Guest:
		if here {
			must = append(must, Start)
			if m.idle { // that of a node with a role is ended by the fence broker, which proves it
				must = append(must, Stop)
			}
		}
	case Daemon:
		must = append(must, Status)
		if here {
			must = append(must, Stop, Start)
			if t.Role != Third {
				must = append(must, Join)
			}
		}
		takesOver := m.roleOf(m.Maintain) != Third
		if takesOver || here {
			must = append(must, Plan)
		}
		if takesOver && t.Node == m.leadsFrom() {
			must = append(must, Takeover)
		}
	}
	if t.Kind == Daemon && !slices.Contains([]string{Sequencer, Partner, Third}, t.Role) || t.Kind != Daemon && t.Role != "" {
		err = fmt.Errorf("role %q", t.Role)
	}
	return must, nil, err
}

// roleOf is the role of the daemon at node, or nothing.
func (m Manifest) roleOf(node string) string {
	for _, t := range m.Targets {
		if t.Kind == Daemon && t.Node == node {
			return t.Role
		}
	}
	return ""
}

// leadsFrom is the node whose daemon says who is who and begins the takeover, if there is one: the sequencer itself if its partner goes away, else
// the third node.
func (m Manifest) leadsFrom() string {
	role := Leader
	if m.Maintain != "" {
		if role = Third; m.roleOf(m.Maintain) == Partner {
			role = Sequencer
		}
	}
	for _, t := range m.Targets {
		if t.Kind == Daemon && t.Role == role {
			return t.Node
		}
	}
	return ""
}

// moves says whether this client has to go to another node. Behind the takeover only the former third node serves clients.
func (m Manifest) moves(t Target) bool {
	return m.roleOf(m.Maintain) != Third && m.roleOf(t.Node) != Third
}

// leads is the daemon of leadsFrom.
func (m Manifest) leads() Target {
	node := m.leadsFrom()
	return m.Targets[slices.IndexFunc(m.Targets, func(t Target) bool { return t.Kind == Daemon && t.Node == node })]
}

// gone is the daemon that a takeover replaces, or that is maintained.
func (m Manifest) gone() Target {
	if m.Maintain == "" {
		return m.daemon(Sequencer)
	}
	return m.daemon(m.roleOf(m.Maintain))
}

// pair are the two others, which serve while it is away. The one that serves the clients then is the last, if they move.
func (m Manifest) pair() (out []Target) {
	gone := m.gone()
	for _, role := range []string{Sequencer, Partner, Leader, Third} {
		for _, t := range m.of(Daemon) {
			if t.Role == role && t.Node != gone.Node {
				out = append(out, t)
			}
		}
	}
	return out
}

// checkClients: which nodes serve clients depends on the front end and on whether there was a takeover, so a client may be at any of the three. But the
// third node goes without a takeover only if it has no role, and then it serves none.
func (m Manifest) checkClients() (errs []error) {
	for _, t := range m.of(Client) {
		switch role := m.roleOf(t.Node); {
		case m.Maintain == "":
		case role == "":
			errs = append(errs, fmt.Errorf("target %q: %q is not the node of a daemon", t.Name, t.Node))
		case role == Third && t.Node == m.Maintain:
			errs = append(errs, fmt.Errorf("target %q: the third node serves no client if it can go away without a takeover", t.Name))
		}
	}
	return errs
}
