package participant

// Independent review of T6 slice 6d, who may ask (docs/spec/Takeover/12-participant-messages.md).
// A test with "Shows" in its name passes while its finding is open. See REVIEW-ad5-t6-2.md.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	registry "git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// contest is an etcd in which attempts supersede each other, as coord.Reserve does it: all
// reservations at once, and higher counters each time. A read may be told from a member that is
// behind by lag attempts, which a linearizable read never is.
type contest struct {
	mu       sync.Mutex
	attempts []coord.Attempt // the last one holds every reservation
	lag      int
	away     bool
	reading  func() // before a reservation is told, without the lock
}

func (e *contest) reserve(t testing.TB, attempt record.UUID, by record.Launch) (counter uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	counter = uint64(len(e.attempts)) + 2
	a := coord.Attempt{Attempt: attempt, Trigger: coord.TriggerSequencer, Controller: coord.Launch{Node: by.Node, Incarnation: by.Incarnation}}
	for _, v := range []byte{0x20, 0x30} {
		h := hashOf(t, authority(v))
		a.Predecessors, a.Members = append(a.Predecessors, hex.EncodeToString(h[:])), append(a.Members, id(v))
		a.Reserved = append(a.Reserved, coord.MemberReservation{Volume: id(v), History: registry.History{Epoch: counter, CoordinatorTerm: counter}})
	}
	e.attempts = append(e.attempts, a)
	return counter
}

func (e *contest) seen() []coord.Attempt { return e.attempts[:max(0, len(e.attempts)-e.lag)] }

func (e *contest) GetAttempt(_ context.Context, want fsapi.UUID) (coord.AttemptRecord, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.away {
		return coord.AttemptRecord{}, coord.ErrUnavailable
	}
	for _, a := range e.seen() {
		if a.Attempt == want {
			return coord.AttemptRecord{Attempt: a}, nil
		}
	}
	return coord.AttemptRecord{}, coord.ErrNotFound
}

