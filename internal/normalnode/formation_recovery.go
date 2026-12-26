package normalnode

// Recovery of a half-formed group (W1, task 055, the y45 split's Y2;
// Replication-protocol-formation-recovery.md).
//
// The problem. A member that restarts between attesting and committing
// leaves the group closed for good: the manifest names its old launch, so
// its new lifetime can neither prepare, announce nor commit, and no member
// can attest again (each holds prepared.json, or an earlier lifetime). No
// spec defines a recovery, so the narrowest rule is taken (default under
// Paul's standing rule, 2026-12-17): an explicit, recorded operator
// procedure with every member present, fail closed, never inferred from
// missing or unreadable state.
//
// The procedure:
//
//  1. FormationAbandon(ref, AbandonPrecondition) on every member, the
//     operator naming the stuck formation by its UUID and manifest hash and
//     confirming the precondition below verbatim. The member must not
//     report SERVING in this lifetime and must hold exactly that prepared
//     manifest (scheme authenticated-v2) and no committed.json. It records
//     abandoned.json (the ref, the abandoning launch and the confirmed
//     precondition) and moves the formation directory aside, intact, to
//     formation-v1/<cluster>.abandoned-<formation>. From then on the
//     formation can never be announced or committed on this member.
//  2. FormationRecoveryAttest(ref) on every member proves, locally, that the
//     member recovered from exactly ref (below) and does not report SERVING;
//     it returns an attestation that names ref as Supersedes.
//  3. The z45 steps as usual over the recovery attestations: the manifest
//     carries Supersedes (so its hash differs from every first-start
//     manifest), FormationPrepare re-proves the recovery instead of
//     emptiness. A recovery announce re-checks the member's own evidence
//     (not SERVING, the abandoned set still without committed.json) before
//     it sends, so its PREPARED vote of the superseding manifest, whose hash
//     binds ref, is that member's authenticated attestation, under the
//     installed authority, that it never committed ref. A commits only with
//     such a vote from every other member and after re-checking its own
//     evidence; the others commit only on A's COMMITTED vote. One member
//     holding committed.json, reporting SERVING, unreachable or refusing to
//     attest refuses the recovery everywhere.
//
// "Recovered from ref" is positive local evidence: no live formation
// directory; every entry of formation-v1 is an abandoned formation directory
// holding exactly prepared.json and abandoned.json of one formation of this
// cluster and closure naming this node (so no committed record); the one
// for ref matches ref and the installed Admitted set; and every lifetime
// the control root records (incarnations/) is accounted for: this node's
// launch in an abandoned manifest, the launch that abandoned it, or the
// current lifetime. An unaccounted lifetime may have run ungated and served,
// so it refuses.
//
// The precondition (055 review B1, a delegated decision): the absence of
// committed.json proves nothing on a control root restored or rolled back
// to a snapshot taken before its commit. A single such member is caught,
// since its peers still hold committed.json or report SERVING and refuse;
// but when every member's control root is rolled back and none still
// serves, nothing distinguishes the group from one that never committed.
// The procedure cannot detect that, so the operator confirms it did not
// happen (AbandonPrecondition) and restoring all members from snapshots is
// not a supported recovery (Lab-replication.md, Backing-store.md).
//
// Crash windows that need operator inspection, not this procedure: a crash
// inside a record write can leave a temporary file in the live directory
// (abandon then refuses), and a crash in a recovery FormationPrepare after
// the directory was created leaves an empty or temp-only live directory
// (recovery then refuses).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// committedRecord is committed.json: this member reported SERVING (or was
// about to) by the manifest. It is never evidence of formation.
type committedRecord struct {
	Scheme    string        `json:"scheme"`
	Formation record.UUID   `json:"formation"`
	Manifest  record.Hash   `json:"manifest"`
	Member    record.Launch `json:"member"`
}

// AbandonPrecondition is the precondition the operator must confirm,
// verbatim, to FormationAbandon (055 review B1, observer addition). The
// procedure cannot detect its violation: when every member's control root
// is restored or rolled back to before its commit, and none still reports
// SERVING, nothing distinguishes a group that served from one that never
// committed. Restoring all members from snapshots is not a supported way to
// recover a group (Lab-replication.md).
const AbandonPrecondition = "not every member's control root was restored or rolled back to a state from before its commit"

