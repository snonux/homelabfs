package barrier

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// A test key from a fixed seed: it signs nothing outside these tests.
var signer = ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))

func public() ed25519.PublicKey { return signer.Public().(ed25519.PublicKey) }

func storage(set record.UUID, i int, e admin.SnapshotAllowlistEntry) snapshot.StorageEntry {
	tag := "hfs_canary_7_" + set.String()
	return snapshot.StorageEntry{Node: e.Node, Host: e.Host, Role: e.Role, Volume: e.Volume, Dataset: e.Dataset, DatasetGUID: e.DatasetGUID,
		Snapshot: e.Dataset + "@" + tag, SnapshotGUID: strconv.Itoa(500 + i), CreateTXG: "6", HoldTag: tag, Children: []snapshot.StorageChild{},
		EncryptionRoot: e.EncryptionRoot, KeyID: e.KeyID, ReferencedBytes: "4096", WrittenBytes: "1024"}
}

// capture runs set to RELEASED with hold-acks that name real storage entries.
func (w *world) captured(set record.UUID) {
	w.t.Helper()
	w.start(set)
	if _, err := w.m.Advance(w.ctx); err != nil {
		w.t.Fatal(err)
	}
	for i, e := range allowlist().Entries {
		se := storage(set, i, e)
		d, err := snapshot.StorageEntryDigest(se)
		if err != nil {
			w.t.Fatal(err)
		}
		raw, err := admin.EncodeSnapshotHoldAck(admin.SnapshotHoldAckDoc{Schema: admin.SnapshotHoldAckSchema, Set: set.String(), Node: e.Node, Dataset: e.Dataset,
			DatasetGUID: e.DatasetGUID, Snapshot: se.Snapshot, SnapshotGUID: se.SnapshotGUID, CreateTXG: "6", HoldTag: se.HoldTag, Holder: holder,
			Children: []admin.SnapshotAckChild{}, EntrySHA256: hex.EncodeToString(d[:])})
		if err != nil {
			w.t.Fatal(err)
		}
		if _, err := w.m.HoldAck(w.ctx, raw); err != nil {
			w.t.Fatal(err)
		}
	}
	if st := w.m.sets[set]; st.terminal == nil || st.terminal.Phase != snapshot.PhaseReleased {
		w.t.Fatal("the set did not end RELEASED")
	}
}

// aborted ends set after its CUT.
func (w *world) aborted(set record.UUID) {
	w.t.Helper()
	w.start(set)
	_, e1 := w.m.Advance(w.ctx)
	_, e2 := w.m.Abort(w.ctx, set, snapshot.ReasonOperator)
	if err := errors.Join(e1, e2); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) manifest(set record.UUID) snapshot.RecoverySet {
	w.t.Helper()
	st := w.m.sets[set]
	cuts, e1 := snapshot.ManifestCuts(st.cut.Cuts)
	ref, e2 := snapshot.ManifestBarrier(st.ends[0])
	if err := errors.Join(e1, e2); err != nil {
		w.t.Fatal(err)
	}
	m := snapshot.RecoverySet{Schema: snapshot.RecoverySetSchema, Set: set.String(), Barrier: ref, CheckpointSHA256: hex.EncodeToString(st.cut.Checkpoint[:]), Cuts: cuts,
		AllowlistSHA256: hex.EncodeToString(st.cut.Allowlist[:]), PlanSHA256: plan, Sections: map[string]json.RawMessage{},
		Coordination: snapshot.Coordination{Revision: "42", Format: "memory-coord/1", SHA256: hex.EncodeToString(bytes.Repeat([]byte{0xcc}, 32)), Length: "7"}}
	for _, s := range snapshot.ManifestSections {
		m.Sections[s] = json.RawMessage(`{}`)
	}
	for i, e := range allowlist().Entries {
		m.Storage = append(m.Storage, storage(set, i, e))
	}
	return m
}

func components(t *testing.T, m snapshot.RecoverySet) []string {
	t.Helper()
	out := []string{m.Coordination.SHA256}
	for _, e := range m.Storage {
		d, err := snapshot.StorageEntryDigest(e)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, hex.EncodeToString(d[:]))
	}
	return out
}

func inventory(t *testing.T, set record.UUID, comps []string, state string) (chain [][]byte, last string) {
	t.Helper()
	var prev *string
	for i, c := range comps {
		r, err := snapshot.EncodeInventoryRecord(snapshot.InventoryRecord{Schema: snapshot.InventorySchema, Sequence: strconv.Itoa(i + 1), PreviousSHA256: prev, Set: set.String(),
			Component: c, State: state, Destination: "offhost", StreamSHA256: c, Length: "1", Time: "2026-12-13T00:00:00Z"})
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(r)
		prev, chain = ptrTo(hex.EncodeToString(h[:])), append(chain, r)
	}
	return chain, *prev
}

