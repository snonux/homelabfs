package participant

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

func askOf(r Request) record.StepAsk {
	a := record.StepAsk{Ask: id(0x71), Attempt: r.Key.Attempt, Step: r.Key.Code, To: r.To, Trigger: uint8(r.Trigger)}
	for _, c := range r.Closes {
		a.Closes = append(a.Closes, record.StepClose{Predecessor: c.Predecessor, Promise: c.Promise})
	}
	return a
}

// sent is what the asker reads. It went through the codec, and the asker takes it as a reply to its ask.
func sent(t *testing.T, ask record.StepAsk, body record.StepRefusal, from record.Launch) record.StepRefusal {
	t.Helper()
	there := record.ControlHeader{Authority: record.Hash{1}, Closure: id(1), Sender: launch(nodeB, life1), Receiver: from, Session: id(4)}
	back := there
	back.Sender, back.Receiver = there.Receiver, there.Sender
	b, err := record.EncodeControl(record.NormalControl{Header: back, Payload: body})
	if err != nil {
		t.Fatalf("%s cannot be sent: %v", body.Name(), err)
	}
	c, err := record.DecodeControl(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.CheckStepReply(record.NormalControl{Header: there, Payload: ask}, c); err != nil {
		t.Fatalf("%s: %v", body.Name(), err)
	}
	return c.Payload.(record.StepRefusal)
}

// bareOf: an asker without the right is told to ask again as long as etcd did not say that it has none,
// whatever err has in it (C42).
func bareOf(t *testing.T, ask record.StepAsk, err error) {
	t.Helper()
	want := record.StepRefusal{Ask: ask.Ask, Attempt: ask.Attempt, Step: ask.Step, Verdict: record.StepNotYet, Reason: record.StepNotShown}
	got, ok := Refused{Err: err, Waiting: time.Minute}.Reply(ask)
	if !ok || !reflect.DeepEqual(sent(t, ask, got, ask.To), want) {
		t.Fatalf("an asker without the right is told %+v for %v", got, err)
	}
	want.Verdict, want.Reason = record.StepPerson, record.StepPersonRefused
	if got, ok := (Refused{Err: &noRightError{err}}).Reply(ask); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("an asker whom etcd refuses is told %+v for %v", got, err)
	}
}

// refusedAs checks what the controller is told, and that anybody else is told no more than that it is refused.
func refusedAs(t *testing.T, r Request, err error, name string) record.StepRefusal {
	t.Helper()
	if err == nil {
		t.Fatalf("no refusal, want %s", name)
	}
	if shown, ok := errors.AsType[*shownError](err); ok {
		err = shown.error // as if this asker had not been shown
	}
	ask := askOf(r)
	body, ok := Refused{Err: &shownError{error: err}, Waiting: 1500 * time.Millisecond}.Reply(ask)
	if !ok || body.Name() != name {
		t.Fatalf("%s (%v), want %s, for: %v", body.Name(), ok, name, err)
	}
	from := r.To
	if body.Verdict == record.StepOtherLaunch {
		from.Incarnation = id(0x99)
	}
	got := sent(t, ask, body, from)
	waits := got.Verdict == record.StepBusy || got.Verdict == record.StepNotYet
	if at, ok := errors.AsType[*atError](err); ok { // the door knows it better than the caller
		if since := uint64(time.Since(at.since).Milliseconds()); got.Verdict != record.StepBusy || at.since.IsZero() || got.Waiting > since || got.Waiting+60_000 < since {
			t.Fatalf("%s, at it for %d ms: %+v", name, since, got)
		}
		got.Waiting = 1500
	}
	if waits != (got.Waiting == 1500) || (got.Detail != "") != (waits || got.Verdict == record.StepPerson) {
		t.Fatalf("%s: %+v", name, got)
	}
	bareOf(t, ask, err)
	return got
}

