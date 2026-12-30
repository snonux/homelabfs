package segment

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of the look that goes on (docs/reviews/REVIEW-ad5-lost-a.md, "The look that goes on").

// Looks of random length beside random changes of the directory: frames that come, a last frame that is cut and written again
// with other bytes, a frame that is replaced by another valid one of the same size, a seal that goes and comes back. Behind
// each change the look that goes on has to say what one that begins anew says, in its error too.
func TestReviewLooksBesideAnyChange(t *testing.T) {
	other := func(n uint64, by byte) []byte { // whole, of the same size, other bytes
		r := originFixture()
		r.Sequence = n
		r.Operation[0] ^= by
		r.Payload = record.NormalFrontier{Stream: r.Stream, Received: n - 1, Durable: n - 1}
		b, err := record.EncodeNormal(r)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	parts, whole, refused := 0, 0, 0
	for seed := range uint64(400) {
		r := rand.New(rand.NewPCG(seed, 11))
		sim, last := keepAll(t), 3+r.Uint64N(6)
		stream := ownDisk(t, sim, last, "", nil)
		dir, l := OriginDirectory(stream)+"/", anyAge()
		put := func(name string, raw []byte) {
			_ = sim.Unlink(t.Context(), dir+name)
			writeRaw(t, sim, dir+name, raw)
		}
		for range 25 {
			switch n := 2 + r.Uint64N(last-1); r.IntN(9) {
			case 0: // regrown to the same end, with other bytes
				put(originName(last), other(last, byte(1+r.IntN(3))))
			case 1:
				put(originName(n), other(n, byte(1+r.IntN(3))))
			case 2:
				put(originName(n), originFrame(t, n))
			case 3:
				put(originName(last), originFrame(t, last)[:40+r.IntN(60)])
			case 4:
				_ = sim.Unlink(t.Context(), dir+originSealName(0))
			}
			ctx, cancel := context.WithCancel(t.Context())
			got, end, err := l.Look(ctx, &opensLeft{Backend: sim, left: 1 + r.IntN(12), cancel: cancel}, stream, rollLimit(2))
			over := ctx.Err() != nil
			cancel()
			if over {
				parts++
				continue
			}
			want, wantEnd, wantErr := LookAtOriginSource(t.Context(), sim, stream, rollLimit(2))
			if (err == nil) != (wantErr == nil) || (end == nil) != (wantEnd == nil) || err != nil && err.Error() != wantErr.Error() {
				t.Fatalf("seed %d: it goes on %v %+v, anew %v %+v", seed, err, end, wantErr, wantEnd)
			}
			if err != nil {
				refused++
				continue
			}
			whole++
			if got.next != want.next || got.first != want.first || string(got.openHash.Sum(nil)) != string(want.openHash.Sum(nil)) || len(got.sealed) != len(want.sealed) {
				t.Fatalf("seed %d: %+v, not %+v", seed, got, want)
			}
		}
	}
	t.Logf("%d looks were too short, %d whole, %d refused", parts, whole, refused)
	if parts < 100 || whole < 100 || refused < 100 {
		t.Fatal("too few of one kind, which shows little")
	}
}

// The age is counted from the begin of the look that verified the first of it, also if that took many looks: nothing is a day old
// because each look added a bit.
func TestReviewTheAgeIsThatOfTheOldestLook(t *testing.T) {
	sim, now := keepAll(t), time.Unix(1000, 0)
	stream := ownDisk(t, sim, 7, "", nil)
	l := &OriginLooks{Age: time.Hour, Now: func() time.Time { return now }}
	look := func(opens int) *OriginSource {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s, _, _ := l.Look(ctx, &opensLeft{Backend: sim, left: opens, cancel: cancel}, stream, rollLimit(2))
		return s
	}
	if look(3) != nil {
		t.Fatal("one look is enough")
	}
	now = now.Add(time.Hour - 1)
	s := look(100)
	if s == nil || look(0) != s {
		t.Fatal("it is no hour old")
	}
	if now = now.Add(1); look(3) != nil {
		t.Fatal("its first frame was verified an hour ago")
	}
}
