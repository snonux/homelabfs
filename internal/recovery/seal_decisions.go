package recovery

import (
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// G-10 flushes A's grants and retained acceptances before appending
// the seal. Sequence numbers are comparable only on the same stream.
func (m *Machine) sealPositions(rec record.NormalRef, p record.LifetimeSeal) bool {
	type place struct {
		stream   record.OriginStream
		sequence uint64
	}
	positions := map[place]record.NormalRef{}
	for _, ref := range slices.Concat(p.Grants, p.Retained) {
		pos := place{ref.Stream, ref.Sequence}
		if ref.Creator != m.authority.Sequencer || !inventoryVolume(m.authority, ref.Stream) ||
			positions[pos].Sequence != 0 || ref.Stream == rec.Stream && ref.Sequence >= rec.Sequence {
			return false
		}
		positions[pos] = ref
	}
	for _, prev := range m.seals {
		ref := prev.ref
		if positions[place{ref.Stream, ref.Sequence}].Sequence != 0 ||
			ref.Stream == rec.Stream && ref.Sequence == rec.Sequence {
			return false
		}
		for _, deps := range [][]record.NormalRef{prev.payload.Grants, prev.payload.Retained} {
			for _, dep := range deps {
				if dep.Stream == rec.Stream && dep.Sequence == rec.Sequence {
					return false
				}
				if got, ok := positions[place{dep.Stream, dep.Sequence}]; ok && got != dep {
					return false
				}
			}
		}
	}
	return true
}

// stagedGrant is the successor's view of one issued grant. A subsequent
// launch may have finished it, even if Old itself never wrote a choice.
type stagedGrant struct {
	fragment Frame
	grant    record.NormalGrant
	choice   Frame
	result   bool
}

func (m *Machine) checkDecisions(seal *sealed, resend []record.NormalRef) string {
	p := seal.payload
	staged, ok := m.stagedGrants(p)
	if !ok {
		return "seal-grants"
	}
	seal.unresolved = map[record.NormalRef]Frame{}
	for _, ref := range p.Unresolved {
		if staged[ref] == nil {
			return "seal-unresolved"
		}
		seal.unresolved[ref] = staged[ref].fragment
	}
	if len(staged) != len(p.Grants) {
		return "seal-grants"
	}
	if !m.sealPositions(seal.ref, p) {
		return "seal-ledger"
	}
	for _, s := range m.scans {
		for _, f := range s.Frames {
			switch c := f.Record.Payload.(type) {
			case record.OriginChoice:
				if g := staged[c.Grant]; g != nil && !g.choose(f, c, p.Old) {
					return "seal-choice"
				}
			case record.NormalResult:
				if g := staged[c.Grant]; g != nil {
					g.result = true
				}
			}
		}
	}
	for ref, g := range staged {
		_, unresolved := seal.unresolved[ref]
		if unresolved != (g.choice.Raw == nil) || unresolved && g.result {
			return "seal-unresolved"
		}
	}
	return m.queueCommits(staged, resend)
}

// Every grant in a successful origin-only seal must be durably staged.
// An unstaged grant would have held A at origin-grant-not-durable.
func (m *Machine) stagedGrants(p record.LifetimeSeal) (map[record.NormalRef]*stagedGrant, bool) {
	staged := make(map[record.NormalRef]*stagedGrant, len(p.Grants))
	for _, r := range m.reports[p.Old] {
		for _, ref := range r.Payload.Fragments {
			frame, err := record.DecodeNormal(r.Frames[ref])
			part, ok := frame.Payload.(record.OriginFragment)
			if err != nil || !ok {
				return nil, false
			}
			key, err := record.NormalReference(part.GrantBytes)
			if err != nil || staged[key] != nil || !slices.Contains(p.Grants, key) {
				return nil, false
			}
			issuer, err := record.DecodeNormal(part.GrantBytes)
			g, ok := issuer.Payload.(record.NormalGrant)
			hash, hashErr := record.NormalAuthorityHash(g.Authority)
			if err != nil || !ok || hashErr != nil || hash != p.Authority || g.Origin != r.Stream || g.OriginLaunch != p.Old || g.Slot.Authority != p.Authority ||
				g.Slot.Sequencer != m.authority.Sequencer || g.Slot.Serial > p.IssuedThrough ||
				issuer.Creator != m.authority.Sequencer || issuer.Operation != g.Operation || frame.Operation != g.Operation {
				return nil, false
			}
			staged[key] = &stagedGrant{grant: g, fragment: Frame{Ref: ref, Raw: r.Frames[ref], Record: frame}}
		}
	}
	return staged, true
}

func (g *stagedGrant) choose(f Frame, c record.OriginChoice, old record.Launch) bool {
	if g.choice.Raw != nil || f.Ref.Stream != g.fragment.Ref.Stream || f.Ref.Sequence <= g.fragment.Ref.Sequence ||
		f.Record.Operation != g.grant.Operation || c.Slot != g.grant.Slot ||
		!slices.Equal(c.Fragment, []record.NormalRef{g.fragment.Ref}) ||
		c.Choice == choiceCommit && f.Ref.Creator != old {
		return false
	}
	g.choice = f
	return true
}

// A chooses which pending COMMITs it still needs. Publish no portion of
// this reply until each distinct fragment/COMMIT pair has been verified.
func (m *Machine) queueCommits(staged map[record.NormalRef]*stagedGrant, refs []record.NormalRef) string {
	if len(refs)%2 != 0 || len(refs)/2 > len(staged) {
		return "resend-pair"
	}
	pending := map[record.NormalRef]*stagedGrant{}
	for _, g := range staged {
		if c, ok := g.choice.Record.Payload.(record.OriginChoice); ok && c.Choice == choiceCommit {
			pending[g.fragment.Ref] = g
		}
	}
	var frames []Frame
	for i := 0; i < len(refs); i += 2 {
		g := pending[refs[i]]
		if g == nil || g.choice.Ref != refs[i+1] {
			return "resend-pair"
		}
		delete(pending, refs[i])
		frames = append(frames, g.fragment, g.choice)
	}
	m.resend = append(m.resend, frames...)
	return ""
}
