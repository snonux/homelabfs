package segment

import (
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func r5Promise(t *testing.T, seq uint64, exclusions int) []byte {
	t.Helper()
	r := originFixture()
	r.Sequence = seq
	p := record.TransitionPromise{Transition: id(9), PredecessorAuthority: record.Hash{1}, RegistryRevision: 1, Epoch: 2, Term: 1}
	for i := range exclusions {
		p.Exclusions = append(p.Exclusions, record.NormalRef{Stream: r.Stream, Sequence: uint64(i + 1), Creator: r.Creator, Kind: record.NormalRecoveryKind, SHA256: record.Hash{byte(i), byte(i >> 8)}})
	}
	r.Payload = p
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatalf("promise with %d exclusions: %v", exclusions, err)
	}
	return b
}

// Frames that come before an install, as many and as large as are taken, never
// use the room that open slots, checkpoints or the last release are owed.
func TestR5PreInstallKeepsOwed(t *testing.T) {
	taken, refused, withSlots, largest := 0, 0, 0, 0
	for seed := range uint64(400) {
		r := rand.New(rand.NewPCG(seed, 3))
		f := newAnchorFixture(t)
		f.limit = OriginLimits{Instance: Limits{Segments: 8 + r.IntN(40), Bytes: int64(32+r.IntN(400)) << 10}, Instances: 3 + r.IntN(5)}
		s := f.mustOpen(t)
		if err := s.ReserveRelease(f.ctx, nil); err != nil {
			continue
		}
		s.ExpectPeers([]record.UUID{id(41), id(42)})
		for n := r.IntN(120); n > 0; n-- {
			if _, err := s.Append(f.ctx, originFrame(t, s.next)); err != nil {
				break
			}
		}
		for i := range r.IntN(4) {
			o := openSlot{first: 1, owed: slotStep(1 + r.IntN(127)), size: int64(r.IntN(40)) << 10}
			ref := record.NormalRef{Sequence: uint64(i + 1)}
			s.slots[ref] = o
			if s.Reserve().Short {
				delete(s.slots, ref)
			}
		}
		if len(s.slots) > 0 {
			withSlots++
		}
		if r.IntN(2) == 0 {
			s.ExpectPeers(nil)
		}
		whole := func() bool {
			return s.owed().and(s.checkpointRoom(slotFrame{})).and(releaseFrames(1)).fits(s, s.sealFiles(), s.next-s.openFirst, s.openBytes)
		}
		for range 60 {
			before := whole()
			b := r5Promise(t, s.next, 1+r.IntN(1+r.IntN(200)))
			next := s.next
			_, err := s.Append(f.ctx, b)
			if err != nil {
				if !errors.Is(err, ErrNoRoom) || s.next != next {
					t.Fatalf("seed %d: %v", seed, err)
				}
				refused++
				continue
			}
			taken++
			largest = max(largest, len(b))
			if !whole() || s.Reserve().Short || !before {
				t.Fatalf("seed %d: a frame of %d bytes before the install took owed room (whole before: %v): %+v", seed, len(b), before, s.Reserve())
			}
		}
	}
	t.Logf("%d taken, %d refused, %d streams with open slots, largest %d bytes", taken, refused, withSlots, largest)
}

// How many of them a stream full of new work still takes.
func TestR5PreInstallCount(t *testing.T) {
	for _, c := range []struct {
		frames, instances int
	}{{24, 3}, {24, 6}, {8, 9}, {4096, 2}} {
		f := newAnchorFixture(t)
		f.limit = OriginLimits{Instance: Limits{Segments: c.frames, Bytes: 1 << 20}, Instances: c.instances}
		s := f.mustOpen(t)
		if err := s.ReserveRelease(f.ctx, nil); err != nil {
			t.Fatal(err)
		}
		s.ExpectPeers([]record.UUID{id(41), id(42)})
		if c.frames > 1000 {
			continue
		}
		f.fill(t, s)
		n := 0
		for ; ; n++ {
			if _, err := s.Append(f.ctx, r5Promise(t, s.next, 1)); err != nil {
				break
			}
		}
		after := s.Reserve()
		t.Logf("%dx%d: %d small frames behind new work, then refused; Short %v, checkpoints %d, one more checkpoint of a peer: %v", c.frames, c.instances, n, after.Short, after.Checkpoints, f.checkpoint(t, s, id(41)))
	}
}