// abandonedRecord is abandoned.json: the operator abandoned the formation
// on this member, from launch By, confirming Precondition.
type abandonedRecord struct {
	Scheme       string        `json:"scheme"`
	Formation    record.UUID   `json:"formation"`
	Manifest     record.Hash   `json:"manifest"`
	By           record.Launch `json:"by"`
	Precondition string        `json:"precondition"`
}

func (n *Node) committedBytes(m FormationManifest) ([]byte, error) {
	h, err := m.Hash()
	if err != nil {
		return nil, err
	}
	return json.Marshal(committedRecord{Scheme: formationScheme, Formation: m.Formation, Manifest: h, Member: n.repl.local})
}

// recordCommitted records committed.json for m before SERVING is reported.
// A repeated commit finds the identical record and goes on; any other
// record refuses.
func (n *Node) recordCommitted(ctx context.Context, m FormationManifest) error {
	raw, err := n.committedBytes(m)
	if err != nil {
		return err
	}
	err = n.formation.write(ctx, committedName, raw)
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	old, err := n.formation.read(ctx, committedName)
	if err != nil {
		return err
	}
	if !bytes.Equal(old, raw) {
		return fmt.Errorf("%w: another committed record exists", ErrNotFormable)
	}
	// The first commit may have failed after the link, before its directory
	// sync (055 review N3): sync again before SERVING is reported.
	return syncDirectory(n.formation.dir)
}

// notServing refuses while this lifetime's readiness gate reports SERVING
// for any closure (055 review B1). Earlier lifetimes report nothing: their
// gate died with them, and the lifetime accounting covers them.
func (n *Node) notServing() error {
	for _, s := range n.readiness.Statuses() {
		if s.Phase == recovery.Serving {
			return fmt.Errorf("%w: this lifetime reports SERVING for closure %v", ErrNotFormable, s.Closure)
		}
	}
	return nil
}

// neverCommitted re-checks, at the time it is used, this member's own
// evidence that it never committed the superseded formation ref: its
// abandoned directory still holds exactly the prepared and abandoned
// records (no committed.json). A recovery announce and commit call it, so a
// PREPARED vote of a superseding manifest is that member's authenticated
// attestation of it (055 review B1).
func (n *Node) neverCommitted(ctx context.Context, authority record.NormalAuthority, ref FormationRef) error {
	if _, _, err := n.abandonedSet(ctx, authority, ref.Formation); err != nil {
		return err
	}
	return n.checkRef(ctx, authority, ref)
}

// FormationAbandon is recovery step 1: it abandons the prepared formation
// ref on this member, which must hold exactly ref's prepared record, never
// have committed it and not report SERVING. confirm must be
// AbandonPrecondition verbatim, the operator's explicit confirmation, which
// abandoned.json records; anything else refuses and writes nothing. A
// repeat after it completed only re-checks the abandoned record; a repeat
// after a crash between the record and the move completes the move.
func (n *Node) FormationAbandon(ctx context.Context, ref FormationRef, confirm string) error {
	n.formationMu.Lock()
	defer n.formationMu.Unlock()
	authority, _, err := n.installedForFormation()
	if err == nil && confirm != AbandonPrecondition {
		err = fmt.Errorf("%w: the operator did not confirm the precondition %q", ErrNotFormable, AbandonPrecondition)
	}
	if err == nil {
		err = n.notServing()
	}
	if err != nil {
		return err
	}
	f := n.formation
	if _, err := os.Lstat(f.dir); errors.Is(err, os.ErrNotExist) {
		_, _, err := n.abandonedSet(ctx, authority, ref.Formation)
		if err == nil {
			err = n.checkRef(ctx, authority, ref)
		}
		return err
	}
	names, err := f.names(ctx, f.dir)
	if err != nil {
		return err
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{preparedName}) && !slices.Equal(names, []string{abandonedName, preparedName}) {
		return fmt.Errorf("%w: formation records %v are not exactly an uncommitted preparation", ErrNotFormable, names)
	}
	m, err := n.preparedManifest(ctx)
	if err == nil {
		err = n.abandonable(m, authority, ref)
	}
	if err != nil {
		return err
	}
	if len(names) == 1 {
		raw, err := json.Marshal(abandonedRecord{Scheme: formationScheme, Formation: ref.Formation, Manifest: ref.Manifest, By: n.repl.local, Precondition: AbandonPrecondition})
		if err == nil {
			err = f.write(ctx, abandonedName, raw)
		}
		if err != nil {
			return err
		}
	} else if err := n.checkAbandoned(ctx, f.dir, ref); err != nil {
		return err
	}
	return f.abandon(ref.Formation)
}

