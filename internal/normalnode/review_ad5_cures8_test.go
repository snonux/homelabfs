package normalnode

// Independent review of the cures of T8a and T7 (task ad5; docs/reviews/REVIEW-ad5-t8.md, "The cures"). A test with C and
// a number in its name shows that finding: it fails until the finding is cured.

import (
	"errors"
	"os"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// back lets the disk of p answer again after its one failed sync.
func (p *power) back() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gone, p.at = false, 0
}

// One sync fails and the process lives. It asks again, now with success at the disk that failed, and is cut at each sync of
// the other one or at none. No later launch may have a mark, and a report that was given is given again.
func TestReviewCuresAFailedSyncAndARetryC1(t *testing.T) {
	for _, control := range []bool{true, false} {
		for first, more := 1, true; more; first++ {
			for cut := 0; ; cut++ {
				s := newSmall(t, vfs.Tear, vfs.Keep) // the journals; of the control directory every unsynced name goes
				var err error
				if s.control, err = vfs.NewSimulator(vfs.Config{Seed: 6, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose}); err != nil {
					t.Fatal(err)
				}
				p, q := &power{at: first}, &power{}
				r := s.launch(func(d *vfs.Simulator) segment.Backend {
					if (d == s.control) == control {
						p.Simulator = d
						return p
					}
					q.Simulator = d
					return q
				})
				r.current = s.empty.Journal
				if _, err := r.seal(t.Context()); err == nil {
					more = false
					break
				}
				p.back()
				if cut > 0 {
					q.mu.Lock()
					q.at = q.syncs + cut
					q.mu.Unlock()
				}
				given, err := r.seal(t.Context())
				s.crash()
				next, after := s.launch(nil).seal(t.Context())
				switch {
				case errors.Is(after, segment.ErrNotCutOff): // zeros in the cut frame: damage by the rule of hb5
				case after != nil:
					t.Errorf("control %v, failed sync %d, cut %d: %v", control, first, cut, after)
				case next.Set.Unknown():
					t.Errorf("control %v, failed sync %d, cut %d: %s", control, first, cut, next.Report.Disk.Mark)
				case err == nil && !slices.Equal(given.Set.Refs, next.Set.Refs):
					t.Errorf("control %v, failed sync %d, cut %d: another report than the one that was given", control, first, cut)
				}
				if cut > 0 && !q.gone { // it has no sync of that number
					break
				}
			}
		}
	}
}

// The bytes of reports have no bound of their own: a look holds them all in memory, also those that another node made.
func TestReviewCuresReportsHaveNoBoundC2(t *testing.T) {
	const most = 4096
	s := newSmall(t, vfs.Lose, vfs.Lose)
	var held int
	for k := range 12 { // of one attempt each
		other := newSmallOf(t, id(4), vfs.Lose, vfs.Lose)
		other.promise.Transition, other.promise.Epoch, other.promise.Term = id(byte(100+k)), other.promise.Epoch+uint64(k), other.promise.Term+uint64(k)
		s.promise = other.promise
		r := s.launch(nil)
		if _, err := r.seal(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := r.forward(t.Context(), other.seals().Set.Frames); err != nil {
			t.Fatal(err)
		}
	}
	r := s.launch(nil)
	r.most = most
	d, err := r.read(t.Context())
	if err != nil {
		t.Logf("refused: %v", err)
		return
	}
	for _, j := range d.disk.Journals {
		for _, raw := range j.Frames {
			held += len(raw)
		}
	}
	for _, x := range d.seals {
		for _, raw := range x.set.Frames {
			held += len(raw)
		}
	}
	if held > 4*most {
		t.Errorf("a look with a bound of %d bytes holds %d", most, held)
	}
}

// What the plan takes for one journal in one record is more than it is.
func TestReviewCuresTheRoomOfAFrontier(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	set := s.seals().Set
	c := set.Records[slices.IndexFunc(set.Records, func(r record.OriginCloseReport) bool { return len(r.Frontiers) > 0 })]
	size := func(n int) int {
		one := c.Frontiers[slices.IndexFunc(c.Frontiers, func(f record.NormalFrontier) bool { return len(f.Sources) > 0 })]
		more := c
		more.Frontiers = nil
		for k := range n {
			f := one
			f.Stream.Journal = fsapi.UUID{0x10, byte(k), 1}
			f.Sources = slices.Clone(one.Sources)
			f.Sources[0].Stream, f.Sources[0].Last.Stream = f.Stream, f.Stream
			more.Frontiers = append(more.Frontiers, f)
		}
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: set.Stream, Sequence: set.First, Operation: c.Promise.Transition, Creator: c.Reporter, Payload: more})
		if err != nil {
			t.Fatal(err)
		}
		return len(raw)
	}
	if none := size(0); none > recordRoom {
		t.Errorf("a record without a frontier has %d bytes, and the plan counts %d", none, recordRoom)
	} else {
		t.Logf("%d bytes without one", none)
	}
	if each := size(101) - size(100); each > frontierRoom {
		t.Errorf("a frontier has %d bytes, and the plan counts %d", each, frontierRoom)
	} else {
		t.Logf("%d bytes", each)
	}
}

