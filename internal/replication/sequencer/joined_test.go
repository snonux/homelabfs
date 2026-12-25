package sequencer_test

import (
	"crypto/sha256"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

// joined is the joining as a daemon will have it: one Machine, one real view for ordinary
// writes and transactions, the real verifier, and the real service of A, whose Lock every
// call of the Machine runs under. B's memory roles are real, the wire is a queue.
type joined struct {
	*mixed
	service *fsservice.TransactionService
	lock    sync.Mutex
	wire    []origintxn.Message // to B; under wireLock, for the service sends under its lock
	wired   sync.Mutex
	client  fsapi.SessionRequest
}

func (j *joined) Send(m origintxn.Message) error {
	j.wired.Lock()
	defer j.wired.Unlock()
	j.wire = append(j.wire, m)
	return nil
}

// Closed implements TransactionGate.
func (j *joined) Closed() bool { return false }

// serviceFrames is the service's chain, which is built after the verifier.
type serviceFrames struct{ j *joined }

func (s serviceFrames) Frame(ref record.NormalRef) ([]byte, bool) {
	return s.j.service.Frames().Frame(ref)
}

func (s serviceFrames) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	return s.j.service.Frames().ResultAcceptance(grant)
}

// emptyLog is A's journal, whose frames the Machine places.
type emptyLog struct{ frameLog }

func (emptyLog) Empty() (bool, error)            { return true, nil }
func (emptyLog) Holds(record.Hash) (bool, error) { return false, nil }

func newJoined(t *testing.T) *joined {
	t.Helper()
	return newJoinedSeen(t, func(v *logicalview.Store) sequencer.View { return v })
}

