package participant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"maps"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

func openAsks(t testing.TB, disk Root, self record.Launch) *AskStore {
	t.Helper()
	s, err := OpenAskStore(t.Context(), disk, cluster, self)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func foundHere(t testing.TB) AskFound {
	f := AskFound{Controller: controller, Revision: 1, Trigger: transition.TriggerSequencer, Members: []record.UUID{id(0x20), id(0x30)},
		Pair: [2]record.Launch{controller, launch(nodeC, life1)}, Activations: []uint64{4, 5}}
	for _, c := range rightsRequest(t).Closes {
		f.Predecessors = append(f.Predecessors, c.Predecessor)
	}
	return f
}

func gateResponse(t testing.TB, r Request) Response {
	t.Helper()
	a := Answer{Cluster: r.Cluster, Key: r.Key, Launch: r.To, Request: r.digest()}
	for _, c := range r.Closes {
		a.Results = append(a.Results, Result{Predecessor: c.Predecessor, Outcome: Done})
	}
	b, err := EncodeAnswer(a)
	if err != nil {
		t.Fatal(err)
	}
	return Response{By: r.To, Answer: b}
}

// askLife is an attempt from D1 to the refusal that ends it, one record for each call.
func askLife(t testing.TB) []func(context.Context, *AskStore) error {
	c := launch(nodeC, life1)
	gate, own, rights := under(t, requestTo(t, StepGate, c)), under(t, requestTo(t, StepGate, controller)), under(t, requestTo(t, StepRights, c))
	sync := func(r Request, n AskNote) func(context.Context, *AskStore) error {
		return func(ctx context.Context, s *AskStore) error { return s.Sync(ctx, r.Key, n) }
	}
	prepare := func(r Request) func(context.Context, *AskStore) error {
		return func(ctx context.Context, s *AskStore) error { return s.Prepare(ctx, r) }
	}
	return []func(context.Context, *AskStore) error{
		func(ctx context.Context, s *AskStore) error { return s.Found(ctx, id(9), foundHere(t)) },
		func(ctx context.Context, s *AskStore) error {
			return s.Reserved(ctx, id(9), AskReserved{Epoch: 2, Term: 2, Revision: 7})
		},
		prepare(gate),
		sync(gate, AskNote{Action: AskRepeat, FirstNotYet: time.Unix(50, 7)}),
		sync(gate, AskNote{Action: AskAnswered, Response: gateResponse(t, gate)}),
		prepare(own),
		sync(own, AskNote{Action: AskExclude}),
		func(ctx context.Context, s *AskStore) error { return s.StorePromises(ctx, id(9), rights.Closes) },
		prepare(rights),
		func(ctx context.Context, s *AskStore) error {
			return s.StoreClosed(ctx, id(9), closedBy(rights, 0, fence.OriginChoice))
		},
		func(ctx context.Context, s *AskStore) error {
			return s.StoreClosed(ctx, id(9), closedBy(rights, 1, fence.OriginChoice))
		},
		func(ctx context.Context, s *AskStore) error {
			return s.StoreTold(ctx, id(9), []record.Launch{launch(nodeC, life2), launch(nodeB, life2)})
		},
		sync(rights, AskNote{Action: AskSuperseded, Problem: "NEVER(registry-revision)", Floor: RevisionFloor{Node: id(nodeC), Revision: 37}}),
	}
}

// closedBy is the close of one right of the launch that is asked, as a Closer gives it.
func closedBy(r Request, n int, kind fence.Kind) fence.Completion {
	return fence.Completion{Domain: fence.Key{Kind: kind, Launch: r.To, Predecessor: r.Closes[n].Predecessor}, Promise: r.Closes[n].Promise, Method: fence.Cooperative, Frontier: 3, Ordinal: 1}
}

// askSays is all that a log tells, but for the time of the end.
func askSays(t testing.TB, s *AskStore) string {
	t.Helper()
	var b strings.Builder
	list, err := s.Attempts()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.End != nil {
			e := *a.End
			e.At = time.Time{}
			a.End = &e
		}
		fmt.Fprintf(&b, "%v %+v %+v %+v %+v\n", a.Attempt, a.Found, a.Reserved, a.Told, a.End)
	}
	for _, step := range fourSteps {
		for _, node := range []byte{nodeB, nodeC} {
			p, err := s.Load(t.Context(), key(9, step, node))
			fmt.Fprintf(&b, "%d %d %x %d %x %v %v\n", step, node, p.Request.digest(), p.FirstNotYet.UnixNano(), p.Stored.Answer, p.Gone, err)
		}
	}
	promises, err := s.Promises(id(9))
	fmt.Fprintf(&b, "%x %v\n", promises, err)
	closed, err := s.Closed(id(9))
	fmt.Fprintf(&b, "%x %v\n", closed, err)
	floor, err := s.Highest(t.Context(), []record.UUID{id(0x30)})
	fmt.Fprintf(&b, "%+v %v", floor, err)
	return b.String()
}

