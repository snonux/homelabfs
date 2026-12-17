package normalnode

// First-start formation (W1, task zz4; Replication-protocol.md, "First-start
// formation (W1)"). No spec defines the initial formation of a volume, so the
// narrowest rule is taken (observer default of 2026-12-17 under Paul's
// standing rule): a closure may reach SERVING on its first start only through
// an explicit, recorded one-time initialisation with every configured member
// present and proven empty. "Fresh" is never inferred from missing or
// unreadable state.
//
// This slice records the initialisation but never reports SERVING (zz4
// review round 1, B1, and the orchestrator's default (b)). Attestations and
// receipts carry no proof of origin: a receipt is computable from the
// manifest, and the codebase has no node signing key and no protocol message
// to collect a peer's prepared record over an authenticated session. A
// member that lost its disk could therefore fabricate its peers' attestations
// and receipts and re-form alone; if a commit reported SERVING, a lost disk
// would look like a new volume. So a gated first start stays fail closed
// (RECOVERING, unknown status) until an authenticated formation exists.
//
// The steps, carried between the members by the operator:
//
//  1. FormationAttest on every member of the installed authority's Admitted
//     set: the member proves it is empty (no formation record and this
//     lifetime is its first) and names its current launch.
//  2. NewFormationManifest combines one attestation per member, exactly the
//     Admitted set, with A's and B's attested launches equal to the
//     authority's, under a fresh formation UUID.
//  3. FormationPrepare on every member records the manifest (prepared.json,
//     marked scheme "unauthenticated-v1"), re-proving emptiness, and returns
//     a receipt.
//  4. FormationCommit on every member, with the manifest and one receipt per
//     member, checks them. It records nothing and reports no readiness (zz4
//     review round 2, B1: no unmarked commit record a later slice could
//     mistake for proof of formation).
//
// What the local record does hold: prepared.json refuses a second attestation
// and preparation on that member and counts as "not empty", and a restart is
// never a first start (the manifest names the launches at formation). Records
// of the scheme "unauthenticated-v1" prove nothing: they are never evidence
// of formation for readiness, restart or a later authenticated formation,
// which must use a new scheme and treat them only as "not empty".

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrNotFormable refuses a formation step: the node is not empty, already
// holds a formation record, or the input does not match the installed
// authority, the node's launch or its records.
var ErrNotFormable = errors.New("normalnode: first-start formation refused")

// formationScheme marks every record this slice writes. Its attestations and
// receipts are unauthenticated, so a reader must check the scheme and must
// never take a record of this scheme as evidence of formation.
const formationScheme = "unauthenticated-v1"

// preparedRecord is prepared.json: the manifest under its scheme.
type preparedRecord struct {
	Scheme   string            `json:"scheme"`
	Manifest FormationManifest `json:"manifest"`
}

// FormationAttestation is one member's proof that it is empty for the
// installed authority: no formation record and no earlier lifetime.
type FormationAttestation struct {
	Cluster   record.UUID   `json:"cluster"`
	Closure   record.UUID   `json:"closure"`
	Authority record.Hash   `json:"authority"`
	Member    record.Launch `json:"member"`
}

// FormationManifest is the group's one-time initialisation: every member of
// the authority's Admitted set with the launch it attested from.
type FormationManifest struct {
	Formation record.UUID     `json:"formation"`
	Cluster   record.UUID     `json:"cluster"`
	Closure   record.UUID     `json:"closure"`
	Authority record.Hash     `json:"authority"`
	Members   []record.Launch `json:"members"`
}

// FormationReceipt claims that Member recorded the manifest with this hash.
// It is not authenticated: anyone who has the manifest can compute it.
type FormationReceipt struct {
	Formation record.UUID   `json:"formation"`
	Member    record.Launch `json:"member"`
	Manifest  record.Hash   `json:"manifest"`
}