func encodeRelease(t *testing.T, r admin.BackupReleaseRequest) []byte {
	t.Helper()
	b, err := admin.EncodeBackupReleaseRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func releaseRequest(t *testing.T, set record.UUID, mode string) admin.BackupReleaseRequest {
	return admin.BackupReleaseRequest{Schema: admin.BackupReleaseRequestSchema, Closure: id(0xc2).String(), Set: set.String(), Mode: mode, ExpectedAuthoritySHA256: authorityHex(t)}
}

// replaceInput seals m and builds the REPLACE of set. change edits the request
// last.
func replaceInput(t *testing.T, set record.UUID, m snapshot.RecoverySet, change func(*admin.BackupReleaseRequest)) admin.BackupReleaseInput {
	t.Helper()
	b, err := snapshot.EncodeRecoverySet(m)
	if err != nil {
		t.Fatal(err)
	}
	d := sha256.Sum256(b)
	seal, err := snapshot.EncodeSeal(snapshot.Seal{Schema: snapshot.SealSchema, SetSHA256: hex.EncodeToString(d[:]), Signer: snapshot.SignerFingerprint(public()),
		Algorithm: "ed25519", Signature: hex.EncodeToString(ed25519.Sign(signer, d[:]))})
	if err != nil {
		t.Fatal(err)
	}
	chain, last := inventory(t, set, components(t, m), "RECEIVED_VERIFIED")
	r := releaseRequest(t, set, admin.BackupReplace)
	r.SetSHA256, r.Inventory = ptrTo(hex.EncodeToString(d[:])), &admin.BackupInventory{Sequence: strconv.Itoa(len(chain)), SHA256: last}
	if change != nil {
		change(&r)
	}
	return admin.BackupReleaseInput{Request: encodeRelease(t, r), Manifest: b, Seal: seal, Inventory: chain}
}

// approved adds the token an approver's confirmation gives, with nonce n.
func approved(t *testing.T, r admin.BackupReleaseRequest, n byte) admin.BackupReleaseInput {
	t.Helper()
	in := admin.BackupReleaseInput{Request: encodeRelease(t, r)}
	d := sha256.Sum256(in.Request)
	var err error
	if in.Approval, err = admin.EncodeBackupReleaseApproval(admin.BackupReleaseApproval{Schema: admin.BackupReleaseApprovalSchema, Action: admin.OpBackupRelease, Mode: r.Mode,
		Closure: r.Closure, Set: r.Set, RequestSHA256: hex.EncodeToString(d[:]), Approver: admin.LossApprover{UID: 7}, Nonce: hex.EncodeToString(bytes.Repeat([]byte{n}, 32))}); err != nil {
		t.Fatal(err)
	}
	return in
}

func discardInput(t *testing.T, set record.UUID, outcome string) admin.BackupReleaseInput {
	r := releaseRequest(t, set, admin.BackupDiscard)
	r.Outcome = &outcome
	return approved(t, r, 1)
}

func retireInput(t *testing.T, set record.UUID, digest string) admin.BackupReleaseInput {
	r := releaseRequest(t, set, admin.BackupRetire)
	r.SetSHA256 = &digest
	return approved(t, r, 1)
}

// releasable gives the machine a pinned signer and a survey that finds no pin.
func (w *world) releasable() {
	w.m.cfg.Signer, w.m.cfg.Referenced = public(), func(record.UUID) error { return nil }
}

func categories(ps []retention.Pin) (snap, backup int) {
	for _, p := range ps {
		switch p.Category {
		case retention.CategorySnapshot:
			snap++
		case retention.CategoryBackup:
			backup++
		}
	}
	return snap, backup
}

func (w *world) wantPins(snap, backup int) {
	w.t.Helper()
	if s, b := categories(w.pins.Pins()); s != snap || b != backup {
		w.t.Fatalf("%d SNAPSHOT and %d BACKUP pins, want %d and %d", s, b, snap, backup)
	}
}

func setDigest(in admin.BackupReleaseInput) string {
	d := sha256.Sum256(in.Manifest)
	return hex.EncodeToString(d[:])
}

func releases(entries []Entry) (n int) {
	for _, e := range entries {
		if e.Kind == snapshot.ReleaseKind {
			n++
		}
	}
	return n
}

// REPLACE turns SNAPSHOT into BACKUP pins at the CUT floors, RETIRE drops
// them. A repeat returns the same result, before and after a restart, and
// writes nothing.
func TestReplaceThenRetire(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.captured(set)
	w.releasable()
	w.wantPins(2, 0)
	replace := replaceInput(t, set, w.manifest(set), nil)
	first, err := w.m.BackupRelease(w.ctx, replace)
	if err != nil || first.Mode != admin.BackupReplace || !first.Status.Pinned || first.ApprovalSHA256 != nil {
		t.Fatalf("REPLACE: %+v %v", first, err)
	}
	w.wantPins(0, 2)
	for _, p := range w.pins.Pins() {
		if !slices.Contains(captureResult().Floors, snapshot.Floor{Stream: p.Stream, Floor: p.From}) {
			t.Fatalf("a BACKUP pin at another floor: %+v", p)
		}
	}
	retire := retireInput(t, set, setDigest(replace))
	last, err := w.m.BackupRelease(w.ctx, retire)
	d := sha256.Sum256(retire.Approval)
	if err != nil || last.Status.Pinned || last.ApprovalSHA256 == nil || *last.ApprovalSHA256 != hex.EncodeToString(d[:]) {
		t.Fatalf("RETIRE: %+v %v", last, err)
	}
	w.wantPins(0, 0)
	for range 2 {
		n := len(w.log().Entries())
		again, err := w.m.BackupRelease(w.ctx, replace)
		if err != nil || again.RecordSHA256 != first.RecordSHA256 || again.Status.Pinned {
			t.Fatalf("repeated REPLACE: %+v %v", again, err)
		}
		r, _ := admin.DecodeBackupReleaseRequest(retire.Request)
		again, err = w.m.BackupRelease(w.ctx, approved(t, r, 2)) // another nonce
		if err != nil || again.RecordSHA256 != last.RecordSHA256 || *again.ApprovalSHA256 != *last.ApprovalSHA256 {
			t.Fatalf("repeated RETIRE: %+v %v", again, err)
		}
		if len(w.log().Entries()) != n {
			t.Fatal("a repeat wrote a record")
		}
		w.restart()
		w.wantPins(0, 0)
	}
}

// DISCARD drops the pins of an INCOMPLETE set and of a CAPTURED one, but only
// when the request says which it is.
func TestDiscard(t *testing.T) {
	for outcome, end := range map[string]func(*world, record.UUID){"INCOMPLETE": (*world).aborted, "CAPTURED": (*world).captured} {
		w := newWorld(t, 1)
		set := id(0x51)
		end(w, set)
		other := map[string]string{"INCOMPLETE": "CAPTURED", "CAPTURED": "INCOMPLETE"}[outcome]
		if _, err := w.m.BackupRelease(w.ctx, discardInput(t, set, other)); refusal(err) != RefuseMode {
			t.Fatalf("%s discarded as %s: %v", outcome, other, err)
		}
		w.wantPins(2, 0)
		if out, err := w.m.BackupRelease(w.ctx, discardInput(t, set, outcome)); err != nil || out.Status.Pinned {
			t.Fatalf("%s: %+v %v", outcome, out, err)
		}
		w.wantPins(0, 0)
		if _, err := w.m.BackupRelease(w.ctx, discardInput(t, set, other)); refusal(err) != RefuseReleaseConflict {
			t.Fatalf("a repeat with another outcome: %v", err)
		}
	}
}

// Every REPLACE check of the spec: one broken fact refuses the release, and
// a refusal writes nothing, asks B nothing and moves no pin.
func TestReplaceRefusals(t *testing.T) {
	set, other := id(0x51), id(0x52)
	for name, c := range map[string]struct {
		reason string
		build  func(w *world) admin.BackupReleaseInput
	}{
		"another manifest": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			return replaceInput(t, set, w.manifest(set), func(r *admin.BackupReleaseRequest) { r.SetSHA256 = ptrTo(hex.EncodeToString(make([]byte, 32))) })
		}},
		"another inventory record": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			return replaceInput(t, set, w.manifest(set), func(r *admin.BackupReleaseRequest) { r.Inventory.Sequence = "3" })
		}},
		"seal of another manifest": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			in, m := replaceInput(t, set, w.manifest(set), nil), w.manifest(set)
			m.Coordination.Revision = "43"
			in.Seal = replaceInput(t, set, m, nil).Seal
			return in
		}},
		"another signer": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			w.m.cfg.Signer = make(ed25519.PublicKey, ed25519.PublicKeySize)
			return replaceInput(t, set, w.manifest(set), nil)
		}},
		"no signer": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			w.m.cfg.Signer = nil
			return replaceInput(t, set, w.manifest(set), nil)
		}},
		"another checkpoint": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m := w.manifest(set)
			m.CheckpointSHA256 = hex.EncodeToString(bytes.Repeat([]byte{9}, 32))
			return replaceInput(t, set, m, nil)
		}},
		"other cuts": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m, c := w.manifest(set), captureResult().Cuts
			c[0].Selected.Slot.Serial++
			m.Cuts, _ = snapshot.ManifestCuts(c)
			return replaceInput(t, set, m, nil)
		}},
		"another barrier": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m := w.manifest(set)
			m.Barrier, _ = snapshot.ManifestBarrier(*w.m.sets[set].cutRef)
			return replaceInput(t, set, m, nil)
		}},
		"a component is missing": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m := w.manifest(set)
			m.Storage = m.Storage[1:]
			return replaceInput(t, set, m, nil)
		}},
		"a component nobody held": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m := w.manifest(set)
			extra := m.Storage[0]
			extra.Dataset += "x"
			extra.Snapshot = extra.Dataset + "@" + extra.HoldTag
			m.Storage = append(m.Storage, extra)
			return replaceInput(t, set, m, nil)
		}},
		"a changed component": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m := w.manifest(set)
			m.Storage[4].WrittenBytes = "1"
			return replaceInput(t, set, m, nil)
		}},
		"a component only captured": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m := w.manifest(set)
			chain, last := inventory(t, set, components(t, m), "TRANSFERRING")
			in := replaceInput(t, set, m, func(r *admin.BackupReleaseRequest) { r.Inventory.SHA256 = last })
			in.Inventory = chain
			return in
		}},
		"a component without a transfer": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m := w.manifest(set)
			chain, last := inventory(t, set, components(t, m)[1:], "RECEIVED_VERIFIED")
			in := replaceInput(t, set, m, func(r *admin.BackupReleaseRequest) {
				r.Inventory.Sequence, r.Inventory.SHA256 = strconv.Itoa(len(chain)), last
			})
			in.Inventory = chain
			return in
		}},
		"inventory of another set": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			m := w.manifest(set)
			chain, last := inventory(t, other, components(t, m), "RECEIVED_VERIFIED")
			in := replaceInput(t, set, m, func(r *admin.BackupReleaseRequest) { r.Inventory.SHA256 = last })
			in.Inventory = chain
			return in
		}},
		"a broken inventory chain": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			in := replaceInput(t, set, w.manifest(set), nil)
			in.Inventory = in.Inventory[1:]
			return in
		}},
		"no manifest": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			in := replaceInput(t, set, w.manifest(set), nil)
			in.Manifest = nil
			return in
		}},
		"with an approval": {RefuseApproval, func(w *world) admin.BackupReleaseInput {
			in := replaceInput(t, set, w.manifest(set), nil)
			in.Approval = []byte("{}")
			return in
		}},
		"an unknown set": {RefuseUnknownSet, func(w *world) admin.BackupReleaseInput {
			return replaceInput(t, set, w.manifest(set), func(r *admin.BackupReleaseRequest) { r.Set = other.String() })
		}},
		"another closure": {RefuseUnknownSet, func(w *world) admin.BackupReleaseInput {
			return replaceInput(t, set, w.manifest(set), func(r *admin.BackupReleaseRequest) { r.Closure = other.String() })
		}},
		"another authority": {RefuseAuthorityChanged, func(w *world) admin.BackupReleaseInput {
			return replaceInput(t, set, w.manifest(set), func(r *admin.BackupReleaseRequest) { r.ExpectedAuthoritySHA256 = plan })
		}},
		"an authority that no longer holds": {RefuseAuthorityChanged, func(w *world) admin.BackupReleaseInput {
			w.m.cfg.Current = func() error { return errors.New("promised away") }
			return replaceInput(t, set, w.manifest(set), nil)
		}},
		"a running barrier": {RefuseBusy, func(w *world) admin.BackupReleaseInput {
			w.start(other)
			return replaceInput(t, set, w.manifest(set), nil)
		}},
		"garbage": {RefuseMalformed, func(*world) admin.BackupReleaseInput { return admin.BackupReleaseInput{Request: []byte(`{}`)} }},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 1)
			w.captured(set)
			w.releasable()
			in := c.build(w)
			w.refused(in, c.reason)
		})
	}
}