// askWaits is an attempt that was told of a launch before D1 found all.
func askWaits(t testing.TB) []func(context.Context, *AskStore) error {
	f := foundHere(t)
	return []func(context.Context, *AskStore) error{
		func(ctx context.Context, s *AskStore) error { return s.Begin(ctx, id(9), f.Members, f.Predecessors) },
		func(ctx context.Context, s *AskStore) error {
			return s.StoreTold(ctx, id(9), []record.Launch{launch(nodeC, life2)})
		},
		func(ctx context.Context, s *AskStore) error { return s.Found(ctx, id(9), f) },
		func(ctx context.Context, s *AskStore) error { return s.End(ctx, id(9), AskSuperseded, "") },
	}
}

func askStates(t *testing.T) (out []string) { return askStatesOf(t, askLife) }

// askStatesOf is what the log says after each call.
func askStatesOf(t *testing.T, life func(testing.TB) []func(context.Context, *AskStore) error) (out []string) {
	s := openAsks(t, newDisk(t, 1, vfs.Lose), controller)
	out = append(out, askSays(t, s))
	for i, call := range life(t) {
		if err := call(t.Context(), s); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		out = append(out, askSays(t, s))
		if out[i] == out[i+1] {
			t.Fatalf("call %d changes nothing", i)
		}
	}
	return out
}

// A power cut before each operation on the disk leaves all calls that came back, and the one that did
// not whole or not at all.
func TestAskStorePowerCutAtEveryOperation(t *testing.T) {
	t.Run("life", func(t *testing.T) { cutsPower(t, askLife) })
	t.Run("told before D1", func(t *testing.T) { cutsPower(t, askWaits) })
}

func cutsPower(t *testing.T, life func(testing.TB) []func(context.Context, *AskStore) error) {
	states := askStatesOf(t, life)
	kept := map[bool]int{}
	for _, mode := range lossModes {
		for seed := uint64(1); seed <= 3; seed++ {
			for at := 1; ; at++ {
				disk := newDisk(t, seed, mode)
				s, fired, done := openAsks(t, disk, controller), disk.crashAt(at), 0
				for _, call := range life(t) {
					if err := call(t.Context(), s); err != nil {
						break
					}
					done++
				}
				if *fired == (done == len(states)-1) {
					t.Fatalf("mode %d, operation %d: cut %v, %d calls", mode, at, *fired, done)
				}
				disk.set(nil)
				_ = s.Close()
				if !*fired {
					disk.Crash()
				}
				got := askSays(t, openAsks(t, disk, controller))
				if got != states[done] && (!*fired || got != states[done+1]) {
					t.Fatalf("mode %d, seed %d, operation %d, after %d calls:\n%s", mode, seed, at, done, got)
				}
				kept[got != states[done]]++
				if !*fired {
					break
				}
			}
		}
	}
	if kept[true] == 0 || kept[false] == 0 {
		t.Fatalf("cuts with and without the last record: %v", kept)
	}
}

// The process ends at each operation and the disk goes on. What the next one finds, the one after a
// power cut finds too.
func TestAskStoreProcessEndThenPowerCut(t *testing.T) {
	states := askStates(t)
	more := 0
	for at := 1; ; at++ {
		disk := newDisk(t, 1, vfs.Lose)
		s, fired, done := openAsks(t, disk, controller), false, 0
		disk.set(func(n int, _, _ string) error {
			if fired = fired || n == at; fired {
				return errCut
			}
			return nil
		})
		for _, call := range askLife(t) {
			if call(t.Context(), s) != nil {
				break
			}
			done++
		}
		disk.set(nil)
		_ = s.Close()
		next := openAsks(t, disk, controller)
		found := askSays(t, next)
		_ = next.Close()
		disk.Crash()
		if last := askSays(t, openAsks(t, disk, controller)); last != found {
			t.Fatalf("operation %d: found %s\nand after the power cut %s", at, found, last)
		}
		if !fired {
			break
		}
		if found == states[done+1] {
			more++
		}
	}
	if more == 0 {
		t.Fatal("no end of the process between the rename and its sync")
	}
}