// FormationCommit is the manifest plus every member's receipt.
type FormationCommit struct {
	Manifest FormationManifest  `json:"manifest"`
	Receipts []FormationReceipt `json:"receipts"`
}

// Hash is the SHA-256 of the manifest's JSON encoding.
func (m FormationManifest) Hash() (record.Hash, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return record.Hash{}, err
	}
	return sha256.Sum256(raw), nil
}

// NewFormationManifest builds the manifest from one attestation per member
// of authority's Admitted set. Every attestation must name authority (its
// cluster, closure and hash), and A's and B's must be the authority's
// launches. formation must be a fresh UUID.
func NewFormationManifest(formation record.UUID, authority record.NormalAuthority, atts []FormationAttestation) (FormationManifest, error) {
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return FormationManifest{}, err
	}
	m := FormationManifest{Formation: formation, Cluster: authority.Cluster, Closure: authority.Closure, Authority: hash}
	for _, a := range atts {
		if a.Cluster != m.Cluster || a.Closure != m.Closure || a.Authority != hash {
			return FormationManifest{}, fmt.Errorf("%w: attestation of %v names another authority", ErrNotFormable, a.Member.Node)
		}
		m.Members = append(m.Members, a.Member)
	}
	slices.SortFunc(m.Members, func(a, b record.Launch) int { return bytes.Compare(a.Node[:], b.Node[:]) })
	return m, m.check(authority)
}

// check validates m against authority: a valid formation UUID, exactly one
// member per Admitted node, and A's and B's launches as installed.
func (m FormationManifest) check(authority record.NormalAuthority) error {
	hash, err := record.NormalAuthorityHash(authority)
	if err != nil {
		return err
	}
	if !m.Formation.Valid() || m.Cluster != authority.Cluster || m.Closure != authority.Closure || m.Authority != hash {
		return fmt.Errorf("%w: manifest does not name the installed authority", ErrNotFormable)
	}
	nodes := make([]record.UUID, 0, len(m.Members))
	for _, l := range m.Members {
		nodes = append(nodes, l.Node)
	}
	if !slices.Equal(nodes, authority.Admitted) {
		return fmt.Errorf("%w: manifest members are not exactly the admitted set", ErrNotFormable)
	}
	for _, role := range []record.Launch{authority.Sequencer, authority.OwnerPartner} {
		if !slices.Contains(m.Members, role) {
			return fmt.Errorf("%w: manifest does not name the authority's launch %v", ErrNotFormable, role)
		}
	}
	return nil
}

// FormationAttest proves this node empty for the installed authority. It
// writes nothing.
func (n *Node) FormationAttest(ctx context.Context) (FormationAttestation, error) {
	authority, hash, err := n.formable(ctx)
	if err != nil {
		return FormationAttestation{}, err
	}
	return FormationAttestation{Cluster: authority.Cluster, Closure: authority.Closure, Authority: hash, Member: n.repl.local}, nil
}

// FormationPrepare records m as this node's one prepared formation and
// returns its receipt. The node must still be empty and named in m by its
// current launch.
func (n *Node) FormationPrepare(ctx context.Context, m FormationManifest) (FormationReceipt, error) {
	n.formationMu.Lock()
	defer n.formationMu.Unlock()
	authority, _, err := n.formable(ctx)
	if err == nil {
		err = n.member(m, authority)
	}
	if err != nil {
		return FormationReceipt{}, err
	}
	hash, err := m.Hash()
	if err != nil {
		return FormationReceipt{}, err
	}
	raw, err := json.Marshal(preparedRecord{Scheme: formationScheme, Manifest: m})
	if err != nil {
		return FormationReceipt{}, err
	}
	if err := n.formation.write(ctx, preparedName, raw); err != nil {
		return FormationReceipt{}, err
	}
	return FormationReceipt{Formation: m.Formation, Member: n.repl.local, Manifest: hash}, nil
}

