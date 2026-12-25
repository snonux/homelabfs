package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Review of tg5, slice 1 (7d388cbc): what the review of hb5-denials wants of every denial.

// rtg5Planner fails at the test's will and counts its calls.
type rtg5Planner struct {
	sequencer.Planner
	err   error
	calls int
}

func (p *rtg5Planner) Plan(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, claim fsapi.UUID, allocation fsapi.ObjectID) (fsservice.Planned, error) {
	p.calls++
	if p.err != nil {
		return fsservice.Planned{}, p.err
	}
	return p.Planner.Plan(ctx, o, cred, c, claim, allocation)
}

func rtg5Exact(t *testing.T) (*fixture, *rtg5Planner) {
	t.Helper()
	f := newFixture(t)
	p := &rtg5Planner{Planner: f.planner}
	f.exact, f.refuses = true, p
	f.rebuildMachine(f.ledger)
	return f, p
}

func rtg5Truncate(size int64) (*record.Intent, fsapi.Command) {
	return &record.Intent{Kind: 9, Arguments: record.Truncate{Object: file, Size: uint64(size)}}, fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: size}
}

// Once the candidate is staged nothing denies it: the install fails again and again, while
// the planner would by now refuse, or find something else. The grant comes in the end.
func TestRtg5StagedIsNeverDenied(t *testing.T) {
	f, p := rtg5Exact(t)
	intent, command := rtg5Truncate(3)
	f.intent = intent
	f.submit(launchO1, 1, command)
	broken := true
	f.flaky.fail = func(record.NormalRef) bool { return broken }
	for range 3 {
		if e, err := f.machine.Step(t.Context()); err == nil {
			t.Fatalf("%+v", e)
		}
		p.err = fsapi.Unavailable
	}
	if p.calls != 1 || f.net.count("reply") != 0 {
		t.Fatalf("planned %d times, %d replies", p.calls, f.net.count("reply"))
	}
	broken = false
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	if f.net.count("reply") != 0 {
		t.Fatal("a denial of what was granted")
	}
}

// A comparison that was not made is no denial: the planner's read fails, or its context
// ends. The request keeps its place, and is denied, or granted, once it can be compared.
func TestRtg5NoComparisonNoDenial(t *testing.T) {
	for _, same := range []bool{true, false} {
		f, p := rtg5Exact(t)
		intent, command := rtg5Truncate(3)
		f.intent = intent
		if !same {
			f.intent, _ = rtg5Truncate(4)
		}
		f.submit(launchO1, 1, command)
		for _, p.err = range []error{errors.New("a read failed"), context.Canceled, context.DeadlineExceeded, fmt.Errorf("later: %w", fsapi.Interrupted)} {
			if e, err := f.machine.Step(t.Context()); err == nil {
				t.Fatalf("%v: %+v", p.err, e)
			}
			if f.net.count("reply") != 0 || !f.machine.InUse(uid(101)) {
				t.Fatalf("%v: denied", p.err)
			}
		}
		p.err = nil
		if same {
			f.step(sequencer.Granted)
		} else if f.step(sequencer.Denied); f.machine.InUse(uid(101)) {
			t.Fatal("denied, and still known")
		}
	}
}

// A poisoned Machine denies nothing more, whatever a plan would say.
func TestRtg5PoisonedDeniesNothing(t *testing.T) {
	f, _ := rtg5Exact(t)
	intent, command := rtg5Truncate(3)
	f.intent = intent
	f.submit(launchO1, 1, command)
	f.intent, _ = rtg5Truncate(4)
	f.submit(launchO2, 2, command)
	f.ledger.fail = true
	for range 3 {
		if _, err := f.machine.Step(t.Context()); !errors.Is(err, sequencer.ErrPoisoned) {
			t.Fatal(err)
		}
	}
	if len(f.net.sent) != 0 {
		t.Fatalf("%+v", f.net.sent)
	}
}

// When the denial goes out, the Machine has already let go of the request and its lease.
type rtg5Network struct {
	*network
	at func(record.RequestReply) error
}

func (n rtg5Network) Reply(ctx context.Context, to record.Launch, r record.RequestReply) error {
	if err := n.at(r); err != nil {
		return err
	}
	return n.network.Reply(ctx, to, r)
}

