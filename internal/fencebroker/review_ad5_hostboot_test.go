package fencebroker_test

// Review of host-boot-succession (docs/reviews/REVIEW-ad5-hostboot.md): any order of starts, ends, restarts of the host, stops, grants and
// one store that is put back, held against what really runs.

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

// reality is the host as it is, beside what the store says.
type reality struct {
	*rebooter
	rnd          *rand.Rand
	boot, nonce  byte
	runs         *codec.NodeLaunch
	permit       bool             // a guard that died left it, and the boot did not empty its place
	last         codec.NodeLaunch // the guest was in it last, and the inventory says so
	kept         [2]fencebroker.Store
	putBacks     int
	pool         []codec.NodeLaunch
	did          []string
	signed, lied int
}

func newReality(t *testing.T, seed uint64, putBacks int) *reality {
	r := &reality{rebooter: newRebooter(t), rnd: rand.New(rand.NewPCG(seed, 7)), boot: 1, putBacks: putBacks}
	r.pool = []codec.NodeLaunch{r.Old(0), r.Fresh(1), r.Fresh(2)}
	mixed := r.Fresh(1)
	mixed.Launch = r.Fresh(3).Launch // shares an incarnation
	r.pool = append(r.pool, mixed)
	r.last = r.Old(0)
	r.Stands(func(s fencebroker.Standing) (fencebroker.Standing, error) {
		s.NoPermit = !r.permit
		return s, nil
	})
	return r
}

// is lets the guest run in l, or not at all.
func (r *reality) is(l *codec.NodeLaunch) {
	if r.runs = l; l != nil {
		r.last = *l
	}
	r.Runs(0, l != nil)
}

// past is "vm start" beside the guard. The guest is in the launch that the host gave it last, before the permit.
func (r *reality) past() {
	switch {
	case !r.permit:
	case r.runs == nil && r.rnd.IntN(3) > 0:
		l := r.last
		r.is(&l)
		r.note("vm start past the guard")
	default: // a person, or the next guard, which then finds a guest that runs
		r.permit = false
		r.note("the permit is taken away")
	}
}

func (r *reality) note(format string, a ...any) { r.did = append(r.did, fmt.Sprintf(format, a...)) }

func (r *reality) step() {
	i := max(0, r.rnd.IntN(2*len(r.pool))-len(r.pool)) // mostly the first one: a lie needs the same launch twice
	l := r.pool[i]
	switch r.rnd.IntN(12) {
	case 0, 1, 2:
		if r.runs != nil { // the guard's look refuses
			return
		}
		if r.b.RecordStart(r.VM(0), l) != nil {
			return
		}
		r.permit = false
		if r.rnd.IntN(5) == 0 {
			r.permit, r.last = r.rnd.IntN(2) == 0, l
			r.note("start %d fails behind its record, permit %v", i, r.permit)
			return
		}
		r.is(&l)
		r.permit = r.rnd.IntN(8) == 0
		r.note("start %d, permit %v", i, r.permit)
	case 3:
		r.boot++
		r.is(nil)
		r.boots(machine(1, r.boot))
		r.note("restart")
	case 4:
		if r.runs != nil && r.rnd.IntN(2) == 0 {
			r.is(nil)
			r.note("ends unseen")
		}
	case 5:
		if r.runs == nil {
			return
		}
		r.nonce++
		r.Host(false, 0)
		if completed(r.b.Submit(r.t.Context(), r.RequestOn(0, *r.runs, r.nonce))) == nil {
			r.is(nil)
			r.note("stop")
		}
	case 10, 11:
		r.past()
	case 6:
		if r.Authorize(l) == nil {
			r.note("grant %d", i)
		}
	default:
		r.store2()
	}
}

// store2 keeps the store and its copy, or puts them back.
func (r *reality) store2() {
	if r.kept[0] == nil || r.rnd.IntN(3) == 0 {
		r.kept = [2]fencebroker.Store{cloneStore(r.t, r.store), cloneStore(r.t, r.copy)}
		r.note("keep")
		return
	}
	if r.putBacks == 0 {
		return
	}
	r.putBacks--
	back := r.kept
	r.kept = [2]fencebroker.Store{cloneStore(r.t, r.store), cloneStore(r.t, r.copy)}
	r.store, r.copy = back[0], back[1]
	r.start(&lifeline{left: -1})
	r.note("put back")
}