func (e *contest) GetReservation(_ context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	if e.reading != nil {
		e.reading()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.away {
		return coord.ReservationRecord{}, coord.ErrUnavailable
	}
	seen := e.seen()
	if len(seen) == 0 {
		return coord.ReservationRecord{}, coord.ErrNotFound
	}
	return coord.ReservationRecord{Reservation: coord.Reservation{Volume: v, Attempt: seen[len(seen)-1].Attempt}}, nil
}

func contested(t testing.TB) (*contest, *faultFS, daemon, *Door) {
	t.Helper()
	etcd, root := &contest{}, newDisk(t, 1, vfs.Lose)
	d := start(t, root, launch(nodeA, life1))
	door, err := NewDoor(noEmergency, etcd, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	door.node = d.node
	return etcd, root, d, door
}

func outcomes(t testing.TB, resp Response) (done bool) {
	t.Helper()
	a, err := DecodeAnswer(resp.Answer)
	if err != nil {
		t.Fatal(err)
	}
	return !slices.ContainsFunc(a.Results, func(r Result) bool { return r.Outcome != Done })
}

// Attempts that supersede each other, asks of all of them in any order, asks by the wrong one of
// the controllers and by their next launches, etcd that goes away and a node that starts again.
func TestReviewT66dManyAttempts(t *testing.T) {
	asks, wrong, dead := 0, 0, 0
	for seed := range uint64(150) {
		rng := rand.New(rand.NewPCG(seed, 6))
		etcd, root, d, door := contested(t)
		self := launch(nodeA, life1)
		owners := []record.Launch{launch(nodeB, life1), launch(nodeC, life1), launch(nodeB, life2), self}
		counters, stored := map[int]uint64{}, map[string]string{}
		promised := -1      // the highest attempt with a promise here
		known := []int{}    // the attempts that this launch found the right of
		touched := []bool{} // the attempts that this launch did a step for
		for range 40 {
			switch n := len(counters); {
			case n == 0 || n < 4 && rng.IntN(8) == 0:
				counters[n], touched = etcd.reserve(t, id(byte(40+n)), owners[n]), append(touched, false)
				continue
			case rng.IntN(10) == 0:
				etcd.away = !etcd.away
				continue
			case rng.IntN(25) == 0: // the same launch cannot come back; its stored answers can
				next := launch(nodeA, byte(0x70+rng.IntN(8)))
				if next == self {
					continue
				}
				self = next
				d = start(t, root, self)
				again, err := NewDoor(noEmergency, etcd, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				again.node, door, known = d.node, again, nil
				clear(touched)
				continue
			}
			i := rng.IntN(len(counters) + 1) // one more than there are
			from := owners[rng.IntN(len(owners))]
			if rng.IntN(3) > 0 && i < len(owners) {
				from = owners[i]
			}
			counter := counters[i]
			if counter == 0 {
				counter = 90
			}
			r := attemptAt(t, byte(40+i), fourSteps[rng.IntN(4)], self, counter)
			key := fmt.Sprint(i, r.Key.Code)
			open, files := d.open(), len(d.node.store.answers)
			resp, err := door.Ask(t.Context(), from, r)
			asks++
			if i == len(counters) || from != owners[i] {
				wrong++
				if _, no := errors.AsType[*shownError](err); err == nil || no || d.open() != open || len(d.node.store.answers) != files {
					t.Fatalf("seed %d: %v got something for attempt %d: %v", seed, from, i, err)
				}
				continue
			}
			if etcd.away && !slices.Contains(known, i) {
				if !errors.Is(err, ErrNotYet) {
					t.Fatalf("seed %d: etcd is away: %v", seed, err)
				}
				continue
			}
			if !slices.Contains(known, i) {
				known = append(known, i)
			}
			if err != nil {
				if i < len(counters)-1 && errors.Is(err, ErrNever) {
					dead++
				}
				continue
			}
			if before := stored[key]; before != "" && before != string(resp.Answer) {
				t.Fatalf("seed %d: another answer for the same key", seed)
			}
			if stored[key] == "" {
				if !touched[i] && i != len(counters)-1 {
					t.Fatalf("seed %d: a dead attempt %d of %d did its first step", seed, i, len(counters))
				}
				touched[i] = true
				if hasPromise(r.Key.Code) && outcomes(t, resp) {
					if i < promised {
						t.Fatalf("seed %d: a promise of attempt %d after that of %d", seed, i, promised)
					}
					promised = i
				}
			}
			stored[key] = string(resp.Answer)
		}
	}
	t.Logf("%d asks, %d by a wrong launch, %d refused for a dead attempt", asks, wrong, dead)
	if wrong < 500 || dead < 20 {
		t.Fatal("hardly tried")
	}
}

// The attempt ends between the look and the effect: another one is reserved right after the last read.
// The steps of the dead attempt go through, which is said to be safe. It is: whatever it left, the
// later attempt gets all four answers, and from its promise on the dead one gets no other one kept.
func TestReviewT66dOvertakenAfterTheLook(t *testing.T) {
	self, old, next := launch(nodeA, life1), launch(nodeB, life1), launch(nodeC, life1)
	for _, step := range fourSteps {
		etcd, _, d, door := contested(t)
		first := etcd.reserve(t, id(40), old)
		var second uint64
		inner := door.askers.etcd
		door.askers.etcd = afterReads{inner, 2, func() { second = etcd.reserve(t, id(41), next) }, new(int)}
		if _, err := door.Ask(t.Context(), old, attemptAt(t, 40, step, self, first)); err != nil {
			t.Fatalf("step %d: %v", step, err)
		}
		door.askers.etcd = inner
		if second <= first {
			t.Fatal("no second attempt")
		}
		for _, s := range fourSteps {
			resp, err := door.Ask(t.Context(), next, attemptAt(t, 41, s, self, second))
			if err != nil || !outcomes(t, resp) {
				t.Fatalf("after step %d of a dead attempt, step %d: %v", step, s, err)
			}
		}
		for _, s := range []uint16{StepPromise, StepRights} {
			if s == step {
				continue // stored
			}
			if resp, err := door.Ask(t.Context(), old, attemptAt(t, 40, s, self, first)); err == nil && outcomes(t, resp) {
				t.Fatalf("a promise of the dead attempt at step %d", s)
			}
		}
		if e, term := floor(t, d); e != second || term != second {
			t.Fatalf("the floor is %d,%d", e, term)
		}
	}
}

// afterReads calls then after the n-th reservation was read, before it is told.
type afterReads struct {
	Attempts
	n    int
	then func()
	seen *int
}

func (a afterReads) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	r, err := a.Attempts.GetReservation(ctx, v)
	if *a.seen++; *a.seen == a.n {
		a.then()
	}
	return r, err
}

// If a read came from a member that is behind, against the contract: the living attempt is refused,
// without any effect, and nothing of the wrong word is kept. A dead attempt that still looks alive
// is that of the test above.
func TestReviewT66dAMemberThatLags(t *testing.T) {
	self, old, next := launch(nodeA, life1), launch(nodeB, life1), launch(nodeC, life1)
	for _, step := range fourSteps {
		etcd, root, d, door := contested(t)
		etcd.reserve(t, id(40), old)
		r := attemptAt(t, 41, step, self, etcd.reserve(t, id(41), next))
		etcd.lag = 1
		open := d.open()
		root.set(func(int, string, string) error { return nil })
		_, err := door.Ask(t.Context(), next, r)
		if got, _ := (Refused{Err: err}).Reply(askOf(r)); got.Name() != "PERSON(refused)" {
			t.Fatalf("%s: %v", got.Name(), err)
		}
		// The attempt is there and its reservation is not.
		etcd.lag = 0
		etcd.reading = func() { etcd.lag = 1 }
		_, err = door.Ask(t.Context(), next, r)
		if got, _ := (Refused{Err: err}).Reply(askOf(r)); got.Name() != "NEVER(not-reserved)" || root.n != 0 || d.open() != open {
			t.Fatalf("%s: %v", got.Name(), err)
		}
		etcd.lag, etcd.reading = 0, nil
		if _, err := door.Ask(t.Context(), next, r); err != nil {
			t.Fatalf("the wrong word was kept: %v", err)
		}
	}
}

// One wrong thing in the record, at every place that is compared, over both predecessors: never an
// effect. The author has them one by one; here they are drawn, two and more at a time.
func TestReviewT66dRecordsThatDoNotFit(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 6))
	self := launch(nodeA, life1)
	edits := []func(*coord.Attempt){
		func(a *coord.Attempt) { a.Trigger = coord.Trigger(rng.IntN(6)) },
		func(a *coord.Attempt) { a.Predecessors = a.Predecessors[rng.IntN(3):] },
		func(a *coord.Attempt) { a.Predecessors[rng.IntN(len(a.Predecessors))] = strings.Repeat("0", 64) },
		func(a *coord.Attempt) { a.Members = a.Members[:rng.IntN(3)] },
		func(a *coord.Attempt) { a.Reserved = a.Reserved[:rng.IntN(3)] },
		func(a *coord.Attempt) { a.Reserved[rng.IntN(len(a.Reserved))].Volume = id(0x44) },
		func(a *coord.Attempt) { a.Reserved[rng.IntN(len(a.Reserved))].History.Epoch += rng.Uint64N(3) },
		func(a *coord.Attempt) {
			a.Reserved[rng.IntN(len(a.Reserved))].History.CoordinatorTerm += rng.Uint64N(3)
		},
	}
	good, bad := 0, 0
	for range 600 {
		etcd := nine()
		var fits bool
		step := fourSteps[rng.IntN(4)]
		order := rng.Perm(len(edits))[:1+rng.IntN(3)]
		etcd.edit = func(a *coord.Attempt) {
			for _, i := range order {
				if len(a.Predecessors) > 0 && len(a.Reserved) > 0 {
					edits[i](a)
				}
			}
			fits = a.Trigger == coord.TriggerSequencer && len(a.Members) == 2 && len(a.Reserved) == 2
			for _, v := range []byte{0x20, 0x30} {
				h := hashOf(t, authority(v))
				fits = fits && slices.Contains(a.Predecessors, hex.EncodeToString(h[:])) && slices.ContainsFunc(a.Reserved, func(m coord.MemberReservation) bool {
					return m.Volume == id(v) && (!hasPromise(step) || m.History.Epoch == 2 && m.History.CoordinatorTerm == 2)
				})
			}
		}
		root, d, door := asked(t, etcd)
		open := d.open()
		root.set(func(int, string, string) error { return nil })
		r := requestTo(t, step, self)
		_, err := askDoor(t, door, r)
		if fits != (err == nil) {
			t.Fatalf("fits %v, step %d: %v", fits, step, err)
		}
		if fits {
			good++
			continue
		}
		bad++
		if got, _ := (Refused{Err: err}).Reply(askOf(r)); got.Name() != "NEVER(attempt-differs)" || root.n != 0 || d.open() != open || len(d.node.store.gates.stopped) != 0 {
			t.Fatalf("%s: %v", got.Name(), err)
		}
	}
	if good < 10 || bad < 300 {
		t.Fatal(good, bad)
	}
}

