package csirecord

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
)

// Interleave two joins at the same revision, then add a third worker while
// the second leaves. A lost release reply must not touch the new reader.
func TestReviewReaderInterleave(t *testing.T) {
	ctx := t.Context()
	m := memoryClaims(t)
	claims := SharedReaders(m)
	want(t, ProvisionClaim(ctx, claims, volA), nil, "provision")
	x, _ := newHost(t, claims, "r0", 2)
	y, fs := newHost(t, claims, "r1", 3)
	z, _ := newHost(t, claims, "r2", 4)
	var second, third uint64
	m.AfterRead(func() {
		m.AfterRead(nil)
		second = mustStage(t, y, roStage(boot1, auth(103, 1)))
	})
	first := mustStage(t, x, roStage(boot1, auth(102, 1)))
	if second == 0 || first <= second {
		t.Fatalf("generation collision %d, %d", second, first)
	}
	m.AfterRead(func() {
		m.AfterRead(nil)
		third = mustStage(t, z, roStage(boot1, auth(104, 1)))
		m.LoseNextReply()
	})
	want(t, y.Unstage(ctx, ref(volA, second), auth(103, 1), revoked), coord.ErrUnavailable, "retried release")
	y = reopen(t, fs, claims, 115)
	want(t, y.Readopt(ctx, volA, auth(115, 1)), nil, "readopt after lost release")
	want(t, y.Unstage(ctx, ref(volA, second), auth(115, 1), revoked), nil, "finish release")
	c := mustClaim(t, claims, volA)
	if len(c.Readers) != 2 || c.Readers[0].Stage != first || c.Readers[1].Stage != third || third <= first || c.Highest != third {
		t.Fatalf("remaining readers %+v", c)
	}
}

func TestReviewReaderBound(t *testing.T) {
	ctx := t.Context()
	claims := SharedReaders(memoryClaims(t))
	want(t, ProvisionClaim(ctx, claims, volA), nil, "provision")
	for i := byte(0); i < 8; i++ {
		h, _ := newHost(t, claims, fmt.Sprintf("reader-%d", i), 10+i)
		mustStage(t, h, roStage(boot1, auth(110+i, 1)))
	}
	full := mustClaim(t, claims, volA)
	for _, tc := range []struct {
		name string
		id   byte
		want error
	}{
		{"reader-1", 20, ErrClaimMismatch}, {"other", 11, ErrClaimMismatch}, {"ninth", 20, ErrClaimHeld},
	} {
		h, _ := newHost(t, claims, tc.name, tc.id)
		_, err := h.stage(ctx, roStage(boot1, auth(100+tc.id, 1)))
		want(t, err, tc.want, tc.name)
		_, err = h.stage(ctx, stageReq(volA, boot1, auth(100+tc.id, 1)))
		want(t, err, ErrModeRefused, "writer")
		if len(h.Stages()) != 0 {
			t.Fatal("refusal created a record")
		}
	}
	after := mustClaim(t, claims, volA)
	if full.Highest != after.Highest || !slices.Equal(full.Readers, after.Readers) {
		t.Fatal("refusals changed the claim")
	}
}

// A different boot on the second member must not pass even though the
// worker, store, view and generation match and the first reader is intact.
func TestReviewReaderChangedBoot(t *testing.T) {
	ctx := t.Context()
	claims := SharedReaders(memoryClaims(t))
	want(t, ProvisionClaim(ctx, claims, volA), nil, "provision")
	x, _ := newHost(t, claims, "r0", 2)
	y, fs := newHost(t, claims, "r1", 3)
	mustStage(t, x, roStage(boot1, auth(102, 1)))
	mustStage(t, y, roStage(boot1, auth(103, 1)))
	r, err := ReadClaim(ctx, claims, volA)
	want(t, err, nil, "read")
	r.Claim.Readers[1].Boot = boot2
	want(t, claims.swap(ctx, r.Revision, r.Claim), nil, "replace")
	y = reopen(t, fs, claims, 115)
	want(t, y.Readopt(ctx, volA, auth(115, 1)), ErrClaimMismatch, "changed boot")
	want(t, CheckClaim(ctx, fs, claims, volA), ErrClaimMismatch, "supervisor")
	_, err = x.Look(ctx, volA)
	want(t, err, nil, "other reader")
}
