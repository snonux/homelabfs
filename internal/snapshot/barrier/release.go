package barrier

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
)

// The backup-release operation (ab5): the only writer of kind 26 and so the
// only way to drop a set's pins. The order is fixed: every check, then B holds
// every record, then B permits the exact payload, then A writes it, and only
// then the pins change, in one step. Before the ask to B a refusal has no
// effect. After it only B's answer decides: the set keeps its pins and the
// same request resumes the same payload, or the next Open completes it.

// Refusals of backup-release (ab5).
const (
	// RefuseNotTerminal: the set's barrier has not ended.
	RefuseNotTerminal = "not-terminal"
	// RefuseNotPinned: the set holds no pins that a release could change.
	RefuseNotPinned = "not-pinned"
	// RefuseMode: the set's state does not admit the mode.
	RefuseMode = "mode-refused"
	// RefuseSet: the sealed set, its inventory or the pinned signer does not
	// verify.
	RefuseSet = "set-refused"
	// RefuseApproval: the approval token is missing or is another request's.
	RefuseApproval = "approval-refused"
	// RefuseReferenced: a restore, catch-up or transfer pin names the set, or
	// this node cannot tell.
	RefuseReferenced = "set-referenced"
	// RefuseReleaseConflict: the set already has a release of this mode with
	// other content.
	RefuseReleaseConflict = "release-conflict"
	// RefusePartner: B did not confirm the earlier records. Nothing changed.
	RefusePartner = "partner-unavailable"
	// RefuseReleasePending: B was asked to permit a release of the set and its
	// outcome is open. It may still take effect; the pins hold until then.
	RefuseReleasePending = "release-pending"
)

// Step boundaries of backup-release and of its completion by Open; not in
// AllPoints, which are the barrier's.
const (
	PointReleasePermitted Point = "release-permitted" // B permitted, kind 26 not written
	PointReleaseWritten   Point = "release-written"   // kind 26 durable, pins unchanged
)

// errReleasePins marks a durable release whose pins could not be installed:
// the table still holds the earlier ones.
var errReleasePins = errors.New("barrier: the release is durable, but its pins are not installed")

var releaseModes = map[string]snapshot.Mode{admin.BackupReplace: snapshot.ModeReplace, admin.BackupDiscard: snapshot.ModeDiscard, admin.BackupRetire: snapshot.ModeRetire}

// releaseState is one release of a set. refs names every record with its
// payload: a sequencer that completes a permitted release may repeat one that
// it does not know.
type releaseState struct {
	name string // the mode as the documents spell it
	rec  snapshot.BackupRelease
	body []byte
	refs []record.NormalRef
}

// BackupRelease runs one release. A repeat of a release that took effect
// returns its result, whatever changed since.
func (m *Machine) BackupRelease(ctx context.Context, in admin.BackupReleaseInput) (admin.BackupReleaseResult, error) {
	req, err := admin.DecodeBackupReleaseRequest(in.Request)
	if err != nil {
		return admin.BackupReleaseResult{}, refuse(RefuseMalformed, "request: %v", err)
	}
	set, _ := fsapi.ParseUUID(req.Set) // the codec checked the spelling
	st, mode := m.sets[set], releaseModes[req.Mode]
	if st == nil || req.Closure != st.requested.Closure.String() {
		return admin.BackupReleaseResult{}, refuse(RefuseUnknownSet, "set %s of closure %s", req.Set, req.Closure)
	}
	if done := st.releases[mode]; done != nil {
		if !m.answers(st, done.rec, req) {
			return admin.BackupReleaseResult{}, refuse(RefuseReleaseConflict, "set %s has another %s", req.Set, req.Mode)
		}
		return m.releaseResult(set, done)
	}
	if err := m.admitRelease(st, req); err != nil {
		return admin.BackupReleaseResult{}, err
	}
	rec, err := m.newRelease(st, req, in)
	if err != nil {
		return admin.BackupReleaseResult{}, err
	}
	if rec, err = m.resume(st, req, rec); err != nil {
		return admin.BackupReleaseResult{}, err
	}
	if err := m.checkRelease(st, rec); err != nil {
		return admin.BackupReleaseResult{}, refuse(RefuseMode, "%v", err)
	}
	return m.commitRelease(ctx, set, st, rec)
}