// refused wants reason and no effect.
func (w *world) refused(in admin.BackupReleaseInput, reason string) {
	w.t.Helper()
	p, before, n := pair(w), w.pins.Pins(), len(w.m.log.Entries())
	if out, err := w.m.BackupRelease(w.ctx, in); refusal(err) != reason {
		w.t.Fatalf("want %s: %+v %v", reason, out, err)
	}
	if len(p.Entries()) != n || p.asks != 0 || !slices.Equal(before, w.pins.Pins()) {
		w.t.Fatalf("a refusal had an effect: %d records of %d, %d asks", len(p.Entries()), n, p.asks)
	}
}

// The other modes' refusals.
func TestDiscardAndRetireRefusals(t *testing.T) {
	set := id(0x51)
	discard := func(change func(*admin.BackupReleaseInput)) func(*world) admin.BackupReleaseInput {
		return func(*world) admin.BackupReleaseInput {
			in := discardInput(t, set, "CAPTURED")
			change(&in)
			return in
		}
	}
	replaced := func(w *world) string {
		in := replaceInput(t, set, w.manifest(set), nil)
		if _, err := w.m.BackupRelease(w.ctx, in); err != nil {
			t.Fatal(err)
		}
		return setDigest(in)
	}
	for name, c := range map[string]struct {
		reason string
		build  func(w *world) admin.BackupReleaseInput
	}{
		"DISCARD without an approval": {RefuseApproval, discard(func(in *admin.BackupReleaseInput) { in.Approval = nil })},
		"DISCARD with the approval of another request": {RefuseApproval, discard(func(in *admin.BackupReleaseInput) {
			in.Approval = discardInput(t, set, "INCOMPLETE").Approval
		})},
		"DISCARD with the approval of another set": {RefuseApproval, discard(func(in *admin.BackupReleaseInput) {
			in.Approval = discardInput(t, id(0x52), "CAPTURED").Approval
		})},
		"DISCARD with a manifest": {RefuseMalformed, discard(func(in *admin.BackupReleaseInput) { in.Manifest = []byte("{}") })},
		"DISCARD of a backup": {RefuseMode, func(w *world) admin.BackupReleaseInput {
			replaced(w)
			return discardInput(t, set, "CAPTURED")
		}},
		"RETIRE before REPLACE": {RefuseMode, func(*world) admin.BackupReleaseInput { return retireInput(t, set, plan) }},
		"RETIRE of another set digest": {RefuseSet, func(w *world) admin.BackupReleaseInput {
			replaced(w)
			return retireInput(t, set, plan)
		}},
		"RETIRE without a survey": {RefuseReferenced, func(w *world) admin.BackupReleaseInput {
			d := replaced(w)
			w.m.cfg.Referenced = nil
			return retireInput(t, set, d)
		}},
		"RETIRE of a set in use": {RefuseReferenced, func(w *world) admin.BackupReleaseInput {
			d := replaced(w)
			w.m.cfg.Referenced = func(record.UUID) error { return errors.New("a restore names it") }
			return retireInput(t, set, d)
		}},
		"RETIRE without an approval": {RefuseApproval, func(w *world) admin.BackupReleaseInput {
			in := retireInput(t, set, replaced(w))
			in.Approval = nil
			return in
		}},
		"another REPLACE": {RefuseReleaseConflict, func(w *world) admin.BackupReleaseInput {
			replaced(w)
			m := w.manifest(set)
			m.Coordination.Revision = "43"
			return replaceInput(t, set, m, nil)
		}},
		"REPLACE after DISCARD": {RefuseNotPinned, func(w *world) admin.BackupReleaseInput {
			if _, err := w.m.BackupRelease(w.ctx, discardInput(t, set, "CAPTURED")); err != nil {
				t.Fatal(err)
			}
			return replaceInput(t, set, w.manifest(set), nil)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, 1)
			w.captured(set)
			w.releasable()
			w.refused(c.build(w), c.reason)
		})
	}
	t.Run("REPLACE of an INCOMPLETE set", func(t *testing.T) {
		w := newWorld(t, 1)
		w.aborted(set)
		w.releasable()
		w.refused(replaceInput(t, set, w.manifest(set), nil), RefuseMode)
	})
	t.Run("a set without a CUT", func(t *testing.T) {
		w := newWorld(t, 1)
		w.start(set)
		if _, err := w.m.Abort(w.ctx, set, snapshot.ReasonOperator); err != nil {
			t.Fatal(err)
		}
		w.refused(discardInput(t, set, "INCOMPLETE"), RefuseNotPinned)
	})
	t.Run("a set that has not ended", func(t *testing.T) {
		w := newWorld(t, 1)
		w.start(set)
		w.refused(discardInput(t, set, "INCOMPLETE"), RefuseNotTerminal)
	})
}

