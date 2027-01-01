package takeover

// I1 to I3 (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "The authority, its manifest and the activation"): the
// authority once more from what is recorded, its manifest in the journals of B and C, and the authority beside the old one at
// both. Nothing of it is in force: that is I4 (activate.go).

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const (
	codeI1 uint16 = 97
	codeI2 uint16 = 98
	codeI3 uint16 = 99
	codeI4 uint16 = 100
)

// installer is the action of I1 to V1. The two nodes of I2 and I3 are B and C. A gave no promise and its launch is over, so it is
// neither asked nor waited for: when it comes back, etcd tells it that there is a successor.
type installer struct{ discoverer }

var _ transition.Installer = installer{}

func (i installer) Perform(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	a := i.a
	switch r.Step.Code {
	case codeI4:
		return a.activates(ctx, r)
	case codeI5, codeV1:
		return a.behindTheCommit(ctx, r)
	}
	if out, ok, err := a.noEmergency(ctx); !ok || err != nil {
		return out, err
	}
	if out, err := a.recheck(ctx); err != nil || out.Hold != transition.Running || out.Superseded {
		return out, err
	}
	ev, err := a.installs(ctx, r, true)
	if err != nil {
		return a.surveyEnds(ctx, err)
	}
	return transition.Outcome{Evidence: ev}, nil
}

// Verify asks again and writes nothing.
func (i installer) Verify(ctx context.Context, r transition.Request, ev []transition.Evidence) (bool, error) {
	var now []transition.Evidence
	var err error
	switch {
	case r.Step.Code == codeI4:
		now, err = i.a.activation(ctx, r)
	case r.Step.Code == codeI5 || r.Step.Code == codeV1:
		return i.a.standsBehind(ctx, r, ev)
	case i.a.past:
		return true, nil
	default:
		now, err = i.a.installs(ctx, r, false)
	}
	if err != nil {
		return verifyFails(err)
	}
	return slices.EqualFunc(transition.SortEvidence(now), transition.SortEvidence(ev), sameEvidence), nil
}

// installs gives the evidence of I1, or of I2 or I3 at one node.
func (a *Attempt) installs(ctx context.Context, r transition.Request, writes bool) ([]transition.Evidence, error) {
	if err := a.agrees(ctx); err != nil {
		return nil, err
	}
	if r.Step.Code == codeI1 {
		hash, err := a.rebuilt(ctx, r)
		return authorityEvidence(hash), err
	}
	it, _ := a.pairAt(*r.Instance)
	q, err := a.toInstall(r, writes)
	if err != nil {
		return nil, err
	}
	if r.Step.Code == codeI2 {
		if writes {
			if err := a.bringsRecovery(ctx, it); err != nil {
				return nil, err
			}
		}
		says, err := a.installedAt(ctx, record.ReportManifest, it, q)
		if err != nil {
			return nil, err
		}
		return frameEvidence([]record.NormalRef{*says.At})
	}
	if _, err := a.installedAt(ctx, record.ReportStored, it, q); err != nil {
		return nil, err
	}
	return a.storedEvidence(it, q)
}

// bringsRecovery gives the node of to the recovery of the other one, before it writes a manifest that names it: with all that the other one wrote in
// its journal behind its work. Else that recovery was on one disk alone, and with that disk gone no later survey had what the manifest
// names (docs/spec/Takeover/24-a-new-disk.md, "A disk that is lost within a takeover"). No survey counts it: what a recovery writes
// behind a report is no work.
func (a *Attempt) bringsRecovery(ctx context.Context, to record.Launch) error {
	_, from := a.pairAt(to.Node)
	ref, err := a.recoveryOf(from.Node)
	if err != nil {
		return err
	}
	way, _, err := a.courier()
	if err != nil {
		return err
	}
	s, err := a.setOf(ctx, from.Node)
	if err != nil {
		return err
	}
	l := lack{last: ref}
	for _, end := range endsOf(s) {
		if end.Stream == ref.Stream && (l.after == nil || end.Sequence > l.after.Sequence) {
			l.after = &end // it has this one since S2
		}
	}
	return way.carry(ctx, l, from, to)
}

// recoveryOf is where the recovery of a node is, by the log.
func (a *Attempt) recoveryOf(node record.UUID) (ref record.NormalRef, err error) {
	code := codeM2
	if node == a.seen.pair[1].Node {
		code = codeM3
	}
	for _, e := range a.last(code, &node) {
		if ref, err := record.DecodeNormalRef(e.Locator); err == nil && ref.Kind == record.NormalRecoveryKind {
			return ref, nil
		}
	}
	return ref, fmt.Errorf("takeover: I2 without the recovery of node %s in the log", node)
}

// rebuilt is I1: the authority made again from the evidence of the log, which has to be the one that both nodes have in their
// recovery. L2 has the digest over what both said of it.
func (a *Attempt) rebuilt(ctx context.Context, r transition.Request) (hash record.Hash, err error) {
	q, err := a.choiceOf(ctx)
	if err != nil {
		return hash, err
	}
	_, p, err := a.courier()
	if err != nil {
		return hash, err
	}
	hash, why := transition.CheckSuccessor(transition.Successor{Authority: q.Successor, Predecessors: []record.NormalAuthority{a.seen.authority}, Promise: p},
		transition.Pair{A: a.seen.pair[0], B: a.seen.pair[1]}, r.Header)
	if why != "" {
		return hash, person(why, errors.New("the authority that follows from the evidence of this attempt breaks a rule of I1"))
	}
	want, err := a.chosenEvidence(hash)
	if err != nil {
		return hash, err
	}
	if had := a.last(codeL2, nil); !slices.EqualFunc(want, had, sameEvidence) {
		return hash, person("successor-authority", fmt.Errorf("authority %x follows from the evidence now, and at L2 both nodes agreed on another one", hash[:]))
	}
	return hash, nil
}

