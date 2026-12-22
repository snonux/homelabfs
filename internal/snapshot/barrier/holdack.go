package barrier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// checkAllowlist matches the allowlist bytes to the request (digest, plan,
// closure, cluster) and checks that the entries cover exactly the recovery
// unit of the installed authority: one data and one journal entry, or one
// volume-parent, per replica of each volume, and one control entry per
// admitted member.
func (m *Machine) checkAllowlist(req admin.SnapshotBarrierRequest, raw []byte) (admin.SnapshotAllowlist, map[ackKey]admin.SnapshotAllowlistEntry, error) {
	a, err := admin.DecodeSnapshotAllowlist(raw)
	if err != nil {
		return a, nil, refuse(RefuseAllowlist, "%v", err)
	}
	d := sha256.Sum256(raw)
	au := m.cfg.Authority
	if req.AllowlistSHA256 != hex.EncodeToString(d[:]) || req.PlanSHA256 != a.PlanSHA256 || req.Closure != au.Closure.String() ||
		a.Closure != au.Closure.String() || a.Cluster != au.Cluster.String() {
		return a, nil, refuse(RefuseAllowlist, "digest, plan, closure or cluster differs")
	}
	want := map[string]int{}
	for _, n := range au.Admitted {
		want[n.String()+"/control"]++
	}
	for _, v := range au.Volumes {
		for _, n := range v.Replicas {
			want[n.String()+"/"+v.Volume.String()]++
		}
	}
	got := map[string]int{}
	entries := map[ackKey]admin.SnapshotAllowlistEntry{}
	for _, e := range a.Entries {
		node, _ := fsapi.ParseUUID(e.Node)
		entries[ackKey{node, e.Dataset}] = e
		switch e.Role {
		case "control":
			got[e.Node+"/control"]++
		case "volume-parent":
			got[e.Node+"/"+*e.Volume] += 2
		default:
			got[e.Node+"/"+*e.Volume]++
		}
	}
	for k, n := range want {
		if k[len(k)-8:] != "/control" {
			n *= 2 // data and journal, or one volume-parent counted twice
		}
		if got[k] != n {
			return a, nil, refuse(RefuseAllowlist, "coverage of %s", k)
		}
		delete(got, k)
	}
	if len(got) > 0 {
		return a, nil, refuse(RefuseAllowlist, "entries outside the recovery unit")
	}
	return a, entries, nil
}

// HoldAck verifies one external hold-ack against the held barrier and writes
// it as kind 25; the last missing ack releases the barrier. A field mismatch,
// an unknown entry or a second different ack for an entry aborts the barrier
// (ack-refused); an exact repeat is idempotent.
func (m *Machine) HoldAck(ctx context.Context, raw []byte) (admin.SnapshotBarrierStatus, error) {
	doc, err := admin.DecodeSnapshotHoldAck(raw)
	if err != nil {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseMalformed, "hold-ack: %v", err)
	}
	_ = m.reopenGate(ctx) // no barrier is held while a reopen is pending
	set, _ := fsapi.ParseUUID(doc.Set)
	st := m.sets[set]
	node, _ := fsapi.ParseUUID(doc.Node)
	k := ackKey{node, doc.Dataset}
	digest := sha256.Sum256(raw)
	if m.active != nil && m.active.st == st && m.active.end != nil {
		if st.acks[k].digest == digest {
			return m.Status(set)
		}
		return admin.SnapshotBarrierStatus{}, errEnding(m.active)
	}
	if err := m.heldOrRefuse(ctx, set, st); err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	if prev, ok := st.acks[k]; ok {
		if prev.digest == digest {
			return m.Status(set)
		}
		return m.refuseAck(ctx, st, "second, different hold-ack for %s", doc.Dataset)
	}
	a := m.active
	v, ok := m.ackRecord(a, doc, node)
	if !ok {
		return m.refuseAck(ctx, st, "hold-ack does not match the allowlist entry %s", doc.Dataset)
	}
	body, err := snapshot.EncodeHoldAck(v)
	if err != nil {
		return m.refuseAck(ctx, st, "hold-ack: %v", err)
	}
	ref, err := m.log.Append(ctx, m.cfg.Creator, snapshot.HoldAckKind, body)
	if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	if err := m.applyAck(ref, v, digest); err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	if m.crash(PointAck) {
		return admin.SnapshotBarrierStatus{}, ErrCrash
	}
	if len(st.acks) == len(a.entries) {
		err := m.release(ctx, a)
		if errors.Is(err, errPartner) {
			return m.Status(set) // the ack is durable; Advance asks B again
		}
		if err != nil && !errors.Is(err, errPins) {
			return admin.SnapshotBarrierStatus{}, err
		}
		if st.terminal.Phase == snapshot.PhaseAborted {
			return admin.SnapshotBarrierStatus{}, refuse(RefuseAborted, "the authority changed")
		}
	}
	return m.Status(set)
}

