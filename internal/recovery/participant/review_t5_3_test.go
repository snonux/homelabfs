package participant

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of ad5-t5-cures, c0eff55d (third part of REVIEW-ad5-t5-2.md on ad5-review-t5-2). A test named "Shows"
// passes while its finding is open; the others of the findings were turned round with the cure.

// onePredecessor is a request with one predecessor and a promise of n exclusions.
func onePredecessor(t testing.TB, step uint16, to record.Launch, a record.NormalAuthority, attempt byte, revision, counter uint64, n int) Request {
	t.Helper()
	p := record.TransitionPromise{Transition: id(attempt), PredecessorAuthority: hashOf(t, a), RegistryRevision: revision, Epoch: counter, Term: counter}
	for seq := range n {
		p.Exclusions = append(p.Exclusions, ref(nodeA, uint64(seq+1)))
	}
	b, err := record.EncodeTransitionPromise(p)
	if err != nil {
		t.Fatal(err)
	}
	r := attemptAt(t, attempt, step, to, counter)
	r.Closes = []Close{{Predecessor: p.PredecessorAuthority, Promise: b}}
	return r
}

// Finding 5. REFUSED(registry-revision) is said to be for good. Etcd holds the attempt's own grant (from Allocate or Activate; the
// reservation of D2 writes none). The next start of the node writes it as a counter floor, and the row for that floor looks at the revision
// too: the same promise stays refused.
func TestReviewT53NeverIsNotTakenBackAfterARestart(t *testing.T) {
	first, later, a := launch(nodeC, life1), launch(nodeC, life2), authority(0x20)
	disk, grants := newDisk(t, 1, vfs.Lose), &etcd{epoch: map[byte]uint64{}}
	d, _ := startOver(t, disk, first, grants, a)
	handle(t, d, onePredecessor(t, StepPromise, first, a, 8, 4, 2, 1))
	grants.epoch[0x20] = 5 // a grant for attempt 9
	_, err := d.node.Handle(t.Context(), onePredecessor(t, StepPromise, first, a, 9, 3, 5, 1))
	var why *Refusal
	if !errors.As(err, &why) || why.Reason != ReasonRevision {
		t.Fatalf("%v", err)
	}
	d, states := startOver(t, disk, later, grants, a)
	for _, step := range []uint16{StepPromise, StepRights} {
		why = nil
		_, err = d.ask(t.Context(), onePredecessor(t, step, later, a, 9, 3, 5, 1))
		if !errors.Is(err, ErrNever) || !errors.As(err, &why) || why.Reason != ReasonRevision || why.Epoch != 5 {
			t.Fatalf("start %v, then step %d: %v", states, step, err)
		}
	}
}

type badGrant struct{ err error }

func (b badGrant) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, b.err
}

// Finding 6. ErrNotYet means that etcd is away. What etcd refuses, and a damaged record, has another name, as it does not pass by itself;
// also when the start of the node met it, and the floor is incomplete for that reason.
func TestReviewT53ADeniedGrantIsNoWait(t *testing.T) {
	first, a := launch(nodeC, life1), authority(0x20)
	pr, err := record.DecodeTransitionPromise(onePredecessor(t, StepPromise, first, a, 9, 3, 5, 1).Closes[0].Promise)
	if err != nil {
		t.Fatal(err)
	}
	for g, want := range map[error]error{coord.ErrDenied: promise.ErrGrantDenied, errors.New("damaged"): promise.ErrGrantUnreadable, coord.ErrUnavailable: ErrNotYet} {
		for _, incomplete := range []bool{false, true} {
			grants := &etcd{epoch: map[byte]uint64{0x20: 5}, down: incomplete}
			d, _ := startOver(t, newDisk(t, 1, vfs.Lose), first, grants, a)
			if incomplete {
				_, _ = d.promises.Startup(t.Context(), promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(0x20)}, nil, badGrant{g})
			}
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: d.rights[0].Domain(), Predecessor: a, Store: d.promises, Grants: badGrant{g}, Flush: granted(0)})
			if err != nil {
				t.Fatal(err)
			}
			res := Result{Predecessor: hashOf(t, a), Outcome: Done}
			err = keepPromise(t.Context(), Closure{Authority: a, Rights: []*fence.Participant{p}}, pr, &res)
			if !errors.Is(err, want) || errors.Is(err, ErrNotYet) != (want == ErrNotYet) || errors.Is(err, ErrNever) {
				t.Fatalf("%v, incomplete %v: %v", g, incomplete, err)
			}
		}
	}
}

