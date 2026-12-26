package fsservice

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// CheckReplicaPublications validates the ordering of ordinary writes.
// No unresolved grant straddles the checkpoint in this path. Each journal
// position used in a later slot must be beyond all earlier phases.
func CheckReplicaPublications(m record.ClosureCheckpoint, claims []logicalview.Claim) error {
	if m.IssuedThrough != m.Cut.Slot.Serial || len(m.Unresolved) != 0 {
		return fsapi.Unsupported
	}
	ends := make(map[record.OriginStream]uint64)
	for _, sc := range m.Sources {
		ends[sc.Stream] = sc.Through
	}
	for _, claim := range claims {
		if !ordinaryPublication(claim, ends) {
			return fmt.Errorf("%w: inconsistent publication in slot %d", fsapi.Stale, claim.Stage.Slot.Serial)
		}
	}
	return nil
}

// Require the sequencer's actual certificate and the origin's result.
// A matching slot number alone lets a different selection enter the view.
func ordinaryPublication(c logicalview.Claim, ends map[record.OriginStream]uint64) bool {
	e, g := c.Evidence, c.Stage
	if e == nil || len(e.Acceptances) != 2 || len(g.Operations) != 1 || len(g.Dependencies) != 0 || len(e.Sources) != 1 {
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
	result, err := record.NormalReference(e.Result)
	if err != nil || e.Sources[0].Last != result || len(e.Sources[0].Dependencies) != 0 || !publicationRefs(g, ref, p, result, last, ends) {
		return false
	}
	res, err := record.DecodeNormal(e.Result)
	if err != nil || res.Operation != g.Claim || res.Creator != g.OriginLaunch || res.Stream != g.Origin || res.Sequence <= p.Choice.Sequence {
		return false
	}
	value, ok := res.Payload.(record.NormalResult)
	return ok && value.Grant == p.Grant && value.Selected == e.Selected
}

func publicationRefs(g logicalview.Stage, cert record.NormalRef, p record.SlotSelection, result, last record.NormalRef, ends map[record.OriginStream]uint64) bool {
	if p.Acceptance.Creator != g.Recipient || last.Creator != g.Recipient || last.Kind != record.NormalAcceptanceKind || last.Stream != p.Acceptance.Stream || last.Sequence <= p.Acceptance.Sequence {
		return false
	}
	for _, ref := range []record.NormalRef{p.Grant, p.Choice, p.Acceptance, cert, result, last} {
		want := g.Origin
		want.Origin, want.Journal = ref.Creator.Node, ref.Stream.Journal
		if ref.Stream != want || ref.SHA256 == (record.Hash{}) || !want.Journal.Valid() || ref.Sequence <= ends[ref.Stream] {
			return false
		}
		ends[ref.Stream] = ref.Sequence
	}
	return true
}
