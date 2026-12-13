package promotion

import (
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Head is the class of the head slot (granted, not yet published) when A
// detects B's loss (Takeover.md, "Losing B while A stays continuous").
type Head uint8

// Head classes, in the order of the head-slot table.
const (
	HeadNone          Head = iota // no granted unpublished slot
	HeadRemote                    // a W slot, W ≠ A: M for it is A
	HeadOwnerUnchosen             // owner-origin, no durable choice or an unaccepted DECLINE: A appends a DECLINE
	HeadOwnerCommit               // owner-origin durable COMMIT without B's CHOICE acceptance
	HeadOwnerResult               // owner-origin selected after B's CHOICE acceptance, B's RESULT acceptance missing
	HeadOwnerRetained             // owner-origin, B's acceptance A needs next arrived
)

var headNames = [...]string{"none", "remote", "owner-unchosen", "owner-commit", "owner-result", "owner-retained"}

func (h Head) String() string {
	if int(h) < len(headNames) {
		return headNames[h]
	}
	return fmt.Sprintf("head(%d)", uint8(h))
}

// Durable choice values at A (OriginChoice.Choice).
const (
	ChoiceCommit  uint8 = 1
	ChoiceDecline uint8 = 2
)

// HeadFacts are A's facts about its head slot: whether a slot is granted and
// unpublished, whether A is its origin, A's durable choice (0 for none) and
// which B acceptances A holds for it.
type HeadFacts struct {
	Granted, Published, OwnerOrigin bool
	Choice                          uint8
	ChoiceAccepted, ResultAccepted  bool
}

// ClassifyHead maps the facts to a head-slot table row. A DECLINE that B
// accepted lets A select NO_EFFECT with M's retained DECLINE, so it is
// retained; an unaccepted one is unretained like no choice at all.
func ClassifyHead(f HeadFacts) Head {
	switch {
	case !f.Granted || f.Published:
		return HeadNone
	case !f.OwnerOrigin:
		return HeadRemote
	case f.Choice == ChoiceCommit && f.ResultAccepted:
		return HeadOwnerRetained
	case f.Choice == ChoiceCommit && f.ChoiceAccepted:
		return HeadOwnerResult
	case f.Choice == ChoiceCommit:
		return HeadOwnerCommit
	case f.Choice == ChoiceDecline && f.ChoiceAccepted:
		return HeadOwnerRetained
	}
	return HeadOwnerUnchosen
}

// Unretained reports a head slot whose next step needs a B acceptance that
// is missing.
func (h Head) Unretained() bool {
	return h == HeadOwnerUnchosen || h == HeadOwnerCommit || h == HeadOwnerResult
}

// Scope is what a B loss gates.
type Scope uint8

// Gate scopes.
const (
	ScopeOpen        Scope = iota // nothing gated (B' installed)
	ScopeOwnerOrigin              // owner-origin grants only
	ScopeAll                      // grants of every origin
)

// Scope is the gate scope until B' is installed.
func (h Head) Scope() Scope {
	if h.Unretained() {
		return ScopeAll
	}
	return ScopeOwnerOrigin
}

// Install errors.
var (
	ErrRevoked        = errors.New("promotion: B' is the revoked B launch")
	ErrHeadUnretained = errors.New("promotion: B' does not retain the unretained head slot")
	ErrInstalled      = errors.New("promotion: another B' is already installed")
)

// PartnerGate is A's grant gate from B's loss to the install of B'. It never
// times out: only Install opens it.
type PartnerGate struct {
	old, partner record.Launch
	head         Head
	installed    bool
}

// LoseB starts the gate for the old B launch and the head class at loss.
// From here A refuses every partner-role receipt of the old launch.
func LoseB(old record.Launch, head Head) *PartnerGate { return &PartnerGate{old: old, head: head} }

// Head is the head-slot class recorded at B's loss.
func (g *PartnerGate) Head() Head { return g.head }

// Scope is the current gate scope.
func (g *PartnerGate) Scope() Scope {
	if g.installed {
		return ScopeOpen
	}
	return g.head.Scope()
}

// Admit reports whether A may grant a new slot of the given origin kind;
// a refused request is QUEUED or BUSY, never declined.
func (g *PartnerGate) Admit(ownerOrigin bool) bool {
	switch g.Scope() {
	case ScopeAll:
		return false
	case ScopeOwnerOrigin:
		return !ownerOrigin
	}
	return true
}

// Accepts reports whether a partner-role receipt from l counts at A: only
// from the installed B', never from the revoked launch.
func (g *PartnerGate) Accepts(l record.Launch) bool {
	return g.installed && l == g.partner && l != g.old
}

// Install binds B' after the partner transition installed it. retainsHead
// states that the durable receipt of B' covers the head slot's grant, fragment,
// choice, result and recovery selection; it is required for an unretained
// head. A repeated install of the same B' is a no-op.
func (g *PartnerGate) Install(b record.Launch, retainsHead bool) error {
	switch {
	case b == g.old || !b.Node.Valid() || !b.Incarnation.Valid():
		return ErrRevoked
	case g.installed && b == g.partner:
		return nil
	case g.installed:
		return ErrInstalled
	case g.head.Unretained() && !retainsHead:
		return ErrHeadUnretained
	}
	g.partner, g.installed = b, true
	return nil
}

// Role is a lost node's role in one closure.
type Role uint8

// Roles.
const (
	RoleNone    Role = iota // not in the closure's R (its origin role restarts under 7r3)
	RoleA                   // the closure's sequencer
	RoleB                   // the closure's owner partner
	RoleReplica             // a member of R other than A and B
)

// Path is how a closure handles the loss.
type Path uint8

// Paths.
const (
	PathNone     Path = iota // no transition and no obligation change
	PathCrash                // SEQUENCER crash transition
	PathPartner              // PARTNER replacement profile
	PathDelivery             // delivery obligations to the lost replica are kept
)

// Closure is one closure's installed roles.
type Closure struct {
	ID       record.UUID
	A, B     record.Launch
	Replicas []record.UUID
}

// Impact is one closure's handling of one VM failure.
type Impact struct {
	Closure record.UUID
	Role    Role
	Path    Path
	Trigger transition.Trigger
}

// Assess maps one lost node to one path per closure, in input order (R06):
// each closure decides from its own roles only, so a VM that is A of one
// closure and B of another starts exactly one transition in each and none
// in a closure where it is only a replica.
func Assess(cs []Closure, lost record.UUID) []Impact {
	out := make([]Impact, 0, len(cs))
	for _, c := range cs {
		im := Impact{Closure: c.ID}
		switch {
		case c.A.Node == lost:
			im.Role, im.Path, im.Trigger = RoleA, PathCrash, transition.TriggerSequencer
		case c.B.Node == lost:
			im.Role, im.Path, im.Trigger = RoleB, PathPartner, transition.TriggerPartner
		case slices.Contains(c.Replicas, lost):
			im.Role, im.Path = RoleReplica, PathDelivery
		}
		out = append(out, im)
	}
	return out
}