// Finding 7. Two predecessors of one request share a volume. The first promise would be kept and make the second a conflict that the
// size check did not see. Every step refuses such a request before any effect; each predecessor alone is answered.
func TestReviewT53NoConflictWithinOneRequest(t *testing.T) {
	first := launch(nodeC, life1)
	x, y := authority(0x20), authority(0x20)
	y.ManifestVersion = 2
	for _, step := range []uint16{StepGate, StepPreserve, StepPromise, StepRights} {
		d, _ := startOver(t, newDisk(t, 1, vfs.Lose), first, &etcd{}, x, y)
		open := d.open()
		r := onePredecessor(t, step, first, x, 9, 3, 5, 2400)
		r.Closes = append(r.Closes, onePredecessor(t, step, first, y, 9, 3, 5, 2400).Closes...)
		if string(r.Closes[0].Predecessor[:]) > string(r.Closes[1].Predecessor[:]) {
			r.Closes[0], r.Closes[1] = r.Closes[1], r.Closes[0]
		}
		if !hasPromise(step) {
			r.Closes[0].Promise, r.Closes[1].Promise = nil, nil
		}
		for range 2 {
			_, err := d.node.Handle(t.Context(), r)
			var why *Refusal
			if !errors.Is(err, ErrNever) || !errors.As(err, &why) || why.Reason != ReasonSharedVolume || why.Predecessor != r.Closes[1].Predecessor {
				t.Fatalf("step %d: %v", step, err)
			}
		}
		if d.promises.Closed(x) != nil || d.promises.Closed(y) != nil || open == 0 || d.open() != open || d.ledger.calls != 0 {
			t.Fatalf("step %d: an effect: %d of %d open", step, d.open(), open)
		}
		r.Closes = r.Closes[:1]
		handle(t, d, r)
	}
}

// What held: etcd is away when the node starts. No right is stopped for that: it is refused until the floor is complete, and
// admitted then. With an older copy of the promises the grant decides, and what it closes stays closed.
func TestReviewT53EtcdAwayAtTheStartStopsNothing(t *testing.T) {
	for _, reserved := range []uint64{0, 1, 5} {
		self, a := launch(nodeA, life1), authority(0x20)
		grants := &etcd{epoch: map[byte]uint64{0x20: reserved}, down: true}
		d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, grants, a)
		if d.open() != 0 {
			t.Fatal("open without a floor")
		}
		grants.down = false
		if _, err := d.promises.Startup(t.Context(), promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(0x20)}, nil, grants); err != nil {
			t.Fatal(err)
		}
		closed := reserved > a.Volumes[0].Epoch
		if closed != (d.open() == 0) || closed != (d.promises.Closed(a) != nil) {
			t.Fatalf("reserved %d: %d open", reserved, d.open())
		}
	}
}

// What held: the floor rises, fails or is retired while rights admit without a pause, by a promise that this right does not see. From
// the moment that the promise is answered nothing new is admitted; what was admitted before is not waited for (its own C2 does that).
func TestReviewT53TheFloorMovesUnderAdmittedWork(t *testing.T) {
	inFlight := 0
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 3))
		self, x, y := launch(nodeA, life1), authority(0x20), authority(0x20)
		y.ManifestVersion = 2
		d, _ := startOver(t, newDisk(t, seed, vfs.Lose), self, &etcd{}, x, y)
		answered, stop := make(chan struct{}), make(chan struct{})
		bad := make(chan error, 1)
		go func() {
			defer close(bad)
			for {
				after := false
				select {
				case <-stop:
					return
				case <-answered:
					after = true
				default:
				}
				if done, err := d.rights[0].Admit(); err == nil {
					done()
					if after {
						bad <- errors.New("admitted after the promise was answered")
						return
					}
				}
			}
		}()
		done, err := d.rights[0].Admit()
		if err != nil {
			t.Fatal(err)
		}
		handle(t, d, onePredecessor(t, []uint16{StepPromise, StepRights}[rng.IntN(2)], self, y, 9, 3, 5, 1))
		close(answered)
		inFlight++
		done()
		for range 200 {
			if done, err := d.rights[0].Admit(); err == nil {
				done()
				t.Fatal("open")
			}
		}
		close(stop)
		if err := <-bad; err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d times another authority's step was answered beside admitted work", inFlight)
}