// A node that started again while etcd is away hands on nothing. Once etcd is back it hands on the
// same bytes to the controller, however often it started; if etcd was put back without the attempt,
// it never does, and another attempt goes on.
func TestReviewT66dNoStandstill(t *testing.T) {
	self, old, next := launch(nodeA, life1), launch(nodeB, life1), launch(nodeC, life1)
	etcd, root, _, door := contested(t)
	r := attemptAt(t, 40, StepRights, self, etcd.reserve(t, id(40), old))
	first, err := door.Ask(t.Context(), old, r)
	if err != nil {
		t.Fatal(err)
	}
	var d daemon
	for life := byte(0x70); life < 0x73; life++ {
		etcd.away = true
		d = start(t, root, launch(nodeA, life))
		if door, err = NewDoor(noEmergency, etcd, time.Minute); err != nil {
			t.Fatal(err)
		}
		door.node = d.node
		if resp, err := door.Ask(t.Context(), old, r); !errors.Is(err, ErrNotYet) || resp.Answer != nil {
			t.Fatal(err)
		}
		etcd.away = false
		if resp, err := door.Ask(t.Context(), old, r); err != nil || string(resp.Answer) != string(first.Answer) {
			t.Fatal(err)
		}
	}
	etcd.attempts = nil // an old copy of etcd
	if door, err = NewDoor(noEmergency, etcd, time.Minute); err != nil {
		t.Fatal(err)
	}
	door.node = d.node
	_, err = door.Ask(t.Context(), old, r)
	if got, _ := (Refused{Err: err}).Reply(askOf(r)); got.Name() != "PERSON(refused)" {
		t.Fatal(got.Name())
	}
	etcd.reserve(t, id(42), old)
	counter := etcd.reserve(t, id(43), next) // above the floor that the lost attempt left
	for _, step := range fourSteps {
		if resp, err := door.Ask(t.Context(), next, attemptAt(t, 43, step, launch(nodeA, 0x72), counter)); err != nil || !outcomes(t, resp) {
			t.Fatalf("step %d: %v", step, err)
		}
	}
}

