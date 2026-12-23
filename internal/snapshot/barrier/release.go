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
// only way to drop a set's pins
// (docs/spec/Backup-policy/04-how-a-set-ends.md, "How a release takes effect").
// The order is fixed: every check, then B holds every record, then B and A hold
// the decision for the exact payload, then A writes it, then B holds it too, and
// only then the pins change, in one step. Before the ask to B a refusal has no
// effect. After it the set keeps its pins until the end of that order: the same
// request resumes the same payload, or the next Open completes it.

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
	// RefuseReleasePending: B was asked to decide a release of the set, and A
	// and B do not both hold its record yet. It may still take effect; the pins
	// hold until then.
	RefuseReleasePending = "release-pending"
)

// Step boundaries of backup-release and of its completion by Open; not in
// AllPoints, which are the barrier's.
const (
	PointReleaseDecided Point = "release-decided" // A and B hold the decision, kind 26 not written
	PointReleaseWritten Point = "release-written" // kind 26 durable on A only
	PointReleaseSettled Point = "release-settled" // kind 26 durable on B too, pins unchanged
)

// errReleasePins marks a durable release whose pins could not be installed:
// the table still holds the earlier ones.
var errReleasePins = errors.New("barrier: the release is durable, but its pins are not installed")

var releaseModes = map[string]snapshot.Mode{admin.BackupReplace: snapshot.ModeReplace, admin.BackupDiscard: snapshot.ModeDiscard, admin.BackupRetire: snapshot.ModeRetire}