// admitRelease applies the refusals that do not depend on the mode.
func (m *Machine) admitRelease(st *setState, req admin.BackupReleaseRequest) error {
	if err := m.current(); err != nil {
		return refuse(RefuseAuthorityChanged, "%v", err)
	}
	switch {
	case req.ExpectedAuthoritySHA256 != hex.EncodeToString(m.authHash[:]):
		return refuse(RefuseAuthorityChanged, "installed authority differs")
	case st.terminal == nil:
		return refuse(RefuseNotTerminal, "set %s", req.Set)
	case m.active != nil:
		return refuse(RefuseBusy, "the barrier of set %s is running", m.active.set)
	case len(snapshot.Pins(st.cut, st.release)) == 0:
		return refuse(RefuseNotPinned, "set %s", req.Set)
	}
	return nil
}

// newRelease checks what the mode requires and builds its record.
func (m *Machine) newRelease(st *setState, req admin.BackupReleaseRequest, in admin.BackupReleaseInput) (snapshot.BackupRelease, error) {
	r := snapshot.BackupRelease{Closure: st.requested.Closure, Set: st.requested.Set, Mode: releaseModes[req.Mode], Barrier: st.ends[0], Released: st.cut.Floors}
	if r.Mode == snapshot.ModeReplace {
		return m.newReplace(st, req, in, r)
	}
	if len(in.Manifest)+len(in.Seal)+len(in.Inventory) > 0 {
		return r, refuse(RefuseMalformed, "%s takes no manifest, seal or inventory", req.Mode)
	}
	if r.Mode == snapshot.ModeDiscard {
		if st.release != nil {
			return r, refuse(RefuseMode, "set %s is a replaced backup; only RETIRE releases it", req.Set)
		}
		if *req.Outcome != outcomeOf(st) {
			return r, refuse(RefuseMode, "set %s is %s, not %s", req.Set, outcomeOf(st), *req.Outcome)
		}
	} else {
		done := st.releases[snapshot.ModeReplace]
		if done == nil {
			return r, refuse(RefuseMode, "set %s has no REPLACE to retire", req.Set)
		}
		if !m.answers(st, r, req) {
			return r, refuse(RefuseSet, "the set digest is not that of the set's REPLACE")
		}
		if m.cfg.Referenced == nil {
			return r, refuse(RefuseReferenced, "this node does not survey restore, catch-up and transfer pins")
		}
		if err := m.cfg.Referenced(r.Set); err != nil {
			return r, refuse(RefuseReferenced, "%v", err)
		}
		r.Previous, r.Released = ptrTo(done.refs[0]), done.rec.Installed
	}
	if err := checkApproval(req, in); err != nil {
		return r, err
	}
	r.Approval = ptrTo(record.Hash(sha256.Sum256(in.Approval)))
	return r, nil
}

// newReplace verifies the sealed set against the set's own records.
func (m *Machine) newReplace(st *setState, req admin.BackupReleaseRequest, in admin.BackupReleaseInput, r snapshot.BackupRelease) (snapshot.BackupRelease, error) {
	switch {
	case len(in.Approval) > 0:
		return r, refuse(RefuseApproval, "REPLACE takes no approval")
	case st.release != nil || st.terminal.Phase != snapshot.PhaseReleased:
		return r, refuse(RefuseMode, "set %s is %s or already released", req.Set, outcomeOf(st))
	case len(m.cfg.Signer) == 0:
		return r, refuse(RefuseSet, "this node has no pinned signer")
	}
	// Each sequencer that ended the set wrote its own RELEASED record; the
	// manifest names one of them.
	m0, err := snapshot.DecodeRecoverySet(in.Manifest)
	if err != nil {
		return r, refuse(RefuseSet, "manifest: %v", err)
	}
	for _, ref := range st.ends {
		if s, err := snapshot.ManifestBarrier(ref); err == nil && s == m0.Barrier {
			r.Barrier = ref
		}
	}
	acks := make([]snapshot.HoldAck, 0, len(st.acks))
	for _, a := range st.acks {
		acks = append(acks, a.ack)
	}
	sealed, err := restore.CheckSealed(restore.Input{Closure: r.Closure, Manifest: in.Manifest, Seal: in.Seal, Signer: m.cfg.Signer, Inventory: in.Inventory,
		CutRef: *st.cutRef, ReleasedRef: r.Barrier, Cut: *st.cut, Released: *st.terminal, Acks: acks})
	if err != nil {
		return r, refuse(RefuseSet, "%v", err)
	}
	r.SetDigest, r.Inventory, r.Installed = &sealed.SetDigest, &sealed.Inventory, r.Released
	if !m.answers(st, r, req) {
		return r, refuse(RefuseSet, "the request names another manifest or inventory record")
	}
	return r, nil
}

