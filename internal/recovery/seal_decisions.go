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

func (m *Machine) checkDecisions(seal *sealed, resend []record.NormalRef, grant []byte) string {
	p := seal.payload
	staged, ok := m.stagedGrants(p)
	if !ok {
		return "seal-grants"
	}
	if grant != nil {
		ref, g, ok := m.unstagedGrant(p, grant)
		if !ok || staged[ref] != nil {
			return "seal-unstaged"
		}
		seal.unstaged, staged[ref] = slices.Clone(grant), &stagedGrant{grant: g}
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

// unstagedGrant checks the grant that A sent because this disk never had it. Only a
// launch before which every return was completed may stage it, and nothing that was scanned may name it. The caller checks
// that the seal has it as unresolved.
func (m *Machine) unstagedGrant(p record.LifetimeSeal, raw []byte) (record.NormalRef, record.NormalGrant, bool) {
	ref, err := record.NormalReference(raw)
	if err != nil || p.Old != m.cfg.Previous || !slices.Contains(p.Unresolved, ref) || len(m.scans) != 1 ||
		len(m.reports) != 1 || !ReturnedInOrder(m.scans[0].Frames, m.cfg.PriorOrder) {
		return ref, record.NormalGrant{}, false
	}
	g, ok := m.issuedGrant(p, raw)
	if !ok || g.Origin != m.scans[0].Stream {
		return ref, g, false
	}
	for _, f := range m.scans[0].Frames {
		var of record.NormalRef
		switch c := f.Record.Payload.(type) {
		case record.OriginFragment:
			of, err = record.NormalReference(c.GrantBytes)
		case record.OriginChoice:
			of = c.Grant
		case record.NormalResult:
			of = c.Grant
		}
		if err != nil || of == ref {
			return ref, g, false
		}
	}
	return ref, g, true
}

// issuedGrant decodes an ordinary grant that A issued to Old under the seal's authority.
func (m *Machine) issuedGrant(p record.LifetimeSeal, raw []byte) (record.NormalGrant, bool) {
	issuer, err := record.DecodeNormal(raw)
	g, ok := issuer.Payload.(record.NormalGrant)
	if err != nil || !ok {
		return g, false
	}
	hash, err := record.NormalAuthorityHash(g.Authority)
	return g, err == nil && hash == p.Authority && g.OriginLaunch == p.Old && g.Slot.Authority == p.Authority &&
		g.Slot.Sequencer == m.authority.Sequencer && g.Slot.Serial <= p.IssuedThrough &&
		issuer.Creator == m.authority.Sequencer && issuer.Operation == g.Operation
}

// Every grant in a successful origin-only seal must be durably staged, but for the one
// whose bytes A sent (unstagedGrant). Any other would have held A at
// origin-grant-not-durable.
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
			if err == nil && m.endedBefore(part.GrantBytes, p) {
				continue
			}
			if err != nil || staged[key] != nil || !slices.Contains(p.Grants, key) {
				return nil, false
			}
			g, ok := m.issuedGrant(p, part.GrantBytes)
			if !ok || g.Origin != r.Stream || frame.Operation != g.Operation {
				return nil, false
			}
			staged[key] = &stagedGrant{grant: g, fragment: Frame{Ref: ref, Raw: r.Frames[ref], Record: frame}}
		}
	}
	return staged, true
}

// endedBefore reports whether raw is a grant of a launch before Old, which Old staged and
// ended when it came back. BuildReports has found the result of it, or that launch
// would have a report of its own.
func (m *Machine) endedBefore(raw []byte, p record.LifetimeSeal) bool {
	f, err := record.DecodeNormal(raw)
	g, ok := f.Payload.(record.NormalGrant)
	return err == nil && ok && len(m.reports[g.OriginLaunch]) == 0 && m.cfg.PriorOrder[g.OriginLaunch] != 0 && m.cfg.PriorOrder[g.OriginLaunch] < m.cfg.PriorOrder[p.Old]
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
