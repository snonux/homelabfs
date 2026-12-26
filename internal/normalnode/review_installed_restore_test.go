package normalnode

import (
	"context"
	"errors"
	"path"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/storage"
)

type reviewRestoreHook func(logicalview.Check)

func (h reviewRestoreHook) Check(_ context.Context, c logicalview.Check) error {
	if c.Phase == logicalview.Recovery {
		h(c)
	}
	return nil
}

func TestReviewRestoreInstalledLateLoss(t *testing.T) {
	for _, which := range []string{"ROOT", "claim", "doubt"} {
		t.Run(which, func(t *testing.T) {
			f := reviewRoomSetup(t, 7023)
			ctx := t.Context()
			_, _, claim := reviewClaimInfo(t, f)
			if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
				t.Fatal(err)
			}
			in := restoreSettings(t, f)
			before := in.View.Budget.Usage()
			in.Proof = []byte("proof")
			called := false
			in.View.Verifier = reviewRestoreHook(func(c logicalview.Check) {
				called = true
				if string(c.Evidence.Proof) != "proof" || c.Recovery == nil {
					t.Fatal("verifier did not receive proof and state")
				}
				c.Evidence.Proof[0] = 'P'
				if which == "doubt" {
					if err := receiver.MarkDoubt(ctx, f.own, "test\n"); err != nil {
						t.Fatal(err)
					}
					return
				}
				name := f.pointer
				if which == "claim" {
					name = path.Join(path.Dir(f.root), claim.Name)
				}
				if err := f.own.Rename(ctx, name, name+".saved"); err != nil {
					t.Fatal(err)
				}
			})
			refuseReplicaView(t, f, in)
			if !called || string(in.Proof) != "proof" || before != in.View.Budget.Usage() {
				t.Fatal("verification skipped, proof aliased or admission charge retained")
			}
		})
	}
}

// Version 1 can carry open handles. Build such a baseline from the first
// checkpoint, before the receipt floor advances.
func reviewInstalledHandle(t *testing.T, f roomCheckFixture) (baseline.Baseline, record.ClosureCheckpoint) {
	t.Helper()
	ctx := t.Context()
	if _, err := f.r.AdvanceResync(ctx, f.rs); err != nil {
		t.Fatal(err)
	}
	_, m, ok, err := receiver.InstalledManifest(ctx, f.own, *f.b.authority)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	b, err := baseline.Decode(m, []byte(diskFiles(t, f.own)[f.root]))
	if err != nil || b.ReceiptFloor != 0 || b.NamelessEnd() {
		t.Fatal("need a first checkpoint", err)
	}
	b.Ranges = nil
	for _, o := range b.Snapshot.Image.Objects {
		if o.Attr.Kind == fsapi.Regular {
			b.State.NextHandle = 1
			b.State.Handles = []logicalview.RecoveryHandle{{ID: 1, Object: o.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}}
			return b, m
		}
	}
	t.Fatal("no regular file")
	return b, m
}

func reviewInstallWithHandle(t *testing.T, f *roomCheckFixture) {
	t.Helper()
	b, m := reviewInstalledHandle(t, *f)
	data, sums, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	m.Checkpoint[0] ^= 1
	m.Catalog, m.Payload, m.Ledgers = sums.Catalog, sums.Payload, sums.Ledgers
	m.Baseline = closurestore.Reference(data)
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	h, err := receiver.NewStageHolder(raw, map[string][]byte{m.Baseline.Name: data})
	if err != nil {
		t.Fatal(err)
	}
	f.rs.Policy = successorPolicyForClaimTest(t, f.rs.Policy, h.Checkpoint())
	f.rs.Holders = []receiver.StageSource{h}
	if _, err := f.r.AdvanceResync(t.Context(), f.rs); err != nil {
		t.Fatal(err)
	}
	// Control: the image is restorable, and cannot be dropped by Close.
	cfg := restoreSettings(t, *f).View
	cfg.Baseline = []storage.Snapshot{b.Snapshot}
	s, err := b.Restore(t.Context(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); !errors.Is(err, fsapi.Busy) {
		t.Fatal("control handle did not hold the store open", err)
	}
	if err := s.ReleaseHandle(t.Context(), s.Generation(), 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewRestoreInstalledHandleOnCancellation(t *testing.T) {
	f := reviewRoomSetup(t, 7024)
	reviewInstallWithHandle(t, &f)
	in := restoreSettings(t, f)
	before := in.View.Budget.Usage()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	in.View.Verifier = reviewRestoreHook(func(logicalview.Check) { cancel() })
	s, m, err := f.r.RestoreInstalled(ctx, in)
	if s != nil || err == nil || !reflect.DeepEqual(m, record.ClosureCheckpoint{}) {
		t.Fatal("accepted a cancelled restore or exposed partial output")
	}
	if got := in.View.Budget.Usage(); got != before {
		t.Fatalf("lost the private store with %d bytes still charged: %v", got.Used.Bytes, err)
	}
}