// checkApproval binds the token to the exact request.
func checkApproval(req admin.BackupReleaseRequest, in admin.BackupReleaseInput) error {
	a, err := admin.DecodeBackupReleaseApproval(in.Approval)
	if err != nil {
		return refuse(RefuseApproval, "%v", err)
	}
	d := sha256.Sum256(in.Request)
	if a.Mode != req.Mode || a.Closure != req.Closure || a.Set != req.Set || a.RequestSHA256 != hex.EncodeToString(d[:]) {
		return refuse(RefuseApproval, "the approval is another request's")
	}
	return nil
}

// answers reports whether r, a release of st in the requested mode, is what
// req asks for. A record holds no request digest, so its content decides.
func (m *Machine) answers(st *setState, r snapshot.BackupRelease, req admin.BackupReleaseRequest) bool {
	switch r.Mode {
	case snapshot.ModeDiscard:
		return *req.Outcome == outcomeOf(st)
	case snapshot.ModeRetire:
		done := st.releases[snapshot.ModeReplace]
		return done != nil && hex.EncodeToString(done.rec.SetDigest[:]) == *req.SetSHA256
	}
	return hex.EncodeToString(r.SetDigest[:]) == *req.SetSHA256 && strconv.FormatUint(r.Inventory.Sequence, 10) == req.Inventory.Sequence &&
		hex.EncodeToString(r.Inventory.Digest[:]) == req.Inventory.SHA256
}

func outcomeOf(st *setState) string {
	if st.terminal.Phase == snapshot.PhaseReleased {
		return "CAPTURED"
	}
	return "INCOMPLETE"
}

// resume returns the payload to ask for: r, or the one already asked for when
// req asks for the same. B may hold that one, so no other can follow it.
func (m *Machine) resume(st *setState, req admin.BackupReleaseRequest, r snapshot.BackupRelease) (snapshot.BackupRelease, error) {
	open, err := m.openReleases(st)
	if err != nil {
		return r, err
	}
	if len(open) == 0 {
		return r, nil
	}
	if len(open) > 1 || open[0].Mode != r.Mode || !m.answers(st, open[0], req) {
		return r, refuse(RefuseReleasePending, "another release of set %s waits for B", req.Set)
	}
	return open[0], nil
}

// openReleases are the payloads B permitted, or was asked to permit, that no
// record settled. A record of the same mode settles a permit, and so does
// every record for a permit of REPLACE or DISCARD, which come first.
func (m *Machine) openReleases(st *setState) ([]snapshot.BackupRelease, error) {
	bodies := m.log.PermittedReleases(st.requested.Set)
	if st.asked != nil && !slices.ContainsFunc(bodies, func(b []byte) bool { return bytes.Equal(b, st.asked) }) {
		bodies = append(bodies, st.asked)
	}
	var out []snapshot.BackupRelease
	for _, body := range bodies {
		r, err := snapshot.DecodeRelease(body)
		if err != nil {
			return nil, fmt.Errorf("barrier: a permitted release of set %s: %w", st.requested.Set, err)
		}
		if st.releases[r.Mode] == nil && (st.release == nil || r.Mode == snapshot.ModeRetire) {
			out = append(out, r)
		}
	}
	return out, nil
}

// commitRelease has B permit r, writes it and changes the pins.
func (m *Machine) commitRelease(ctx context.Context, set record.UUID, st *setState, r snapshot.BackupRelease) (admin.BackupReleaseResult, error) {
	body, err := snapshot.EncodeRelease(r)
	if err != nil {
		return admin.BackupReleaseResult{}, err
	}
	if err := m.log.Settle(ctx); err != nil {
		if st.asked != nil {
			return admin.BackupReleaseResult{}, refuse(RefuseReleasePending, "set %s: %v", set, err)
		}
		return admin.BackupReleaseResult{}, refuse(RefusePartner, "%v", err)
	}
	st.asked = body
	if err := m.log.PermitRelease(ctx, body); err != nil {
		return admin.BackupReleaseResult{}, refuse(RefuseReleasePending, "set %s: B has not confirmed; repeat the same request: %v", set, err)
	}
	if m.crash(PointReleasePermitted) {
		return admin.BackupReleaseResult{}, ErrCrash
	}
	if err := m.writeRelease(ctx, set, body); err != nil && !errors.Is(err, errReleasePins) {
		if errors.Is(err, ErrCrash) {
			return admin.BackupReleaseResult{}, err
		}
		return admin.BackupReleaseResult{}, refuse(RefuseReleasePending, "set %s: B permitted the release, but A could not write it: %v", set, err)
	} else if err != nil {
		out, _ := m.releaseResult(set, st.releases[r.Mode])
		return out, err
	}
	_ = m.log.Settle(ctx) // B drops the pins with its copy; its permit already decides a recovery
	return m.releaseResult(set, st.releases[r.Mode])
}