// FormationCommit checks c: this node must have prepared exactly c.Manifest
// in this lifetime, and c must carry one receipt of that manifest per member,
// by the launch the manifest names. It records nothing and reports no
// readiness: the receipts are unauthenticated (see the file comment), so the
// closure stays RECOVERING until an authenticated formation exists.
func (n *Node) FormationCommit(ctx context.Context, c FormationCommit) error {
	n.formationMu.Lock()
	defer n.formationMu.Unlock()
	authority, _, err := n.installedForFormation()
	if err == nil {
		err = n.member(c.Manifest, authority)
	}
	if err == nil {
		err = n.prepared(ctx, c.Manifest)
	}
	if err == nil {
		err = c.complete()
	}
	return err
}

// complete reports whether c carries exactly one receipt of its manifest
// from every member, by the member's manifest launch.
func (c FormationCommit) complete() error {
	want, err := c.Manifest.Hash()
	if err != nil {
		return err
	}
	if len(c.Receipts) != len(c.Manifest.Members) {
		return fmt.Errorf("%w: %d receipts for %d members", ErrNotFormable, len(c.Receipts), len(c.Manifest.Members))
	}
	for _, member := range c.Manifest.Members {
		r := FormationReceipt{Formation: c.Manifest.Formation, Member: member, Manifest: want}
		if !slices.Contains(c.Receipts, r) {
			return fmt.Errorf("%w: no receipt of the manifest from %v", ErrNotFormable, member)
		}
	}
	return nil
}

// formable returns the installed authority when this node may attest or
// prepare: gating is on, an authority is installed and the node is empty.
func (n *Node) formable(ctx context.Context) (record.NormalAuthority, record.Hash, error) {
	authority, hash, err := n.installedForFormation()
	if err == nil {
		err = n.formation.empty(ctx, n.lifetime.Identity().Incarnation)
	}
	return authority, hash, err
}

// installedForFormation returns the installed authority; formation needs
// readiness gating and an authority naming this node as admitted.
func (n *Node) installedForFormation() (record.NormalAuthority, record.Hash, error) {
	if n.readiness == nil || n.formation == nil {
		return record.NormalAuthority{}, record.Hash{}, errReadinessOff
	}
	authority, hash, ok := n.repl.installed()
	switch {
	case !ok:
		return record.NormalAuthority{}, record.Hash{}, fmt.Errorf("%w: no installed authority", ErrNotFormable)
	case !slices.Contains(authority.Admitted, n.repl.local.Node):
		return record.NormalAuthority{}, record.Hash{}, fmt.Errorf("%w: not an admitted member", ErrNotFormable)
	}
	return authority, hash, nil
}

// member checks m against the installed authority and this node's launch.
func (n *Node) member(m FormationManifest, authority record.NormalAuthority) error {
	if err := m.check(authority); err != nil {
		return err
	}
	if !slices.Contains(m.Members, n.repl.local) {
		return fmt.Errorf("%w: the manifest does not name this lifetime %v", ErrNotFormable, n.repl.local)
	}
	return nil
}

// prepared checks that this node prepared exactly m under formationScheme.
// A record of any other scheme, or with unknown fields, refuses.
func (n *Node) prepared(ctx context.Context, m FormationManifest) error {
	raw, err := n.formation.read(ctx, preparedName)
	if err != nil {
		return err
	}
	var rec preparedRecord
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return fmt.Errorf("%w: prepared record: %w", ErrNotFormable, err)
	}
	if rec.Scheme != formationScheme {
		return fmt.Errorf("%w: prepared record of scheme %q", ErrNotFormable, rec.Scheme)
	}
	got, err := json.Marshal(rec.Manifest)
	if err != nil {
		return err
	}
	want, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("%w: the prepared formation is another manifest", ErrNotFormable)
	}
	return nil
}

// installed returns the installed authority and its hash.
func (r *Replication) installed() (record.NormalAuthority, record.Hash, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil {
		return record.NormalAuthority{}, record.Hash{}, false
	}
	return *r.authority, r.hash, true
}