// Every reason that the node itself has today, from the error that it really gives.
func TestRefusedFromTheRealError(t *testing.T) {
	self := launch(nodeC, life1)
	fresh := func(t *testing.T) (*faultFS, daemon) {
		disk := newDisk(t, 1, vfs.Lose)
		return disk, start(t, disk, self)
	}
	t.Run("door", func(t *testing.T) {
		var barred error
		_, _, door := behindDoor(t, func() error { return barred })
		r := requestTo(t, StepGate, launch(nodeA, life1))
		again, err := NewDoor(noEmergency, &reservedAll{attempt: id(9), counter: 2}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		_, err = askDoor(t, again, r)
		refusedAs(t, r, err, "PERSON(other)") // no steps
		barred = errors.New("latched")
		_, err = askDoor(t, door, r)
		refusedAs(t, r, err, "PERSON(emergency)")
		barred = nil
		done, err := door.Shut(record.Hash{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = askDoor(t, door, r)
		refusedAs(t, r, err, "BUSY")
		done(false)
		leave, err := door.place.enter(r.Key) // another request is being answered
		if err != nil {
			t.Fatal(err)
		}
		_, err = askDoor(t, door, r)
		refusedAs(t, r, err, "BUSY")
		leave()
	})
	t.Run("work", func(t *testing.T) {
		d := start(t, newDisk(t, 1, vfs.Lose), launch(nodeA, life1))
		done, err := d.rights[0].Admit()
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		r := requestTo(t, StepPreserve, launch(nodeA, life1))
		_, err = d.node.Handle(ctx, r)
		refusedAs(t, r, err, "NOT_YET(work)")
	})
	t.Run("another launch", func(t *testing.T) {
		_, d := fresh(t)
		r := requestTo(t, StepGate, launch(nodeC, life2))
		_, err := d.node.Handle(t.Context(), r)
		refusedAs(t, r, err, "OTHER_LAUNCH")
	})
	t.Run("another node", func(t *testing.T) {
		_, d := fresh(t)
		r := requestTo(t, StepGate, launch(nodeB, life1))
		_, err := d.node.Handle(t.Context(), r)
		for _, err := range []error{err, &shownError{error: err}} {
			if body, ok := (Refused{Err: err}).Reply(askOf(r)); ok || !reflect.DeepEqual(body, record.StepRefusal{}) {
				t.Fatalf("a request that no controller sends got %+v", body)
			}
		}
	})
	t.Run("unknown predecessor", func(t *testing.T) {
		_, d := fresh(t)
		r := requestTo(t, StepGate, self)
		r.Closes[1].Predecessor[0] = 0xff
		_, err := d.node.Handle(t.Context(), r)
		refusedAs(t, r, err, "PERSON(unknown-predecessor)")
	})
	t.Run("other request", func(t *testing.T) {
		_, d := fresh(t)
		handle(t, d, requestTo(t, StepPromise, self))
		r := requestTo(t, StepRights, self)
		for i, c := range r.Closes {
			r.Closes[i].Promise = promiseBytes(t, c.Predecessor, 9, 3)
		}
		_, err := d.node.Handle(t.Context(), r)
		refusedAs(t, r, err, "PERSON(other-request)")
	})
	t.Run("full", func(t *testing.T) {
		defer func(n int) { maxAnswers = n }(maxAnswers)
		maxAnswers = 0
		_, d := fresh(t)
		r := requestTo(t, StepGate, self)
		_, err := d.node.Handle(t.Context(), r)
		refusedAs(t, r, err, "PERSON(store-full)")
	})
	t.Run("damage and newer", func(t *testing.T) {
		for name, b := range map[string][]byte{"PERSON(damage)": []byte("damaged"), "PERSON(newer-format)": nil} {
			disk, d := fresh(t)
			gate := requestTo(t, StepGate, self)
			resp, err := d.node.Handle(t.Context(), gate)
			if err != nil {
				t.Fatal(err)
			}
			if b == nil {
				b = slices.Clone(resp.Answer)
				b[9] = 9 // the version
				binary.BigEndian.PutUint32(b[len(b)-4:], crc32.Checksum(b[:len(b)-4], castagnoli))
			}
			overwrite(t, disk, d.node.store.dir()+"/"+gate.Key.Attempt.String()+"/"+fileName(StepGate), b)
			later := launch(nodeC, life2)
			d = start(t, disk, later)
			r := requestTo(t, StepPreserve, later)
			_, err = d.node.Handle(t.Context(), r)
			refusedAs(t, r, err, name)
		}
	})
	t.Run("disk", func(t *testing.T) {
		seen := map[string]int{}
		for at := 1; ; at++ {
			disk, d := fresh(t)
			last := false
			cause := syscall.ENOSPC
			disk.set(func(n int, op, name string) error {
				if n == at {
					last = true
					return cause
				}
				return nil
			})
			r := requestTo(t, StepGate, self)
			_, err := d.node.Handle(t.Context(), r)
			disk.set(nil)
			if !last {
				break
			}
			if err == nil {
				continue
			}
			want := "NOT_YET(no-room)"
			if errors.Is(err, ErrFailed) {
				want = "PERSON(store-failed)"
			}
			refusedAs(t, r, err, want)
			seen[want]++
		}
		if len(seen) != 2 {
			t.Fatal(seen)
		}
	})
}

// What the promise store and etcd say, through the real path of C1 and C2.
func TestRefusedByThePromise(t *testing.T) {
	self, a := launch(nodeC, life1), authority(0x20)
	for name, c := range map[string]struct {
		result promise.Result
		err    error
	}{
		"NOT_YET(coordination)":           {promise.Result{Outcome: promise.WaitingCoordination}, nil},
		"NOT_YET(startup-floor)":          {promise.Result{}, promise.ErrIncomplete},
		"PERSON(coordination-denied)":     {promise.Result{}, fmt.Errorf("%w: %w: %w", promise.ErrIncomplete, promise.ErrGrantDenied, coord.ErrDenied)},
		"PERSON(coordination-unreadable)": {promise.Result{}, fmt.Errorf("%w: %w", promise.ErrIncomplete, promise.ErrGrantUnreadable)},
		"PERSON(damage)":                  {promise.Result{}, promise.ErrQuarantined},
		"PERSON(store-failed)":            {promise.Result{}, fmt.Errorf("%w: %w", promise.ErrFailed, syscall.ENOSPC)},
		"PERSON(other)":                   {promise.Result{}, promise.ErrForeignGeneration},
		"NEVER(counters-exhausted)":       {promise.Result{Outcome: promise.NeedsOperator, Epoch: math.MaxUint64, Term: 7}, nil},
		"NEVER(retired)":                  {promise.Result{}, promise.ErrRetired},
		"NEVER(invalid-promise)":          {promise.Result{}, promise.ErrInvalid},
	} {
		for _, step := range []uint16{StepPromise, StepRights} {
			says := &promiseSays{result: c.result, err: c.err}
			s, err := OpenStore(t.Context(), newDisk(t, 1, vfs.Lose), cluster, self.Node)
			if err != nil {
				t.Fatal(err)
			}
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: Rights(a, hashOf(t, a), self)[0]}, Predecessor: a, Store: says, Flush: granted(0)})
			if err != nil {
				t.Fatal(err)
			}
			n, err := NewNode(Config{Self: self, Store: s, Promises: says, Closures: []Closure{{Authority: a, Rights: []*fence.Participant{p}, Ledger: &ledger{node: nodeC}}}})
			if err != nil {
				t.Fatal(err)
			}
			r := onePredecessor(t, step, self, a, 9, 1, 2, 1)
			_, err = n.Handle(t.Context(), r)
			got := refusedAs(t, r, err, name)
			if strings.HasPrefix(name, "NEVER") && got.Predecessor != hashOf(t, a) || name == "NEVER(counters-exhausted)" && (got.Epoch != math.MaxUint64 || got.Term != 7) {
				t.Fatalf("%+v", got)
			}
		}
	}
	d := start(t, newDisk(t, 1, vfs.Lose), launch(nodeA, life1))
	r := sized(t, requestTo(t, StepRights, launch(nodeA, life1)), 4096, 4096)
	_, err := d.node.Handle(t.Context(), r)
	refusedAs(t, r, err, "NEVER(answer-too-large)")

	d = start(t, newDisk(t, 1, vfs.Lose), self)
	held := attemptAt(t, 8, StepPromise, self, 2)
	held.Closes = held.Closes[:1]
	handle(t, d, sized(t, held, 4096))
	r = requestTo(t, StepPromise, self)
	r.Closes = r.Closes[:1]
	r = sized(t, r, 4096)
	_, err = d.node.Handle(t.Context(), r)
	refusedAs(t, r, err, "NEVER(conflict-too-large)")

	x, y := authority(0x20), authority(0x20)
	y.ManifestVersion = 2
	d, _ = startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, x, y)
	r = onePredecessor(t, StepGate, self, x, 9, 3, 5, 1)
	r.Closes = append(r.Closes, Close{Predecessor: hashOf(t, y)})
	r.Closes[0].Promise = nil
	slices.SortFunc(r.Closes, func(a, b Close) int { return slices.Compare(a.Predecessor[:], b.Predecessor[:]) })
	_, err = d.node.Handle(t.Context(), r)
	refusedAs(t, r, err, "NEVER(two-predecessors-of-one-volume)")
}

