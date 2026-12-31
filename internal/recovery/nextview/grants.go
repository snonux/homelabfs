package nextview

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// Grants gives the exact frame of a grant, whoever's journal or copy it was in.
type Grants interface {
	Grant(ref record.NormalRef) ([]byte, bool)
}

// FromDisks finds the grants on these disks: in A's journal and its copies, and inside the
// fragments, of which each origin has one in its own journal for each slot that it chose. If
// A lost its memory, and with it what it had sent and not yet synced, a fragment can be the only
// place. The disk of a lost A is not needed (survey.LostSequencer).
func FromDisks(disks []survey.Disk) (Grants, error) {
	found := diskGrants{}
	var last []survey.Journal
	for _, d := range disks {
		if len(d.Journals) > 0 && len(d.Journals) == len(last) && &d.Journals[0] == &last[0] {
			continue // survey.Pair gives both nodes the same ones
		}
		last = d.Journals
		for _, j := range d.Journals {
			for _, raw := range j.Frames {
				if err := found.add(raw); err != nil {
					return nil, fmt.Errorf("nextview: a frame on the disk of %s: %w", d.Reporter.Node, err)
				}
			}
		}
	}
	return found, nil
}

// diskGrants has the frame in which each grant lies, not a copy: with large writes the grants
// of all slots together do not fit twice.
type diskGrants map[record.NormalRef][]byte

func (g diskGrants) add(raw []byte) error {
	f, err := record.DecodeNamed(raw)
	if err != nil {
		return err
	}
	switch f.Payload.(type) {
	case record.NormalGrant:
		g[f.Ref] = raw
	case record.OriginFragment:
		g[f.Grant.Ref] = raw
	case record.PartnerKept, record.SequencerJournals: // only the partner of a sequencer with transactions writes one
		return fmt.Errorf("what the partner kept of transactions, which the first version does not take over: %w", fsapi.Unsupported)
	}
	return nil
}

func (g diskGrants) Grant(ref record.NormalRef) ([]byte, bool) {
	raw, ok := g[ref]
	if !ok {
		return nil, false
	}
	f, err := record.DecodeNormal(raw)
	if err != nil {
		return nil, false
	}
	if p, ok := f.Payload.(record.OriginFragment); ok {
		return p.GrantBytes, true
	}
	return raw, true
}

// grantAt decodes the exact grant ref, which must be an ordinary one.
func grantAt(from Grants, ref record.NormalRef) (record.NormalGrant, error) {
	var none record.NormalGrant
	if ref.Kind != record.NormalGrantKind {
		return none, fmt.Errorf("%w: a transaction, which the first version does not take over", fsapi.Unsupported)
	}
	raw, ok := from.Grant(ref)
	if !ok {
		return none, fmt.Errorf("%w: nobody has the bytes of its grant", fsapi.Unavailable)
	}
	f, err := record.DecodeNamed(raw)
	if err != nil || f.Ref != ref {
		return none, fmt.Errorf("%w: other bytes than those of its grant", fsapi.Stale)
	}
	g, ok := f.Payload.(record.NormalGrant)
	if !ok {
		return none, fsapi.Stale
	}
	return g, nil
}