// Finding 43, cured (C46). The way out says before anything else that it cannot be done to its end today,
// why, and what is missing; and after a wrong promise that the gates stay stopped and that restarting the
// daemons opens nothing.
func TestReviewT66dTheWayOutSaysWhereItEnds(t *testing.T) {
	kept := WayOut(record.StepRefusal{Verdict: record.StepNever, Reason: record.StepNeverRevision, Kept: 9})
	ahead := WayOut(record.StepRefusal{Verdict: record.StepPerson, Reason: record.StepPersonRevisionAhead, Own: 5})
	for _, way := range []string{kept, ahead} {
		first, list, ok := strings.Cut(way, "\n1. ")
		if !ok || !strings.Contains(list, "Stop all guests") {
			t.Fatal(way)
		}
		for _, says := range []string{"Today there is no safe way", "stop no guest", "cannot all be asked", "no command and no status shows", "no command ends an attempt", "in a guest", "started by hand", "the guard has not recorded", "Missing are", "daemon held back", "etcd's policy"} {
			if !strings.Contains(first, says) {
				t.Fatalf("%q is not said before the list:\n%s", says, way)
			}
		}
	}
	wrong, _, _ := strings.Cut(ahead, "2. Only")
	for _, says := range []string{"end the attempt", "gates that the attempt stopped stay stopped", "until another attempt installs a successor", "Do not restart the daemons", "a restart opens nothing", "its own exclusion"} {
		if !strings.Contains(wrong, says) {
			t.Fatalf("%q is not said:\n%s", says, ahead)
		}
	}
}

// Many asks at once, of a controller, its next launch and strangers, with a door that is shut in
// between: the race detector looks, and only the controller gets an answer.
func TestReviewT66dTogether(t *testing.T) {
	etcd, _, _, door := contested(t)
	self, owner := launch(nodeA, life1), launch(nodeB, life1)
	counter := etcd.reserve(t, id(40), owner)
	var wg sync.WaitGroup
	for i, from := range []record.Launch{owner, owner, launch(nodeB, life2), launch(nodeC, life1), self} {
		wg.Go(func() {
			for n := range 200 {
				resp, err := door.Ask(t.Context(), from, attemptAt(t, 40, fourSteps[(n+i)%4], self, counter))
				if from != owner && (err == nil || resp.Answer != nil) || from == owner && err != nil && !errors.Is(err, ErrInstalling) && !errors.Is(err, ErrBusy) && !errors.Is(err, ErrNotYet) {
					t.Errorf("%v: %v", from, err)
				}
			}
		})
	}
	wg.Go(func() {
		for range 200 {
			if done, err := door.Shut(); err == nil {
				done(false)
			}
		}
	})
	wg.Wait()
	// Two asks of one node at once: one of them may be told to come again (6i-2b, one look at a
	// time for each asking node). With nobody beside it the controller has its answer.
	if resp, err := door.Ask(t.Context(), owner, attemptAt(t, 40, fourSteps[0], self, counter)); err != nil || resp.Answer == nil {
		t.Errorf("the controller alone: %v", err)
	}
	if _, err := door.node.promises.Floor(promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(0x20)}); err != nil {
		t.Fatal(err)
	}
}