// What held: the directory of another version stops an older build before it answers, also after a power cut and whatever else is
// there, and the older build answers again as soon as only its own directory is there. Nothing in v1 is changed by it.
func TestReviewT53AnotherVersionBesideThisOne(t *testing.T) {
	self := launch(nodeC, life1)
	for name, newer := range map[string]bool{"participant-v2": true, "participant-v0": true, "participant-v01": true, "participant-v18446744073709551615": true,
		"participant-v2.tmp": false, "participant-v": false, "participant-V2": false} {
		disk := newDisk(t, 1, vfs.Lose)
		d := start(t, disk, self)
		before := handle(t, d, requestTo(t, StepRights, self))
		if err := disk.Mkdir(t.Context(), name, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := disk.SyncDir(t.Context(), "."); err != nil {
			t.Fatal(err)
		}
		disk.Crash()
		_, err := openNext(t, disk, self.Node)
		if newer != errors.Is(err, ErrNewer) {
			t.Errorf("%s: %v", name, err)
		}
		if newer {
			continue
		}
		d = start(t, disk, self)
		if after := handle(t, d, requestTo(t, StepRights, self)); len(after.Results) != len(before.Results) {
			t.Errorf("%s: another answer", name)
		}
	}
}

// For finding 5: the revision that the node keeps does not fall, so a third attempt between the two revisions stays refused too,
// and one with the kept revision is taken. No authority is opened by any of it.
func TestReviewT53NeitherTheRevisionNorTheFloorFalls(t *testing.T) {
	a, grants := authority(0x20), &etcd{epoch: map[byte]uint64{}}
	disk := newDisk(t, 1, vfs.Lose)
	first, later := launch(nodeC, life1), launch(nodeC, life2)
	d, _ := startOver(t, disk, first, grants, a)
	handle(t, d, onePredecessor(t, StepPromise, first, a, 8, 4, 2, 1))
	grants.epoch[0x20] = 5
	d, _ = startOver(t, disk, later, grants, a)
	kept := func(counter uint64) {
		t.Helper()
		f, err := d.promises.Floor(promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(0x20)})
		if err != nil {
			t.Fatal(err)
		}
		if e, n := f.Effective(); e != counter || n != counter || f.Promise.RegistryRevision != 4 || d.promises.Closed(a) == nil || d.open() != 0 {
			t.Fatalf("floor %d,%d, revision %d, %d open", e, n, f.Promise.RegistryRevision, d.open())
		}
	}
	for i, counter := range []uint64{5, 6} { // at the counter floor, and above it
		if _, err := d.ask(t.Context(), onePredecessor(t, StepPromise, later, a, byte(9+i), 3, counter, 1)); !errors.Is(err, ErrNever) {
			t.Fatal(err)
		}
		kept(5)
	}
	handle(t, d, onePredecessor(t, StepPromise, later, a, 11, 4, 6, 1))
	kept(6)
}

// What held: C1 of the largest size that is taken is followed by a C2 that fits, also when the floor rises or the node starts again between them,
// whatever the outcome.
func TestReviewT53SizeOfC2BehindC1(t *testing.T) {
	const most = 5850 - (1<<20-maxRecordBytes+record.NormalRefSize-1)/record.NormalRefSize // 5850 at the limit of 1 MiB, less what T6 took off
	for _, between := range []string{"restart", "higher floor"} {
		x, z := authority(0x20), authority(0x30)
		disk, self := newDisk(t, 1, vfs.Lose), launch(nodeA, life1)
		d, _ := startOver(t, disk, self, &etcd{}, x, z)
		request := func(step uint16, to record.Launch) Request {
			r := onePredecessor(t, step, to, x, 9, 3, 5, 4096)
			r.Closes = append(r.Closes, onePredecessor(t, step, to, z, 9, 3, 5, most-4096).Closes...)
			if string(r.Closes[0].Predecessor[:]) > string(r.Closes[1].Predecessor[:]) {
				r.Closes[0], r.Closes[1] = r.Closes[1], r.Closes[0]
			}
			return r
		}
		handle(t, d, request(StepPromise, self))
		switch between {
		case "restart":
			self = launch(nodeA, life2)
			d, _ = startOver(t, disk, self, &etcd{}, x, z)
		case "higher floor":
			handle(t, d, onePredecessor(t, StepPromise, self, x, 7, 3, 8, 4096))
		}
		got := handle(t, d, request(StepRights, self))
		t.Logf("%s: %d and %d", between, got.Results[0].Outcome, got.Results[1].Outcome)
	}
}

// Finding 8. Whoever closes a right by Close itself, as a view at C3 will, hears the name of the refusal and the floor. It is no
// error, which the controller takes for silence, and not the refusal of a mounted view, which wants a fence.
func TestReviewT53CloseNamesALowRevision(t *testing.T) {
	first, a := launch(nodeC, life1), authority(0x20)
	d, _ := startOver(t, newDisk(t, 1, vfs.Lose), first, &etcd{}, a)
	handle(t, d, onePredecessor(t, StepPromise, first, a, 8, 4, 2, 1))
	pr, err := record.DecodeTransitionPromise(onePredecessor(t, StepPromise, first, a, 9, 3, 5, 1).Closes[0].Promise)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := d.rights[0].Close(t.Context(), pr)
	if err != nil || reply.Answer != fence.AnswerLowRevision || reply.Epoch != 2 || reply.Term != 2 || len(reply.Promise) != 0 {
		t.Fatalf("%+v, %v", reply, err)
	}
}
