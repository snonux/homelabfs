package segment

import (
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// pack writes frames of the given sizes one after the other, as Append does,
// and returns how many seals there are then.
func pack(l Limits, seals int, count uint64, used int64, sizes []int64) int {
	for _, size := range sizes {
		if count == uint64(l.Segments) || size > l.Bytes-used {
			seals, count, used = seals+1, 0, 0
		}
		count, used = count+1, used+size
	}
	return seals
}

// Whatever fits says yes to is written within the instance bound, in every
// order and of any size up to the bounds, and stays a yes on the way: the
// proof obligation of ReserveRelease, against the packing itself.
func TestDemandFitsIsSoundAndKept(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 9))
	yes, no, exact := 0, 0, 0
	for range 60000 {
		s := &OriginSource{instances: 1 + r.IntN(6), limit: Limits{Segments: 1 + r.IntN(8), Bytes: int64(10 + r.IntN(90))}}
		count := uint64(r.IntN(s.limit.Segments + 1))
		var used int64
		if count > 0 {
			used = int64(r.IntN(int(s.limit.Bytes) + 1))
		}
		seals := r.IntN(s.instances)
		var bounds []int64
		var d demand
		for range r.IntN(12) {
			b := 1 + r.Int64N(s.limit.Bytes)
			if r.IntN(2) == 0 {
				b = 1 + b/6
			}
			bounds, d = append(bounds, b), d.and(demand{1, b, b})
		}
		if !d.fits(s, seals, count, used) {
			no++
			continue
		}
		yes++
		if len(bounds) > 0 && pack(s.limit, seals, count, used, bounds) == s.instances-1 {
			exact++
		}
		for i := range bounds {
			size := bounds[i]
			if r.IntN(3) == 0 {
				size = 1 + r.Int64N(size)
			}
			if next := pack(s.limit, seals, count, used, []int64{size}); next != seals {
				seals, count, used = next, 1, size
			} else {
				count, used = count+1, used+size
			}
			var left demand
			for _, b := range bounds[i+1:] {
				left = left.and(demand{1, b, b})
			}
			if seals >= s.instances || !left.fits(s, seals, count, used) {
				t.Fatalf("%+v x %d: %v from %d on no longer fits", s.limit, s.instances, bounds, i)
			}
		}
	}
	if yes < 5000 || no < 5000 || exact < 500 {
		t.Fatalf("weak walk: %d yes, %d no, %d with nothing to spare", yes, no, exact)
	}
}

// Admits answers for the hard bound too, also without the reserve.
func TestAdmitsAtHardBound(t *testing.T) {
	f := newAnchorFixture(t)
	f.limit.Instances = 2
	s := f.mustOpen(t)
	f.append(t, s, 1, 5)
	b := originFrame(t, 6)
	if err := s.Admits(b); err != nil {
		t.Fatal(err)
	}
	f.append(t, s, 6, 6)
	b = originFrame(t, 7)
	if err := s.Admits(b); !errors.Is(err, ErrNoRoom) || !errors.Is(err, ErrLimit) {
		t.Fatalf("admits: %v", err)
	}
	if _, err := s.Append(f.ctx, b); !errors.Is(err, ErrNoRoom) || s.err != nil {
		t.Fatalf("append: %v, %v", err, s.err)
	}
}

// A source that an earlier append left torn says so, full or not: no trim can
// make room in it (review ib5 round 2, N1).
func TestTornSourceIsNotFull(t *testing.T) {
	for _, last := range []uint64{5, 6} { // room for one frame, or none
		f := newAnchorFixture(t)
		f.limit.Instances = 2
		s := f.mustOpen(t)
		f.append(t, s, 1, last)
		if err := s.ReserveRelease(f.ctx, []record.UUID{}); err == nil {
			t.Fatal("two instances of three frames cannot keep room")
		}
		torn := errors.New("torn")
		s.err = torn
		if err := s.Admits(originFrame(t, last+1)); !errors.Is(err, torn) || errors.Is(err, ErrNoRoom) {
			t.Fatalf("admits after %d: %v", last, err)
		}
		s.reserve = true
		if err := s.ExpectGrants(9); !errors.Is(err, torn) || errors.Is(err, ErrNoRoom) || s.expected != 0 {
			t.Fatalf("expect after %d: %v", last, err)
		}
	}
}

// Kinds that finish something without a counted slot come before new work.
func TestFinishingKinds(t *testing.T) {
	finishing := []uint16{record.TxnResultKind, record.TxnInstallKind, record.TxnViewBarrierKind, record.TxnCompleteKind, record.NormalRecoveryKind, record.NormalPartnerKeptKind, record.NormalSequencerJournalsKind}
	for _, kind := range finishing {
		if !finishesUncounted(kind) {
			t.Fatalf("kind %d", kind)
		}
	}
	for _, kind := range []uint16{record.NormalGrantKind, record.NormalBarrierKind, record.NormalFrontierKind, record.TxnBeginKind, record.TxnDecisionKind} {
		if finishesUncounted(kind) {
			t.Fatalf("kind %d", kind)
		}
	}
}