// last is the evidence of the last COMPLETE of a step, at one node if it has one.
func (a *Attempt) last(code uint16, at *record.UUID) (ev []transition.Evidence) {
	for _, r := range a.log.Records() {
		if r.Type == transition.TypeComplete && r.Step == code && (at == nil || r.Instance != nil && *r.Instance == *at) {
			ev = r.Evidence
		}
	}
	return ev
}

// manifest follows from the log and the promise alone, so that I4 is known again also when a node does not answer any more.
func (a *Attempt) manifest(r transition.Request) (m record.TransitionManifest, err error) {
	_, p, err := a.courier()
	if err != nil {
		return m, err
	}
	of := transition.Successor{Promise: p}
	for _, e := range a.last(codeS5, nil) {
		if e.Class == transition.ClassFrame {
			ref, err := record.DecodeNormalRef(e.Locator)
			if err != nil {
				return m, err
			}
			of.Reports = append(of.Reports, ref)
		}
	}
	for _, e := range a.exclusions() {
		of.Fences = append(of.Fences, e.Digest)
	}
	return transition.BuildManifest(a.log, r, transition.Pair{A: a.seen.pair[0], B: a.seen.pair[1]}, of)
}

// toInstall is what both nodes get, but for the name of the look.
func (a *Attempt) toInstall(r transition.Request, writes bool) (q record.ReportInstall, err error) {
	m, err := a.manifest(r)
	return record.ReportInstall{Survey: a.choice.from.Survey, Recovery: a.choice.from.Agreed.Recovery, Manifest: m, Writes: writes}, err
}

// installedAt makes one ask at one node. The manifest has to be where the node said at I2.
func (a *Attempt) installedAt(ctx context.Context, what uint8, at record.Launch, q record.ReportInstall) (says record.ReportInstalled, err error) {
	way, _, err := a.courier()
	if err != nil {
		return says, err
	}
	if says, err = way.Install(ctx, what, at, q); err != nil {
		return says, err
	}
	was, err := frameEvidence([]record.NormalRef{*says.At})
	if had := a.last(codeI2, &at.Node); err == nil && had != nil && !slices.EqualFunc(had, was, sameEvidence) {
		err = person("manifest-differs:"+at.Node.String(), fmt.Errorf("it is frame %d of its journal now, and I2 has another one", says.At.Sequence))
	}
	return says, err
}

// storedEvidence is that of I3 at one node, in the form of transition.Install.
func (a *Attempt) storedEvidence(at record.Launch, q record.ReportInstall) ([]transition.Evidence, error) {
	inst := transition.Installation{Attempt: a.id, Authority: a.choice.from.Successor, Predecessors: []record.NormalAuthority{a.seen.authority}, Promise: q.Manifest.Promise, Expected: a.seen.pair[:]}
	for _, l := range a.seen.pair {
		for _, e := range a.last(codeI2, &l.Node) {
			ref, err := record.DecodeNormalRef(e.Locator)
			if err != nil {
				return nil, err
			}
			inst.Manifests = append(inst.Manifests, ref)
		}
	}
	digest, err := transition.InstallationDigest(inst)
	return []transition.Evidence{{Class: transition.ClassAcknowledge, Digest: digest, Locator: slices.Concat(at.Node[:], at.Incarnation[:])}}, err
}

// Install is ReportManifest or ReportStored at one node. Whatever else than that it did it the node says is an end by its name.
func (c Courier) Install(ctx context.Context, what uint8, at record.Launch, q record.ReportInstall) (says record.ReportInstalled, err error) {
	c = c.waitsAs("install:", at)
	left, err := c.question(ctx, what, at, func(look record.UUID) ([]byte, error) { q.Look = look; return record.EncodeReportInstall(q) })
	if err != nil {
		return says, c.names(err)
	}
	invalid := func(why error) error { return person("install-invalid:"+at.Node.String(), why) }
	if says, err = record.DecodeReportInstalled(left); err != nil {
		return says, invalid(err)
	}
	if says.Ends != "" {
		return says, ends(says.Ends, says.Why, says.Damaged)
	}
	stored := record.Hash{}
	if what == record.ReportStored {
		stored = q.Manifest.Successor
	}
	if says.At.Kind != record.NormalTransitionManifestKind || says.At.Creator != at || says.At.Stream.Origin != at.Node || says.Stored != stored {
		return says, invalid(errors.New("it does not say that this launch has the manifest and the authority"))
	}
	return says, nil
}

// ends is the end that a node named.
func ends(name, why string, damaged bool) error {
	end := &surveyEnd{participant.AskNeedsOperator, reasonText(name), errors.New(why)}
	if damaged {
		end.action = participant.AskQuarantined
	}
	return end
}
