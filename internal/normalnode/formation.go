package normalnode

// First-start formation (W1, tasks zz4 and z45; Replication-protocol.md,
// "First-start formation (W1)" and "Authenticated formation (W1, z45)"). No
// spec defines the initial formation of a volume, so the narrowest rule is
// taken (observer default of 2026-12-17 under Paul's standing rule): a
// closure may reach SERVING on its first start only through an explicit,
// recorded one-time initialisation with every configured member present and
// proven empty. "Fresh" is never inferred from missing or unreadable state.
//
// Proof of origin (z45). zz4's attestations and receipts carried none: a
// member that lost its disk could fabricate its peers' and re-form alone, so
// zz4 never reported SERVING. The codebase has no node signing key, and a
// key a member generates for itself proves nothing (a forger generates one
// too); the only anchor of a member's identity is the transport session,
// whose peer launch the registry's pinned addresses, the handshake and the
// Authorizer's installed expectations bind. So the evidence is collected
// over those sessions: each member other than A sends A a PREPARED
// FORMATION_VOTE, and A, once it holds one from every member, sends each a
// COMMITTED vote. A vote names no member; its origin is the session's
// authenticated peer launch, so no member can produce another's. Operator
// receipts are still checked but prove nothing on their own.
//
// The steps:
//
//  1. FormationAttest on every member of the installed authority's Admitted
//     set: the member proves it is empty (no formation record and this
//     lifetime is its first) and names its current launch.
//  2. NewFormationManifest combines one attestation per member, exactly the
//     Admitted set, with A's and B's attested launches equal to the
//     authority's, under a fresh formation UUID (the replay binding: every
//     vote names it and the manifest's hash, and the manifest names each
//     member's launch).
//  3. FormationPrepare on every member records the manifest (prepared.json,
//     scheme "authenticated-v1"), re-proving emptiness, and returns a
//     receipt.
//  4. FormationAnnounce on every member other than A sends A its PREPARED
//     vote over its session with A.
//  5. FormationCommit on A checks its own record, the receipts and a
//     PREPARED vote of this manifest from every other member's exact launch
//     on a bound session; then it reports SERVING and sends every member a
//     COMMITTED vote. FormationCommit on another member checks its own
//     record, the receipts and A's COMMITTED vote of this manifest, then
//     reports SERVING. Every refusal leaves the status untouched.
//
// Beyond prepared.json it records only committed.json (055), written before
// SERVING is reported and never read as evidence of formation: SERVING
// lives in this lifetime's readiness gate only, and a restart is never a
// first start (the manifest names the launches at formation), so it stays
// RECOVERING until a restart driver exists. Records of the older schemes
// "unauthenticated-v1" (zz4) and "authenticated-v1" (z45) prove nothing:
// they are never upgraded or read as evidence, only as "not empty".
//
// A group left half-formed (a member restarted between attesting and
// committing, so the manifest no longer names its launch and nobody can
// attest again) is recovered only by the explicit operator procedure in
// formation_recovery.go, never by inference from missing state.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// ErrNotFormable refuses a formation step: the node is not empty, already
// holds a formation record, or the input does not match the installed
// authority, the node's launch or its records.
var ErrNotFormable = errors.New("normalnode: first-start formation refused")

// ErrCommittedNotSent reports that A's commit succeeded, so A reports
// SERVING, but a COMMITTED vote did not reach every other member (z45
// review item 2). It is not a refusal: A's status stands, and the members
// without the vote stay unready until a repeated commit on A, which
// re-checks and re-sends, delivers it.
var ErrCommittedNotSent = errors.New("normalnode: formation committed, COMMITTED vote not sent")

// formationScheme marks every formation record. Every reader checks it: a
// record of any other scheme refuses. "authenticated-v2" (055, Y2) is z45's
// "authenticated-v1" plus one guarantee the recovery of a half-formed group
// rests on: a member records committed.json before it reports SERVING, so a
// v2 record set without committed.json proves that no lifetime of this
// member ever served by it. A v1 record gives no such proof: like zz4's
// "unauthenticated-v1" it refuses announce, commit and recovery, and counts
// only as "not empty".
const formationScheme = "authenticated-v2"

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
	// Supersedes is set only by FormationRecoveryAttest: the abandoned
	// formation this member recovered from (055, Y2).
	Supersedes *FormationRef `json:"supersedes,omitempty"`
}