// One operation fails, each in turn. The log then says and takes nothing until it is reconciled; then it
// has the record that failed, once, and goes on to the same end.
func TestAskStoreReconcilesAFailedAppend(t *testing.T) {
	states := askStates(t)
	for at := 1; ; at++ {
		disk := newDisk(t, 1, vfs.Lose)
		s, op, failed := openAsks(t, disk, controller), "", 0
		disk.set(func(n int, o, _ string) error {
			if n != at {
				return nil
			}
			op = o
			return syscall.EIO
		})
		for i, call := range askLife(t) {
			err := call(t.Context(), s)
			if err == nil {
				continue
			}
			failed++
			if !errors.Is(err, ErrAskLogFailed) || !errors.Is(err, syscall.EIO) {
				t.Fatalf("operation %d (%s): %v", at, op, err)
			}
			_, load := s.Load(t.Context(), key(9, StepGate, nodeC))
			_, highest := s.Highest(t.Context(), []record.UUID{id(0x30)})
			_, list := s.Attempts()
			for _, err := range []error{load, highest, list, call(t.Context(), s), s.Found(t.Context(), id(8), foundHere(t))} {
				if !errors.Is(err, ErrAskLogFailed) {
					t.Fatalf("operation %d (%s): a failed log went on: %v", at, op, err)
				}
			}
			disk.set(func(int, string, string) error { return errCut }) // the disk is still bad
			if err := s.Reconcile(t.Context()); !errors.Is(err, errCut) {
				t.Fatal(err)
			}
			if _, err := s.Attempts(); !errors.Is(err, ErrAskLogFailed) {
				t.Fatalf("operation %d (%s): %v", at, op, err)
			}
			disk.set(nil)
			if err := s.Reconcile(t.Context()); err != nil {
				t.Fatalf("operation %d (%s): %v", at, op, err)
			}
			if got := askSays(t, s); got != states[i+1] {
				t.Fatalf("operation %d (%s): reconciled to\n%s", at, op, got)
			}
		}
		disk.set(nil)
		_ = s.Close()
		disk.Crash()
		if got := askSays(t, openAsks(t, disk, controller)); got != states[len(states)-1] {
			t.Fatalf("operation %d (%s): in the end\n%s", at, op, got)
		}
		if op == "" {
			return
		}
		if failed != 1 {
			t.Fatalf("operation %d (%s): %d calls failed", at, op, failed)
		}
	}
}

