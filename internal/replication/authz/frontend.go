package authz

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// AdmitLabFrontend selects one exact descriptor before any installation.
// It never changes the feature set of an existing session.
func (a *Authorizer) AdmitLabFrontend() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.auth != nil || a.transactions && !a.order || !a.barriers || len(a.sessions) != 0 {
		return fmt.Errorf("lab frontend requires barriers on a fresh authorizer")
	}
	a.frontend = true
	return nil
}

// AdmitLabTakeover lets the lab frontend go on under the next authority, and on the next session with a launch that it had one
// with. It is for a mount that sends nothing twice by itself (normalnode's lab_mount_takeover.go), and only right after AdmitLabFrontend.
func (a *Authorizer) AdmitLabTakeover() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.frontend || a.auth != nil || len(a.sessions) != 0 {
		return fmt.Errorf("a lab frontend goes on only if that is said before any installation")
	}
	a.goesOn = true
	return nil
}

// snapshot has already checked that both launches are admitted. The
// third member is C, distinct from both A and A's memory partner.
func frontendPair(a record.NormalAuthority, x, y record.Launch) bool {
	return x.Node != y.Node && x.Node != a.OwnerPartner.Node && y.Node != a.OwnerPartner.Node &&
		(x == a.Sequencer || y == a.Sequencer)
}

// clientsNode says whether the sender is the one node whose clients write under the authority: C, or behind a takeover, where the third
// node is the lost one, the partner.
func (v view) clientsNode() bool {
	a := v.auth.authority
	if v.goesOn && record.TakenOver(a) {
		return v.sender == a.OwnerPartner && v.receiver == a.Sequencer
	}
	return frontendPair(a, v.sender, v.receiver)
}

// frontend: behind a takeover nobody passes calls on.
func (v view) frontend(f transport.Frame) error {
	a := v.auth.authority
	if v.goesOn && record.TakenOver(a) || !v.session.frontend || !v.session.ready || !frontendPair(a, v.sender, v.receiver) {
		return fmt.Errorf("not the READY lab frontend session")
	}
	body, err := transport.DecodeFrontendFrame(f)
	if err != nil {
		return err
	}
	h := record.ControlHeader{Sender: v.sender, Receiver: v.receiver, Authority: v.auth.hash, Closure: a.Closure, Session: f.Session}
	switch m := body.(type) {
	case transport.FrontendCall:
		if m.Header == h && m.Command.Mount == a.Volumes[0].Volume {
			return v.need(Sequencer, Origin)
		}
	case transport.FrontendReply:
		if m.Header == h {
			return v.need(Origin, Sequencer)
		}
	case transport.FrontendRecord:
		if m.Header == h {
			return v.need(Sequencer, Origin)
		}
	case transport.FrontendAnswer:
		if m.Header == h {
			return v.need(Origin, Sequencer)
		}
	case transport.FrontendObserved:
		if m.Header == h {
			// C echoes the exact confirmed digest only after releasing the RPC.
			if v.sender == a.Sequencer {
				return v.need(Sequencer, Origin)
			}
			return v.need(Origin, Sequencer)
		}
	}
	return fmt.Errorf("frontend call outside the installed authority")
}
