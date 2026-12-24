package sequencer

import (
	"bytes"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// grantFrame builds the exact NormalGrant at the next position of A's stream.
// Every per-volume cut names the predecessor the request was planned on.
func (m *Machine) grantFrame(g logicalview.Stage, r Request, p fsservice.Planned) ([]byte, record.NormalRef, error) {
	result, err := grantResult(r.Command, p.Result)
	if err != nil {
		return nil, record.NormalRef{}, err
	}
	document, err := grantDocument(r.Wire.Document, p.Mutation.Intent)
	if err != nil {
		return nil, record.NormalRef{}, err
	}
	var cuts []record.NormalCut
	if g.Previous != nil {
		for _, v := range m.config.Authority.Volumes {
			cuts = append(cuts, record.NormalCut{Volume: v.Volume, Selected: *g.Previous})
		}
	}
	grant := record.NormalGrant{Authority: m.config.Authority, Slot: g.Slot, Predecessor: g.Previous, Baseline: m.config.Baseline,
		Origin: g.Origin, OriginLaunch: g.OriginLaunch, Recipient: g.Recipient, Operation: g.Claim, Document: document,
		Credentials: r.Wire.Credentials, Mutation: p.Mutation, Result: result, NoEffectResult: m.config.NoEffect, Cuts: cuts}
	return m.encode(g.Claim, grant)
}

// selectionFrame builds the SlotSelection certificate for the outstanding
// grant from O's exact choice; the outcome is the choice itself.
func (m *Machine) selectionFrame(s *outstanding, c Choice, outcome uint8) ([]byte, record.NormalRef, error) {
	volumes := []record.UUID{s.stage.Origin.Volume}
	selection := record.SlotSelection{Grant: s.grant, Slot: s.stage.Slot, Predecessor: s.stage.Previous, Outcome: outcome,
		Choice: c.Choice, Acceptance: c.Acceptance, Volumes: volumes}
	return m.encode(s.stage.Claim, selection)
}

func (m *Machine) encode(operation fsapi.UUID, payload any) ([]byte, record.NormalRef, error) {
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: m.config.Stream, Sequence: m.config.Ledger.Next(), Operation: operation,
		Creator: m.config.Authority.Sequencer, Payload: payload})
	if err != nil {
		// Deterministic: the same input never encodes, so it is INVALID,
		// never a transient failure that would hold the closure head.
		return nil, record.NormalRef{}, fmt.Errorf("%s: encode own frame: %w: %w", errPrefix, fsapi.Invalid, err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		return nil, record.NormalRef{}, fmt.Errorf("%s: reference own frame: %w", errPrefix, err)
	}
	return raw, ref, nil
}

// grantDocument binds the origin's internal request identity to the intent A
// selected on the committed cut ("A selects the metadata", record.Request).
// Public original documents wait for G-09 and are refused as unsupported.
func grantDocument(d record.RequestDocument, intent record.Intent) (record.RequestDocument, error) {
	if d.Internal == nil || d.Original != nil {
		return record.RequestDocument{}, reject(fsapi.Unsupported, "only internal request documents can be granted (G-09)")
	}
	internal := *d.Internal
	internal.Intent = intent
	return record.RequestDocument{Class: d.Class, Internal: &internal}, nil
}

// sameIntent refuses a plan that is not the mutation that O asked for: A
// resolved a name to another object, or its planner derived other arguments. O
// compares the grant with its own request byte for byte and would refuse it, and
// a refused grant leaves A's one slot open. So the same bytes decide here. The
// names may have changed since O looked: the refusal is Unavailable, nothing
// happened, and O may look and ask again. What has no canonical form was not
// compared and never will be: Invalid.
func sameIntent(d record.RequestDocument, planned record.Intent) error {
	if d.Internal == nil || d.Internal.Intent.Kind != planned.Kind || len(d.Internal.Intent.SelectedMetadata) != 0 {
		return reject(fsapi.Unavailable, "the plan is not the requested operation")
	}
	asked, err := record.EncodeArguments(planned.Kind, d.Internal.Intent.Arguments)
	if err != nil {
		return reject(fsapi.Invalid, "the request has no canonical form")
	}
	plan, err := record.EncodeArguments(planned.Kind, planned.Arguments)
	if err != nil {
		return reject(fsapi.Invalid, "the plan has no canonical form")
	}
	if !bytes.Equal(asked, plan) {
		return reject(fsapi.Unavailable, "the plan has other arguments than the request")
	}
	return nil
}

// grantResult fixes the terminal syscall output once, at grant time. The
// mapping from fsapi.Result is provisional until G-09 decides the public
// request representation: the code, the accepted byte count of a write and
// the object a creation allocated.
func grantResult(c fsapi.Command, r fsapi.Result) (record.GrantResult, error) {
	if int(r.Code) > maxReplyCode || r.Count < 0 {
		return record.GrantResult{}, reject(fsapi.Invalid, "planned result outside the grant result range")
	}
	g := record.GrantResult{Code: uint16(r.Code), AcceptedBytes: uint64(r.Count)}
	creation := c.Operation == fsapi.Create || c.Operation == fsapi.Mkdir || c.Operation == fsapi.SymlinkOp
	if creation && r.Attr != nil {
		g.Objects = []record.ObjectID{r.Attr.Object}
	}
	return g, nil
}

// sameCredentials checks the wire claim's credentials against the planning
// credentials; the wire form keeps groups sorted.
func sameCredentials(w record.Credentials, c fsapi.Cred) bool {
	groups := slices.Clone(c.Groups)
	slices.Sort(groups)
	return w.UID == c.UID && w.GID == c.GID && slices.Equal(slices.Compact(groups), w.Groups)
}