// No pin moves before A and B hold the decision and the record. While B's answer
// is out the set keeps its pins, no other release can overtake the first one,
// and the same request with a new approval resumes the first payload.
func TestReleaseWaitsForB(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.captured(set)
	w.releasable()
	p := pair(w)
	discard, replace := discardInput(t, set, "CAPTURED"), replaceInput(t, set, w.manifest(set), nil)
	p.settle = errors.New("no session")
	if _, err := w.m.BackupRelease(w.ctx, discard); refusal(err) != RefusePartner || p.asks != 0 {
		t.Fatalf("without B: %v, %d asks", err, p.asks)
	}
	p.settle = nil
	if _, err := w.m.BackupRelease(w.ctx, replaceInput(t, set, w.manifest(set), func(r *admin.BackupReleaseRequest) { r.Inventory.Sequence = "3" })); refusal(err) != RefuseSet {
		t.Fatal(err)
	}
	p.decideRelease = errors.New("lost")
	for range 2 {
		if _, err := w.m.BackupRelease(w.ctx, discard); refusal(err) != RefuseReleasePending || releases(p.Entries()) != 0 {
			t.Fatalf("B did not answer: %v", err)
		}
		w.wantPins(2, 0)
	}
	asked := w.m.sets[set].asked
	p.decideRelease = nil
	if _, err := w.m.BackupRelease(w.ctx, replace); refusal(err) != RefuseReleasePending || releases(p.Entries()) != 0 {
		t.Fatalf("REPLACE overtook an open DISCARD: %v", err)
	}
	r, _ := admin.DecodeBackupReleaseRequest(discard.Request)
	out, err := w.m.BackupRelease(w.ctx, approved(t, r, 9))
	d := sha256.Sum256(discard.Approval)
	if err != nil || *out.ApprovalSHA256 != hex.EncodeToString(d[:]) || !bytes.Equal(p.releases[0], asked) {
		t.Fatalf("resumed: %+v %v", out, err)
	}
	w.wantPins(0, 0)
}

