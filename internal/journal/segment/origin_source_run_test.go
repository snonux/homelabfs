package segment

import (
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// phaseFrame is a frame of a run at n: an acceptance of a phase grant, with some
// dependencies, so that it has different sizes.
func phaseFrame(t *testing.T, n uint64, serial, phase, dependencies int) []byte {
	t.Helper()
	r := originFixture()
	grant := record.NormalRef{Stream: r.Stream, Sequence: uint64(serial), Creator: r.Creator, Kind: record.TxnClaimKind, SHA256: record.Hash{byte(serial), byte(serial >> 8), 1}}
	target := grant
	switch phase {
	case 2:
		target.Kind = record.NormalChoiceKind
	case 3:
		target.Kind = record.NormalResultKind
	}
	a := record.MemoryAcceptance{Grant: grant, Slot: record.OrderedSlot{Authority: record.Hash{1}, Sequencer: r.Creator, Serial: uint64(serial)}, Origin: journalOf(id(41), 6),
		Recipient: r.Creator, Phase: uint8(phase), Target: target}
	if phase > 1 {
		target.Stream, target.Creator = a.Origin, record.Launch{Node: a.Origin.Origin, Incarnation: id(42)}
		a.Target = target
		a.DurableThrough = target.Sequence
	}
	for i := range dependencies {
		d := target
		d.Sequence += uint64(i)
		a.Dependencies = append(a.Dependencies, d)
	}
	r.Sequence, r.Payload = n, a
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *anchorFixture) phase(t *testing.T, s *OriginSource, serial, phase, dependencies int) (int64, error) {
	t.Helper()
	b := phaseFrame(t, s.next, serial, phase, dependencies)
	admits := s.Admits(b)
	_, err := s.Append(f.ctx, b)
	if (err == nil) != (admits == nil) {
		t.Fatalf("admits %v, append %v", admits, err)
	}
	return int64(len(b)), err
}

// Whatever a stream holds and whatever else is written meanwhile, a run that got its room
// writes all of its frames, and the stream still takes the release that a trim needs. One
// that got none left nothing behind.
func TestARunHasItsRoomAtEachFillLevel(t *testing.T) {
	const slots, dependencies = 5, 12
	kept, refused := 0, 0
	for level := range uint64(70) {
		f, s := roomFixture(t, 3)
		r := rand.New(rand.NewPCG(level, 1)) //nolint:gosec // a seeded order
		peer := id(41)
		s.ExpectPeers([]record.UUID{peer})
		for s.next <= level {
			if _, err := s.Append(f.ctx, originFrame(t, s.next)); errors.Is(err, ErrNoRoom) {
				break
			} else if err != nil {
				t.Fatal(err)
			}
		}
		largest := int64(len(phaseFrame(t, 1<<40, slots, 3, dependencies)))
		before := s.Reserve()
		release, err := s.KeepRun(RunRoom{Frames: 3 * slots, Bytes: 3 * slots * largest, Largest: largest})
		if errors.Is(err, ErrNoRoom) {
			if refused++; s.Reserve() != before {
				t.Fatalf("level %d: a refusal changed %+v into %+v", level, before, s.Reserve())
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		kept++
		for serial := 1; serial <= slots; serial++ {
			for phase := 1; phase <= 3; phase++ {
				if r.IntN(2) == 0 {
					f.fillUp(t, s) // others take all that they may
				}
				if r.IntN(2) == 0 {
					_ = f.checkpoint(t, s, peer)
				}
				if _, err := f.phase(t, s, serial, phase, 1+r.IntN(dependencies)); err != nil {
					t.Fatalf("level %d: phase %d of slot %d: %v", level, phase, serial, err)
				}
			}
		}
		f.fillUp(t, s)
		f.frames[s.sealed[0].last] = f.read(t, originName(s.sealed[0].last))
		if _, err := s.AppendSpooled(f.ctx, f.releaseFrame(t, s.next, s.sealed[0].last, 0), "tmp-release"); err != nil {
			t.Fatalf("level %d: the trim's release: %v", level, err)
		}
		release()
	}
	if kept < 10 || refused < 10 {
		t.Fatalf("%d kept, %d refused", kept, refused)
	}
}

// The room is the run's alone, one run has it at a time, and its end gives back what is left.
func TestTheRoomOfARunEndsWithIt(t *testing.T) {
	f, s := roomFixture(t, 3)
	room := RunRoom{Frames: 10, Bytes: 20 << 10, Largest: 2 << 10}
	release, err := s.KeepRun(room)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.KeepRun(room); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("a second run beside it: %v", err)
	}
	f.fillUp(t, s)
	stop := s.next
	release()
	f.fillUp(t, s)
	if s.next != stop+10 {
		t.Fatalf("other work stopped at %d beside the run and at %d after it", stop, s.next)
	}

	f, s = roomFixture(t, 3)
	first, err := s.KeepRun(room)
	if err != nil {
		t.Fatal(err)
	}
	first()
	if _, err := s.KeepRun(room); err != nil {
		t.Fatal(err)
	}
	first() // late, and twice: the second run keeps its room
	f.fillUp(t, s)
	if s.next != stop {
		t.Fatalf("other work stopped at %d, not at %d", s.next, stop)
	}
	for serial := 1; serial <= 10; serial++ {
		if _, err := f.phase(t, s, serial, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	if s.run.demand != (demand{}) {
		t.Fatalf("after its last frame the run still has %+v", s.run.demand)
	}
	if f.fillUp(t, s); s.next != stop+10 {
		t.Fatalf("the run's end left room to others: %d, not %d", s.next, stop+10)
	}
}

// What no trim can help is said so, and a full stream is not taken for it.
func TestARunThatNeverFits(t *testing.T) {
	f, s := roomFixture(t, 3)
	fits := RunRoom{Frames: 10, Bytes: 10 << 10, Largest: 1 << 10}
	for name, c := range map[string]struct {
		room RunRoom
		want error
	}{
		"more frames than a trimmed stream has": {RunRoom{Frames: 40, Bytes: 40 << 10, Largest: 1 << 10}, ErrNeverFits},
		"more bytes":                            {RunRoom{Frames: 4, Bytes: 3 << 20, Largest: 1 << 20}, ErrNeverFits},
		"a frame larger than an instance":       {RunRoom{Frames: 1, Bytes: 1<<20 + 1, Largest: 1<<20 + 1}, ErrNeverFits},
	} {
		if _, err := s.KeepRun(c.room); !errors.Is(err, c.want) || errors.Is(err, ErrNoRoom) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, room := range map[string]RunRoom{"nothing": {}, "no bytes": {Frames: 1}, "a frame above the sum": {Frames: 1, Bytes: 1, Largest: 2}} {
		if _, err := s.KeepRun(room); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	f.fillUp(t, s)
	if _, err := s.KeepRun(fits); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("in a full stream: %v", err)
	}
	f.trimFirst(t, s)
	if err := s.Reopen(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.KeepRun(fits); err != nil {
		t.Fatalf("after a trim: %v", err)
	}

	plain := newAnchorFixture(t).mustOpen(t)
	if _, err := plain.KeepRun(fits); !errors.Is(err, ErrNeverFits) {
		t.Fatalf("a stream that holds nothing back: %v", err)
	}
}
