package normalnode

// Attacks of the independent review of the takeover without the disk of A (docs/reviews/REVIEW-ad5-lost-a.md), on the
// cures C1 to C4. A test with F and a number in its name fails until that finding is cured.

import (
	"math/rand/v2"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

func setBytes(s survey.Set) (n int64) {
	for _, raw := range s.Frames {
		n += int64(len(raw))
	}
	return n
}

// F4: a report may have a third of the room, and a node keeps three. The frame around each frame of the other report, and the
// names of earlier attempts, are in none of the thirds. So two reports that each pass do not fit together, and that is found
// at S2, when the authority is closed.
func TestReviewLostDiskF4TwoReportsThatEachFit(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	o := newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
	o.promise = s.promise
	other := o.seals().Set
	r := s.launch(nil)
	own, err := r.seal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	third := max(setBytes(own.Set), setBytes(other))
	r.mostReports, r.remembers = 3*third, nil
	if _, err := r.forward(t.Context(), other.Frames); err != nil {
		t.Errorf("own report %d bytes, the other %d, room for three of %d: %v", setBytes(own.Set), setBytes(other), third, err)
	}
}

// Whatever any reader can see at A, before a client heard of it, is on the disk of its origin. A reader watches A's visible
// cut as fast as it can, and at a random one B and C lose their power at that very moment. A's disk is never read. What was
// seen has to be in the view that B builds, and so has every write that a client was told of.
func TestReviewLostDiskWhatAReaderSawIsThere(t *testing.T) {
	var most, open, cuts uint64
	for seed := range uint64(16) {
		w := newLastWorld(t, 900+seed)
		a := w.nodes[roleA].r
		cl, err := a.roles.closureFor(a.hash)
		if err != nil {
			t.Fatal(err)
		}
		rng := rand.New(rand.NewPCG(seed, 77))
		at := 1 + rng.Uint64N(10)
		var seen uint64
		var reader sync.WaitGroup
		stop := make(chan struct{})
		reader.Go(func() {
			for seen < at {
				select {
				case <-stop:
					return
				default:
				}
				o, err := cl.view.Begin(t.Context())
				if err != nil {
					continue
				}
				if cut, err := o.Cut(); err == nil && cut != nil {
					seen = max(seen, cut.Slot.Serial)
				}
				_ = o.Close()
			}
			w.dead.Store(true) // the clients try nothing again
			w.journals[roleB].Crash()
			w.journals[roleC].Crash()
			for _, s := range w.net.b.sessions {
				for _, n := range w.nodes {
					go n.r.CloseSession(s)
				}
			}
		})
		w.works(6)
		close(stop)
		reader.Wait()
		b, c := w.reported()
		p := pairOfNodes(t, b, c)
		if _, err := p.exchange(b, c); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		p.givesUpA(w.authority)
		agreed, err := p.agrees(b, c)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		v, in := w.view(p.nodes[b.starts[0].Node], p.promise, agreed)
		through, _ := v.Through()
		if through < seen {
			t.Errorf("seed %d: a reader saw slot %d, and the successor ends at slot %d", seed, seen, through)
		}
		for _, s := range selection.Select(in.Survey).Cut {
			if s.Basis == selection.BasisClosedAbsence {
				open++
				if s.Serial <= seen {
					t.Errorf("seed %d: slot %d was seen, and has no effect", seed, s.Serial)
				}
			}
		}
		w.tells(contents(v.Inherited().Files))
		most, cuts = max(most, seen), cuts+through
	}
	t.Logf("%d slots, the highest that was seen is %d, %d open grants without effect", cuts, most, open)
	if most < 3 {
		t.Fatal("the reader saw too little")
	}
}