// both is a request of C1 or C2 for two predecessors at one registry revision.
func both(t *testing.T, step uint16, to record.Launch, attempt byte, revision, counter uint64, auths ...record.NormalAuthority) Request {
	r := onePredecessor(t, step, to, auths[0], attempt, revision, counter, 1)
	for _, a := range auths[1:] {
		r.Closes = append(r.Closes, onePredecessor(t, step, to, a, attempt, revision, counter, 1).Closes...)
	}
	slices.SortFunc(r.Closes, func(a, b Close) int { return slices.Compare(a.Predecessor[:], b.Predecessor[:]) })
	return r
}

// C23. The refusal has the highest kept revision over every predecessor, and not that of the first one
// that refused: an attempt with exactly this revision is taken. Without a floor there is no number, and
// the refusal is that of the floor.
func TestRefusedNamesTheHighestKeptRevision(t *testing.T) {
	self, x, y := launch(nodeC, life1), authority(0x20), authority(0x30)
	for _, high := range []record.NormalAuthority{x, y} {
		d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, x, y)
		low := x
		if hashOf(t, high) == hashOf(t, x) {
			low = y
		}
		handle(t, d, both(t, StepPromise, self, 7, 5, 2, low))
		handle(t, d, both(t, StepPromise, self, 8, 9, 2, high))
		for _, step := range []uint16{StepPromise, StepRights} {
			r := both(t, step, self, 9, 4, 3, x, y)
			_, err := d.node.Handle(t.Context(), r)
			got := refusedAs(t, r, err, "NEVER(registry-revision)")
			if got.Kept != 9 || got.Epoch != 2 || got.Term != 2 || got.Predecessor != r.Closes[0].Predecessor {
				t.Fatalf("step %d: %+v", step, got)
			}
			if way := WayOut(got); !strings.Contains(way, "revision 9 ") || !strings.Contains(way, "restarts every daemon") || !strings.Contains(way, "own exclusion") {
				t.Fatal(way)
			}
		}
		handle(t, d, both(t, StepPromise, self, 10, 9, 4, x, y))
	}

	d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, x, y)
	handle(t, d, both(t, StepPromise, self, 7, 5, 2, x, y))
	r := both(t, StepPromise, self, 9, 4, 3, x, y)
	second := x // the first one refuses
	if hashOf(t, x) == r.Closes[0].Predecessor {
		second = y
	}
	d.node.promises = blindFloor{d.promises, second.Volumes[0].Volume}
	_, err := d.node.Handle(t.Context(), r)
	refusedAs(t, r, err, "PERSON(damage)")
	// The same if the floor was still read before the promise.
	err = d.node.withKept(r, &Refusal{Predecessor: r.Closes[0].Predecessor, Reason: ReasonRevision})
	refusedAs(t, r, err, "PERSON(damage)")
}

