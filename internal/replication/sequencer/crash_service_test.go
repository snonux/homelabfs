package sequencer_test

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// crashService is A of the crash world as a daemon will have it: the real service over the
// real Machine and one real view, and its successor over the recovered history.
type crashService struct {
	w       *crashWorld
	service *fsservice.TransactionService
	node    *crashNode
	first   []storage.Snapshot // what the first authority was installed over
	history *fsservice.TransactionHistory
	client  fsapi.SessionRequest
}

func newCrashService(t *testing.T, seed uint64, loss vfs.LossMode, with func(*crashWorld)) *crashService {
	t.Helper()
	s := &crashService{}
	s.w = newCrashWorldWith(t, simulated(t, seed, loss), func(w *crashWorld) {
		s.w, w.served = w, s
		if with != nil {
			with(w)
		}
	})
	var err error
	if s.client, err = fsapi.NewSessionRequest(s.w.session, owner); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.service.Close() })
	return s
}

// see gives the fixture the one view of both volumes, over the baseline or what was
// recovered, and the real verifier of A's own chain.
func (s *crashService) see(a record.NormalAuthority) {
	t := s.w.t
	t.Helper()
	s.w.f.authority = a
	verifier, err := verify.New(verify.Config{Authority: a, Frames: s.w.f.frames, Delegate: allow{}, Transactions: &verify.Transactions{Frames: s, Runs: true}})
	if err != nil {
		t.Fatal(err)
	}
	x := &mixed{fixture: s.w.f}
	images := bothBaselines(a)
	if s.history != nil {
		images = s.history.Images()
	} else {
		s.first = images
	}
	x.seeImages(verifier, images)
}

// Frame and ResultAcceptance are the service's chain, which is built after the verifier.
func (s *crashService) Frame(ref record.NormalRef) ([]byte, bool) {
	return s.service.Frames().Frame(ref)
}

func (s *crashService) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	return s.service.Frames().ResultAcceptance(grant)
}

// Send implements TransactionCarrier. The service sends under A's lock.
func (s *crashService) Send(m origintxn.Message) error {
	s.node.send(m)
	return nil
}

// Closed implements TransactionGate.
func (*crashService) Closed() bool { return false }

func (s *crashService) build(a record.NormalAuthority, n *crashNode) error {
	w := s.w
	if s.service != nil {
		s.service.Close()
	}
	s.node = n
	c := fsservice.TransactionConfig{View: w.f.view, Authority: a, Baseline: w.baseline, Journals: w.journal, Log: emptyLog{}, Carrier: s,
		Views: []fsservice.TransactionView{{ID: uid(55), Volume: volume}, {ID: uid(56), Volume: second}}, FreshHistory: s.history == nil, Gate: s, Clock: fixedClock{},
		Order: w.machine, Room: w.gate, Place: w.machine.PlaceFrame, Lock: &n.mu, Stuck: w.machine.Stuck}
	var err error
	if s.history == nil {
		s.service, err = fsservice.NewTransactionService(c)
	} else {
		s.service, err = fsservice.ResumeTransactionService(c, s.history)
	}
	return err
}

func (s *crashService) deliver(m origintxn.Message) error {
	_ = s.service.Deliver(m) // a service that failed says so in Err
	return nil
}

func (s *crashService) recover(in origintxn.RecoverInput) (*origintxn.Recovered, error) {
	var err error
	s.history, err = fsservice.RecoverTransactions(s.w.t.Context(), fsservice.TransactionRecovery{Evidence: in, Images: s.first, MaxBytes: 64 << 10,
		Retain: func(context.Context, []origintxn.Equivalent) error { return nil }})
	if err != nil {
		return nil, err
	}
	return origintxn.Recover(in) // the same again, for the world's bookkeeping
}

// next ends the authority and lets a be the next A, with B as before.
func (s *crashService) next(a int) {
	s.w.t.Helper()
	s.service.Close()
	if err := s.w.takeover(a, inB); err != nil {
		s.w.t.Fatal(err)
	}
	s.service.Resume()
}