// asks holds every answer against what runs. No floor and an inventory that says what is so: all rests on the records.
func (r *reality) asks() {
	for i, l := range r.pool {
		r.floor = codec.Floor{}
		s, err := r.ended(l, r.last)
		if err != nil || s.Succession == (codec.Succession{}) {
			continue
		}
		r.signed++
		if r.runs != nil && *r.runs == l {
			r.lied++
			r.note("LIE about %d", i)
		}
	}
}

func cloneStore(t *testing.T, s fencebroker.Store) fencebroker.Store {
	t.Helper()
	names, err := s.List("")
	files := map[string][]byte{}
	for _, n := range names {
		files[n] = get(t, s, n)
	}
	if err != nil {
		t.Fatal(err)
	}
	return memStore(t, files)
}

// walks does 500 of them. A blind host says of every guest that it is not there and that nothing opens it.
func walks(t *testing.T, putBacks int, blind bool) (signed, lied int, how []string) {
	for seed := range uint64(500) {
		r := newReality(t, seed, putBacks)
		if blind {
			r.Stands(func(s fencebroker.Standing) (fencebroker.Standing, error) {
				return fencebroker.Standing{HostBoot: s.HostBoot, NoPermit: true, Closed: true, NoProcess: true, NoContext: true}, nil
			})
		}
		for range 16 {
			r.step()
			r.asks()
		}
		if signed += r.signed; r.lied > 0 && (how == nil || len(r.did) < len(how)) {
			how = r.did
		}
		lied += r.lied
	}
	return signed, lied, how
}

// Whatever happens, also a start past the guard by a permit that was left, and with a store that is put back twice, no launch is called over
// while it runs. The second one was a limit until the broker asked the host.
func TestReviewHostBootNeverALaunchThatRuns(t *testing.T) {
	t.Parallel()
	for _, putBacks := range []int{1, 2} {
		signed, lied, how := walks(t, putBacks, false)
		if signed < 500 || lied != 0 {
			t.Fatalf("%d put back: %d signed, %d of them false: %v", putBacks, signed, lied, how)
		}
		t.Log(putBacks, "put back:", signed, "signed, none false")
	}
}

// The word of the host is what holds it, and the walk can find a lie: without that word there are some, with no store put back at all.
func TestReviewHostBootTheWalkFindsALie(t *testing.T) {
	t.Parallel()
	signed, lied, how := walks(t, 0, true)
	if lied == 0 {
		t.Fatalf("%d signed, none false: the walk is blind", signed)
	}
	t.Log(signed, "signed,", lied, "false:", how)
}

// The power fails at each write of a stop that the broker had begun. Behind the restart the operation ends UNKNOWN, as nobody saw the exit, and
// then the restart is the proof: nothing of the broken stop holds it for good.
func TestReviewHostBootBehindAStopThatThePowerCut(t *testing.T) {
	t.Parallel()
	for cut := range 40 {
		for _, after := range []bool{false, true} {
			r := newRebooter(t)
			old := r.Old(0)
			r.starts(old)
			r.Host(true, 0)
			life := &lifeline{left: cut, after: after}
			r.start(life)
			request := r.RequestOn(0, old, 1)
			_, first := r.b.Submit(t.Context(), request)
			r.boots(machine(1, 2))
			if r.differ() {
				r.settle()
			}
			r.Host(true, 0)
			_, second := r.b.Submit(t.Context(), request)
			if s, err := r.ended(old, old); err != nil || s.Succession.Ran != machine(1, 1).Boot {
				t.Errorf("cut %d after %v: %+v, %v; the stop: %v; again: %v", cut, after, s.Succession, err, first, second)
			}
			if !errors.Is(first, errKilled) {
				if cut < 5 {
					t.Fatal("no cut:", first)
				}
				return
			}
		}
	}
	t.Error("the stop never ended")
}