// FormationRecoveryAttest is recovery step 2: it proves this member
// recovered from exactly the abandoned formation ref and returns its
// attestation for the recovery manifest. It writes nothing.
func (n *Node) FormationRecoveryAttest(ctx context.Context, ref FormationRef) (FormationAttestation, error) {
	authority, hash, err := n.recoverable(ctx, ref)
	if err != nil {
		return FormationAttestation{}, err
	}
	return FormationAttestation{Cluster: authority.Cluster, Closure: authority.Closure, Authority: hash, Member: n.repl.local, Supersedes: &ref}, nil
}

// recoverable returns the installed authority when this node may attest or
// prepare a formation superseding ref (see the file comment).
func (n *Node) recoverable(ctx context.Context, ref FormationRef) (record.NormalAuthority, record.Hash, error) {
	authority, hash, err := n.installedForFormation()
	if err == nil {
		err = n.notServing()
	}
	if err != nil {
		return record.NormalAuthority{}, record.Hash{}, err
	}
	f := n.formation
	names, err := f.names(ctx, filepath.Join(f.control, formationRoot))
	if err != nil {
		return record.NormalAuthority{}, record.Hash{}, err
	}
	current := n.lifetime.Identity().Incarnation
	accounted := map[fsapi.UUID]bool{current: true}
	found := false
	prefix := f.cluster.String() + abandonedInfix
	for _, name := range names {
		formation, perr := fsapi.ParseUUID(strings.TrimPrefix(name, prefix))
		if !strings.HasPrefix(name, prefix) || perr != nil || name != prefix+formation.String() {
			return record.NormalAuthority{}, record.Hash{}, fmt.Errorf("%w: formation state %q is not an abandoned formation", ErrNotFormable, name)
		}
		mine, by, err := n.abandonedSet(ctx, authority, formation)
		if err != nil {
			return record.NormalAuthority{}, record.Hash{}, err
		}
		accounted[mine.Incarnation], accounted[by.Incarnation] = true, true
		found = found || formation == ref.Formation
	}
	if !found {
		return record.NormalAuthority{}, record.Hash{}, fmt.Errorf("%w: formation %v was not abandoned here", ErrNotFormable, ref.Formation)
	}
	if err := n.checkRef(ctx, authority, ref); err != nil {
		return record.NormalAuthority{}, record.Hash{}, err
	}
	lifetimes, err := f.names(ctx, filepath.Join(f.control, "incarnations"))
	if err != nil {
		return record.NormalAuthority{}, record.Hash{}, fmt.Errorf("%w: lifetimes unreadable: %w", ErrNotFormable, err)
	}
	for _, name := range lifetimes {
		inc, err := fsapi.ParseUUID(strings.TrimSuffix(name, ".json"))
		if err != nil || name != inc.String()+".json" || !accounted[inc] {
			return record.NormalAuthority{}, record.Hash{}, fmt.Errorf("%w: lifetime %q is not accounted for by an abandoned formation", ErrNotFormable, name)
		}
	}
	return authority, hash, nil
}

// checkRef checks that the abandoned formation ref is exactly the prepared
// manifest with ref's hash and members exactly the installed Admitted set.
func (n *Node) checkRef(ctx context.Context, authority record.NormalAuthority, ref FormationRef) error {
	raw, err := n.formation.readIn(ctx, n.formation.abandonedDir(ref.Formation), preparedName)
	if err != nil {
		return err
	}
	m, err := decodePrepared(raw)
	if err == nil {
		err = n.abandonable(m, authority, ref)
	}
	if err != nil {
		return err
	}
	nodes := make([]record.UUID, 0, len(m.Members))
	for _, l := range m.Members {
		nodes = append(nodes, l.Node)
	}
	if !slices.Equal(nodes, authority.Admitted) {
		return fmt.Errorf("%w: the abandoned formation's members are not the installed admitted set", ErrNotFormable)
	}
	return nil
}