// heldOrRefuse refuses an ack outside B4 without changing the barrier, and
// aborts a held barrier whose hold deadline has passed.
func (m *Machine) heldOrRefuse(ctx context.Context, set record.UUID, st *setState) error {
	switch {
	case st == nil:
		return refuse(RefuseUnknownSet, "set %s", set)
	case st.terminal != nil && st.terminal.Phase == snapshot.PhaseReleased:
		return refuse(RefuseReleased, "set %s", set)
	case st.terminal != nil:
		return refuse(RefuseAborted, "set %s", set)
	case m.active == nil || m.active.set != set || st.step < stepHeld:
		return refuse(RefuseNotHeld, "set %s is not in B4", set)
	case m.current() != nil:
		if err := m.abort(ctx, st, snapshot.ReasonTransition); errors.Is(err, errPartner) {
			return errEnding(m.active)
		} else if err != nil && !errors.Is(err, errPins) {
			return err
		}
		return refuse(RefuseAborted, "the authority changed")
	case m.expired(m.active.start, st.requested.HoldMS):
		if err := m.abort(ctx, st, snapshot.ReasonHoldTimeout); errors.Is(err, errPins) {
			return refuse(RefuseAborted, "hold deadline passed; %v", err)
		} else if errors.Is(err, errPartner) {
			return errEnding(m.active)
		} else if err != nil {
			return err
		}
		return refuse(RefuseAborted, "hold deadline passed")
	}
	return nil
}

func (m *Machine) refuseAck(ctx context.Context, st *setState, format string, args ...any) (admin.SnapshotBarrierStatus, error) {
	if err := m.abort(ctx, st, snapshot.ReasonAckRefused); errors.Is(err, errPins) || errors.Is(err, errPartner) {
		return admin.SnapshotBarrierStatus{}, refuse(RefuseAckRefused, format+"; %v", append(args, err)...)
	} else if err != nil {
		return admin.SnapshotBarrierStatus{}, err
	}
	return admin.SnapshotBarrierStatus{}, refuse(RefuseAckRefused, format, args...)
}

// ackRecord checks the ack against its allowlist entry and builds kind 25.
func (m *Machine) ackRecord(a *active, doc admin.SnapshotHoldAckDoc, node record.UUID) (snapshot.HoldAck, bool) {
	e, ok := a.entries[ackKey{node, doc.Dataset}]
	tag := a.allow.HoldPrefix + a.set.String()
	if !ok || doc.DatasetGUID != e.DatasetGUID || doc.HoldTag != tag || doc.Holder != m.cfg.Holder || len(doc.Children) != len(e.Children) {
		return snapshot.HoldAck{}, false
	}
	v := snapshot.HoldAck{Closure: a.st.requested.Closure, Set: a.set, Node: node, Barrier: *a.st.cutRef, Dataset: doc.Dataset,
		Snapshot: doc.Snapshot, HoldTag: doc.HoldTag, Holder: doc.Holder, Entry: hashOf(doc.EntrySHA256)}
	nums := []string{doc.DatasetGUID, doc.SnapshotGUID, doc.CreateTXG}
	vals := []*uint64{&v.DatasetGUID, &v.SnapshotGUID, &v.CreateTXG}
	if len(doc.Children) > 0 {
		v.Children = make([]snapshot.Child, len(doc.Children))
	}
	for i, c := range doc.Children {
		if c.Dataset != e.Children[i] {
			return snapshot.HoldAck{}, false
		}
		v.Children[i].Dataset = c.Dataset
		nums = append(nums, c.DatasetGUID, c.SnapshotGUID)
		vals = append(vals, &v.Children[i].DatasetGUID, &v.Children[i].SnapshotGUID)
	}
	for i, s := range nums {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return snapshot.HoldAck{}, false
		}
		*vals[i] = n
	}
	return v, true
}
