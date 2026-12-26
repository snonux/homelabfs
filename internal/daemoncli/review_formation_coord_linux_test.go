//go:build linux

package daemoncli

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// Keep the dial loops stopped. Advance installation and formation one step
// at a time so an immediate retry cannot hide the recovery-only interval.
func reviewFormationMembers(t *testing.T) (*serveCluster, *coord.Memory) {
	t.Helper()
	m, err := coord.NewMemory(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	s := newServeCluster(t)
	o := reviewFirstOptions(t)
	for i := range s.configs {
		d := orderedConnection(t, m, coord.Daemon)
		o.grants, o.activations = d, d
		o.formationDir = freshFormationDir(t)
		startSolo(t, s, i, o, reviewFirstConfig)
	}
	return s, m
}

// The authority files are genuine, but their registration is absent from
// the store used by these daemons. P3 permits an empty startup floor.
// Neither the installed file nor that floor can supply an activation.
func TestReview9d5FormationCoordMissing(t *testing.T) {
	s, m := reviewFormationMembers(t)
	other, err := coord.NewMemory(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	a := registerOrdered(t, s, other)
	d := orderedConnection(t, m, coord.Daemon)
	if _, err := d.GetGrant(t.Context(), a.Volumes[0].Volume); !errors.Is(err, coord.ErrNotFound) {
		t.Fatalf("expected missing grant: %v", err)
	}
	for _, srv := range s.serves {
		if ok, err := srv.node.InstallAuthority(); !ok || err != nil {
			t.Fatalf("empty startup floor: %v %v", ok, err)
		}
	}
	reviewAdvanceFormation(t, s, a, false, false, 0)
	for _, srv := range s.serves {
		if !emptyDir(srv.opts.formationDir) {
			t.Fatal("published formation evidence without registration")
		}
	}
}

func TestReview9d5FormationCoordUnavailable(t *testing.T) {
	s, m := reviewFormationMembers(t)
	a := registerOrdered(t, s, m)
	m.SetQuorum(false)
	for _, srv := range s.serves {
		reviewGrantWait(t, srv)
	}
	m.SetQuorum(true)
	for _, srv := range s.serves {
		reviewGrantWait(t, srv)
	}
	checkOrderedFloors(t, s, orderedConnection(t, m, coord.Daemon))
	digest, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, srv := range s.serves {
		if ok, err := srv.node.InstallAuthority(); !ok || err != nil {
			t.Fatalf("retry above synced floor: %v %v", ok, err)
		}
		if closure, hash, ok := srv.node.Replication().InstalledAuthority(); !ok || closure != a.Closure || hash != digest {
			t.Fatal("different authority installed")
		}
	}
	m.SetQuorum(false)
	reviewAdvanceFormation(t, s, a, false, false, 0)
	m.SetQuorum(true)
	reviewAdvanceFormation(t, s, a, true, false, 0)
	carryOrderedRecords(t, s, "attestation")
	reviewSupersedeFormation(t, m, a)
	reviewAdvanceFormation(t, s, a, true, false, 0)
}

func reviewGrantWait(t *testing.T, srv *replicationServe) {
	t.Helper()
	if ok, err := srv.node.InstallAuthority(); ok || !errors.Is(err, normalnode.ErrPromiseStartup) {
		t.Fatalf("expected startup hold: %v %v", ok, err)
	}
	if srv.node.Replication().Installed() || srv.node.Replication().Ready() == nil || !emptyDir(srv.opts.formationDir) {
		t.Fatal("advanced during startup hold")
	}
}

// A newer reservation alone cannot change either input. Activate its
// matching grant and registration together, leaving the old installer files.
func reviewSupersedeFormation(t *testing.T, m *coord.Memory, a record.NormalAuthority) {
	t.Helper()
	ctx := t.Context()
	ctl := orderedConnection(t, m, coord.Controller)
	volume := a.Volumes[0].Volume
	grant, err := ctl.GetGrant(ctx, volume)
	if err != nil {
		t.Fatal(err)
	}
	act, err := ctl.GetActivation(ctx, volume)
	if err != nil || act.Revision != grant.Revision {
		t.Fatalf("first registration and grant: %v", err)
	}
	old, err := record.NormalAuthorityHash(a)
	if err != nil || hexHash(old) != act.Activation.Authority {
		t.Fatalf("first activation differs from installed bytes: %v", err)
	}
	members := []coord.MemberRevision{{Volume: volume, Revision: grant.Revision}}
	req := coord.ReserveRequest{Attempt: uuidN(52), Controller: coord.Launch(a.Sequencer),
		Trigger: coord.TriggerSequencer, Members: members, Predecessors: []string{act.Activation.Authority},
		PolicyRevision: grant.Grant.PolicyRevision, Supersedes: []record.UUID{act.Activation.Attempt}}
	r, err := ctl.Reserve(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	h := r.Attempt.Reserved[0].History
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Configuration, a.Volumes[0].Epoch = h.Configuration, h.Epoch
	a.FenceLineage = []record.Hash{old}
	a.ManifestVersion++
	next, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ctl.Activate(ctx, coord.ActivateRequest{Attempt: req.Attempt, Authority: hexHash(next),
		Manifest: hexHash(record.Hash{3}), Sequencer: coord.Launch(a.Sequencer), Partner: coord.Launch(a.OwnerPartner), Activations: members})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReview9d5FormationCoordHigherGrant(t *testing.T) {
	s, m := reviewFormationMembers(t)
	a := registerOrdered(t, s, m)
	reviewSupersedeFormation(t, m, a)
	for _, srv := range s.serves {
		reviewGrantWait(t, srv)
		if err := srv.node.Promises().Closed(a); !errors.Is(err, promise.ErrClosed) {
			t.Fatalf("old epoch should be closed: %v", err)
		}
		if ok, err := srv.node.InstallAuthority(); ok || err == nil || srv.node.Replication().Installed() {
			t.Fatalf("retry installed a superseded authority: %v %v", ok, err)
		}
	}
	checkOrderedFloors(t, s, orderedConnection(t, m, coord.Daemon))
}