// Two origins, plans that differ, planner errors of both sorts, failed installs, CANCELs,
// lost sessions and lost replies at random. Every operation is denied, withdrawn or granted,
// and never two of them; no lease is left.
func TestRtg5OneEndForEveryRequest(t *testing.T) {
	ends := map[string]int{}
	for seed := range uint64(100) {
		f, p := rtg5Exact(t)
		rng := rand.New(rand.NewPCG(seed, 9))
		var broken, silent bool
		denied, withdrawn, granted := map[fsapi.UUID]bool{}, map[fsapi.UUID]bool{}, map[fsapi.UUID]bool{}
		from, differs := map[fsapi.UUID]record.Launch{}, map[fsapi.UUID]bool{}
		config := sequencer.Config{Authority: f.authority, Closure: "closure", Stream: f.stream(launchA.Node), Baseline: record.Hash{1},
			Planner: p, View: f.view, Verifier: f.verifier, Ledger: f.ledger, Frames: f.flaky, Budget: f.budget, Exact: true}
		before := f.budget.Usage()
		config.Network = rtg5Network{f.net, func(r record.RequestReply) error {
			if f.machine.InUse(r.Operation) {
				t.Errorf("seed %d: answered before it was let go", seed)
			}
			if n := f.budget.Usage().Running; n != before.Running {
				t.Errorf("seed %d: %d leases at the answer", seed, n)
			}
			denied[r.Operation] = true // also if it is lost
			if silent {
				return fsapi.Unavailable
			}
			return nil
		}}
		m, err := sequencer.New(config)
		if err != nil {
			t.Fatal(err)
		}
		f.machine = m
		f.flaky.fail = func(record.NormalRef) bool { return broken }
		next := byte(1)
		finish := func(e sequencer.Event) {
			if e.Kind != sequencer.Granted {
				return
			}
			granted[e.Operation] = true
			if differs[e.Operation] {
				t.Fatalf("seed %d: a grant of another plan", seed)
			}
			broken = false
			f.origin(from[e.Operation]).complete(rng.IntN(3) > 0)
		}
		for range 60 {
			p.err = []error{nil, nil, nil, fsapi.Exists, fsapi.Busy, fsapi.TooManyLinks, errors.New("later")}[rng.IntN(7)]
			broken = rng.IntN(4) == 0
			silent = rng.IntN(6) == 0
			switch k := rng.IntN(8); {
			case k < 3 && next < 20:
				size := int64(next)
				intent, command := rtg5Truncate(size)
				at := []record.Launch{launchO1, launchO2}[rng.IntN(2)]
				id := uid(100 + next)
				if differs[id] = rng.IntN(3) == 0; differs[id] {
					intent, _ = rtg5Truncate(size + 1)
				}
				f.intent, from[id] = intent, at
				f.submit(at, next, command)
				next++
			case k == 3 && next > 1:
				id := uid(100 + 1 + byte(rng.IntN(int(next-1))))
				switch r := f.machine.CancelFrom(from[id], id); {
				case r.State == 1:
					withdrawn[id] = true
				case denied[id] && r.Grant != nil:
					t.Fatalf("seed %d: a CANCEL names the grant of what was denied", seed)
				}
			default:
				e, _ := f.machine.Step(t.Context())
				finish(e)
			}
		}
		p.err, broken, silent = nil, false, false
		for range 60 {
			e, err := f.machine.Step(t.Context())
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			if finish(e); e.Kind == sequencer.Idle {
				break
			}
		}
		if !f.machine.Quiescent() {
			t.Fatalf("seed %d: something is open", seed)
		}
		for n := byte(1); n < next; n++ {
			id := uid(100 + n)
			count := 0
			for what, set := range map[string]map[fsapi.UUID]bool{"denied": denied, "withdrawn": withdrawn, "granted": granted} {
				if set[id] {
					count++
					ends[what]++
				}
			}
			if count != 1 {
				t.Errorf("seed %d: operation %d: denied %v, withdrawn %v, granted %v", seed, n, denied[id], withdrawn[id], granted[id])
			}
		}
		if after := f.budget.Usage(); after.Queued != before.Queued || after.Running != before.Running || after.Pools[admission.Live] != before.Pools[admission.Live] {
			t.Errorf("seed %d: leases left: %+v", seed, after)
		}
	}
	if ends["denied"] < 300 || ends["withdrawn"] < 50 || ends["granted"] < 300 {
		t.Errorf("%v", ends)
	}
	t.Logf("%v", ends)
}