// releaseState is one recorded release of a set. refs names every record with
// its payload: a sequencer that completes a decided release may repeat one that
// it does not know. held says that B holds a record too; the pins follow it and
// nothing reports the release before.
type releaseState struct {
	name string // the mode as the documents spell it
	rec  snapshot.BackupRelease
	body []byte
	refs []record.NormalRef
	held bool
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
		if !done.held {
			if err := m.finishRelease(ctx, set, st, done); err != nil {
				return m.unfinished(set, st, mode, err)
			}
		}
		return m.releaseResult(set, done)
	}
	for _, done := range st.releases {
		if !done.held {
			return admin.BackupReleaseResult{}, refuse(RefuseReleasePending, "the %s of set %s is not on B yet; repeat its request", done.name, req.Set)
		}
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
		if err := m.referenced(r); err != nil {
			return r, refuse(RefuseReferenced, "%v", err)
		}
	} else {
		done := st.releases[snapshot.ModeReplace]
		if done == nil {
			return r, refuse(RefuseMode, "set %s has no REPLACE to retire", req.Set)
		}
		if !m.answers(st, r, req) {
			return r, refuse(RefuseSet, "the set digest is not that of the set's REPLACE")
		}
		if err := m.referenced(r); err != nil {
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

// resume returns the payload to decide: r, or the one that already has its
// place when req asks for the same. That is what this install asked B for, whatever B
// answered, or a decided RETIRE that Open left open. B may hold it, so no other
// can follow it.
func (m *Machine) resume(st *setState, req admin.BackupReleaseRequest, r snapshot.BackupRelease) (snapshot.BackupRelease, error) {
	if st.asked == nil {
		st.asked = m.log.DecidedRelease(st.requested.Set, r.Mode == snapshot.ModeRetire)
	}
	if st.asked == nil {
		return r, nil
	}
	open, err := snapshot.DecodeRelease(st.asked)
	if err != nil {
		return r, fmt.Errorf("barrier: the decided release of set %s: %w", req.Set, err)
	}
	if open.Mode != r.Mode || !m.answers(st, open, req) {
		return r, refuse(RefuseReleasePending, "another release of set %s is not finished", req.Set)
	}
	return open, nil
}

// commitRelease has B hold what the set has so far and then runs r.
func (m *Machine) commitRelease(ctx context.Context, set record.UUID, st *setState, r snapshot.BackupRelease) (admin.BackupReleaseResult, error) {
	err := m.log.Settle(ctx)
	switch {
	case err != nil && st.asked != nil:
		return m.unfinished(set, st, r.Mode, partner(err))
	case ownStream(err):
		return admin.BackupReleaseResult{}, err
	case err != nil:
		return admin.BackupReleaseResult{}, refuse(RefusePartner, "%v", err)
	}
	if err := m.decideRelease(ctx, set, st, r); err != nil {
		return m.unfinished(set, st, r.Mode, err)
	}
	return m.releaseResult(set, st.releases[r.Mode])
}

// unfinished is the answer to a release that stopped after the ask to B, or
// before it when an earlier ask is still open.
func (m *Machine) unfinished(set record.UUID, st *setState, mode snapshot.Mode, err error) (admin.BackupReleaseResult, error) {
	if errors.Is(err, errReleasePins) {
		out, _ := m.releaseResult(set, st.releases[mode])
		return out, err
	}
	if errors.Is(err, ErrCrash) {
		return admin.BackupReleaseResult{}, err
	}
	return admin.BackupReleaseResult{}, refuse(RefuseReleasePending, "set %s keeps its pins until the release is on A and B; repeat the same request, or the next install completes it: %v", set, err)
}

// decideRelease has B and A decide r, writes it and finishes it.
func (m *Machine) decideRelease(ctx context.Context, set record.UUID, st *setState, r snapshot.BackupRelease) error {
	body, err := snapshot.EncodeRelease(r)
	if err != nil {
		return err
	}
	st.asked = body
	if err := m.log.DecideRelease(ctx, body); err != nil {
		return partner(err)
	}
	if m.crash(PointReleaseDecided) {
		return ErrCrash
	}
	ref, err := m.log.Append(ctx, m.cfg.Creator, snapshot.ReleaseKind, body)
	if err != nil {
		return err
	}
	if err := m.applyRelease(ref, r, false); err != nil {
		return err
	}
	if m.crash(PointReleaseWritten) {
		return ErrCrash
	}
	return m.finishRelease(ctx, set, st, st.releases[r.Mode])
}

// finishRelease has B hold the record of done and then changes the pins. Only a
// record that both hold may be reported: every later pair finds it.
func (m *Machine) finishRelease(ctx context.Context, set record.UUID, st *setState, done *releaseState) error {
	if err := m.log.Settle(ctx); err != nil {
		return partner(err)
	}
	if m.crash(PointReleaseSettled) {
		return ErrCrash
	}
	done.held, st.release = true, &done.rec
	if err := m.installPins(set); err != nil {
		return fmt.Errorf("%w: %w", errReleasePins, err)
	}
	return nil
}

// complete finishes every release of a set that a sequencer decided and whose
// record this pair does not know. The record may be on the absent node, so no
// other release can take its place. As with an end, the payload is decided
// again in this epoch. A RETIRE or DISCARD waits while something uses the set: a
// restore can have started where the decision was not known. It then stays
// open, with its pins, for a repeat of its request or the next Open.
func (m *Machine) complete(ctx context.Context, st *setState) error {
	set := st.requested.Set
	for _, retire := range []bool{false, true} {
		body := m.log.DecidedRelease(set, retire)
		if body == nil || recorded(st, retire) {
			continue
		}
		r, err := snapshot.DecodeRelease(body)
		if err == nil {
			err = m.checkRelease(st, r)
		}
		if err != nil {
			return fmt.Errorf("barrier: the decided release of set %s: %w", set, err)
		}
		if m.referenced(r) != nil {
			st.asked = body
			continue
		}
		if err := m.decideRelease(ctx, set, st, r); err != nil {
			return err
		}
	}
	return nil
}

// recorded reports whether one of the two places of st has a record.
func recorded(st *setState, retire bool) bool {
	if retire {
		return st.releases[snapshot.ModeRetire] != nil
	}
	return st.releases[snapshot.ModeReplace] != nil || st.releases[snapshot.ModeDiscard] != nil
}

// referenced returns why r may not take effect now. A REPLACE keeps pins at the
// same floors, so it takes nothing from a user of the set. Without a survey
// nothing on this node uses a set (Config.Referenced), and a DISCARD goes by its
// approval.
func (m *Machine) referenced(r snapshot.BackupRelease) error {
	switch {
	case r.Mode == snapshot.ModeReplace:
		return nil
	case m.cfg.Referenced != nil:
		return m.cfg.Referenced(r.Set)
	case r.Mode == snapshot.ModeDiscard:
		return nil
	}
	return errors.New("this node does not survey restore, catch-up and transfer pins")
}

// releasePending reports whether a release of st was asked for, or is known to
// be decided, and is not finished.
func (st *setState) releasePending() bool {
	for _, done := range st.releases {
		if !done.held {
			return true
		}
	}
	return st.asked != nil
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
	case st.releases[snapshot.ModeDiscard] != nil || st.releases[snapshot.ModeRetire] != nil:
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

// applyRelease adds a kind 26 record; held says that B holds it too. A second
// record with the same payload must come from another sequencer, which completed
// a decided release. One sequencer never needs two: after a failed write its
// book finds out whether the first one is there.
func (m *Machine) applyRelease(ref record.NormalRef, r snapshot.BackupRelease, held bool) error {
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
	done := &releaseState{rec: r, body: body, refs: []record.NormalRef{ref}, held: held}
	for name, mode := range releaseModes {
		if mode == r.Mode {
			done.name = name
		}
	}
	st.releases[r.Mode], st.asked = done, nil
	if held {
		st.release = &done.rec
	}
	return nil
}