// A machine that dies at any step leaves a set whose pins the next one derives:
// it completes exactly what was decided, and dies there in the same ways. Until
// then, and without a decision, the pins stay as they were.
func TestReleaseCrashes(t *testing.T) {
	set := id(0x51)
	for _, mode := range []string{admin.BackupReplace, admin.BackupDiscard, admin.BackupRetire} {
		for _, c := range []struct {
			name    string
			at      Point
			decided bool
		}{
			{"decided", PointReleaseDecided, true},
			{"written", PointReleaseWritten, true},
			{"settled", PointReleaseSettled, true},
			{"answer lost at B", "", true},
			{"never decided", "", false},
		} {
			t.Run(mode+" "+c.name, func(t *testing.T) {
				w := newWorld(t, 1)
				w.captured(set)
				w.releasable()
				p := pair(w)
				replace := replaceInput(t, set, w.manifest(set), nil)
				in, before, after, records := replace, [2]int{2, 0}, [2]int{0, 2}, 1
				switch mode {
				case admin.BackupDiscard:
					in, after = discardInput(t, set, "CAPTURED"), [2]int{}
				case admin.BackupRetire:
					if _, err := w.m.BackupRelease(w.ctx, replace); err != nil {
						t.Fatal(err)
					}
					in, before, after, records = retireInput(t, set, setDigest(replace)), [2]int{0, 2}, [2]int{}, 2
				}
				if c.at == "" {
					p.decideRelease, p.keepAnyway = errors.New("lost"), c.decided
				}
				w.m.cfg.Crash = func(at Point) bool { return at == c.at }
				if _, err := w.m.BackupRelease(w.ctx, in); err == nil {
					t.Fatal("no crash")
				}
				w.wantPins(before[0], before[1])
				w.pins = &testPins{} // RAM is lost
				cfg := w.m.cfg
				cfg.Pins, p.decideRelease = w.pins, nil
				if written := releases(p.Entries()) == records; c.at != "" && !written { // the next one dies at the same step
					if _, err := Open(w.ctx, p, cfg); !errors.Is(err, ErrCrash) {
						t.Fatalf("no crash in Open: %v", err)
					}
					w.wantPins(before[0], before[1])
				}
				cfg.Crash = nil
				for range 2 { // the second Open finds the record
					m, err := Open(w.ctx, p, cfg)
					if err != nil {
						t.Fatal(err)
					}
					w.m = m
					want, n := after, records
					if !c.decided {
						want, n = before, records-1
					}
					w.wantPins(want[0], want[1])
					if got := releases(p.Entries()); got != n {
						t.Fatalf("%d kind 26 records, want %d", got, n)
					}
				}
				out, err := w.m.BackupRelease(w.ctx, in) // the client asks again
				if err != nil || out.Status.Pinned != (after[1] > 0) || releases(p.Entries()) != records {
					t.Fatalf("repeat: %+v %v", out, err)
				}
				w.wantPins(after[0], after[1])
			})
		}
	}
}