// until moves the closure until done. The view's barrier runs beside it.
func (s *crashService) until(done func() bool) {
	s.w.t.Helper()
	for !done() {
		if s.w.t.Context().Err() != nil || s.service.Err() != nil {
			s.w.t.Fatalf("service %v, Machine stuck %v", s.service.Err(), s.w.machine.Stuck())
		}
		if !s.w.move() {
			runtime.Gosched()
		}
	}
}

func servedAnswer[T fsapi.Reply[T]](s *crashService, c *fsapi.Completion[T]) T {
	s.w.t.Helper()
	s.until(func() bool { return isDone(c.Done()) })
	out, err := c.Wait(s.w.t.Context())
	if err != nil {
		s.w.t.Fatal(err)
	}
	return out
}

func isDone(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func (s *crashService) move(number uint64, from, to fsapi.Endpoint) *fsapi.Completion[fsapi.TransactionOutcome] {
	return (&joined{mixed: &mixed{fixture: s.w.f, session: s.w.session}, service: s.service}).move(number, from, to)
}

// at says where the one file is, by a reader of the view.
func (s *crashService) at() string {
	s.w.t.Helper()
	x := mixed{fixture: s.w.f}
	out := ""
	for name, e := range map[string]fsapi.Endpoint{"here": here, "there": there} {
		c := fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: e.Components[0]}
		if e.Volume == second {
			c.Parent = fsapi.ObjectID{Home: second, Allocation: root.Allocation}
		}
		if x.finds(c) {
			out += name
		}
	}
	return out
}

// A, or A with the disk's last frames in doubt, dies at the steps of a rename over the real
// service. Its successor, on the same node or another, resumes it: what was decided stays,
// an answer never changes, and the file is at the one place that the answers say.
func TestTheServiceDiesAndItsSuccessorGoesOn(t *testing.T) {
	parts, stride := 4, shortStride(9)
	for part := range parts {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			t.Parallel()
			seen := map[string]int{}
			for at := part * 2; ; at += stride {
				if !diesAt(t, at, []int{inA, inC}[(at/stride+part)%2], seen) {
					break
				}
			}
			if t.Logf("%v", seen); seen["committed later"] == 0 {
				t.Fatal("no crash was in the middle")
			}
		})
	}
}

func diesAt(t *testing.T, at, next int, seen map[string]int) bool {
	s := newCrashService(t, uint64(at), vfs.Lose, nil)
	if out := servedAnswer(s, s.service.RegisterSession(s.client)); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	if out := servedAnswer(s, s.move(1, here, there)); out.State != fsapi.Committed || s.at() != "there" {
		t.Fatalf("%+v, the file is %s", out, s.at())
	}
	second := s.move(2, there, here)
	for i := 0; i < at; {
		if isDone(second.Done()) && s.service.Quiescent() {
			return false
		}
		if s.w.move() {
			i++
		} else {
			runtime.Gosched()
		}
	}
	answered := isDone(second.Done())
	s.w.crash(s.w.nodes[inA])
	decided := s.w.decisions()
	s.next(next)
	early := s.move(2, there, here) // while it resumes
	ready := s.service.RegisterSession(s.client)
	s.until(func() bool { return isDone(s.service.Resumed()) })
	if out := servedAnswer(s, ready); out.State != fsapi.SessionReady {
		t.Fatalf("crash at %d: the session: %+v", at, out)
	}
	first := servedAnswer(s, early)
	again := servedAnswer(s, s.move(2, there, here))
	if first.State != again.State && first.State != fsapi.Indeterminate || again.State != fsapi.Committed && again.State != fsapi.Aborted && again.State != fsapi.Rejected {
		t.Fatalf("crash at %d: %+v, then %+v", at, first, again)
	}
	commit, fixed := decided[2]
	if (answered || fixed && commit) && again.State != fsapi.Committed || fixed && !commit && again.State != fsapi.Aborted {
		t.Fatalf("crash at %d: decided %v (%v), answered %v, now %+v", at, commit, fixed, answered, again)
	}
	want := "there"
	if again.State == fsapi.Committed {
		want = "here"
	}
	if s.at() != want {
		t.Fatalf("crash at %d: %+v and the file is %q", at, again, s.at())
	}
	if out := servedAnswer(s, s.move(1, here, there)); out.State != fsapi.Committed {
		t.Fatalf("crash at %d: request 1 is now %+v", at, out)
	}
	if want == "there" {
		if out := servedAnswer(s, s.move(3, there, here)); out.State != fsapi.Committed || s.at() != "here" {
			t.Fatalf("crash at %d: a new one: %+v", at, out)
		}
	}
	s.w.slots()
	switch {
	case answered:
		seen["answered"]++
	case again.State == fsapi.Committed:
		seen["committed later"]++
	default:
		seen["not committed"]++
	}
	return true
}