// blindFloor cannot read the floor of one volume.
type blindFloor struct {
	Promises
	volume record.UUID
}

func (b blindFloor) Floor(l promise.Lineage) (promise.Floor, error) {
	if l.Volume == b.volume {
		return promise.Floor{}, promise.ErrQuarantined
	}
	return b.Promises.Floor(l)
}

// C24. A promise above the registry of this node is refused before any effect, with the node's own
// revision; at it, and once the registry was raised, it is taken. D3 and D4 have no promise.
func TestRevisionAhead(t *testing.T) {
	self, a := launch(nodeA, life1), authority(0x20)
	for _, step := range []uint16{StepPromise, StepRights} {
		disk := newDisk(t, 1, vfs.Lose)
		d, _ := startOver(t, disk, self, &etcd{}, a)
		own, open := uint64(5), d.open()
		d.node.revision = func() uint64 { return own }
		disk.set(func(int, string, string) error { return nil }) // it counts the writes
		for _, ahead := range []uint64{6, math.MaxUint64} {
			r := onePredecessor(t, step, self, a, 9, ahead, 2, 1)
			_, err := d.node.Handle(t.Context(), r)
			got := refusedAs(t, r, err, "PERSON(revision-ahead)")
			if got.Own != 5 || !strings.Contains(WayOut(got), "has registry revision 5.") {
				t.Fatalf("%+v", got)
			}
			if f, err := d.promises.Floor(promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(0x20)}); err != nil || f.Promise != nil || disk.n != 0 || d.open() != open || d.ledger.calls != 0 || len(d.node.store.gates.stopped) != 0 {
				t.Fatalf("step %d at %d had an effect: %d writes, %d open, %v", step, ahead, disk.n, d.open(), err)
			}
		}
		own = 0 // not known
		r := onePredecessor(t, step, self, a, 9, 5, 2, 1)
		_, err := d.node.Handle(t.Context(), r)
		refusedAs(t, r, err, "PERSON(other)")
		own = 5
		handle(t, d, r)
		own = 6
		handle(t, d, onePredecessor(t, step, self, a, 10, 6, 3, 1))
		own = 1 // a stored answer is given all the same
		handle(t, d, r)
	}
	d := start(t, newDisk(t, 1, vfs.Lose), self)
	cfg := Config{Self: self, Store: d.node.store, Promises: d.promises, Revision: func() uint64 { return 1 }}
	for _, c := range d.node.closures {
		cfg.Closures = append(cfg.Closures, c)
	}
	if _, err := newNode(cfg); err != nil {
		t.Fatal(err)
	}
	cfg.Revision = nil
	if _, err := newNode(cfg); !errors.Is(err, ErrInvalid) {
		t.Fatal("a node that does not know its registry:", err)
	}
}