// Reconcile does not take a disk that lost what was synced, or has what nobody here wrote.
func TestAskStoreReconcileRefusesAnotherDisk(t *testing.T) {
	for name, change := range map[string]func(*faultFS, string){
		"lost": func(d *faultFS, dir string) { _ = d.Simulator.Unlink(context.Background(), dir+askName(3)) },
		"all lost": func(d *faultFS, dir string) {
			for n := range uint64(3) {
				_ = d.Simulator.Unlink(context.Background(), dir+askName(n+1))
			}
		},
		"more": func(d *faultFS, dir string) {
			other := openAsks(t, newDisk(t, 1, vfs.Lose), controller)
			for _, call := range askLife(t)[:3] {
				_ = call(t.Context(), other)
			}
			_ = other.Sync(t.Context(), key(9, StepGate, nodeC), AskNote{Action: AskExclude})
			f, _ := other.root.Open(t.Context(), dir+askName(4), 0, 0)
			b := make([]byte, 4096)
			n, _ := f.ReadAt(t.Context(), b, 0)
			plant(t, d.Simulator, dir+askName(4), b[:n])
		},
	} {
		disk := newDisk(t, 1, vfs.Lose)
		s := openAsks(t, disk, controller)
		for _, call := range askLife(t)[:3] {
			if err := call(t.Context(), s); err != nil {
				t.Fatal(err)
			}
		}
		change(disk, s.dir()+"/"+id(9).String()+"/")
		for range 2 {
			if err := s.Reconcile(t.Context()); !errors.Is(err, ErrAskLogFailed) || !errors.Is(err, ErrCorrupt) {
				t.Fatalf("%s: %v", name, err)
			}
			if _, err := s.Attempts(); !errors.Is(err, ErrAskLogFailed) {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
}

// Each call that the rules forbid, after n records: refused, and the disk is not touched.
func TestAskStoreRefuses(t *testing.T) {
	c, ctx := launch(nodeC, life1), t.Context()
	gate, rights := under(t, requestTo(t, StepGate, c)), under(t, requestTo(t, StepRights, c))
	edit := func(r Request, f func(*Request)) Request {
		r, err := r.own()
		if err != nil {
			t.Fatal(err)
		}
		f(&r)
		return r
	}
	promise := func(n int, more func(*record.TransitionPromise)) []byte {
		p, err := record.DecodeTransitionPromise(rights.Closes[n].Promise)
		if err != nil {
			t.Fatal(err)
		}
		more(&p)
		b, err := record.EncodeTransitionPromise(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	one := func(b []byte) Request {
		return edit(rights, func(r *Request) { r.Closes = r.Closes[:1]; r.Closes[0].Promise = b })
	}
	both := func(more func(*record.TransitionPromise)) []Close {
		return edit(rights, func(r *Request) { r.Closes[0].Promise, r.Closes[1].Promise = promise(0, more), promise(1, more) }).Closes
	}
	answered := AskNote{Action: AskAnswered, Response: gateResponse(t, gate)}
	later := edit(rights, func(r *Request) {
		r.Closes[0].Promise = promise(0, func(p *record.TransitionPromise) { p.Exclusions[0].Sequence++ })
	}).Closes
	other := edit(gate, func(r *Request) { r.To.Incarnation = id(life2) })
	conflict := gateResponse(t, gate)
	conflict.By = launch(nodeC, life2)
	for name, x := range map[string]struct {
		n    int
		call func(*AskStore) error
		want error
	}{
		"another launch's attempt": {0, func(s *AskStore) error {
			f := foundHere(t)
			f.Controller.Incarnation = id(life2)
			return s.Found(ctx, id(9), f)
		}, ErrInvalid},
		"no volume": {0, func(s *AskStore) error {
			f := foundHere(t)
			f.Members, f.Activations = nil, nil
			return s.Found(ctx, id(9), f)
		}, ErrInvalid},
		"volumes in disorder":    {0, func(s *AskStore) error { f := foundHere(t); slices.Reverse(f.Members); return s.Found(ctx, id(9), f) }, ErrInvalid},
		"a pair of one node":     {0, func(s *AskStore) error { f := foundHere(t); f.Pair[1] = f.Pair[0]; return s.Found(ctx, id(9), f) }, ErrInvalid},
		"no activation":          {0, func(s *AskStore) error { f := foundHere(t); f.Activations[1] = 0; return s.Found(ctx, id(9), f) }, ErrInvalid},
		"nothing found":          {0, func(s *AskStore) error { return s.Reserved(ctx, id(9), AskReserved{2, 2, 7}) }, ErrNoAsk},
		"found another":          {1, func(s *AskStore) error { f := foundHere(t); f.Revision++; return s.Found(ctx, id(9), f) }, ErrInvalid},
		"an ask before D2":       {1, func(s *AskStore) error { return s.Prepare(ctx, gate) }, ErrInvalid},
		"another reservation":    {2, func(s *AskStore) error { return s.Reserved(ctx, id(9), AskReserved{3, 3, 8}) }, ErrInvalid},
		"no reservation":         {1, func(s *AskStore) error { return s.Reserved(ctx, id(9), AskReserved{}) }, ErrInvalid},
		"a reply without an ask": {2, func(s *AskStore) error { return s.Sync(ctx, gate.Key, answered) }, ErrInvalid},
		"another trigger": {2, func(s *AskStore) error {
			return s.Prepare(ctx, edit(gate, func(r *Request) { r.Trigger = transition.TriggerCold }))
		}, ErrInvalid},
		"another predecessor": {2, func(s *AskStore) error {
			return s.Prepare(ctx, edit(gate, func(r *Request) { r.Closes[1].Predecessor[0] = 0xff }))
		}, ErrInvalid},
		"no closure": {2, func(s *AskStore) error {
			return s.Prepare(ctx, edit(gate, func(r *Request) { r.Closure = record.UUID{} }))
		}, ErrInvalid},
		"other counters": {2, func(s *AskStore) error {
			return s.StorePromises(ctx, id(9), both(func(p *record.TransitionPromise) { p.Term = 3 }))
		}, ErrInvalid},
		"another registry revision": {2, func(s *AskStore) error {
			return s.StorePromises(ctx, id(9), both(func(p *record.TransitionPromise) { p.RegistryRevision = 2 }))
		}, ErrInvalid},
		"other bytes under a key": {3, func(s *AskStore) error { return s.Prepare(ctx, other) }, ErrOtherRequest},
		"an answer to another ask": {3, func(s *AskStore) error {
			return s.Sync(ctx, gate.Key, AskNote{Action: AskAnswered, Response: gateResponse(t, other)})
		}, ErrInvalid},
		"a gate of a launch gone": {3, func(s *AskStore) error {
			return s.Sync(ctx, gate.Key, AskNote{Action: AskAnswered, Response: conflict})
		}, ErrHandedOn},
		"an answer called a conflict": {3, func(s *AskStore) error {
			return s.Sync(ctx, gate.Key, AskNote{Action: AskQuarantined, Response: answered.Response})
		}, ErrInvalid},
		"NOT_YET without a time": {3, func(s *AskStore) error { return s.Sync(ctx, gate.Key, AskNote{Action: AskRepeat}) }, ErrInvalid},
		"an attempt left":        {3, func(s *AskStore) error { return s.Sync(ctx, gate.Key, AskNote{Action: AskLeave}) }, ErrInvalid},
		"a floor of nobody": {3, func(s *AskStore) error {
			return s.Sync(ctx, gate.Key, AskNote{Action: AskSuperseded, Floor: RevisionFloor{Revision: 3}})
		}, ErrInvalid},
		"a second NOT_YET": {4, func(s *AskStore) error {
			return s.Sync(ctx, gate.Key, AskNote{Action: AskRepeat, FirstNotYet: time.Unix(60, 0)})
		}, ErrInvalid},
		"a second answer":      {5, func(s *AskStore) error { return s.Sync(ctx, gate.Key, answered) }, ErrInvalid},
		"gone after an answer": {5, func(s *AskStore) error { return s.Sync(ctx, gate.Key, AskNote{Action: AskExclude}) }, ErrInvalid},
		"an answer after gone": {7, func(s *AskStore) error { return s.Sync(ctx, key(9, StepGate, nodeB), AskNote{Action: AskAnswered}) }, ErrInvalid},
		"a second promise": {9, func(s *AskStore) error {
			r := one(promise(0, func(p *record.TransitionPromise) { p.Exclusions[0].Sequence++ }))
			r.Key.Code = StepPromise
			return s.Prepare(ctx, r)
		}, ErrInvalid},
		"an ask before its promise is stored": {7, func(s *AskStore) error { return s.Prepare(ctx, rights) }, ErrInvalid},
		"other promises":                      {8, func(s *AskStore) error { return s.StorePromises(ctx, id(9), later) }, ErrOtherRequest},
		"promises before D2":                  {1, func(s *AskStore) error { return s.StorePromises(ctx, id(9), rights.Closes) }, ErrInvalid},
		"no promises":                         {7, func(s *AskStore) error { return s.StorePromises(ctx, id(9), nil) }, ErrInvalid},
		"a promise for one predecessor only":  {7, func(s *AskStore) error { return s.StorePromises(ctx, id(9), rights.Closes[:1]) }, ErrInvalid},
		"promises of another attempt":         {0, func(s *AskStore) error { return s.StorePromises(ctx, id(9), rights.Closes) }, ErrNoAsk},
		"promises after the end":              {13, func(s *AskStore) error { return s.StorePromises(ctx, id(9), rights.Closes) }, ErrAttemptOver},
		"a close for another promise": {9, func(s *AskStore) error {
			c := closedBy(rights, 0, fence.OriginChoice)
			c.Promise = later[0].Promise
			return s.StoreClosed(ctx, id(9), c)
		}, ErrInvalid},
		"a close before the promise": {7, func(s *AskStore) error { return s.StoreClosed(ctx, id(9), closedBy(rights, 0, fence.OriginChoice)) }, ErrInvalid},
		"a close after the end":      {13, func(s *AskStore) error { return s.StoreClosed(ctx, id(9), closedBy(rights, 0, fence.PartnerMemory)) }, ErrAttemptOver},
		"an ask after the end":       {13, func(s *AskStore) error { return s.Prepare(ctx, gate) }, ErrAttemptOver},
		"a load after the end":       {13, func(s *AskStore) error { _, err := s.Load(ctx, gate.Key); return err }, ErrAttemptOver},
		"a second end":               {13, func(s *AskStore) error { return s.End(ctx, id(9), AskSuperseded, "x") }, ErrAttemptOver},
		"an end that is none":        {2, func(s *AskStore) error { return s.End(ctx, id(9), AskAnswered, "x") }, ErrInvalid},
	} {
		disk := newDisk(t, 1, vfs.Lose)
		s := openAsks(t, disk, controller)
		for _, call := range askLife(t)[:x.n] {
			if err := call(ctx, s); err != nil {
				t.Fatal(name, err)
			}
		}
		before := askSays(t, s)
		disk.set(func(int, string, string) error { return nil })
		if err := x.call(s); !errors.Is(err, x.want) {
			t.Errorf("%s: %v", name, err)
		}
		if disk.n != 0 || askSays(t, s) != before {
			t.Errorf("%s: %d operations on the disk", name, disk.n)
		}
	}
}

// The same again is no error and no second record.
func TestAskStoreTakesARepeat(t *testing.T) {
	disk, life := newDisk(t, 1, vfs.Lose), askLife(t)
	s := openAsks(t, disk, controller)
	for i, call := range life[:11] {
		if err := call(t.Context(), s); err != nil {
			t.Fatal(i, err)
		}
		if i == 3 || i == 4 {
			continue // refused, above
		}
		disk.set(func(int, string, string) error { return nil })
		if err := call(t.Context(), s); err != nil || disk.n != 0 {
			t.Fatal(i, err, disk.n)
		}
	}
}

// An end that no reply made, before D2 and after it.
func TestAskStoreEndsWithoutAReply(t *testing.T) {
	for n := 1; n <= 3; n++ {
		disk := newDisk(t, 1, vfs.Lose)
		s := openAsks(t, disk, controller)
		for _, call := range askLife(t)[:n] {
			if err := call(t.Context(), s); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.End(t.Context(), id(9), AskNeedsOperator, "etcd-\x9brestored"); err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
		disk.Crash()
		s = openAsks(t, disk, controller)
		if list, err := s.Attempts(); err != nil || list[0].End == nil || list[0].End.Problem != "etcd-?restored" {
			t.Fatal(list, err)
		}
		if err := s.Prepare(t.Context(), under(t, requestTo(t, StepGate, controller))); !errors.Is(err, ErrAttemptOver) {
			t.Fatal(err)
		}
	}
}

// What an earlier launch asked is never asked again; what it learned of a registry revision stays.
func TestAskStoreOfAnEarlierLaunch(t *testing.T) {
	disk, life := newDisk(t, 1, vfs.Lose), askLife(t)
	s := openAsks(t, disk, controller)
	for _, call := range life[:5] {
		if err := call(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	s = openAsks(t, disk, launch(nodeB, life2))
	_, load := s.Load(t.Context(), key(9, StepGate, nodeC))
	for i, err := range []error{load, life[5](t.Context(), s), life[8](t.Context(), s), s.End(t.Context(), id(9), AskSuperseded, "x")} {
		if !errors.Is(err, ErrControllerRestarted) {
			t.Fatal(i, err)
		}
	}
	if list, err := s.Attempts(); err != nil || len(list) != 1 || !list[0].Restarted || list[0].Reserved.Epoch != 2 {
		t.Fatal(list, err)
	}
	_ = s.Close()
	s = openAsks(t, disk, controller)
	for _, call := range life[5:] {
		if err := call(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.Close()
	s = openAsks(t, disk, launch(nodeB, life2))
	for v, want := range map[byte]uint64{0x20: 37, 0x30: 37, 0x40: 0} {
		if f, err := s.Highest(t.Context(), []record.UUID{id(v)}); err != nil || f.Revision != want {
			t.Fatal(v, f, err)
		}
	}
}

// Damage of any kind closes the log by name, and leaves it as it is.
func TestAskStoreDamage(t *testing.T) {
	dir := AskDirectory + "/" + cluster.String() + "/" + id(9).String() + "/"
	for name, x := range map[string]struct {
		damage func(*faultFS)
		want   error
	}{
		"a flipped byte":    {func(d *faultFS) { flip(t, d, dir+askName(3), 60) }, ErrCorrupt},
		"an empty record":   {func(d *faultFS) { overwrite(t, d, dir+askName(9), nil) }, ErrCorrupt},
		"a hole":            {func(d *faultFS) { _ = d.Unlink(t.Context(), dir+askName(3)) }, ErrCorrupt},
		"an unknown name":   {func(d *faultFS) { plant(t, d, dir+"notes", []byte("x")) }, ErrCorrupt},
		"another cluster":   {func(d *faultFS) { plant(t, d, AskDirectory+"/"+id(77).String()+"/x", []byte("x")) }, ErrCorrupt},
		"two swapped":       {func(d *faultFS) { swap(t, d, dir+askName(3), dir+askName(6)) }, ErrCorrupt},
		"a newer record":    {func(d *faultFS) { flip(t, d, dir+askName(3), 9) }, ErrNewer},
		"a newer directory": {func(d *faultFS) { plant(t, d, "asks-v2/x", []byte("x")) }, ErrNewer},
		"a record elsewhere": {func(d *faultFS) {
			copyTo(t, d, dir+askName(1), strings.Replace(dir, id(9).String(), id(8).String(), 1)+askName(1))
		}, ErrCorrupt},
	} {
		disk := newDisk(t, 1, vfs.Lose)
		s := openAsks(t, disk, controller)
		for _, call := range askLife(t) {
			if err := call(t.Context(), s); err != nil {
				t.Fatal(err)
			}
		}
		_ = s.Close()
		x.damage(disk)
		for range 2 {
			if _, err := OpenAskStore(t.Context(), disk, cluster, controller); !errors.Is(err, x.want) {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
}

func contents(t testing.TB, d *faultFS, name string) []byte {
	t.Helper()
	info, err := d.Stat(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := d.Open(t.Context(), name, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, info.Size)
	if _, err := f.ReadAt(t.Context(), b, 0); err != nil {
		t.Fatal(err)
	}
	return b
}

// flip changes one byte. In the version it also makes the checksum fit, as a newer build would.
func flip(t *testing.T, d *faultFS, name string, at int) {
	b := contents(t, d, name)
	if b[at] ^= 1; at < headerBytes {
		b[at] = 9
		binary.BigEndian.PutUint32(b[len(b)-4:], crc32.Checksum(b[:len(b)-4], castagnoli))
	}
	overwrite(t, d, name, b)
}

func swap(t *testing.T, d *faultFS, x, y string) {
	a, b := contents(t, d, x), contents(t, d, y)
	overwrite(t, d, x, b)
	overwrite(t, d, y, a)
}

func copyTo(t *testing.T, d *faultFS, from, to string) { plant(t, d, to, contents(t, d, from)) }

func TestAskStoreHasOneWriter(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	if _, err := OpenAskStore(t.Context(), disk, cluster, controller); !errors.Is(err, vfs.ErrLocked) {
		t.Fatal(err)
	}
	if err := errors.Join(s.Close(), s.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Attempts(); !errors.Is(err, errClosed) || !errors.Is(s.Reconcile(t.Context()), errClosed) {
		t.Fatal(err)
	}
	openAsks(t, disk, controller)
}

// The last place of an attempt is for its end, and there is a bound to the attempts.
func TestAskStoreFull(t *testing.T) {
	records, attempts := maxAskRecords, maxAskAttempts
	defer func() { maxAskRecords, maxAskAttempts = records, attempts }()
	maxAskRecords, maxAskAttempts = 4, 1
	s, life := openAsks(t, newDisk(t, 1, vfs.Lose), controller), askLife(t)
	for _, call := range life[:3] {
		if err := call(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if err := life[3](t.Context(), s); !errors.Is(err, ErrAskLogFull) {
		t.Fatal(err)
	}
	if err := s.Found(t.Context(), id(8), foundHere(t)); !errors.Is(err, ErrAskLogFull) {
		t.Fatal(err)
	}
	if err := s.End(t.Context(), id(9), AskSuperseded, ""); err != nil {
		t.Fatal(err)
	}
}

// The bytes on the disk: a change of them needs another version.
func TestAskRecordBytes(t *testing.T) {
	r := askRecord{Cluster: cluster, Attempt: id(9), Ordinal: 9, Previous: record.Hash{1}, Kind: askEnd, Step: StepRights, Node: id(nodeC),
		End: AskEnd{Step: StepRights, Node: id(nodeC), Action: AskSuperseded, Floor: RevisionFloor{Node: id(nodeC), Revision: 37}, Problem: "x", At: time.Unix(1, 2)}}
	b, err := encodeAsk(r)
	if err != nil {
		t.Fatal(err)
	}
	f := askRecord{Cluster: cluster, Attempt: id(9), Ordinal: 1, Kind: askFound, Found: foundHere(t)}
	first, err := encodeAsk(f)
	if err != nil {
		t.Fatal(err)
	}
	promises, err := encodeAsk(askRecord{Cluster: cluster, Attempt: id(9), Ordinal: 8, Previous: record.Hash{1}, Kind: askPromises, Promises: rightsRequest(t).Closes})
	if err != nil {
		t.Fatal(err)
	}
	closed, err := encodeAsk(askRecord{Cluster: cluster, Attempt: id(9), Ordinal: 8, Previous: record.Hash{1}, Kind: askClosed, Closed: closedBy(rightsRequest(t), 0, fence.OriginChoice)})
	if err != nil {
		t.Fatal(err)
	}
	want := "4846534e41534b00" + "00010000" + "00000000"
	if got := hex.EncodeToString(b[:16]); got != want {
		t.Fatal(got)
	}
	for i, x := range [][]byte{first, b, promises, closed} {
		sum := sha256.Sum256(x)
		if got := hex.EncodeToString(sum[:8]); got != []string{"da01087c76996fa6", "ba784b5001f65fed", "f5c3248f9edb4192", "9fa17bec31479f6f"}[i] {
			t.Errorf("%d: %s, %d bytes", i, got, len(x))
		}
		again, err := decodeAsk(x)
		if err != nil {
			t.Fatal(err)
		}
		if y, err := encodeAsk(again); err != nil || !bytes.Equal(x, y) {
			t.Fatal(err)
		}
	}
}

// Damage names the one directory that a person moves away. While it is there neither Reconcile nor Reopen takes the log;
// after that only Reopen does, and it forgets that attempt alone, also what of it never got to the disk.
func TestAskStoreReopenForgetsWhatWasMoved(t *testing.T) {
	ctx := t.Context()
	disk := newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	if err := s.Found(ctx, id(8), foundHere(t)); err != nil {
		t.Fatal(err)
	}
	for _, call := range askLife(t)[:3] {
		if err := call(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	dir := s.attemptDir(id(9))
	if err := disk.Simulator.Unlink(ctx, dir+"/"+askName(2)); err != nil {
		t.Fatal(err)
	}
	disk.set(func(int, string, string) error { return errors.New("no space") })
	if err := s.Sync(ctx, key(9, StepGate, nodeC), AskNote{Action: AskExclude}); err == nil {
		t.Fatal("it was written")
	}
	disk.set(nil)
	bad := new(Damaged)
	reopen := func(ctx context.Context) error {
		forgot, err := s.Reopen(ctx)
		if len(forgot) != 0 {
			t.Errorf("it forgot %v, which is there", forgot)
		}
		return err
	}
	for _, read := range []func(context.Context) error{s.Reconcile, reopen} {
		if err := read(ctx); !errors.As(err, &bad) || bad.Path != dir || !errors.Is(err, ErrCorrupt) {
			t.Fatal(err)
		}
	}
	if err := disk.Simulator.Rename(ctx, dir, "kept"); err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(ctx); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a record is gone, and nobody said so: %v", err)
	}
	if forgot, err := s.Reopen(ctx); err != nil || !slices.Equal(forgot, []record.UUID{id(9)}) {
		t.Fatal(forgot, err)
	}
	if all, err := s.Attempts(); err != nil || len(all) != 1 || all[0].Attempt != id(8) {
		t.Fatalf("%+v, %v", all, err)
	}
	_ = s.Close()
	if all, err := openAsks(t, disk, controller).Attempts(); err != nil || len(all) != 1 {
		t.Fatalf("%+v, %v", all, err)
	}
}

// A file or a directory that is no attempt is named itself.
func TestAskStoreNamesWhatDoesNotBelongThere(t *testing.T) {
	for _, name := range []string{AskDirectory + "/" + cluster.String() + "/notes", AskDirectory + "/" + id(77).String() + "/x"} {
		disk := newDisk(t, 1, vfs.Lose)
		plant(t, disk.Simulator, name, []byte("x"))
		_, err := OpenAskStore(t.Context(), disk, cluster, controller)
		if bad := new(Damaged); !errors.As(err, &bad) || !strings.HasPrefix(name, bad.Path) || bad.Path == AskDirectory {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// filesOf is one directory of the disk.
func filesOf(t *testing.T, disk *faultFS, dir string) map[string][]byte {
	t.Helper()
	entries, err := tree{disk}.list(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, e := range entries {
		raw, damage, err := tree{disk}.read(t.Context(), dir+"/"+e.Name, e.Info, maxAskBytes)
		if err := errors.Join(damage, err); err != nil {
			t.Fatal(err)
		}
		out[e.Name] = raw
	}
	return out
}

// Whoever only reads the files sees the same damage as a load: a lost record, one of another place, and one that changed.
func TestCheckDirSeesDamage(t *testing.T) {
	disk := newDisk(t, 1, vfs.Lose)
	s := openAsks(t, disk, controller)
	for _, call := range askLife(t) {
		if err := call(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	d := start(t, disk, launch(nodeC, life1))
	ask := requestTo(t, StepGate, launch(nodeC, life1))
	if _, err := d.node.Handle(t.Context(), ask); err != nil {
		t.Fatal(err)
	}
	answers := Directory + "/" + cluster.String() + "/" + ask.Key.Attempt.String()
	for dir, file := range map[string]string{s.attemptDir(id(9)): askName(2), answers: fileName(StepGate)} {
		files := filesOf(t, disk, dir)
		files[file+tmpSuffix] = []byte("half of")
		if err := CheckDir(dir, files); err != nil || len(files) < 2 {
			t.Fatalf("%s: %v", dir, err)
		}
		for what, change := range map[string]func(map[string][]byte) string{
			"another attempt": func(map[string][]byte) string { return dir[:len(dir)-36] + id(77).String() },
			"another cluster": func(map[string][]byte) string { return dir[:len(dir)-73] + id(77).String() + dir[len(dir)-37:] },
			"no directory":    func(map[string][]byte) string { return dir[:len(dir)-37] },
			"a byte":          func(f map[string][]byte) string { f[file] = slices.Clone(f[file]); f[file][40] ^= 1; return dir },
			"a foreign name":  func(f map[string][]byte) string { f["x"] = nil; return dir },
		} {
			f := maps.Clone(files)
			if err := CheckDir(change(f), f); err == nil {
				t.Errorf("%s: %s", dir, what)
			}
		}
		if delete(files, file); (CheckDir(dir, files) == nil) != (dir == answers) {
			t.Errorf("%s: one is gone", dir)
		}
	}
}