// B1 of review 1: what A alone holds is not reported. The answer is pending,
// status and pins stay, no other release of the set runs, and the repeat of the
// request or the next Open ends it with the one record.
func TestReleaseIsReportedOnceBHoldsIt(t *testing.T) {
	set := id(0x51)
	for _, reopen := range []bool{false, true} {
		w := newWorld(t, 1)
		w.captured(set)
		w.releasable()
		p := pair(w)
		in := discardInput(t, set, "CAPTURED")
		p.after = errors.New("no session")
		for range 2 {
			if _, err := w.m.BackupRelease(w.ctx, in); refusal(err) != RefuseReleasePending {
				t.Fatalf("reported although B lacks the record: %v", err)
			}
			w.wantPins(2, 0)
			if st, err := w.m.Status(set); err != nil || !st.Pinned || len(w.m.pinnedSets()) != 1 {
				t.Fatalf("status %+v %v", st, err)
			}
		}
		if _, err := w.m.BackupRelease(w.ctx, replaceInput(t, set, w.manifest(set), nil)); refusal(err) != RefuseReleasePending {
			t.Fatalf("a REPLACE over an unfinished DISCARD: %v", err)
		}
		p.after = nil
		if reopen {
			m, err := Open(w.ctx, p, w.m.cfg)
			if err != nil {
				t.Fatal(err)
			}
			w.m = m
			w.wantPins(0, 0)
		}
		if out, err := w.m.BackupRelease(w.ctx, in); err != nil || out.Status.Pinned || releases(p.Entries()) != 1 {
			t.Fatalf("B is back: %+v %v, %d records", out, err, releases(p.Entries()))
		}
		w.wantPins(0, 0)
	}
}

// A failed write of the record, uncertain or refused for want of room, moves
// no pin; the next Open completes the decided release. The same state before
// the ask leaves nothing of this release behind.
func TestReleaseOverAFailedWrite(t *testing.T) {
	set := id(0x51)
	for _, state := range []error{ErrUncertain, ErrRefused} {
		w := newWorld(t, 1)
		w.captured(set)
		w.releasable()
		p := pair(w)
		in := discardInput(t, set, "CAPTURED")
		p.settle = fmt.Errorf("the stream: %w", state)
		if _, err := w.m.BackupRelease(w.ctx, in); !errors.Is(err, state) || p.asks != 0 || w.m.sets[set].asked != nil {
			t.Fatalf("before the ask: %v, %d asks", err, p.asks)
		}
		p.settle, p.write = nil, state
		if _, err := w.m.BackupRelease(w.ctx, in); refusal(err) != RefuseReleasePending {
			t.Fatalf("a failed write: %v", err)
		}
		if _, err := Open(w.ctx, p, w.m.cfg); !errors.Is(err, state) {
			t.Fatalf("opened over a failed write: %v", err)
		}
		w.wantPins(2, 0)
		p.write = nil
		if _, err := Open(w.ctx, p, w.m.cfg); err != nil || releases(p.Entries()) != 1 {
			t.Fatalf("the next Open: %v, %d records", err, releases(p.Entries()))
		}
		w.wantPins(0, 0)
	}
}

