package fsservice

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// BootstrapReplica builds a private view from one installed checkpoint and
// every subsequent ordinary publication. No caller admits clients yet.
// The caller holds the closure and lifetime gates, proves current policy,
// supplies the authenticated publication frontier independently of the
// claims, and verifies all sources, grants, choices, results and retentions
// through the view verifier. No durable obligation ends at bootstrap.
func BootstrapReplica(ctx context.Context, r *receiver.Receiver, in receiver.RestoreInput) (*logicalview.Store, error) {
	if r == nil || in.Published == nil {
		return nil, fsapi.Unavailable
	}
	suffix := *in.Published
	if len(suffix.Claims) > in.View.Limits.WithDefaults().Claims {
		return nil, logicalview.ErrFull
	}
	for _, claim := range suffix.Claims {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !ordinaryPublication(claim) {
			return nil, fmt.Errorf("%w: inconsistent publication in slot %d", fsapi.Stale, claim.Stage.Slot.Serial)
		}
	}
	in.Published = &suffix
	view, _, err := r.RestoreInstalled(ctx, in)
	return view, err
}

// Require the sequencer's actual certificate and the origin's result.
// A matching slot number alone lets a different selection enter the view.
func ordinaryPublication(c logicalview.Claim) bool {
	e, g := c.Evidence, c.Stage
	if e == nil || len(e.Acceptances) != 2 || len(g.Operations) != 1 {
		return false
	}
	ref, err := record.NormalReference(e.Proof)
	if err != nil || ref != e.Selected.Certificate || ref.Creator != g.Slot.Sequencer {
		return false
	}
	cert, err := record.DecodeNormal(e.Proof)
	if err != nil || cert.Operation != g.Claim {
		return false
	}
	p, ok := cert.Payload.(record.SlotSelection)
	if !ok || p.Slot != g.Slot || p.Predecessor == nil || g.Previous == nil || *p.Predecessor != *g.Previous || len(p.Volumes) != 1 || p.Volumes[0] != g.Origin.Volume {
		return false
	}
	if (p.Outcome == 2) != e.NoEffect || p.Acceptance != e.Acceptances[0] || p.Choice.Creator != g.OriginLaunch || p.Choice.Stream != g.Origin {
		return false
	}
	if p.Grant.Kind != record.NormalGrantKind || p.Grant.Creator != ref.Creator || p.Grant.Stream != ref.Stream || p.Grant.Sequence >= ref.Sequence {
		return false
	}
	last := e.Acceptances[1]
	if !publicationRefs(g, ref, p, last) {
		return false
	}
	res, err := record.DecodeNormal(e.Result)
	if err != nil || res.Operation != g.Claim || res.Creator != g.OriginLaunch || res.Stream != g.Origin || res.Sequence <= p.Choice.Sequence {
		return false
	}
	value, ok := res.Payload.(record.NormalResult)
	return ok && value.Grant == p.Grant && value.Selected == e.Selected
}

func publicationRefs(g logicalview.Stage, cert record.NormalRef, p record.SlotSelection, last record.NormalRef) bool {
	if p.Acceptance.Creator != g.Recipient || last.Creator != g.Recipient || last.Kind != record.NormalAcceptanceKind || last.Stream != p.Acceptance.Stream || last.Sequence <= p.Acceptance.Sequence {
		return false
	}
	for _, ref := range []record.NormalRef{cert, p.Grant, p.Choice, p.Acceptance, last} {
		want := g.Origin
		want.Origin, want.Journal = ref.Creator.Node, ref.Stream.Journal
		if ref.Stream != want || ref.SHA256 == (record.Hash{}) || !want.Journal.Valid() {
			return false
		}
	}
	if cert.Stream == last.Stream && (p.Acceptance.Sequence <= p.Grant.Sequence || p.Acceptance.Sequence >= cert.Sequence || last.Sequence <= cert.Sequence) {
		return false
	}
	return true
}