// FormationRef names one formation by its UUID and manifest hash.
type FormationRef struct {
	Formation record.UUID `json:"formation"`
	Manifest  record.Hash `json:"manifest"`
}

// FormationManifest is the group's one-time initialisation: every member of
// the authority's Admitted set with the launch it attested from.
type FormationManifest struct {
	Formation record.UUID     `json:"formation"`
	Cluster   record.UUID     `json:"cluster"`
	Closure   record.UUID     `json:"closure"`
	Authority record.Hash     `json:"authority"`
	Members   []record.Launch `json:"members"`
	// Supersedes names the abandoned formation a recovery formation
	// replaces (055, Y2). It is absent (and the manifest's encoding and hash
	// are z45's) for a first-start formation.
	Supersedes *FormationRef `json:"supersedes,omitempty"`
}

// FormationReceipt claims that Member recorded the manifest with this hash.
// It is not authenticated: anyone who has the manifest can compute it. Only
// the votes on authenticated sessions prove a member's preparation.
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
	for i, a := range atts {
		if a.Cluster != m.Cluster || a.Closure != m.Closure || a.Authority != hash {
			return FormationManifest{}, fmt.Errorf("%w: attestation of %v names another authority", ErrNotFormable, a.Member.Node)
		}
		if i == 0 {
			m.Supersedes = a.Supersedes
		}
		if (a.Supersedes == nil) != (m.Supersedes == nil) || a.Supersedes != nil && *a.Supersedes != *m.Supersedes {
			return FormationManifest{}, fmt.Errorf("%w: attestations of first-start and recovery, or of different recoveries, mixed", ErrNotFormable)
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
// current launch; for a recovery manifest (m.Supersedes set, 055) it must
// instead be recovered from exactly that abandoned formation.
func (n *Node) FormationPrepare(ctx context.Context, m FormationManifest) (FormationReceipt, error) {
	n.formationMu.Lock()
	defer n.formationMu.Unlock()
	var authority record.NormalAuthority
	var err error
	if m.Supersedes == nil {
		authority, _, err = n.formable(ctx)
	} else {
		authority, _, err = n.recoverable(ctx, *m.Supersedes)
	}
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

// FormationAnnounce sends this member's PREPARED vote to A over its session
// with A: the manifest this lifetime prepared, by formation UUID and hash. A
// has nothing to announce. For a recovery manifest it first re-checks this
// member's evidence that it never committed the superseded formation (055). It needs a session carrier and a bound session
// with A's installed launch.
func (n *Node) FormationAnnounce(ctx context.Context) error {
	n.formationMu.Lock()
	defer n.formationMu.Unlock()
	authority, _, err := n.installedForFormation()
	if err != nil {
		return err
	}
	m, err := n.preparedManifest(ctx)
	if err == nil {
		err = n.member(m, authority)
	}
	if err == nil && m.Supersedes != nil { // a recovery vote attests (055)
		err = n.notServing()
		if err == nil {
			err = n.neverCommitted(ctx, authority, *m.Supersedes)
		}
	}
	if err != nil || n.repl.local == authority.Sequencer {
		return err
	}
	return n.sendVote(ctx, authority.Sequencer, m, record.FormationPrepared)
}

// FormationCommit checks c: this node must have prepared exactly c.Manifest
// in this lifetime, c must carry one receipt of that manifest per member by
// the launch the manifest names, and the authenticated votes must be held
// (A: a PREPARED vote of this manifest from every other member's launch;
// another member: A's COMMITTED vote). Only then does it report SERVING for
// the installed closure; A then sends each other member its COMMITTED vote.
// A refusal (ErrNotFormable and the like) reports nothing. On A, SERVING is
// reported before the COMMITTED votes are sent: a failed send returns
// ErrCommittedNotSent while A already serves, and a repeated commit re-checks
// and re-sends. Before it reports SERVING it records committed.json (055):
// never evidence of formation, only the proof that this member may have
// served, which refuses a recovery (FormationAbandon).
func (n *Node) FormationCommit(ctx context.Context, c FormationCommit) error {
	return n.commitFormation(ctx, c, nil)
}

func (n *Node) commitFormation(ctx context.Context, c FormationCommit, links *FormationLinks) error {
	n.formationMu.Lock()
	defer n.formationMu.Unlock()
	authority, hash, err := n.installedForFormation()
	if err == nil {
		err = n.member(c.Manifest, authority)
	}
	if err == nil {
		err = n.prepared(ctx, c.Manifest)
	}
	if err == nil {
		err = c.complete()
	}
	if err == nil && c.Manifest.Supersedes != nil { // 055: own evidence, now
		err = n.neverCommitted(ctx, authority, *c.Manifest.Supersedes)
	}
	if err == nil {
		err = n.authenticated(authority, hash, c.Manifest)
	}
	if err == nil && links != nil {
		if current, ok := (RestartSessions{Node: n}).FormationLinks(c.Manifest); !ok || current != *links {
			return ErrNotReady
		}
	}
	if err == nil {
		err = n.recordCommitted(ctx, c.Manifest)
	}
	if err != nil {
		return err
	}
	serving := recovery.Status{Closure: authority.Closure, Phase: recovery.Serving, Hold: recovery.Running, RecoveryReady: true}
	if err := n.repl.ReportReadiness(hash, serving); err != nil {
		return err
	}
	if n.repl.local != authority.Sequencer {
		return nil
	}
	if links != nil {
		err = links.deliver(ctx, n, c.Manifest, authority.Sequencer)
	} else {
		err = n.broadcastCommitted(ctx, c.Manifest)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCommittedNotSent, err)
	}
	return nil
}

func (n *Node) broadcastCommitted(ctx context.Context, m FormationManifest) error {
	var errs []error
	for _, member := range m.Members {
		if member != n.repl.local {
			errs = append(errs, n.sendVote(ctx, member, m, record.FormationCommitted))
		}
	}
	return errors.Join(errs...)
}

// authenticated checks the votes this lifetime holds on its bound sessions
// for m under the installed authority hash: on A a PREPARED vote from every
// other member, on another member A's COMMITTED vote. A vote counts only
// from the exact launch the manifest names, read from the session it
// arrived on, and only with m's formation UUID and hash.
func (n *Node) authenticated(authority record.NormalAuthority, hash record.Hash, m FormationManifest) error {
	mh, err := m.Hash()
	if err != nil {
		return err
	}
	votes := n.repl.formationVotes(hash)
	want := func(from record.Launch, phase uint8) error {
		if votes[from] != (record.FormationVote{Formation: m.Formation, Manifest: mh, Phase: phase}) {
			return fmt.Errorf("%w: no authenticated vote (phase %d) of this manifest from %v", ErrNotFormable, phase, from)
		}
		return nil
	}
	if n.repl.local != authority.Sequencer {
		return want(authority.Sequencer, record.FormationCommitted)
	}
	for _, member := range m.Members {
		if member == n.repl.local {
			continue
		}
		if err := want(member, record.FormationPrepared); err != nil {
			return err
		}
	}
	return nil
}

// sendVote sends m's vote of phase to the exact launch to over its session.
func (n *Node) sendVote(ctx context.Context, to record.Launch, m FormationManifest, phase uint8) error {
	if n.carrier == nil {
		return fmt.Errorf("%w: no session carrier", ErrNotFormable)
	}
	mh, err := m.Hash()
	if err != nil {
		return err
	}
	return n.carrier.controlTo(ctx, to, record.FormationVote{Formation: m.Formation, Manifest: mh, Phase: phase})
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
func (n *Node) prepared(ctx context.Context, m FormationManifest) error {
	rec, err := n.preparedManifest(ctx)
	if err != nil {
		return err
	}
	got, err := json.Marshal(rec)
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

// preparedManifest reads this node's prepared manifest. A record of any
// other scheme (zz4's "unauthenticated-v1" included), or with unknown
// fields, refuses.
func (n *Node) preparedManifest(ctx context.Context) (FormationManifest, error) {
	raw, err := n.formation.read(ctx, preparedName)
	if err != nil {
		return FormationManifest{}, err
	}
	return decodePrepared(raw)
}

// decodePrepared decodes a prepared record of formationScheme.
func decodePrepared(raw []byte) (FormationManifest, error) {
	var rec preparedRecord
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return FormationManifest{}, fmt.Errorf("%w: prepared record: %w", ErrNotFormable, err)
	}
	if rec.Scheme != formationScheme {
		return FormationManifest{}, fmt.Errorf("%w: prepared record of scheme %q", ErrNotFormable, rec.Scheme)
	}
	return rec.Manifest, nil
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
