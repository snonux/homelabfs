package csirecord

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
)

// setClaim rewrites the claim behind every host's back, as a restored or
// hand-edited claim store would.
func setClaim(t *testing.T, claims ClaimStore, change func(*Claim)) {
	t.Helper()
	r, err := ReadClaim(t.Context(), claims, volA)
	if err != nil {
		t.Fatal(err)
	}
	change(&r.Claim)
	if err := claims.swap(t.Context(), r.Revision, r.Claim); err != nil {
		t.Fatal(err)
	}
}

func free(c *Claim) {
	*c = Claim{Format: claimFormat, Cluster: c.Cluster, Volume: c.Volume, Highest: c.Highest, Unproven: []Unproven{}}
}

func TestReleaseRefusesContradictingClaim(t *testing.T) {
	for name, c := range map[string]struct {
		end    End
		change func(*Claim)
	}{
		"older claim":              {Unmounted, func(c *Claim) { free(c); c.Highest = 0 }},
		"reboot without unproven":  {Rebooted, free},
		"unmount yet unproven":     {Unmounted, func(c *Claim) { *c = c.drop(Rebooted) }},
		"same stage, another view": {Unmounted, func(c *Claim) { c.View = "music-state" }},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			claims := memoryClaims(t, volA)
			x, _ := newHost(t, claims, "r0", 2)
			a := auth(102, 1)
			s := mustStage(t, x, stageReq(volA, boot1, a))
			call := x.Unstage
			if c.end == Rebooted {
				call = x.EndBoot
			}
			cut := func(context.Context) error { claims.SetAvailable(false); return nil }
			want(t, call(ctx, ref(volA, s), a, cut), coord.ErrUnavailable, "interrupted release")
			claims.SetAvailable(true)
			setClaim(t, claims, c.change)
			before := mustClaim(t, claims, volA)
			want(t, call(ctx, ref(volA, s), a, revoked), ErrClaimMismatch, "release")
			if cur, ok := x.Current(volA); !ok || cur.State != Releasing {
				t.Fatalf("the record must stay for inspection: %+v", cur)
			}
			if after := mustClaim(t, claims, volA); after.Worker != before.Worker || after.Stage != before.Stage {
				t.Fatalf("claim changed: %+v", after)
			}
		})
	}
}

func TestInterruptedEndKeepsItsReason(t *testing.T) {
	ctx := t.Context()
	stop := errors.New("not revoked")
	for _, reboot := range []bool{false, true} {
		claims := memoryClaims(t, volA)
		x, _ := newHost(t, claims, "r0", 2)
		a := auth(102, 1)
		s := mustStage(t, x, stageReq(volA, boot1, a))
		first, second := x.Unstage, x.EndBoot
		if reboot {
			first, second = second, first
		}
		want(t, first(ctx, ref(volA, s), a, func(context.Context) error { return stop }), stop, "interrupted end")
		want(t, second(ctx, ref(volA, s), a, revoked), ErrEnding, "other end")
		_, err := x.Stage(ctx, stageReq(volA, boot1, a))
		want(t, err, ErrEnding, "stage while ending")
		want(t, first(ctx, ref(volA, s), a, revoked), nil, "resumed end")
		if c := mustClaim(t, claims, volA); (c.Worker != "") != reboot {
			t.Fatalf("reboot=%v: claim %+v", reboot, c)
		}
	}
}

func TestLostRaceRemovesIntent(t *testing.T) {
	ctx := t.Context()
	claims := &lateClaims{MemoryClaims: memoryClaims(t, volA), hold: true}
	x, fs := newHost(t, claims, "r0", 2)
	y, _ := newHost(t, claims, "r1", 3)
	_, err := x.Stage(ctx, stageReq(volA, boot1, auth(102, 1)))
	want(t, err, coord.ErrUnavailable, "lost claim write")
	mustStage(t, y, stageReq(volA, boot1, auth(103, 1)))
	_, err = x.Stage(ctx, stageReq(volA, boot1, auth(102, 1)))
	want(t, err, ErrClaimHeld, "resumed stage")
	fs.Crash()
	if left := reopen(t, fs, claims, 110).Stages(); len(left) != 0 {
		t.Fatalf("intent left behind: %+v", left)
	}
}

func TestHeldStageRechecksClaim(t *testing.T) {
	ctx := t.Context()
	other := func(c *Claim) { c.Worker, c.Store = "r1", tid(3) }
	for name, c := range map[string]struct {
		change func(*Claim)
		err    error
	}{
		"other worker":       {other, ErrClaimHeld},
		"other record store": {func(c *Claim) { c.Store = tid(9) }, ErrClaimMismatch},
		"other view":         {func(c *Claim) { c.View = "music-state" }, ErrClaimMismatch},
		"other boot":         {func(c *Claim) { c.Boot = boot2 }, ErrClaimMismatch},
	} {
		claims := memoryClaims(t, volA)
		x, _ := newHost(t, claims, "r0", 2)
		mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
		setClaim(t, claims, c.change)
		_, err := x.Stage(ctx, stageReq(volA, boot1, auth(102, 1)))
		want(t, err, c.err, name+": repeated stage")
		want(t, x.Readopt(ctx, volA, auth(102, 2)), c.err, name+": readopt")
	}

	claims := memoryClaims(t, volA)
	x, fs := newHost(t, claims, "r0", 2)
	s := mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
	stop := errors.New("not revoked")
	want(t, x.Unstage(ctx, ref(volA, s), auth(102, 1), func(context.Context) error { return stop }), stop, "interrupted end")
	setClaim(t, claims, other)
	x = reopen(t, fs, claims, 110)
	want(t, x.Readopt(ctx, volA, auth(110, 1)), ErrClaimHeld, "readopt while closing")
}

func TestReadoptIsDurable(t *testing.T) {
	claims := memoryClaims(t, volA)
	x, fs := newHost(t, claims, "r0", 2)
	mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
	want(t, x.Readopt(t.Context(), volA, auth(102, 2)), nil, "readopt")
	fs.Crash()
	d, err := readRecords(t.Context(), fs)
	want(t, err, nil, "read")
	if d.Stages[0].Authority != auth(102, 2) {
		t.Fatalf("durable authority: %+v", d.Stages[0].Authority)
	}
	_, err = Open(t.Context(), fs, claims, tid(102))
	want(t, err, ErrStaleAuthority, "reused incarnation")
}

// A new record file of the same worker owns nothing of the old one, even when
// generation, view and boot agree, or when only an unproven stage is left.
func TestNewRecordStoreHoldsNoOldClaim(t *testing.T) {
	ctx := t.Context()
	claims := &lateClaims{MemoryClaims: memoryClaims(t, volA), hold: true}
	z, _ := newHost(t, claims, "r0", 9)
	_, err := z.Stage(ctx, stageReq(volA, boot1, auth(109, 1)))
	want(t, err, coord.ErrUnavailable, "lost claim write")
	x, _ := newHost(t, claims, "r0", 2)
	s := mustStage(t, x, stageReq(volA, boot1, auth(102, 1)))
	_, err = z.Stage(ctx, stageReq(volA, boot1, auth(109, 1)))
	want(t, err, ErrClaimMismatch, "same generation, other store")
	want(t, x.EndBoot(ctx, ref(volA, s), auth(102, 1), revoked), nil, "end boot")
	_, err = z.Stage(ctx, stageReq(volA, boot1, auth(109, 1)))
	want(t, err, ErrClaimMismatch, "only unproven left, other store")
}
