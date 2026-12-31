package fencebroker

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

const maxPerson = 128

// GiveUpProof records that by, a named person, gives up the proof that launch l of vm
// ended. Without it AuthorizeRecoveryLaunch refuses while that proof is missing:
// once a later launch was allowed, nobody can get it any more. l must be the launch that
// was revoked last, with no COMPLETED operation and no open one on the VM. It allows no
// launch by itself. A new request about l takes it back; after an error, call it again.
// The broker cannot check the name: whoever calls it knows the person.
func (b *Broker) GiveUpProof(_ context.Context, vm record.UUID, l codec.NodeLaunch, by string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.enrolled(vm); !ok {
		return fmt.Errorf("%w: VM %v", ErrTarget, vm)
	}
	if !ValidPerson(by) {
		return fmt.Errorf("%w: a person has to be named, in at most %d printable bytes", ErrBinding, maxPerson)
	}
	v, err := checkVM(b.cfg.Store, vm)
	if err != nil {
		return err
	}
	if op, ok := v.open(vm); ok {
		return fmt.Errorf("%w: VM %v has open operation %x", ErrConflict, vm, op.digest[:8])
	}
	if !v.exists {
		return fmt.Errorf("%w: VM %v has no tombstone", ErrNotFound, vm)
	}
	last := v.guard.last()
	if last.Launch != l {
		return fmt.Errorf("%w: launch %v of VM %v was not revoked last", ErrTarget, l.Launch, vm)
	}
	if v.proven(l) {
		return fmt.Errorf("%w: the proof about launch %v is there", ErrConflict, l.Launch)
	}
	return b.audit(EventProofGivenUp, last.Request, vm, 0, "proof given up by "+by)
}

// ValidPerson is a name as GiveUpProof takes it.
func ValidPerson(s string) bool {
	return s != "" && len(s) <= maxPerson && s == strings.TrimSpace(s) && utf8.ValidString(s) &&
		!strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// last is the newest revocation: they are only appended.
func (t tombstone) last() revocation { return t.Revoked[len(t.Revoked)-1] }

// proven reports whether a stop of launch l is COMPLETED.
func (v vmRecords) proven(l codec.NodeLaunch) bool {
	return slices.ContainsFunc(v.ops, func(op stored) bool { return op.req.Target.Launch == l && op.state.Step == StepCompleted })
}

// givenUp reports whether the proof about the revocation r was given up, and nobody asked
// for it again since.
func (v vmRecords) givenUp(r revocation) bool {
	given := false
	for _, a := range v.audits {
		switch {
		case a.Event == EventProofGivenUp:
			given = given || a.Request == r.Request
		case slices.ContainsFunc(v.ops, func(op stored) bool { return op.digest == a.Request && op.req.Target.Launch == r.Launch }):
			given = false
		}
	}
	return given
}

// checkProof refuses a recovery launch that would lose the proof about the launch before. That of a later start stays in the records whatever is granted.
func (v vmRecords) checkProof() error {
	last := v.guard.last()
	if v.proven(last.Launch) || v.givenUp(last) || v.endedByStart(codec.Target{VM: v.guard.VM, Launch: last.Launch}) {
		return nil
	}
	return fmt.Errorf("%w: there is no proof that launch %v ended, and a recovery launch loses it for good: send a new request about it, or a person gives the proof up",
		ErrUnproven, last.Launch.Launch)
}
