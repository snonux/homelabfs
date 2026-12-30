package normalnode

// Attacks of the independent review of the takeover without the disk of A (docs/reviews/REVIEW-ad5-lost-a.md), on the
// cures C1 to C4. F and a number in the name of a test is the finding that it showed; it is cured.

import (
	"context"
	"errors"
	"math/rand/v2"
	"path"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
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
// names of earlier attempts, were in none of the thirds. So two reports that each passed did not fit together, and that was
// found at S2, when the authority is closed. Now neither counts there, nor is a report counted three times whose seal a try
// before had kept.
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
	for try := range 2 { // the second one finds it all on the disk
		if _, err := r.forward(t.Context(), other.Frames); err != nil {
			t.Fatalf("own report %d bytes, the other %d, room for three of %d, try %d: %v", setBytes(own.Set), setBytes(other), third, try, err)
		}
		r.remembers = nil
	}
	s = newSmall(t, vfs.Lose, vfs.Lose)
	s.promise = o.promise
	r = s.launch(nil)
	d, _, err := r.standing(t.Context())
	if !errors.Is(err, errNoReport) {
		t.Fatal(err)
	}
	if _, err := r.sealAnew(t.Context(), d); err != nil { // and here the append fails
		t.Fatal(err)
	}
	r.mostReports = 3 * third
	if _, err := r.seal(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.forward(t.Context(), other.Frames); err != nil {
		t.Fatalf("behind a seal that was there: %v", err)
	}
}

// liar is a disk whose sync of a directory fails once and then succeeds without having written, as some file systems do. What
// is renamed into the directory after that goes with the next sync.
type liar struct {
	*vfs.Simulator
	dir   string
	at    int // the sync of dir that fails
	syncs int
	lies  bool
}

func (l *liar) SyncDir(ctx context.Context, name string) error {
	if name != l.dir {
		return l.Simulator.SyncDir(ctx, name)
	}
	if l.syncs++; l.syncs == l.at {
		l.lies = true
		return errors.New("one sync failed")
	}
	if l.lies {
		return nil
	}
	return l.Simulator.SyncDir(ctx, name)
}

func (l *liar) Rename(ctx context.Context, from, to string) error {
	l.lies = l.lies && path.Dir(to) != l.dir
	return l.Simulator.Rename(ctx, from, to)
}

// F7: the sync of the seal failed, and the next one says that all is well. Then the seal could still go with the power, and a
// later launch found the report without it. So a repeat writes it under a new name. The same for what S5 keeps.
func TestReviewLostDiskF7ASyncThatSaysYesAfterItFailed(t *testing.T) {
	for at := 1; at <= 3; at++ {
		s := newSmall(t, vfs.Lose, vfs.Lose)
		l := &liar{Simulator: s.control, dir: reportSeals{attempt: s.promise.Transition}.dir(), at: at}
		keep := func(do func(reportSeals) error) {
			t.Helper()
			if err := do(reportSeals{l, s.promise.Transition}); err != nil {
				if err = do(reportSeals{l, s.promise.Transition}); err != nil {
					t.Fatal(at, err)
				}
			}
			s.crash()
		}
		r := s.launch(func(d *vfs.Simulator) segment.Backend {
			if d == s.control {
				return l
			}
			return d
		})
		keep(func(reportSeals) error {
			d, _, err := r.standing(t.Context())
			if errors.Is(err, errNoReport) {
				_, err = r.sealAnew(t.Context(), d)
			}
			return err
		})
		if names, err := namesIn(t.Context(), s.control, l.dir); err != nil || !slices.Contains(names, r.self.Incarnation.String()+sealSuffix) {
			t.Fatalf("sync %d failed, and the seal is gone: %v, %v", at, names, err)
		}
		l.syncs, l.lies = 0, false
		keep(func(all reportSeals) error { return all.keepSaid(t.Context(), id(4), record.ReportSaid{Selected: 3}) })
		if said, err := (reportSeals{s.control, s.promise.Transition}).said(t.Context(), id(4)); err != nil || said.Selected != 3 {
			t.Fatalf("sync %d failed, and what S5 keeps is gone: %+v, %v", at, said, err)
		}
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