// writeRelease appends the permitted payload body, applies it and installs the
// pins that follow from it.
func (m *Machine) writeRelease(ctx context.Context, set record.UUID, body []byte) error {
	r, err := snapshot.DecodeRelease(body)
	if err != nil {
		return err
	}
	ref, err := m.log.Append(ctx, m.cfg.Creator, snapshot.ReleaseKind, body)
	if err != nil {
		return err
	}
	if err := m.applyRelease(ref, r); err != nil {
		return err
	}
	if m.crash(PointReleaseWritten) {
		return ErrCrash
	}
	if err := m.installPins(set); err != nil {
		return fmt.Errorf("%w: %w", errReleasePins, err)
	}
	return nil
}

// complete writes the one release that B permitted and no record settled: the
// sequencer that asked may have reported it. With several, which only a B that
// was away for a whole install can cause, the set keeps its pins.
func (m *Machine) complete(ctx context.Context, set record.UUID, st *setState) error {
	open, err := m.openReleases(st)
	if err != nil || len(open) != 1 {
		return err
	}
	if err := m.checkRelease(st, open[0]); err != nil {
		return fmt.Errorf("barrier: the release B permitted for set %s: %w", set, err)
	}
	body, err := snapshot.EncodeRelease(open[0])
	if err != nil {
		return err
	}
	return m.writeRelease(ctx, set, body)
}

func (m *Machine) releaseResult(set record.UUID, done *releaseState) (admin.BackupReleaseResult, error) {
	status, err := m.Status(set)
	if err != nil {
		return admin.BackupReleaseResult{}, err
	}
	d := sha256.Sum256(done.body)
	out := admin.BackupReleaseResult{Set: set.String(), Mode: done.name, RecordSHA256: hex.EncodeToString(d[:]), Status: status}
	if done.rec.Approval != nil {
		out.ApprovalSHA256 = ptrTo(hex.EncodeToString(done.rec.Approval[:]))
	}
	return out, nil
}

// checkRelease holds every kind 26 record, read or about to be written, to its
// set: the terminal record it names, the order of the modes, and the floors.
func (m *Machine) checkRelease(st *setState, r snapshot.BackupRelease) error {
	if st == nil || r.Closure != m.cfg.Authority.Closure || !slices.Contains(st.ends, r.Barrier) || st.cut == nil {
		return errors.New("kind 26 without a CUT and a terminal kind 24 of its set")
	}
	done := st.releases[snapshot.ModeReplace]
	switch {
	case st.release != nil && st.release.Mode != snapshot.ModeReplace:
		return errors.New("kind 26 after DISCARD or RETIRE")
	case r.Mode == snapshot.ModeRetire:
		if done == nil || !slices.Contains(done.refs, *r.Previous) || !slices.Equal(r.Released, done.rec.Installed) {
			return errors.New("RETIRE without the set's REPLACE, or of other floors")
		}
	case done != nil:
		return errors.New("REPLACE or DISCARD after REPLACE")
	case r.Mode == snapshot.ModeReplace && st.terminal.Phase != snapshot.PhaseReleased:
		return errors.New("REPLACE of a set that did not end RELEASED")
	case !slices.Equal(r.Released, st.cut.Floors):
		return errors.New("kind 26 releases other floors than the CUT's")
	}
	return nil
}

// applyRelease adds a kind 26 record. A second record with the same payload
// must come from another sequencer, which completed what B permitted.
func (m *Machine) applyRelease(ref record.NormalRef, r snapshot.BackupRelease) error {
	st := m.sets[r.Set]
	body, err := snapshot.EncodeRelease(r)
	if err != nil {
		return err
	}
	if st != nil && st.releases[r.Mode] != nil {
		done := st.releases[r.Mode]
		if !bytes.Equal(done.body, body) || slices.ContainsFunc(done.refs, func(old record.NormalRef) bool { return old.Creator == ref.Creator }) {
			return errors.New("second kind 26 of one mode for a set")
		}
		done.refs = append(done.refs, ref)
		return nil
	}
	if err := m.checkRelease(st, r); err != nil {
		return err
	}
	if st.releases == nil {
		st.releases = map[snapshot.Mode]*releaseState{}
	}
	done := &releaseState{rec: r, body: body, refs: []record.NormalRef{ref}}
	for name, mode := range releaseModes {
		if mode == r.Mode {
			done.name = name
		}
	}
	st.releases[r.Mode], st.release, st.asked = done, &r, nil
	return nil
}
