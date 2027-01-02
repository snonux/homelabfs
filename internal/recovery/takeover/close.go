package takeover

// C1 and C2, and where C3 stands (task ad5, T19; docs/spec/Takeover/18-building-the-controller.md, "T19, the close"): the two
// nodes of the pair keep the promise of the attempt, and then close each right under the old authority
// for good. Both are asked as at D3. A is not: only an exclusion closes it, and that is C3.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// exclusionNotBuilt is why an attempt ends behind C2: nothing here can show that A is over.
const exclusionNotBuilt = "exclusion-not-built"

// reasonAsksDamaged: nobody can say any more which bytes were sent.
const reasonAsksDamaged = "ask-log-damaged"

// CloseConfig lets a controller go on behind D5. A promise stays at a node for good, so whoever makes
// the controller has to ask for it: a daemon does only with the keys of the fence broker.
type CloseConfig struct {
	// Selected gives the selection certificate of the last selected slot of a volume of which this node
	// durably holds a verified copy, and false if it has none. Under a successor without a slot it can be the first frame of a journal. The promise lists it (part 7, P1e). It proves
	// no close, and it is no end of the selected cut. The last argument is the lost node: a sequencer that stays brings its copy of that node's journals up to the
	// slot first.
	Selected func(ctx context.Context, a record.NormalAuthority, volume, lost record.UUID) (record.NormalRef, bool, error)
	// Exclusion is C3. Nil ends the attempt behind C2.
	Exclusion *Exclusion
	// Survey is S1 to S5 with L1 to M4 and I1 to V1 behind it, and needs Exclusion. Nil ends the attempt behind C4. Who
	// sets it has every node serve a successor (normalnode.Node.SuccessorServer): from I4 on there is no way back.
	Survey *SurveyConfig
}

func (c *CloseConfig) whole() bool {
	return c == nil || c.Selected != nil && c.Exclusion.whole() && c.Survey.whole() && (c.Survey == nil || c.Exclusion != nil)
}

// selected: without a selected slot there is no promise, and so no takeover. That is refused before
// anything is reserved or stopped.
func (l *lines) selected(ctx context.Context, cfg *CloseConfig, a record.NormalAuthority, lost record.UUID) {
	if cfg == nil {
		return
	}
	for _, v := range a.Volumes {
		switch _, ok, err := cfg.Selected(ctx, a, v.Volume, lost); {
		case err != nil:
			l.add(BlockDiscovery, "see to this node", "this node cannot say what was selected last in volume %s: %v", v.Volume, err)
		case !ok:
			l.add(BlockNoSelected, needsSlot, "this node has no certificate of a selected slot of volume %s", v.Volume)
		}
	}
}

// closer is the action of C1 to C4 for one attempt. At C1 and C2 nodes are asked and answers verified as at D3.
type closer struct{ discoverer }

const codeC3 uint16 = 35

func (c closer) Participants(ctx context.Context, r transition.Request) ([]record.UUID, error) {
	if r.Step.Code == codeC3 {
		return c.a.excludedNodes(ctx)
	}
	return c.discoverer.Participants(ctx, r)
}

func (c closer) Perform(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	switch r.Step.Code {
	case codeC3:
		return c.a.excludes(ctx, r)
	case codeC4:
		return c.a.verifyClose(ctx)
	}
	return c.a.ask(ctx, r)
}

func (c closer) Verify(ctx context.Context, r transition.Request, ev []transition.Evidence) (bool, error) {
	if c.a.past {
		return true, nil
	}
	switch r.Step.Code {
	case codeC3:
		return c.a.c.cfg.Close.Exclusion.Step.Verify(ctx, c.a.id, *r.Instance, ev)
	case codeC4:
		return c.a.closeStands(ctx)
	}
	return c.discoverer.Verify(ctx, r, ev)
}

var (
	_ transition.Closer     = closer{}
	_ transition.ByteSender = closer{}
)

func sendsPromise(code uint16) bool {
	return code == participant.StepPromise || code == participant.StepRights
}

// StoredBytes are for C1 and C2 the promises, synced before the INTENT of C1 that names them. They are built once.
// Built again, a promise could differ at equal counters, and each node that has the first one would
// answer CONFLICT for good.
func (c closer) StoredBytes(ctx context.Context, r transition.Request) ([]record.Hash, error) {
	a := c.a
	if !sendsPromise(r.Step.Code) {
		if r.Step.Code == codeC3 {
			return a.c.cfg.Close.Exclusion.Step.StoredBytes(ctx, a.id, *r.Instance)
		}
		return nil, nil
	}
	stored, err := a.c.cfg.Asks.Promises(a.id)
	if err != nil {
		return nil, err
	}
	if stored == nil {
		if a.promised() {
			return nil, transition.ErrBytes
		}
		if stored, err = a.promises(ctx); err != nil {
			return nil, err
		}
		if err := a.c.cfg.Asks.StorePromises(ctx, a.id, stored); err != nil {
			return nil, err
		}
	}
	a.sends = true
	var out []record.Hash
	for _, p := range stored {
		out = append(out, sha256.Sum256(p.Promise))
	}
	slices.SortFunc(out, func(x, y record.Hash) int { return bytes.Compare(x[:], y[:]) })
	return out, nil
}

