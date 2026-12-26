package csirecord

import (
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
)

func TestSharedReaderLifecycle(t *testing.T) {
	ctx := t.Context()
	m := memoryClaims(t, volB)
	claims := SharedReaders(m)
	want(t, ProvisionClaim(ctx, claims, volA), nil, "provision")
	_, err := ReadClaim(ctx, m, volA)
	want(t, err, ErrCorrupt, "disabled host")
	_, err = ReadClaim(ctx, claims, volB)
	want(t, err, ErrCorrupt, "exclusive volume")
	x, fs := newHost(t, claims, "r0", 2)
	y, _ := newHost(t, claims, "r1", 3)
	_, err = x.stage(ctx, stageReq(volA, boot1, auth(102, 1)))
	want(t, err, ErrModeRefused, "writer even when empty")
	s := mustStage(t, x, roStage(boot1, auth(102, 1)))
	m.LoseNextReply()
	_, err = y.stage(ctx, roStage(boot2, auth(103, 1)))
	want(t, err, coord.ErrUnavailable, "joining")
	u := mustStage(t, y, roStage(boot2, auth(103, 1)))
	if u <= s || len(mustClaim(t, claims, volA).Readers) != 2 {
		t.Fatal("reader retry lost a member or reused a generation")
	}
	_, err = Open(ctx, fs, m, tid(110))
	want(t, err, ErrInvalid, "changed sharing under a stage")
	x = reopen(t, fs, claims, 110)
	a := auth(110, 1)
	want(t, x.Readopt(ctx, volA, a), nil, "readopt older reader")
	want(t, x.Unstage(ctx, ref(volA, s), a, revoked), nil, "first leaves")
	if w, g, n, count := mustClaim(t, claims, volA).Summary(); w != "r1" || g != u || n != 0 || count != 1 {
		t.Fatal(w, g, n, count)
	}
	mustPublish(t, y, roPublishWithBoot(u, boot2, auth(103, 1)))
	if v := mustStage(t, x, roStage(boot1, a)); v <= u {
		t.Fatal("generation reused")
	}
}

func roPublishWithBoot(s uint64, boot ID, a Authority) PublishRequest {
	r := roPublish(s, "p1", a)
	r.Boot = boot
	return r
}

func TestSharedReaderLateJoin(t *testing.T) {
	ctx := t.Context()
	late := &lateClaims{MemoryClaims: memoryClaims(t)}
	claims := SharedReaders(late)
	want(t, ProvisionClaim(ctx, claims, volA), nil, "provision")
	x, _ := newHost(t, claims, "r0", 2)
	y, _ := newHost(t, claims, "r1", 3)
	s := mustStage(t, x, roStage(boot1, auth(102, 1)))
	late.hold = true
	_, err := y.stage(ctx, roStage(boot1, auth(103, 1)))
	want(t, err, coord.ErrUnavailable, "held join")
	cur, _ := y.Current(volA)
	want(t, y.Unstage(ctx, ref(volA, cur.Generation), auth(103, 1), revoked), nil, "abandon")
	want(t, late.late(), coord.ErrConflict, "late join")
	want(t, x.EndBoot(ctx, ref(volA, s), auth(102, 1), revoked), nil, "end without proof")
	_, err = y.stage(ctx, roStage(boot1, auth(103, 1)))
	want(t, err, ErrClaimHeld, "unproven reader")
	if w, g, n, count := mustClaim(t, claims, volA).Summary(); w != "r0" || g != 0 || n != 1 || count != 1 {
		t.Fatal(w, g, n, count)
	}
}