// A successor that never hears B's word takes its first run back. Whoever waits for the
// recovered session or request then gets an answer that a later authority cannot break, and
// the resumption is not over.
func TestASuccessorsFirstRunIsTakenBack(t *testing.T) {
	now := time.Unix(1000, 0)
	s := newCrashService(t, 3, vfs.Lose, func(w *crashWorld) { w.now = func() time.Time { return now } })
	if out := servedAnswer(s, s.service.RegisterSession(s.client)); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	if out := servedAnswer(s, s.move(1, here, there)); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	s.w.crash(s.w.nodes[inA])
	s.next(inA)
	session, known, fresh := s.service.RegisterSession(s.client), s.move(1, here, there), s.move(2, there, here)
	step := func() { // no message goes through
		t.Helper()
		a := s.w.nodes[inA]
		a.mu.Lock()
		defer a.mu.Unlock()
		if _, err := s.w.machine.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := s.w.machine.AnswerOverdue(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	step()
	s.service.Advance()
	if isDone(session.Done()) {
		t.Fatal("answered before it was overdue")
	}
	now = now.Add(sequencer.HolderWait)
	for range 5 {
		step()
		s.service.Advance()
	}
	if len(s.w.slots()) != 0 {
		t.Fatalf("slots %v", s.w.slots())
	}
	for name, c := range map[string]<-chan struct{}{"the session": session.Done(), "the known request": known.Done(), "the new request": fresh.Done()} {
		if !isDone(c) {
			t.Errorf("%s waits for ever", name)
		}
	}
	if t.Failed() {
		return
	}
	// Red before the fix: REJECTED, the session forgotten, and the resumption over.
	a, _ := session.Wait(t.Context())
	b, _ := known.Wait(t.Context())
	c, _ := fresh.Wait(t.Context())
	if a.State != fsapi.SessionIndeterminate || b.State != fsapi.Indeterminate || c.State != fsapi.Indeterminate {
		t.Fatalf("answers %+v, %+v, %+v", a, b, c)
	}
	if isDone(s.service.Resumed()) || s.service.Quiescent() || s.service.Err() != nil {
		t.Fatalf("resumed, or quiescent, or failed: %v", s.service.Err())
	}
	if out, _ := s.service.RegisterSession(s.client).Wait(t.Context()); out.State != fsapi.SessionIndeterminate {
		t.Fatalf("the session again: %+v", out)
	}
	// The next authority, which B hears, has all of it.
	s.w.crash(s.w.nodes[inA])
	s.next(inC)
	s.until(func() bool { return isDone(s.service.Resumed()) })
	if out := servedAnswer(s, s.move(1, here, there)); out.State != fsapi.Committed || s.at() != "there" {
		t.Fatalf("request 1 again: %+v", out)
	}
	if out := servedAnswer(s, s.move(2, there, here)); out.State != fsapi.Committed || s.at() != "here" {
		t.Fatalf("request 2: %+v", out)
	}
}

func bothBaselines(a record.NormalAuthority) []storage.Snapshot {
	images := twoBaselines()
	for i := range images {
		images[i].Image.Position.Epoch = a.Volumes[0].Epoch
	}
	return images
}