// newJoinedSeen lets the Machine see the view through what seen makes of it.
func newJoinedSeen(t *testing.T, seen func(*logicalview.Store) sequencer.View) *joined {
	t.Helper()
	x := newMixed(t)
	j := &joined{mixed: x}
	verifier, err := verify.New(verify.Config{Authority: x.authority, Frames: x.frames, Delegate: allow{}, Transactions: &verify.Transactions{Frames: serviceFrames{j}, Runs: true}})
	if err != nil {
		t.Fatal(err)
	}
	x.seeBoth(verifier)
	base := record.Hash(sha256.Sum256([]byte("baseline")))
	x.machine, err = sequencer.NewJoined(t, sequencer.Config{Authority: x.authority, Closure: "closure", Stream: x.stream(launchA.Node), Baseline: base,
		Planner: x.planner, View: seen(x.view), Verifier: x.verifier, Ledger: x.ledgers[volume], Frames: x.flaky, Network: x.net, Budget: x.budget},
		sequencer.RunInputs{Ledgers: map[record.UUID]sequencer.Ledger{second: x.ledgers[second]}, Certificates: framesUnder{x.flaky}, Stop: func(map[record.UUID]uint64) {}, Now: time.Now},
		func(m *sequencer.Machine) error {
			j.service, err = fsservice.NewTransactionService(fsservice.TransactionConfig{View: x.view, Authority: x.authority, Baseline: base, Journals: x.journal, Log: emptyLog{}, Carrier: j,
				Views: []fsservice.TransactionView{{ID: uid(55), Volume: volume}, {ID: uid(56), Volume: second}}, FreshHistory: true, Gate: j, Clock: fixedClock{},
				Order: m, Room: x.gate, Place: m.PlaceFrame, Lock: &j.lock, Stuck: m.Stuck})
			return err
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(j.service.Close)
	if err := x.machine.PartnerKnowsOrder(launchB); err != nil {
		t.Fatal(err)
	}
	if j.client, err = fsapi.NewSessionRequest(x.session, owner); err != nil {
		t.Fatal(err)
	}
	return j
}

// framesUnder reads A's certificates back.
type framesUnder struct{ frames *flakyFrames }

func (f framesUnder) Certificate(ref record.NormalRef) ([]byte, error) {
	if raw, ok := f.frames.Frame(ref); ok {
		return raw, nil
	}
	return nil, fsapi.NotFound
}

// step moves the Machine once and all messages, and says whether anything happened.
func (j *joined) step() bool {
	j.t.Helper()
	j.lock.Lock()
	e, err := j.machine.Step(j.t.Context())
	if err != nil {
		j.lock.Unlock()
		j.t.Fatal(err)
	}
	if e.Kind == sequencer.Granted {
		for _, l := range []record.Launch{launchA, launchO1, launchO2} {
			if j.net.last(j.t, "grant").to == l {
				j.origin(l).complete(true)
			}
		}
	}
	j.lock.Unlock()
	j.service.Advance()
	moved := e.Kind != sequencer.Idle && e.Kind != sequencer.Waiting
	for {
		j.wired.Lock()
		out := j.wire
		j.wire = nil
		j.wired.Unlock()
		if len(out) == 0 {
			return moved
		}
		moved = true
		for _, m := range out {
			j.toPartner(m)
		}
	}
}

func (j *joined) toPartner(m origintxn.Message) {
	j.t.Helper()
	if m.Kind == origintxn.MsgGrant {
		j.lock.Lock()
		err := j.toB(m.To)
		j.lock.Unlock()
		if err != nil {
			j.t.Fatal(err)
		}
	}
	if err := j.mem[launchB].Handle(m); err != nil {
		j.t.Fatal(err)
	}
	for _, answer := range j.mem[launchB].Outbox() {
		if err := j.service.Deliver(answer); err != nil {
			j.t.Fatal(err)
		}
	}
}

// until moves the closure until done. The view's barrier runs beside it, so an idle step is
// no end.
func (j *joined) until(done func() bool) {
	j.t.Helper()
	for !done() {
		if j.t.Context().Err() != nil || j.service.Err() != nil {
			j.t.Fatalf("service %v, Machine stuck %v", j.service.Err(), j.machine.Stuck())
		}
		if !j.step() {
			runtime.Gosched()
		}
	}
}

func answerOf[T fsapi.Reply[T]](j *joined, c *fsapi.Completion[T]) T {
	j.t.Helper()
	j.until(func() bool {
		select {
		case <-c.Done():
			return true
		default:
			return false
		}
	})
	out, err := c.Wait(j.t.Context())
	if err != nil {
		j.t.Fatal(err)
	}
	return out
}

func (j *joined) move(number uint64, from, to fsapi.Endpoint) *fsapi.Completion[fsapi.TransactionOutcome] {
	j.t.Helper()
	original, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: j.session, Number: number}, Operation: fsapi.Rename, Source: from, Destination: to, Replacement: fsapi.NoReplace})
	if err != nil {
		j.t.Fatal(err)
	}
	r, err := fsapi.NewExecuteRequest(original, owner)
	if err != nil {
		j.t.Fatal(err)
	}
	return j.service.Execute(r)
}

// put submits an ordinary write under the one lock.
func (j *joined) put(from record.Launch, op byte) {
	j.lock.Lock()
	defer j.lock.Unlock()
	j.write(from, op)
}

func (j *joined) published(op byte) bool {
	r, err := j.observe(owner, fsapi.Command{Operation: fsapi.Getattr, Object: file})
	return err == nil && r.Attr.Size == int64(op)
}

var (
	here  = fsapi.Endpoint{Volume: volume, View: uid(55), Components: []string{"f"}}
	there = fsapi.Endpoint{Volume: second, View: uid(56), Components: []string{"g"}}
)

