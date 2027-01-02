package authz

import (
	"fmt"
	"slices"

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

// AdmitLabPartner lets the clients of the partner write too, beside those of C, and lets the sequencer pass calls on to either
// (ClientOptions.LabPartner). Only right after AdmitLabTakeover.
func (a *Authorizer) AdmitLabPartner() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.goesOn || a.auth != nil || len(a.sessions) != 0 {
		return fmt.Errorf("the partner serves clients only if that is said before any installation, beside a lab frontend that goes on")
	}
	a.partnerToo = true
	return nil
}

// snapshot has already checked that both launches are admitted. The
// third member is C, distinct from both A and A's memory partner.
func frontendPair(a record.NormalAuthority, x, y record.Launch) bool {
	return x.Node != y.Node && x.Node != a.OwnerPartner.Node && y.Node != a.OwnerPartner.Node &&
		(x == a.Sequencer || y == a.Sequencer)
}

// keepsNone says whether node is admitted without a copy: the fourth node (docs/design/Fourth-node.md, slice 4). Its own clients write there, and it
// takes no call that another node passes on.
func keepsNone(a record.NormalAuthority, node record.UUID) bool {
	return !slices.Contains(a.Volumes[0].Replicas, node)
}

// takesFrontend says whether a frontend goes under a: three nodes with a copy each, or, if it goes on over a takeover, one more without.
func takesFrontend(a record.NormalAuthority, goesOn bool) bool {
	if len(a.Volumes) != 1 || len(a.Volumes[0].Replicas) != 3 {
		return false
	}
	none := 0
	for _, node := range a.Admitted {
		if keepsNone(a, node) {
			none++
		}
	}
	return len(a.Admitted) == 3+none && (none == 0 || none == 1 && goesOn)
}

// clientsNode says whether the sender is a node whose clients write under the authority: C, or behind a takeover, where the third
// node is the lost one, the partner. With partnerToo the partner is one in both cases, and the fourth node is always one. Which launch of it may
// write behind a takeover is for the sequencer to say (normalnode, claimed).
func (v view) clientsNode() bool {
	a := v.auth.authority
	if (v.partnerToo || v.goesOn && record.TakenOver(a)) && v.sender == a.OwnerPartner && v.receiver == a.Sequencer {
		return true
	}
	if v.goesOn && v.receiver == a.Sequencer && keepsNone(a, v.sender.Node) {
		return true
	}
	return (!v.goesOn || !record.TakenOver(a)) && frontendPair(a, v.sender, v.receiver)
}

// passesOn says whether the sequencer may pass the calls of its clients on between these two: to a node whose clients write
// and that keeps a copy.
// Behind a takeover nobody does, but with partnerToo.
func (v view) passesOn() bool {
	a := v.auth.authority
	if v.partnerToo && (v.sender == a.Sequencer && v.receiver == a.OwnerPartner || v.sender == a.OwnerPartner && v.receiver == a.Sequencer) {
		return true
	}
	if keepsNone(a, v.sender.Node) || keepsNone(a, v.receiver.Node) {
		return false
	}
	return (!v.goesOn || !record.TakenOver(a)) && frontendPair(a, v.sender, v.receiver)
}

func (v view) frontend(f transport.Frame) error {
	a := v.auth.authority
	if !v.session.frontend || !v.session.ready || !v.passesOn() {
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