// An error with several names gets the one that needs a person, one without a name too, and every one
// makes a body that can be sent, also if it is long or has line ends.
func TestRefusedOfManyErrors(t *testing.T) {
	r := requestTo(t, StepRights, launch(nodeC, life1))
	first := r.Closes[0].Predecessor
	never := func(reason Reason, kept uint64) error {
		return fmt.Errorf("a: %w", &Refusal{Predecessor: first, Reason: reason, Kept: kept})
	}
	for _, c := range []struct {
		want string
		errs []error
	}{
		{"PERSON(other)", []error{errors.New("no name")}},
		{"PERSON(other)", []error{syscall.ENOSPC}}, // not of the answer
		{"PERSON(other)", []error{promise.ErrIncomplete}},
		{"PERSON(emergency)", []error{ErrNotYet, ErrCorrupt, ErrEmergency}},
		{"PERSON(promise-gone)", []error{ErrNotYet, ErrPromiseGone}},
		{"PERSON(damage)", []error{ErrBlocked, ErrNewer, ErrCorrupt}},
		{"PERSON(damage)", []error{ErrBlocked, syscall.EIO}},
		{"PERSON(newer-format)", []error{ErrBlocked, ErrNewer}},
		{"PERSON(store-failed)", []error{errNotStored, syscall.ENOSPC, ErrFailed}},
		{"PERSON(store-failed)", []error{context.Canceled, fence.ErrFailed}},
		{"PERSON(coordination-denied)", []error{ErrNotYet, promise.ErrIncomplete, promise.ErrGrantDenied}},
		{"PERSON(write-uncertain)", []error{context.Canceled, ErrUncertain, ErrFailed}},
		{"PERSON(damage)", []error{never(ReasonRetired, 0), promise.ErrQuarantined}},
		{"PERSON(other)", []error{&RevisionAhead{Promise: 3}}}, // without its number
		{"PERSON(other)", []error{never(ReasonRevision, 0)}},
		{"PERSON(other)", []error{never(0, 0)}},
		{"PERSON(other)", []error{never(ReasonSharedVolume+1, 0)}}, // not-the-controller
		{"PERSON(other)", []error{never(ReasonNotReserved+1, 0)}},
		{"PERSON(other)", []error{&Refusal{Reason: ReasonRetired, Predecessor: record.Hash{0xff}}}}, // not asked for
		{"PERSON(revision-ahead)", []error{ErrNotYet, &RevisionAhead{Promise: 3, Own: 2}}},
		{"NEVER(retired)", []error{ErrNotYet, never(ReasonRetired, 0)}},
		{"NOT_YET(no-room)", []error{errNotStored, syscall.EDQUOT}},
		{"NOT_YET(startup-floor)", []error{ErrNotYet, promise.ErrIncomplete, context.DeadlineExceeded}},
		{"NOT_YET(coordination)", []error{ErrNotYet, context.DeadlineExceeded}},
		{"NOT_YET(work)", []error{context.Canceled}},
		{"BUSY", []error{ErrBusy, context.Canceled}},
	} {
		refusedAs(t, r, errors.Join(c.errs...), c.want)
		slices.Reverse(c.errs)
		long := fmt.Errorf("%s\x00\xff\n%w", strings.Repeat("ä\n", 4000), errors.Join(c.errs...))
		refusedAs(t, r, long, c.want)
	}
	// The zero value says least, and time does not run backwards.
	if got, ok := (Refused{}).Reply(askOf(r)); !ok || got.Name() != "NOT_YET(not-shown)" {
		t.Fatalf("%+v", got)
	}
	if got, _ := (Refused{Err: &shownError{error: ErrBusy}, Waiting: -time.Hour}).Reply(askOf(r)); got.Waiting != 0 {
		t.Fatalf("%+v", got)
	}
	for _, other := range []record.StepRefusal{{Verdict: record.StepBusy}, {Verdict: record.StepNever, Reason: 2}, {Verdict: record.StepNotYet, Reason: 1}, {Verdict: record.StepNotYet, Reason: 10}, {Verdict: 9, Reason: 1}} {
		if WayOut(other) != "" {
			t.Errorf("%s has a way out", other.Name())
		}
	}
}