// promised: the log has an INTENT that names the bytes of a promise.
func (a *Attempt) promised() bool {
	return slices.ContainsFunc(a.log.Records(), func(r transition.Record) bool {
		return r.Type == transition.TypeIntent && sendsPromise(r.Step)
	})
}

// promises builds the promise for each predecessor from what D1 found and D2 reserved.
func (a *Attempt) promises(ctx context.Context) ([]participant.Close, error) {
	asked, ok, err := a.c.asked(a.id)
	if err != nil || !ok || asked.Reserved == nil || a.seen == nil {
		return nil, errors.Join(err, fmt.Errorf("takeover: a promise without what D1 found and D2 reserved (%t)", ok))
	}
	p := record.TransitionPromise{Transition: a.id, PredecessorAuthority: a.cmd.Authority, RegistryRevision: asked.Found.Revision, Epoch: asked.Reserved.Epoch, Term: asked.Reserved.Term}
	for _, v := range a.seen.authority.Volumes { // one, as the look allows no more
		ref, ok, err := a.c.cfg.Close.Selected(ctx, a.seen.authority, v.Volume, a.cmd.LostNode)
		if err == nil && !ok {
			err = errors.New("the certificate that D1 found is gone")
		}
		if err != nil {
			return nil, &passing{"discovery", err}
		}
		if ref.Kind != record.NormalSelectionKind && (ref.Kind != record.NormalOpen || First(a.seen.authority)) || ref.Stream.Cluster != a.c.cfg.Ask.Cluster || ref.Stream.Volume != v.Volume {
			return nil, fmt.Errorf("takeover: %+v is no certificate of a selection in volume %s", ref, v.Volume)
		}
		p.Exclusions = append(p.Exclusions, ref)
	}
	raw, err := record.EncodeTransitionPromise(p)
	return []participant.Close{{Predecessor: a.cmd.Authority, Promise: raw}}, err
}

// notClosed is why an answer does not complete its step, though it says that it is done.
func (a *Attempt) notClosed(ctx context.Context, key transition.Key, r participant.Response) (out transition.Outcome, ok bool, err error) {
	p, err := a.c.cfg.Asks.Load(ctx, key)
	if err != nil {
		return out, false, err
	}
	if r.By != p.Request.To {
		// The answer closes the launch that made it. But the pair of the attempt is over, and the launch
		// that handed the answer on has a right of its own, which nobody closes.
		out, err := a.otherLaunch(ctx, key)
		return out, false, err
	}
	answer, _, err := participant.ReadResponse(p.Request, r)
	if err != nil {
		return out, false, err
	}
	for _, x := range answer.Results {
		if x.LastState == participant.NoLast {
			// That proves no absence (C32), and nothing else shows here what the node has. The answer never changes.
			out, err := a.stop(ctx, participant.AskNeedsOperator, "no-last-frame:"+key.Instance.String())
			return out, false, err
		}
	}
	return out, true, nil
}

// lastFrames are the frames that a C2 names, as evidence that each is there. None is a frontier or an
// upper bound, for no journal (C32): what a node has comes from its report at S1.
func lastFrames(raw []byte) ([]transition.Evidence, error) {
	answer, err := participant.DecodeAnswer(raw)
	if err != nil {
		return nil, err
	}
	var out []transition.Evidence
	for _, x := range answer.Results {
		if x.Last == nil {
			continue
		}
		ref, err := record.EncodeNormalRef(*x.Last)
		if err != nil {
			return nil, err
		}
		out = append(out, transition.Evidence{Class: transition.ClassFrame, Digest: x.Last.SHA256, Locator: ref})
	}
	return out, nil
}

// notBuilt is where the attempt ends because nothing here does what comes next.
func (a *Attempt) notBuilt() (step, reason string) {
	done := func(code uint16) (n int) {
		for _, r := range a.log.Records() {
			if r.Type == transition.TypeComplete && r.Step == code {
				n++
			}
		}
		return n
	}
	switch {
	case a.c.cfg.Close == nil && done(codeD5) > 0:
		return "D5", closeNotBuilt
	case a.c.cfg.Close != nil && a.c.cfg.Close.Exclusion == nil && done(participant.StepRights) == len(seen{}.pair):
		return "C2", exclusionNotBuilt
	case done(codeC4) > 0 && a.c.cfg.Close.Survey == nil:
		return "C4", surveyNotBuilt
	}
	return "", ""
}