// N1 of review 1: a decided RETIRE that no record shows is surveyed again. A
// restore may have started at a pair that did not know the decision. Until the
// survey is clean the backup stays; the machine opens all the same.
func TestDecidedRetireIsSurveyedAgain(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.captured(set)
	w.releasable()
	p := pair(w)
	replace := replaceInput(t, set, w.manifest(set), nil)
	if _, err := w.m.BackupRelease(w.ctx, replace); err != nil {
		t.Fatal(err)
	}
	retire := retireInput(t, set, setDigest(replace))
	p.decideRelease, p.keepAnyway = errors.New("lost"), true
	if _, err := w.m.BackupRelease(w.ctx, retire); refusal(err) != RefuseReleasePending {
		t.Fatal(err)
	}
	p.decideRelease = nil
	cfg, asks := w.m.cfg, p.asks
	for _, survey := range []func(record.UUID) error{nil, func(record.UUID) error { return errors.New("a restore names it") }} {
		cfg.Referenced = survey
		m, err := Open(w.ctx, p, cfg)
		if err != nil {
			t.Fatal(err)
		}
		w.m = m
		w.wantPins(0, 2)
		if _, err := m.BackupRelease(w.ctx, retire); refusal(err) != RefuseReferenced || releases(p.Entries()) != 1 || p.asks != asks {
			t.Fatalf("a RETIRE of a set in use: %v", err)
		}
	}
	w.m.cfg.Referenced = func(record.UUID) error { return nil } // the restore ended
	r, _ := admin.DecodeBackupReleaseRequest(retire.Request)
	out, err := w.m.BackupRelease(w.ctx, approved(t, r, 7))
	d := sha256.Sum256(retire.Approval)
	if err != nil || out.Status.Pinned || *out.ApprovalSHA256 != hex.EncodeToString(d[:]) {
		t.Fatalf("the same request resumes the decided one: %+v %v", out, err)
	}
	w.wantPins(0, 0)
}

// N5 of review 2: a DISCARD that only an absent B knew is surveyed when that B
// returns, where there is a survey. It then stays open, status says so, and
// repeating it asks again. N6: so does a release that is waiting for B.
func TestLateDiscardIsSurveyed(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.captured(set)
	w.releasable()
	p := pair(w)
	open := func(m *Machine, want bool) {
		t.Helper()
		if st, err := m.Status(set); err != nil || st.ReleasePending != want {
			t.Fatalf("release pending %v, want %v (%v)", st.ReleasePending, want, err)
		}
	}
	open(w.m, false)
	in := discardInput(t, set, "CAPTURED")
	p.decideRelease, p.keepAnyway = errors.New("lost"), true
	if _, err := w.m.BackupRelease(w.ctx, in); refusal(err) != RefuseReleasePending {
		t.Fatal(err)
	}
	open(w.m, true)
	p.decideRelease = nil
	cfg, asks := w.m.cfg, p.asks
	cfg.Referenced = func(record.UUID) error { return errors.New("a restore names it") }
	m, err := Open(w.ctx, p, cfg)
	if err != nil {
		t.Fatal(err)
	}
	open(m, true)
	if _, err := m.BackupRelease(w.ctx, in); refusal(err) != RefuseReferenced || releases(p.Entries()) != 0 || p.asks != asks {
		t.Fatalf("a DISCARD of a set in use: %v", err)
	}
	w.m = m
	w.wantPins(2, 0)
	m.cfg.Referenced = nil // today's daemon: nothing there can use a set
	if out, err := m.BackupRelease(w.ctx, in); err != nil || out.Status.Pinned || out.Status.ReleasePending {
		t.Fatalf("%+v %v", out, err)
	}
	open(m, false)
}

