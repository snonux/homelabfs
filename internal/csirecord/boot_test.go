package csirecord

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

// TestOtherBootChangesNothing: a call from another guest boot than the stage's
// is refused before any record or claim changes and before any revocation. The
// same call from the stage's own boot works, and once the generation has ended
// a repeat from any boot is the usual no-op.
func TestOtherBootChangesNothing(t *testing.T) {
	a := auth(102, 1)
	type world struct {
		x       *Store
		stage   uint64
		pub     uint64
		revokes int
	}
	revoke := func(w *world) func(context.Context) error {
		return func(context.Context) error { w.revokes++; return nil }
	}
	publication := func(w *world, boot ID) PublishRequest {
		r := pubReq(volA, w.stage, "p1", a)
		r.StageRef = refBoot(volA, boot, w.stage)
		return r
	}
	for name, c := range map[string]struct {
		published bool
		repeats   bool // the call ends its generation, so a repeat is a no-op
		call      func(*world, ID) error
	}{
		"Unstage": {false, true, func(w *world, boot ID) error {
			return w.x.Unstage(t.Context(), refBoot(volA, boot, w.stage), a, revoke(w))
		}},
		"EndBoot": {true, true, func(w *world, boot ID) error {
			return w.x.EndBoot(t.Context(), refBoot(volA, boot, w.stage), a, revoke(w))
		}},
		"Unpublish": {true, true, func(w *world, boot ID) error {
			return w.x.Unpublish(t.Context(), publication(w, boot), w.pub)
		}},
		"Publish": {false, false, func(w *world, boot ID) error {
			_, err := w.x.Publish(t.Context(), publication(w, boot))
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			claims := memoryClaims(t, volA)
			w := &world{}
			w.x, _ = newHost(t, claims, "r0", 2)
			w.stage = mustStage(t, w.x, stageReq(volA, boot1, a))
			if c.published {
				w.pub = mustPublish(t, w.x, pubReq(volA, w.stage, "p1", a))
			}
			records, claim := w.x.Stages(), mustClaim(t, claims, volA)
			want(t, c.call(w, boot2), ErrOtherBoot, "other boot")
			if !reflect.DeepEqual(records, w.x.Stages()) || !reflect.DeepEqual(claim, mustClaim(t, claims, volA)) || w.revokes != 0 {
				t.Fatalf("changed: %+v, %+v, %d revocations", w.x.Stages(), mustClaim(t, claims, volA), w.revokes)
			}
			want(t, c.call(w, boot1), nil, "own boot")
			if reflect.DeepEqual(records, w.x.Stages()) {
				t.Fatal("the own boot's call did nothing")
			}
			if c.repeats {
				records = w.x.Stages()
				want(t, c.call(w, boot2), nil, "repeat from another boot")
				if !reflect.DeepEqual(records, w.x.Stages()) {
					t.Fatal("the repeat changed something")
				}
			}
		})
	}
}

// TestInterruptedUnstageAfterReboot: the unmount was proved before the guest
// went away. The new boot cannot finish it, and it is no reboot any more; the
// host finishes it under the boot that the record names.
func TestInterruptedUnstageAfterReboot(t *testing.T) {
	ctx := t.Context()
	claims := memoryClaims(t, volA)
	x, _ := newHost(t, claims, "r0", 2)
	a := auth(102, 1)
	s := mustStage(t, x, stageReq(volA, boot1, a))
	stop := errors.New("not revoked")
	want(t, x.Unstage(ctx, ref(volA, s), a, func(context.Context) error { return stop }), stop, "interrupted unstage")
	want(t, x.Unstage(ctx, refBoot(volA, boot2, s), a, revoked), ErrOtherBoot, "new boot")
	want(t, x.EndBoot(ctx, ref(volA, s), a, revoked), ErrEnding, "end boot")
	cur, _ := x.Current(volA)
	want(t, x.Unstage(ctx, refBoot(volA, cur.Boot, cur.Generation), a, revoked), nil, "the host finishes it")
	if c := mustClaim(t, claims, volA); c.Worker != "" {
		t.Fatalf("claim: %+v", c)
	}
}

// TestLateCallFromTheOldBoot: once the next boot has its own stage, a late call
// for the retired one is still a no-op, not a refusal.
func TestLateCallFromTheOldBoot(t *testing.T) {
	ctx := t.Context()
	x, _ := newHost(t, memoryClaims(t, volA), "r0", 2)
	a := auth(102, 1)
	s := mustStage(t, x, stageReq(volA, boot1, a))
	g := mustPublish(t, x, pubReq(volA, s, "p1", a))
	want(t, x.EndBoot(ctx, ref(volA, s), a, revoked), nil, "end boot")
	mustStage(t, x, stageReq(volA, boot2, a))
	before := x.Stages()
	touched := func(context.Context) error { t.Error("revoked"); return nil }
	want(t, x.Unpublish(ctx, pubReq(volA, s, "p1", a), g), nil, "late unpublish")
	want(t, x.Unstage(ctx, ref(volA, s), a, touched), nil, "late unstage")
	want(t, x.EndBoot(ctx, ref(volA, s), a, touched), nil, "late end boot")
	if !reflect.DeepEqual(before, x.Stages()) {
		t.Fatalf("stages: %+v", x.Stages())
	}
	want(t, refBoot(volA, ID{}, s).Check(), ErrInvalid, "no boot")
}