// F1: a set-back control directory beside the damaged journal that alone knows of the promise. As long as etcd has the
// attempt or a later one, or does not answer, the floor does not complete. An etcd that forgot it too opens the authority.
func TestReviewCuresAForgottenPromise(t *testing.T) {
	setBack := func(t *testing.T) (*unopened, *reservedAt) {
		u := newUnopened(t)
		u.opens(65)
		before := t.TempDir()
		u.must(os.CopyFS(before, os.DirFS(u.cfg.ControlDir)))
		p := u.promiseBody(u.promise(5))
		u.promises(p)
		if _, err := u.n.sealReport(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		u.must(u.n.Close())
		own, err := EarlierStreams(t.Context(), segment.ReadOnly(u.disk), u.auth, id(2), record.UUID{})
		if err != nil {
			t.Fatal(err)
		}
		for _, stream := range own { // every one, so that nothing here has the promise
			for k := uint64(1); k <= 32; k++ {
				if _, err := os.Stat(u.at(stream, k)); err == nil {
					u.flip(u.at(stream, k))
				}
			}
		}
		u.must(os.RemoveAll(u.cfg.ControlDir))
		u.must(os.CopyFS(u.cfg.ControlDir, os.DirFS(before)))
		u.private()
		etcd := &reservedAt{attemptsOver: &attemptsOver{u.heldNode}, attempt: p.Transition, counters: 5}
		u.cfg.Replication.Takeover.Attempts = etcd
		return u, etcd
	}
	for name, edit := range map[string]func(*reservedAt){
		"the attempt":           func(*reservedAt) {},
		"a later one":           func(e *reservedAt) { e.attempt, e.counters = id(91), 6 },
		"etcd is away":          func(e *reservedAt) { e.err = errAway },
		"etcd is away, wrapped": func(e *reservedAt) { e.err = errors.Join(errAway, errors.New("x")) },
	} {
		t.Run(name, func(t *testing.T) {
			u, etcd := setBack(t)
			edit(etcd)
			n := u.startWith(u.disk)
			for range 3 {
				if err := n.completeFloor(t.Context(), u.auth); err == nil {
					t.Fatal("the floor is complete, and the promise forgotten:", n.promises.Shut(u.auth))
				}
				if err := n.promises.Closed(u.auth); err == nil {
					t.Fatal("the authority is open")
				}
			}
		})
	}
	t.Run("etcd is as old as the control directory", func(t *testing.T) {
		u, etcd := setBack(t)
		etcd.err = coord.ErrNotFound
		n := u.startWith(u.disk)
		if err := n.completeFloor(t.Context(), u.auth); err != nil {
			t.Fatal(err)
		}
		if err := n.promises.Closed(u.auth); err != nil {
			t.Fatal("something still knows of it:", err)
		} // the authority is open again. Only the text can say so: finding C4
	})
}

// Two ledgers of one history. The union is the same from both sides, has all of both, takes nothing twice and refuses bytes
// that are no ledger.
func TestReviewCuresUnite(t *testing.T) {
	w, disks, k := endedHistory(t, 948)
	in := w.input(disks, k)
	v := built(t, in)
	a, b := v.Inherited(), v.Inherited()
	x, y := fsapi.UUID{0xfe, 1}, fsapi.UUID{0xfe, 2}
	object := a.Allocations[0].Object
	object.Allocation = fsapi.UUID{0xfe, 3}
	a.Identities = append([]logicalview.RecoveryIdentity{{ID: x, State: 2}}, a.Identities...)
	b.Identities = append(slices.Clone(b.Identities), logicalview.RecoveryIdentity{ID: y, State: 3})
	b.Used = append(slices.Clone(b.Used), object)
	b.Allocations = append(slices.Clone(b.Allocations), logicalview.RecoveryAllocation{Object: object, Claim: y})
	ab, err := a.Unite(b, in.Limits)
	if err != nil {
		t.Fatal(err)
	}
	ba, err := b.Unite(a, in.Limits)
	if err != nil || ab.LedgerHash() != ba.LedgerHash() {
		t.Fatal("the two sides differ", err)
	}
	if again, err := ab.Unite(b, in.Limits); err != nil || again.LedgerHash() != ab.LedgerHash() {
		t.Fatal("not the same again", err)
	}
	for _, id := range []fsapi.UUID{x, y} {
		if !slices.Contains(ab.Identities, logicalview.RecoveryIdentity{ID: id, State: 3}) {
			t.Errorf("%v is not retired", id)
		}
	}
	history, _ := v.Parts()
	for what, edit := range map[string]func(*logicalview.Inherited){
		"an ID of zeros": func(o *logicalview.Inherited) {
			o.Identities = append(slices.Clone(o.Identities), logicalview.RecoveryIdentity{State: 3})
		},
		"an object of nobody's ID": func(o *logicalview.Inherited) {
			o.Allocations = append(slices.Clone(o.Allocations), logicalview.RecoveryAllocation{Object: object, Claim: fsapi.UUID{0xfe, 9}})
		},
		"an object that was there before": func(o *logicalview.Inherited) {
			o.Allocations = slices.DeleteFunc(slices.Clone(o.Allocations), func(e logicalview.RecoveryAllocation) bool { return e.Object == a.Allocations[0].Object })
		},
		"an object of zeros": func(o *logicalview.Inherited) { o.Used = append(slices.Clone(o.Used), fsapi.ObjectID{}) },
	} {
		other := v.Inherited()
		edit(&other)
		if _, err := v.Unite(history, other, in.Limits); err == nil {
			t.Errorf("%s is taken", what)
		}
	}
	united, err := v.Unite(history, b, in.Limits)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range v.Inherited().Identities { // what a client was told stays
		one, ok, err := v.Answer(t.Context(), e.ID)
		two, also, err2 := united.Answer(t.Context(), e.ID)
		if ok != also || (err == nil) != (err2 == nil) || one.NoEffect != two.NoEffect {
			t.Errorf("%v: %v and %v", e.ID, one, two)
		}
	}
	w.succeeds(united, in)
}

// A seal of an attempt that is over is held against the disk in whichever journal the loss is, and a later whole report does
// not hide it.
func TestReviewCuresASetBackBehindALaterSeal(t *testing.T) {
	s := newSmall(t, vfs.Lose, vfs.Lose)
	s.seals()
	s.nextAttempt()
	s.seals()
	last := s.at(s.work, 4)
	reviewT8Must(t, s.disk.Unlink(t.Context(), last))
	out, err := s.launch(nil).seal(t.Context())
	if err == nil && !out.Set.Unknown() {
		t.Fatal("a frame is gone behind a whole report")
	}
	if !errors.Is(err, survey.ErrBroken) {
		t.Logf("%v, %v", err, out.Report.Disk.Mark)
	}
	s.promise.Transition, s.promise.Epoch = id(212), s.promise.Epoch+1
	if out := s.seals(); !out.Set.Unknown() {
		t.Fatal("no mark for the attempt after it")
	}
}