// N7 of review 1: A cannot tell a refusal by B from a lost answer. So the
// payload keeps its place until the next Open, which finds no decision.
func TestRefusedReleaseKeepsItsPlace(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.captured(set)
	w.releasable()
	p := pair(w)
	p.decideRelease = errors.New("B did not record the decision")
	if _, err := w.m.BackupRelease(w.ctx, discardInput(t, set, "CAPTURED")); refusal(err) != RefuseReleasePending {
		t.Fatal(err)
	}
	p.decideRelease = nil
	replace := replaceInput(t, set, w.manifest(set), nil)
	if _, err := w.m.BackupRelease(w.ctx, replace); refusal(err) != RefuseReleasePending || p.asks != 1 {
		t.Fatalf("another release: %v, %d asks", err, p.asks)
	}
	m, err := Open(w.ctx, p, w.m.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := m.BackupRelease(w.ctx, replace); err != nil || !out.Status.Pinned {
		t.Fatalf("after the next Open: %+v %v", out, err)
	}
	w.wantPins(0, 2)
}

// A second sequencer that completed a decided release leaves the same payload
// twice. Both are one release, and a RETIRE may name either.
func TestReleaseWrittenByTwoSequencers(t *testing.T) {
	w := newWorld(t, 1)
	set := id(0x51)
	w.captured(set)
	w.releasable()
	in := replaceInput(t, set, w.manifest(set), nil)
	if _, err := w.m.BackupRelease(w.ctx, in); err != nil {
		t.Fatal(err)
	}
	es := slices.Clone(w.log().Entries())
	second := es[len(es)-1]
	second.Ref.Stream, second.Ref.Creator, second.Ref.Sequence = stream(nodeB), launch(nodeB), 1
	retire := snapshot.BackupRelease{Closure: id(0xc2), Set: set, Mode: snapshot.ModeRetire, Barrier: w.m.sets[set].ends[0], Released: captureResult().Floors,
		Approval: ptrTo(hash(0xab)), Previous: &second.Ref}
	body, err := snapshot.EncodeRelease(retire)
	if err != nil {
		t.Fatal(err)
	}
	third := second
	third.Ref.Sequence, third.Body = 2, body
	for _, records := range [][]Entry{append(slices.Clone(es), second), append(slices.Clone(es), second, third), append([]Entry{third, second}, es...)} {
		m := &Machine{sets: map[record.UUID]*setState{}, cfg: w.m.cfg}
		if err := m.replay(records); err != nil {
			t.Fatal(err)
		}
		if got, want := m.sets[set].release.Mode == snapshot.ModeRetire, len(records) == len(es)+2; got != want {
			t.Fatalf("latest release %v", m.sets[set].release.Mode)
		}
	}
	other := second
	r, _ := snapshot.DecodeRelease(second.Body)
	r.Inventory.Sequence++
	other.Body, _ = snapshot.EncodeRelease(r)
	if err := (&Machine{sets: map[record.UUID]*setState{}, cfg: w.m.cfg}).replay(append(slices.Clone(es), other)); err == nil {
		t.Fatal("two different REPLACE records replayed")
	}
}

// A decided release must fit the set, or nothing opens. One for a place that has
// a record is over, whatever it says.
func TestOpenWithForeignOrOldDecision(t *testing.T) {
	set := id(0x51)
	w := newWorld(t, 1)
	w.captured(set)
	w.releasable()
	p := pair(w)
	p.decideRelease, p.keepAnyway = errors.New("lost"), true
	_, _ = w.m.BackupRelease(w.ctx, discardInput(t, set, "CAPTURED"))
	good := p.releases[0]
	r, err := snapshot.DecodeRelease(good)
	if err != nil {
		t.Fatal(err)
	}
	r.Released = r.Released[1:]
	p.releases[0], _ = snapshot.EncodeRelease(r)
	p.decideRelease = nil
	if _, err := Open(w.ctx, p, w.m.cfg); err == nil || releases(p.Entries()) != 0 {
		t.Fatalf("opened over a foreign decision: %v", err)
	}
	w.wantPins(2, 0)
	p.releases[0] = good
	if _, err := Open(w.ctx, p, w.m.cfg); err != nil || releases(p.Entries()) != 1 {
		t.Fatal(err)
	}
	r, _ = snapshot.DecodeRelease(good)
	r.Approval = ptrTo(hash(0xab))
	p.releases[0], _ = snapshot.EncodeRelease(r)
	if _, err := Open(w.ctx, p, w.m.cfg); err != nil || releases(p.Entries()) != 1 {
		t.Fatalf("over the decision of a finished release: %v", err)
	}
	w.wantPins(0, 0)
}

// The service publishes the new state of the ended set, and retries pins that
// could not be installed; the release itself is done.
func TestServiceBackupRelease(t *testing.T) {
	w := newServiceWorld(t)
	w.open(nil)
	set := id(0x51)
	w.start(set, long)
	w.await(set, "HELD")
	w.ackAll(set)
	w.pins.mu.Lock()
	w.pins.fail = 2
	w.pins.mu.Unlock()
	in := discardInput(t, set, "CAPTURED")
	out, err := w.s.BackupRelease(t.Context(), in)
	if err != nil || out.Status.Pinned || out.Status.Phase != "RELEASED" {
		t.Fatalf("release: %+v %v", out, err)
	}
	if st, err := w.s.BarrierStatus(t.Context(), set.String()); err != nil || st.Pinned {
		t.Fatalf("status after the release: %+v %v", st, err)
	}
	eventually(t, "the pins to go", func() bool { return w.pins.held() == 0 })
	if again, err := w.s.BackupRelease(t.Context(), in); err != nil || again.RecordSHA256 != out.RecordSHA256 {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	if u, _ := fsapi.ParseUUID(out.Set); u != set {
		t.Fatal(out.Set)
	}
	w.s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err := w.s.BackupRelease(ctx, in); refusal(err) != RefuseStepRunning {
		t.Fatalf("after Close: %v", err)
	}
}
