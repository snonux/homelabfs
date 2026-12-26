package recovery

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// start checks the verified hints. Nothing of the old journal is read.
func (m *Machine) start(context.Context) error {
	if c := m.cfg.Hints.Candidate; c != nil {
		h, err := record.NormalAuthorityHash(*c)
		if err != nil {
			m.hold(Quarantined, "authority-candidate")
			m.status.LocalEvidence = true
			return nil
		}
		if m.cfg.ListStreams != nil {
			m.inventoryHash = &h
		}
	}
	m.advance(Excluding)
	return nil
}

// waitSet is every node a hint names as A; without hints, all of S. The
// successor's own node is never in it.
func (m *Machine) waitSet() []record.UUID {
	set := map[record.UUID]bool{}
	if c := m.cfg.Hints.Candidate; c != nil {
		set[c.Sequencer.Node] = true
	}
	if p := m.cfg.Hints.Pointer; p != nil {
		set[p.Sequencer] = true
	}
	if len(set) == 0 {
		for _, n := range m.cfg.Admitted {
			set[n] = true
		}
	}
	delete(set, m.cfg.Successor.Node)
	out := make([]record.UUID, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	slices.SortFunc(out, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return out
}

// exclude collects revocation confirmations from the wait set and proves
// facts 2 and 3. A missing confirmation or fact is WAITING(exclusion) for
// this closure only.
func (m *Machine) exclude(ctx context.Context) error {
	if err := m.intent(ctx, Excluding); err != nil {
		return err
	}
	var missing []record.UUID
	for _, n := range m.waitSet() {
		if _, ok := m.revoked[n]; !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		if err := m.revoke(ctx, missing); err != nil {
			return err
		}
	}
	facts, ok, err := m.cfg.Excluder.Local(ctx)
	if err != nil {
		return err
	}
	for _, n := range missing {
		if _, done := m.revoked[n]; !done {
			ok = false
		}
	}
	if !ok {
		m.hold(Waiting, ReasonExclusion)
		return nil
	}
	m.local = facts
	if err := m.attest(); err != nil {
		m.hold(Waiting, ReasonExclusion)
		return nil
	}
	m.advance(LocalVerify)
	return nil
}

// revoke records the confirmations of the asked nodes; others are ignored.
func (m *Machine) revoke(ctx context.Context, nodes []record.UUID) error {
	confirmed, err := m.cfg.Excluder.Revoke(ctx, nodes)
	if err != nil {
		return err
	}
	for _, l := range confirmed {
		if slices.Contains(nodes, l.Node) && l.Node != m.cfg.Successor.Node && l.Incarnation.Valid() {
			m.revoked[l.Node] = l
		}
	}
	return nil
}

// attest encodes the exclusion attestation of the current confirmations.
func (m *Machine) attest() error {
	a := segment.ExclusionAttestation{Cluster: m.cfg.Cluster, Old: m.cfg.Previous, Successor: m.cfg.Successor, Boot: m.local.Boot,
		LocalCache: m.local.LocalCache, Clients: m.local.Clients}
	for _, l := range m.revoked {
		a.Revocations = append(a.Revocations, l)
	}
	slices.SortFunc(a.Revocations, compareLaunch)
	raw, err := segment.EncodeExclusionAttestation(a)
	if err != nil {
		return err
	}
	h, err := segment.ExclusionAttestationHash(a)
	if err != nil {
		return err
	}
	m.attestation, m.exclusion = raw, h
	return nil
}

// localStreams never caches a directory listing. Discovery may establish
// that the first inventory preceded revocation at the actual sequencer.
func (m *Machine) localStreams(ctx context.Context) ([]record.OriginStream, error) {
	if m.cfg.ListStreams == nil {
		return m.cfg.Streams, nil
	}
	streams, err := m.cfg.ListStreams(ctx)
	if err != nil {
		return nil, err
	}
	if len(streams) == 0 {
		return nil, errors.New("recovery: no streams after exclusion")
	}
	seen := make(map[record.OriginStream]bool, len(streams))
	for _, s := range streams {
		if seen[s] || !m.localStream(s) {
			return nil, errors.New("recovery: invalid, duplicate or foreign stream in inventory")
		}
		seen[s] = true
	}
	return slices.Clone(streams), nil
}

func (m *Machine) localStream(s record.OriginStream) bool {
	if s.Origin != m.cfg.Successor.Node || s.Cluster != m.cfg.Cluster || !s.Journal.Valid() {
		return false
	}
	if a := m.cfg.Hints.Candidate; a != nil {
		return inventoryVolume(*a, s)
	}
	return s.Volume.Valid() && s.Generation.Valid() && s.Configuration.Valid() && s.Epoch != 0
}

func inventoryVolume(a record.NormalAuthority, s record.OriginStream) bool {
	return a.Cluster == s.Cluster && slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool {
		return v.Volume == s.Volume && v.Configuration == s.Configuration && v.Generation == s.Generation && v.Epoch == s.Epoch
	})
}

// verify scans every local stream read-only. Corrupt local evidence
// quarantines; completion sets RecoveryReady.
func (m *Machine) verify(ctx context.Context) error {
	if save := m.cfg.SaveExclusion; save != nil {
		if err := save(ctx, m.exclusion, slices.Clone(m.attestation)); err != nil {
			return err
		}
	}
	streams, err := m.localStreams(ctx)
	if err != nil {
		return err
	}
	scans := make([]Scan, 0, len(streams))
	for _, s := range streams {
		scan, err := m.cfg.Disk.Scan(ctx, s)
		if errors.Is(err, segment.ErrCorrupt) {
			m.hold(Quarantined, "local-stream")
			m.status.LocalEvidence = true
			return nil
		}
		if err != nil {
			return err
		}
		if scan.Stream != s {
			return errors.New("recovery: scan does not match the listed stream")
		}
		scans = append(scans, scan)
	}
	m.scans = scans
	m.advance(Discovering)
	return nil
}

// discover verifies the authority and A, classifies the closure, and makes
// sure the verified A itself confirmed revocation. If it had not (the hints
// did not name it), the earlier LOCAL_VERIFY is discarded and repeated after
// A confirms, so no disk read made before full exclusion feeds a report.
func (m *Machine) discover(ctx context.Context) error {
	d, err := m.cfg.Discovery.Discover(ctx)
	if err != nil {
		return err
	}
	h, herr := record.NormalAuthorityHash(d.Authority)
	pointer := m.cfg.Hints.Pointer
	if pointer == nil {
		pointer = d.Pointer
	}
	switch {
	case !d.Reachable || herr != nil || pointer == nil || pointer.Authority != h:
		m.hold(Waiting, ReasonCoordination)
		return nil
	case m.cfg.Hints.Candidate != nil && !descends(*m.cfg.Hints.Candidate, d.Authority):
		m.hold(Quarantined, "authority-lineage")
		return nil
	}
	m.scope = ScopeOf(d.Authority, m.cfg.Successor.Node)
	if hold, reason := m.scope.hold(); hold != Running {
		m.hold(hold, reason)
		return nil
	}
	if !d.Continuous {
		m.hold(Waiting, ReasonSequencer)
		return nil
	}
	if a := d.Authority.Sequencer; m.revoked[a.Node] != a {
		return m.reexclude(ctx, a)
	}
	if m.cfg.ListStreams != nil && !m.inventoryFits(d.Authority, h) {
		m.hold(Quarantined, "inventory-authority")
		return nil
	}
	m.authority, m.hash = d.Authority, h
	// Keep the verified volume identities for G-10 even if Discovery
	// reuses the buffer for its next answer. No replica lists are used.
	m.authority.Volumes = slices.Clone(d.Authority.Volumes)
	m.advance(Reconciling)
	return nil
}

// A directory listing under the installed candidate says nothing about
// a volume added later. Bind the entire candidate, even its empty volumes.
// With no candidate only positive evidence covers a discovered volume.
func (m *Machine) inventoryFits(a record.NormalAuthority, hash record.Hash) bool {
	if a.Closure != m.cfg.Closure || a.Cluster != m.cfg.Cluster {
		return false
	}
	if m.inventoryHash != nil && *m.inventoryHash != hash {
		return false
	}
	seen := make(map[record.UUID]bool)
	for _, scan := range m.scans {
		if !inventoryVolume(a, scan.Stream) {
			return false
		}
		seen[scan.Stream.Volume] = true
	}
	return m.inventoryHash != nil || len(seen) == len(a.Volumes)
}

// reexclude asks the verified A for revocation; on its confirmation the scans
// are discarded and LOCAL_VERIFY runs again. Revoke opens sessions, so the
// DISCOVERING intent is persisted first.
func (m *Machine) reexclude(ctx context.Context, a record.Launch) error {
	if err := m.intent(ctx, Discovering); err != nil {
		return err
	}
	delete(m.revoked, a.Node)
	if err := m.revoke(ctx, []record.UUID{a.Node}); err != nil {
		return err
	}
	if m.revoked[a.Node] != a {
		delete(m.revoked, a.Node)
		m.hold(Waiting, ReasonExclusion)
		return nil
	}
	if err := m.attest(); err != nil {
		// Discovery must ask again. Never let a retry use this new
		// confirmation with the previous scans and attestation.
		delete(m.revoked, a.Node)
		m.hold(Waiting, ReasonExclusion)
		return nil
	}
	m.scans = nil
	m.advance(LocalVerify)
	return nil
}

// descends reports whether the verified authority descends from the local
// candidate: same cluster and closure, and the candidate's whole fence
// lineage is contained in it.
func descends(candidate, current record.NormalAuthority) bool {
	if candidate.Cluster != current.Cluster || candidate.Closure != current.Closure {
		return false
	}
	for _, h := range candidate.FenceLineage {
		if !slices.Contains(current.FenceLineage, h) {
			return false
		}
	}
	return true
}
