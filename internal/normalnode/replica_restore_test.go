package normalnode

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

func restoreSettings(t *testing.T, f roomCheckFixture) receiver.RestoreInput {
	t.Helper()
	cfg := f.b.roles.cfg
	return receiver.RestoreInput{Policy: f.rs.Policy, Inputs: f.rs.Inputs, View: logicalview.Config{
		Authority: *f.b.authority, Budget: viewBudget(t), Verifier: allowChecks{}, Limits: cfg.Limits, NamelessEnd: cfg.NamelessEnd}}
}

func closeReplicaView(t *testing.T, s *logicalview.Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Errorf("close replica view: %v", err)
	}
}

func refuseReplicaView(t *testing.T, f roomCheckFixture, in receiver.RestoreInput) {
	t.Helper()
	s, m, err := f.r.RestoreInstalled(t.Context(), in)
	if s != nil {
		defer closeReplicaView(t, s)
	}
	if err == nil || s != nil || !reflect.DeepEqual(m, record.ClosureCheckpoint{}) {
		t.Fatalf("returned private view %v or checkpoint %v: %v", s != nil, m.Checkpoint, err)
	}
}

func TestRestoreInstalledReplica(t *testing.T) {
	f := reviewRoomSetup(t, 6460)
	in := restoreSettings(t, f)
	ctx := t.Context()
	blocked := f.rs
	blocked.Room = func(context.Context, uint64) error {
		if exists(f.own, f.root) {
			return ErrArchiveFull
		}
		return nil
	}
	if _, err := f.r.AdvanceResync(ctx, blocked); !errors.Is(err, ErrArchiveFull) || !exists(f.own, f.root) || exists(f.own, f.pointer) {
		t.Fatal("expected staged files without ROOT", err)
	}
	refuseReplicaView(t, f, in)
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
		t.Fatal(err)
	}
	before := diskFiles(t, f.own)
	s, m, err := f.r.RestoreInstalled(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReplicaView(t, s)
	want, ok, err := f.r.InstalledCheckpoint(ctx)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if end := s.Frontiers().Visible; err != nil || d != want || end == nil || *end != m.Cut || len(s.Claims()) != 0 {
		t.Fatalf("restored another checkpoint or kept retired claims: %v", err)
	}
	if !reflect.DeepEqual(before, diskFiles(t, f.own)) {
		t.Fatal("restore changed the installed files")
	}
}

func TestRestoreInstalledReplicaEvidence(t *testing.T) {
	f := reviewRoomSetup(t, 6461)
	ctx := t.Context()
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
		t.Fatal(err)
	}
	in := restoreSettings(t, f)
	rec, err := record.DecodeNormal(in.Policy)
	if err != nil {
		t.Fatal(err)
	}
	rec.Sequence++
	other := in
	other.Policy, err = record.EncodeNormal(rec)
	if err != nil {
		t.Fatal(err)
	}
	refuseReplicaView(t, f, other)
	other = in
	other.Inputs.Promise = &record.NormalRef{}
	refuseReplicaView(t, f, other)
	other = in
	other.View.Verifier = refuseChecks{}
	refuseReplicaView(t, f, other)
	other = in
	other.View.Authority.Cluster[0] ^= 1
	refuseReplicaView(t, f, other)
	for _, file := range []string{f.root, f.pointer} {
		checkInstalledDamage(t, f.own, file, func() { refuseReplicaView(t, f, in) })
	}
	if err := f.r.NoteDoubt(ctx); err != nil {
		t.Fatal(err)
	}
	refuseReplicaView(t, f, in)
}
