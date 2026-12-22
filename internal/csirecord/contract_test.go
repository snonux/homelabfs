package csirecord

import (
	"context"
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
)

func TestMemoryClaimContract(t *testing.T) {
	runClaimContract(t, func(*testing.T) ClaimStore { return NewMemoryClaims(testCluster) })
}

// runClaimContract holds for every claim store.
func runClaimContract(t *testing.T, newStore func(*testing.T) ClaimStore) {
	t.Helper()
	provisioned := func(t *testing.T) ClaimStore {
		t.Helper()
		c := newStore(t)
		want(t, ProvisionClaim(t.Context(), c, volA), nil, "provision")
		return c
	}
	t.Run("CompareAndSet", func(t *testing.T) { testCompareAndSet(t, newStore(t)) })
	t.Run("MoveOnlyAfterRelease", func(t *testing.T) { testMoveOnlyAfterRelease(t, provisioned(t)) })
	t.Run("RebootKeepsBlocking", func(t *testing.T) { testRebootKeepsBlocking(t, provisioned(t)) })
	t.Run("RacingWorkers", func(t *testing.T) { testRacingWorkers(t, provisioned(t)) })
}

func testCompareAndSet(t *testing.T, c ClaimStore) {
	ctx := t.Context()
	_, err := ReadClaim(ctx, c, volA)
	want(t, err, ErrNoClaim, "absent claim")
	x, _ := newHost(t, c, "r0", 2)
	_, err = x.stage(ctx, stageReq(volA, boot1, auth(102, 1)))
	want(t, err, ErrNoClaim, "a missing key is not a free claim")
	if len(x.Stages()) != 0 {
		t.Fatal("refused stage left a record")
	}
	want(t, ProvisionClaim(ctx, c, volA), nil, "provision")
	want(t, ProvisionClaim(ctx, c, volA), coord.ErrConflict, "provision twice")
	r, err := ReadClaim(ctx, c, volA)
	want(t, err, nil, "read")
	next := r.Claim
	next.Highest = 7
	want(t, c.swap(ctx, r.Revision, next), nil, "exact revision")
	want(t, c.swap(ctx, r.Revision, next), coord.ErrConflict, "old revision")
	want(t, c.swap(ctx, 0, next), coord.ErrConflict, "create over existing")
	if got := mustClaim(t, c, volA); got.Highest != 7 {
		t.Fatalf("claim: %+v", got)
	}
}

func testMoveOnlyAfterRelease(t *testing.T, c ClaimStore) {
	ctx := t.Context()
	x, _ := newHost(t, c, "r0", 2)
	y, _ := newHost(t, c, "r1", 3)
	ax, ay := auth(102, 1), auth(103, 1)
	s := mustStage(t, x, stageReq(volA, boot1, ax))
	for range 5 { // Repetition and X's silence never move it.
		_, err := y.stage(ctx, stageReq(volA, boot2, ay))
		want(t, err, ErrClaimHeld, "second worker")
	}
	if len(y.Stages()) != 0 {
		t.Fatal("refused stage left a record")
	}
	// The front end is not revoked: the claim stays.
	open := errors.New("front end still open")
	want(t, x.Unstage(ctx, ref(volA, s), ax, func(context.Context) error { return open }), open, "failed revocation")
	_, err := y.stage(ctx, stageReq(volA, boot2, ay))
	want(t, err, ErrClaimHeld, "after failed revocation")
	want(t, x.Unstage(ctx, ref(volA, s), ax, revoked), nil, "unstage")
	next := mustStage(t, y, stageReq(volA, boot2, ay))
	if next <= s {
		t.Fatalf("stage generation %d does not follow %d", next, s)
	}
	// The old holder's repeated call must not touch the new holder.
	want(t, x.Unstage(ctx, ref(volA, s), ax, revoked), nil, "stale unstage")
	if got := mustClaim(t, c, volA); got.Worker != "r1" || got.Stage != next {
		t.Fatalf("claim: %+v", got)
	}
}

func testRebootKeepsBlocking(t *testing.T, c ClaimStore) {
	ctx := t.Context()
	x, _ := newHost(t, c, "r0", 2)
	y, _ := newHost(t, c, "r1", 3)
	ax, ay := auth(102, 1), auth(103, 1)
	old := mustStage(t, x, stageReq(volA, boot1, ax))
	mustPublish(t, x, pubReq(volA, old, "p1", ax))
	_, err := x.stage(ctx, stageReq(volA, boot2, ax))
	want(t, err, ErrStaged, "a new boot ID alone ends nothing")
	want(t, x.EndBoot(ctx, ref(volA, old), ax, revoked), nil, "end boot")
	_, err = y.stage(ctx, stageReq(volA, boot2, ay))
	want(t, err, ErrClaimHeld, "other worker after reboot")
	next := mustStage(t, x, stageReq(volA, boot2, ax))
	want(t, x.Unstage(ctx, refBoot(volA, boot2, next), ax, revoked), nil, "unstage new")
	want(t, x.EndBoot(ctx, ref(volA, old), ax, revoked), nil, "stale end boot")
	_, err = y.stage(ctx, stageReq(volA, boot2, ay))
	want(t, err, ErrClaimHeld, "the unproven stage still blocks")
	got := mustClaim(t, c, volA)
	if got.Worker != "r0" || got.Stage != 0 || len(got.Unproven) != 1 || got.Unproven[0] != (Unproven{old, "music-writer", boot1}) {
		t.Fatalf("claim: %+v", got)
	}
}

func testRacingWorkers(t *testing.T, c ClaimStore) {
	hosts := make([]*Store, 6)
	for i := range hosts {
		hosts[i], _ = newHost(t, c, "r"+string(rune('0'+i)), byte(2+i))
	}
	errs := make([]error, len(hosts))
	var wg sync.WaitGroup
	for i, h := range hosts {
		wg.Go(func() { _, errs[i] = h.stage(t.Context(), stageReq(volA, boot1, auth(byte(102+i), 1))) })
	}
	wg.Wait()
	winners := 0
	for i, err := range errs {
		if err == nil {
			winners++
			if got := mustClaim(t, c, volA); got.Worker != "r"+string(rune('0'+i)) {
				t.Fatalf("winner %d, claim %+v", i, got)
			}
		} else if !errors.Is(err, ErrClaimHeld) {
			t.Fatalf("loser %d: %v", i, err)
		}
	}
	if winners != 1 {
		t.Fatalf("%d winners", winners)
	}
}