// abandonedSet checks the abandoned directory of formation: exactly a
// prepared and an abandoned record of that formation, under this cluster
// and closure, both naming this node. It returns this node's launch in the
// manifest and the launch that abandoned it.
func (n *Node) abandonedSet(ctx context.Context, authority record.NormalAuthority, formation record.UUID) (record.Launch, record.Launch, error) {
	f := n.formation
	dir := f.abandonedDir(formation)
	names, err := f.names(ctx, dir)
	if err != nil {
		return record.Launch{}, record.Launch{}, err
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{abandonedName, preparedName}) {
		return record.Launch{}, record.Launch{}, fmt.Errorf("%w: abandoned formation %v holds %v", ErrNotFormable, formation, names)
	}
	raw, err := f.readIn(ctx, dir, preparedName)
	if err != nil {
		return record.Launch{}, record.Launch{}, err
	}
	m, err := decodePrepared(raw)
	if err != nil {
		return record.Launch{}, record.Launch{}, err
	}
	h, err := m.Hash()
	if err != nil {
		return record.Launch{}, record.Launch{}, err
	}
	ref := FormationRef{Formation: formation, Manifest: h}
	if err := n.abandonable(m, authority, ref); err != nil {
		return record.Launch{}, record.Launch{}, err
	}
	rec, err := n.readAbandoned(ctx, dir, ref)
	if err != nil {
		return record.Launch{}, record.Launch{}, err
	}
	i := slices.IndexFunc(m.Members, func(l record.Launch) bool { return l.Node == n.repl.local.Node })
	return m.Members[i], rec.By, nil
}

// abandonable checks that the prepared manifest m is exactly ref, under the
// installed cluster and closure, and names this node (by any launch: the
// member may have restarted since).
func (n *Node) abandonable(m FormationManifest, authority record.NormalAuthority, ref FormationRef) error {
	h, err := m.Hash()
	if err != nil {
		return err
	}
	switch {
	case !ref.Formation.Valid() || m.Formation != ref.Formation || h != ref.Manifest:
		return fmt.Errorf("%w: the prepared formation is not %v", ErrNotFormable, ref.Formation)
	case m.Cluster != authority.Cluster || m.Closure != authority.Closure:
		return fmt.Errorf("%w: the prepared formation names another cluster or closure", ErrNotFormable)
	case !slices.ContainsFunc(m.Members, func(l record.Launch) bool { return l.Node == n.repl.local.Node }):
		return fmt.Errorf("%w: the prepared formation does not name this node", ErrNotFormable)
	}
	return nil
}

// checkAbandoned checks dir's abandoned record against ref.
func (n *Node) checkAbandoned(ctx context.Context, dir string, ref FormationRef) error {
	_, err := n.readAbandoned(ctx, dir, ref)
	return err
}

// readAbandoned reads dir's abandoned record, which must be of this scheme,
// name ref and have been written by a launch of this node.
func (n *Node) readAbandoned(ctx context.Context, dir string, ref FormationRef) (abandonedRecord, error) {
	raw, err := n.formation.readIn(ctx, dir, abandonedName)
	if err != nil {
		return abandonedRecord{}, err
	}
	var rec abandonedRecord
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return abandonedRecord{}, fmt.Errorf("%w: abandoned record: %w", ErrNotFormable, err)
	}
	if rec.Scheme != formationScheme || rec.Formation != ref.Formation || rec.Manifest != ref.Manifest || rec.By.Node != n.repl.local.Node || !rec.By.Incarnation.Valid() || rec.Precondition != AbandonPrecondition {
		return abandonedRecord{}, fmt.Errorf("%w: the abandoned record does not name %v from this node", ErrNotFormable, ref.Formation)
	}
	return rec, nil
}