// One view shows ordinary writes and transactions of one order: a rename across the volumes
// between writes of each origin, one of them queued while the transaction runs. Every slot
// of both is in one chain, and the name and the bytes are those of that order.
func TestOneViewShowsWritesAndTransactions(t *testing.T) {
	for _, o := range []record.Launch{launchO1, launchA} {
		t.Run(o.Node.String()[:2]+o.Node.String()[34:], func(t *testing.T) {
			j := newJoined(t)
			if out := answerOf(j, j.service.RegisterSession(j.client)); out.State != fsapi.SessionReady {
				t.Fatalf("%+v", out)
			}
			j.put(o, 1)
			j.until(func() bool { return j.published(1) })
			first := j.move(1, here, there)
			j.put(o, 2)
			if out := answerOf(j, first); out.State != fsapi.Committed {
				t.Fatalf("%+v", out)
			}
			j.until(func() bool { return j.published(2) })
			if out := answerOf(j, j.move(2, there, here)); out.State != fsapi.Committed {
				t.Fatalf("%+v", out)
			}
			j.put(o, 3)
			j.until(func() bool { return j.published(3) })
			j.until(func() bool { return !j.step() })
			ordinary, complete := 0, 0
			for _, s := range j.chain() {
				switch s.kind {
				case record.NormalGrantKind:
					ordinary++
				case record.TxnCompleteKind:
					complete++
				}
			}
			if ordinary != 3 || complete != 2 {
				t.Fatalf("%d writes and %d transactions in the chain", ordinary, complete)
			}
			if r, err := j.observe(owner, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "f"}); err != nil || r.Attr.Object != file {
				t.Fatalf("%+v, %v", r, err)
			}
		})
	}
}

// What the order refuses is answered by name, is as if it had never been asked for, and gets
// its turn when it comes again.
func TestARefusedRunIsAnswered(t *testing.T) {
	j := newJoined(t)
	j.gate.refuse = fsapi.Busy
	if out := answerOf(j, j.service.RegisterSession(j.client)); out.State != fsapi.SessionRejected || out.Code != fsapi.AuthorityUnavailable {
		t.Fatalf("a refused session: %+v", out)
	}
	j.gate.refuse = nil
	if out := answerOf(j, j.service.RegisterSession(j.client)); out.State != fsapi.SessionReady {
		t.Fatalf("the same again: %+v", out)
	}
	j.gate.refuse = fsapi.Busy
	if out := answerOf(j, j.move(1, here, there)); out.State != fsapi.Rejected || out.Claimed || out.Code != fsapi.AuthorityUnavailable {
		t.Fatalf("a refused request: %+v", out)
	}
	if !j.service.Quiescent() {
		t.Fatal("something is still open")
	}
	end, err := fsapi.NewRetirementRequest(j.client, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if out := answerOf(j, j.service.RetireSession(end)); out.State != fsapi.SessionRejected || out.Code != fsapi.AuthorityUnavailable {
		t.Fatalf("a refused end: %+v", out)
	}
	j.gate.refuse = nil
	if out := answerOf(j, j.move(1, here, there)); out.State != fsapi.Committed {
		t.Fatalf("the same request again: %+v", out)
	}
}

// If what goes over the Machine cannot be built, there is no Machine, and the one that the
// builder saw grants nothing.
func TestNoMachineWithoutItsService(t *testing.T) {
	x := newMixed(t)
	broken := errors.New("broken")
	var kept *sequencer.Machine
	m, err := sequencer.NewJoined(t, sequencer.Config{Authority: x.authority, Closure: "closure", Stream: x.stream(launchA.Node), Baseline: sha256.Sum256([]byte("baseline")),
		Planner: x.planner, View: headView{x.view}, Verifier: allow{}, Ledger: x.ledgers[volume], Frames: x.flaky, Network: x.net, Budget: x.budget},
		sequencer.RunInputs{Ledgers: map[record.UUID]sequencer.Ledger{second: x.ledgers[second]}, Certificates: framesUnder{x.flaky}, Stop: func(map[record.UUID]uint64) {}, Now: time.Now},
		func(m *sequencer.Machine) error { kept = m; return broken })
	if m != nil || !errors.Is(err, broken) || kept == nil {
		t.Fatalf("%v, %v", m, err)
	}
	if _, err := kept.SubmitRun(origintxn.RunRequest{}); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("a run: %v", err)
	}
	if _, err := kept.Step(t.Context()); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("a step: %v", err)
	}
}
