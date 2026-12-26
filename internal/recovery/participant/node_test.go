package participant

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

type noGrants struct{}

// granted is a right's source of the issued frontier.
type granted uint64

func (g granted) Flush(context.Context) (uint64, error) { return uint64(g), nil }

func (noGrants) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}

// ledger is a node's own stream: one pending frame that Preserve syncs.
type ledger struct {
	node  byte
	calls int
	more  int  // frames that could be pending beyond those of Preserve
	empty bool // nothing pending, no frame at all
	err   error
}

func (l *ledger) MaxPending() int { return 3 + l.more }

func (l *ledger) Preserve(context.Context) ([]record.NormalRef, RAM, error) {
	l.calls++
	if l.empty {
		return nil, RAMEmpty, l.err
	}
	return []record.NormalRef{ref(l.node, 8), ref(l.node, 7), ref(l.node, 8)}, RAMFlushed, l.err // as they come
}

func (l *ledger) Last(context.Context) (*record.NormalRef, LastState, error) {
	l.calls++
	if l.empty {
		return nil, NoLast, l.err
	}
	last := ref(l.node, 9)
	return &last, HasLast, l.err
}

// daemon is one launch of a node over two closures, with the real promise store.
type daemon struct {
	node     *Node
	promises *promise.Store
	rights   []*fence.Participant
	ledger   *ledger
}

func start(t testing.TB, root *faultFS, self record.Launch) daemon {
	t.Helper()
	d, err := tryStart(t, root, self)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func tryStart(t testing.TB, root *faultFS, self record.Launch) (d daemon, err error) {
	t.Helper()
	if d.promises, err = promise.Open(t.Context(), root, promise.Config{Cluster: cluster, Generation: id(3)}); err != nil {
		return d, err
	}
	d.ledger = &ledger{node: self.Node[15]}
	cfg := Config{Self: self, Promises: d.promises}
	for _, v := range []byte{0x20, 0x30} {
		a := authority(v)
		if st, err := d.promises.Startup(t.Context(), promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(v)}, nil, noGrants{}); err != nil || st != promise.StartupReady {
			return d, fmt.Errorf("startup %v: %w", st, err)
		}
		c := Closure{Authority: a, Ledger: d.ledger}
		for _, k := range Rights(a, hashOf(t, a), self) {
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: k}, Predecessor: a, Store: d.promises, Grants: noGrants{}, Flush: granted(0)})
			if err != nil {
				t.Fatal(err)
			}
			c.Rights = append(c.Rights, p)
		}
		d.rights = append(d.rights, c.Rights...)
		cfg.Closures = append(cfg.Closures, c)
	}
	if cfg.Store, err = openNext(t, root, self.Node); err != nil {
		return d, err
	}
	d.node, err = NewNode(cfg)
	return d, err
}

// open says how many rights still admit work.
func (d daemon) open() (n int) {
	for _, r := range d.rights {
		if done, err := r.Admit(); err == nil {
			done()
			n++
		}
	}
	return n
}

// closed says how many predecessors the promise floor closes.
func (d daemon) closed() (n int) {
	for _, v := range []byte{0x20, 0x30} {
		if errors.Is(d.promises.Closed(authority(v)), promise.ErrClosed) {
			n++
		}
	}
	return n
}

var steps = []uint16{StepGate, StepPreserve, StepPromise, StepRights}

func requestTo(t testing.TB, step uint16, to record.Launch) Request {
	r := rightsRequest(t)
	r.To, r.Key.Instance, r.Key.Code = to, to.Node, step
	if !hasPromise(step) {
		for i := range r.Closes {
			r.Closes[i].Promise = nil
		}
	}
	return r
}

func handle(t testing.TB, d daemon, r Request) Answer {
	t.Helper()
	resp, err := d.node.Handle(t.Context(), r)
	if err != nil {
		t.Fatalf("step %d: %v", r.Key.Code, err)
	}
	a, handedOn, err := ReadResponse(r, resp)
	if err != nil || handedOn {
		t.Fatalf("handed on %v, %v", handedOn, err)
	}
	return a
}

// ask returns the stored bytes alone.
func (d daemon) ask(ctx context.Context, r Request) ([]byte, error) {
	resp, err := d.node.Handle(ctx, r)
	return resp.Answer, err
}

// TestStepsPowerCutAtEveryOperation cuts the power before each operation of the
// four steps. An answer that was given comes back byte for byte, its effect is
// there, and the steps can be finished.
func TestStepsPowerCutAtEveryOperation(t *testing.T) {
	self := launch(nodeC, life1)
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for at := 1; ; at++ {
			disk := newDisk(t, uint64(at), mode)
			d := start(t, disk, self)
			given := map[uint16][]byte{}
			fired := disk.crashAt(at)
			for _, step := range steps {
				raw, err := d.ask(t.Context(), requestTo(t, step, self))
				if err != nil {
					break
				}
				given[step] = raw
			}
			disk.set(nil)
			if !*fired {
				if len(given) != 4 {
					t.Fatalf("%d answers without a cut", len(given))
				}
				break
			}
			d = start(t, disk, self)
			if given[StepPromise] != nil && d.closed() != 2 {
				t.Fatalf("mode %d, cut %d: C1 was answered and %d of 2 predecessors are closed", mode, at, d.closed())
			}
			if given[StepGate] != nil && d.open() != 0 {
				t.Fatalf("mode %d, cut %d: D3 was answered and %d rights are open", mode, at, d.open())
			}
			for _, step := range steps {
				raw, err := d.ask(t.Context(), requestTo(t, step, self))
				if err != nil {
					t.Fatalf("mode %d, cut %d, step %d: %v", mode, at, step, err)
				}
				if given[step] != nil && !bytes.Equal(raw, given[step]) {
					t.Fatalf("mode %d, cut %d, step %d: another answer", mode, at, step)
				}
				if _, err := readAnswerTo(requestTo(t, step, self), raw); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestAnswersOfTheSteps(t *testing.T) {
	for _, c := range []struct {
		node  byte
		kinds []fence.Kind
	}{{nodeA, []fence.Kind{fence.SequencerGate, fence.OriginChoice}}, {nodeB, []fence.Kind{fence.OriginChoice, fence.PartnerMemory}}, {nodeC, []fence.Kind{fence.OriginChoice}}} {
		self := launch(c.node, life1)
		d := start(t, newDisk(t, 1, vfs.Lose), self)
		if d.open() != 2*len(c.kinds) {
			t.Fatalf("%d rights open at the start", d.open())
		}
		handle(t, d, requestTo(t, StepGate, self))
		if d.open() != 0 || d.closed() != 0 {
			t.Fatalf("after D3: %d rights open, %d predecessors closed", d.open(), d.closed())
		}
		for _, r := range handle(t, d, requestTo(t, StepPreserve, self)).Results {
			if r.RAM != RAMFlushed || !slices.Equal(r.Frames, []record.NormalRef{ref(c.node, 7), ref(c.node, 8)}) {
				t.Fatalf("D4: %+v", r)
			}
		}
		handle(t, d, requestTo(t, StepPromise, self))
		if d.closed() != 2 {
			t.Fatalf("after C1 %d predecessors closed", d.closed())
		}
		for _, r := range handle(t, d, requestTo(t, StepRights, self)).Results {
			var kinds []fence.Kind
			for _, right := range r.Rights {
				kinds = append(kinds, right.Kind)
			}
			if !slices.Equal(kinds, c.kinds) || r.LastState != HasLast || *r.Last != ref(c.node, 9) {
				t.Fatalf("C2: %+v", r)
			}
		}
	}
}

// A later launch hands on what is stored and makes nothing in the name of the
// earlier one. What it says of its own is that the RAM is lost.
func TestLaterLaunch(t *testing.T) {
	for _, node := range []byte{nodeA, nodeB, nodeC} {
		before, now := launch(node, life1), launch(node, life2)
		disk := newDisk(t, 1, vfs.Lose)
		first, err := start(t, disk, before).ask(t.Context(), requestTo(t, StepGate, before))
		if err != nil {
			t.Fatal(err)
		}
		d := start(t, disk, now)
		if d.open() != 0 {
			t.Fatalf("the gate that D3 closed is open for the later launch: %d", d.open())
		}
		if raw, err := d.ask(t.Context(), requestTo(t, StepGate, before)); err != nil || !bytes.Equal(raw, first) {
			t.Fatalf("stored answer: %v", err)
		}
		if _, err := d.ask(t.Context(), requestTo(t, StepGate, now)); !errors.Is(err, ErrOtherRequest) {
			t.Fatalf("the same key for another launch: %v", err)
		}
		if _, err := d.ask(t.Context(), requestTo(t, StepRights, before)); !errors.Is(err, ErrOtherLaunch) || d.closed() != 0 {
			t.Fatalf("an answer in the name of the earlier launch: %v, %d closed", err, d.closed())
		}
		for _, r := range handle(t, d, requestTo(t, StepPreserve, now)).Results {
			if (r.RAM == RAMLost) != (node != nodeC) { // A and B held RAM under the authority
				t.Fatalf("node %d: RAM %v", node, r.RAM)
			}
		}
		for _, r := range handle(t, d, requestTo(t, StepRights, now)).Results {
			if len(r.Rights) != 1 || r.Rights[0].Kind != fence.OriginChoice {
				t.Fatalf("a later launch closed %+v", r.Rights)
			}
		}
	}
}

// Every refusal comes before the first effect.
func TestRefusalsHaveNoEffect(t *testing.T) {
	self := launch(nodeC, life1)
	other := authority(0x40)
	h := hashOf(t, other)
	for name, c := range map[string]struct {
		change func(*Request)
		want   error
	}{
		"other launch":  {func(r *Request) { r.To = launch(nodeC, life2) }, ErrOtherLaunch},
		"other node":    {func(r *Request) { r.To, r.Key.Instance = launch(nodeA, life1), id(nodeA) }, ErrInvalid},
		"other cluster": {func(r *Request) { r.Cluster = id(77) }, ErrInvalid},
		"malformed":     {func(r *Request) { r.Closes = nil }, ErrInvalid},
		"one predecessor unknown": {func(r *Request) {
			r.Closes = append(r.Closes, Close{Predecessor: h, Promise: promiseBytes(t, h, 9, 2)})
			slices.SortFunc(r.Closes, func(a, b Close) int { return bytes.Compare(a.Predecessor[:], b.Predecessor[:]) })
		}, ErrUnknownPredecessor},
	} {
		d := start(t, newDisk(t, 1, vfs.Lose), self)
		r := requestTo(t, StepRights, self)
		c.change(&r)
		if _, err := d.ask(t.Context(), r); !errors.Is(err, c.want) || d.open() != 2 || d.closed() != 0 || d.ledger.calls != 0 {
			t.Errorf("%s: %v; %d rights open, %d predecessors closed, %d ledger calls", name, err, d.open(), d.closed(), d.ledger.calls)
		}
	}

	// C2 with other promises than C1 had, although they are higher.
	d := start(t, newDisk(t, 1, vfs.Lose), self)
	handle(t, d, requestTo(t, StepPromise, self))
	r := requestTo(t, StepRights, self)
	for i, c := range r.Closes {
		r.Closes[i].Promise = promiseBytes(t, c.Predecessor, 9, 3)
	}
	if _, err := d.ask(t.Context(), r); !errors.Is(err, ErrOtherRequest) || d.ledger.calls != 0 {
		t.Errorf("C2 with another promise: %v", err)
	}
	if e, _ := floor(t, d); e != 2 {
		t.Errorf("floor %d after the refusal", e)
	}

	defer func(n int) { maxAnswers = n }(maxAnswers)
	maxAnswers = 0
	d = start(t, newDisk(t, 1, vfs.Lose), self)
	if _, err := d.ask(t.Context(), requestTo(t, StepRights, self)); !errors.Is(err, ErrFull) || d.open() != 2 || d.closed() != 0 {
		t.Errorf("full store: %v", err)
	}
}

func floor(t *testing.T, d daemon) (uint64, uint64) {
	t.Helper()
	f, err := d.promises.Floor(promise.Lineage{Cluster: cluster, Generation: id(3), Volume: id(0x20)})
	if err != nil {
		t.Fatal(err)
	}
	return f.Effective()
}

// A higher promise, and another one at the same counters, are answers too: they
// are stored, close nothing and come back.
func TestPromiseRefused(t *testing.T) {
	self := launch(nodeC, life1)
	for _, step := range []uint16{StepPromise, StepRights} {
		for counter, want := range map[uint64]Outcome{5: Superseded, 2: Conflict} {
			disk := newDisk(t, 1, vfs.Lose)
			d := start(t, disk, self)
			held := requestTo(t, StepPromise, self) // of attempt 8
			held.Key.Attempt = id(8)
			for i, c := range held.Closes {
				held.Closes[i].Promise = promiseBytes(t, c.Predecessor, 8, counter)
			}
			handle(t, d, held)
			raw, err := d.ask(t.Context(), requestTo(t, step, self))
			if err != nil {
				t.Fatal(err)
			}
			a, _ := DecodeAnswer(raw)
			for i, r := range a.Results {
				switch {
				case r.Outcome != want || len(a.Replies()) != 0:
					t.Fatalf("step %d against %d: %+v", step, counter, r)
				case want == Superseded && (r.Epoch != 5 || r.Term != 5):
					t.Fatalf("floor (%d,%d)", r.Epoch, r.Term)
				case want == Conflict && !bytes.Equal(r.Existing, held.Closes[i].Promise):
					t.Fatal("the promise that is held is not named")
				}
			}
			disk.Crash()
			if again, err := start(t, disk, self).ask(t.Context(), requestTo(t, step, self)); err != nil || !bytes.Equal(raw, again) {
				t.Fatalf("again: %v", err)
			}
		}
	}
}

// noPromise is a promise store whose floor closes nothing.
type noPromise struct{}

func (noPromise) Closed(record.NormalAuthority) error { return nil }

func (noPromise) Floor(promise.Lineage) (promise.Floor, error) { return promise.Floor{}, nil }

// overtaken is a promise store whose floor rises after the first right closed.
type overtaken struct {
	noPromise
	calls int
}

func (o *overtaken) Promise(context.Context, record.NormalAuthority, record.TransitionPromise, promise.GrantReader) (promise.Result, error) {
	if o.calls++; o.calls <= 2 { // the promise, and the first right
		return promise.Result{Outcome: promise.Accepted}, nil
	}
	return promise.Result{Outcome: promise.Superseded, Epoch: 5, Term: 5}, nil
}

func (o *overtaken) Holds(context.Context, promise.Lineage, []byte) (bool, error) { return true, nil }

// A refusal of one right is the answer for all of them, also of those that
// closed before it.
func TestRefusalAfterAClosedRight(t *testing.T) {
	self, a, promises := launch(nodeA, life1), authority(0x20), &overtaken{}
	s, err := OpenStore(t.Context(), newDisk(t, 1, vfs.Lose), cluster, self.Node)
	if err != nil {
		t.Fatal(err)
	}
	c := Closure{Authority: a, Ledger: &ledger{node: nodeA}}
	for _, k := range Rights(a, hashOf(t, a), self) {
		p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: k}, Predecessor: a, Store: promises, Flush: granted(0)})
		if err != nil {
			t.Fatal(err)
		}
		c.Rights = append(c.Rights, p)
	}
	n, err := NewNode(Config{Self: self, Store: s, Promises: promises, Closures: []Closure{c}})
	if err != nil {
		t.Fatal(err)
	}
	r := requestTo(t, StepRights, self)
	r.Closes = slices.DeleteFunc(r.Closes, func(c Close) bool { return c.Predecessor != hashOf(t, a) })
	got := handle(t, daemon{node: n}, r).Results[0]
	if promises.calls != 4 || got.Outcome != Superseded || got.Epoch != 5 || len(got.Rights) != 0 {
		t.Fatalf("%d calls, %+v", promises.calls, got)
	}
}

// D4 and C2 wait for work that was admitted before; meanwhile there is no
// answer and nothing new is admitted, under any of the predecessors.
func TestStepsWaitForAdmittedWork(t *testing.T) {
	self := launch(nodeA, life1)
	for _, step := range []uint16{StepPreserve, StepRights} {
		d := start(t, newDisk(t, 1, vfs.Lose), self)
		done, err := d.rights[len(d.rights)-1].Admit()
		if err != nil {
			t.Fatal(err)
		}
		// Time enough to stop the rights: nothing begins after the end of an ask (C67).
		short, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		_, err = d.ask(short, requestTo(t, step, self))
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || d.open() != 0 {
			t.Fatalf("step %d: %v, %d rights open", step, err, d.open())
		}
		if _, ok := d.node.store.get(requestTo(t, step, self).Key); ok {
			t.Fatal("an answer was stored")
		}
		done()
		handle(t, d, requestTo(t, step, self))
	}
}

// Without an answer from the ledger or room on the disk there is none, and the
// same request then gets the whole answer: the frames of D4 are named again.
func TestStepAgainAfterAnError(t *testing.T) {
	self := launch(nodeC, life1)
	for _, step := range []uint16{StepPreserve, StepRights} {
		disk := newDisk(t, 1, vfs.Lose)
		d := start(t, disk, self)
		d.ledger.err = errCut
		if _, err := d.ask(t.Context(), requestTo(t, step, self)); !errors.Is(err, errCut) {
			t.Fatal(err)
		}
		d.ledger.err = nil
		disk.set(func(_ int, op, name string) error {
			if op == "write" && len(name) > len(Directory) && name[:len(Directory)] == Directory {
				return errCut
			}
			return nil
		})
		if _, err := d.ask(t.Context(), requestTo(t, step, self)); !errors.Is(err, errCut) || errors.Is(err, ErrFailed) {
			t.Fatalf("no room: %v", err)
		}
		disk.set(nil)
		for _, r := range handle(t, d, requestTo(t, step, self)).Results {
			if step == StepPreserve && len(r.Frames) != 2 || step == StepRights && r.Last == nil {
				t.Fatalf("step %d again: %+v", step, r)
			}
		}
	}
}

func TestNewNodeRefusals(t *testing.T) {
	self := launch(nodeA, life1)
	a := authority(0x20)
	right := func(k fence.Kind, l record.Launch) *fence.Participant {
		p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: fence.Key{Kind: k, Launch: l, Predecessor: hashOf(t, a)}}, Predecessor: a, Store: &promise.Store{}})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	gate, choice := right(fence.SequencerGate, self), right(fence.OriginChoice, self)
	good := func() Config {
		s, err := OpenStore(t.Context(), newDisk(t, 1, vfs.Lose), cluster, id(nodeA))
		if err != nil {
			t.Fatal(err)
		}
		return Config{Self: self, Store: s, Promises: &promise.Store{}, Closures: []Closure{{Authority: a, Rights: []*fence.Participant{choice, gate}, Ledger: &ledger{}}}}
	}
	if _, err := NewNode(good()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"no store":         func(c *Config) { c.Store = nil },
		"no promises":      func(c *Config) { c.Promises = nil },
		"store of another": func(c *Config) { c.Self = launch(nodeB, life1) },
		"no closure":       func(c *Config) { c.Closures = nil },
		"closure twice":    func(c *Config) { c.Closures = append(c.Closures, c.Closures[0]) },
		"no ledger":        func(c *Config) { c.Closures[0].Ledger = nil },
		"a right missing":  func(c *Config) { c.Closures[0].Rights = []*fence.Participant{choice} },
		"a right twice":    func(c *Config) { c.Closures[0].Rights = []*fence.Participant{gate, choice, choice} },
		"right of a launch": func(c *Config) {
			c.Closures[0].Rights = []*fence.Participant{gate, right(fence.OriginChoice, launch(nodeA, life2))}
		},
		"other cluster": func(c *Config) { c.Closures[0].Authority.Cluster = id(77) },
	} {
		c := good()
		change(&c)
		if _, err := NewNode(c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The response names the launch that gives the answer. A gate and RAM of a
// launch that is over are no answer of the node; CLOSED(P) is one, for the
// rights of the earlier launch only.
func TestHandedOnAnswerNamesItsGiver(t *testing.T) {
	before, now := launch(nodeC, life1), launch(nodeC, life2)
	disk := newDisk(t, 1, vfs.Lose)
	d := start(t, disk, before)
	for _, step := range steps {
		handle(t, d, requestTo(t, step, before))
	}
	disk.Crash()
	d = start(t, disk, now)
	for _, step := range steps {
		r := requestTo(t, step, before)
		resp, err := d.node.Handle(t.Context(), r)
		if err != nil || resp.By != now {
			t.Fatalf("step %d: given by %v, %v", step, resp.By, err)
		}
		a, handedOn, err := ReadResponse(r, resp)
		if weak := !hasPromise(step); !handedOn || weak != errors.Is(err, ErrHandedOn) || !weak && err != nil {
			t.Fatalf("step %d: handed on %v, %v", step, handedOn, err)
		}
		for _, reply := range a.Replies() {
			if reply.Domain.Launch != before {
				t.Fatalf("closes a right of %v", reply.Domain.Launch)
			}
		}
		for name, by := range map[string]record.Launch{"another node": launch(nodeB, life1), "nobody": {}} {
			if _, _, err := ReadResponse(r, Response{By: by, Answer: resp.Answer}); !errors.Is(err, ErrInvalid) {
				t.Errorf("step %d from %s: %v", step, name, err)
			}
		}
	}
}

// Somebody put back only a part of the control root: the answers are there and
// a promise is not. No launch gives CLOSED(P) again, and the attempt gets no
// new answer. Another attempt is not concerned, and with the promise back the
// same answer counts again.
func TestAnswerWithoutItsPromise(t *testing.T) {
	self := launch(nodeC, life1)
	for _, step := range []uint16{StepPromise, StepRights} {
		for _, higher := range []bool{false, true} {
			disk := newDisk(t, 1, vfs.Lose)
			d := start(t, disk, self)
			given, err := d.ask(t.Context(), requestTo(t, step, self))
			if err != nil {
				t.Fatal(err)
			}
			if higher { // a later attempt's promise is no reason to take P for granted, nor to miss it
				r := requestTo(t, StepPromise, self)
				r.Key.Attempt = id(7)
				for i, c := range r.Closes {
					r.Closes[i].Promise = promiseBytes(t, c.Predecessor, 7, 5)
				}
				handle(t, d, r)
			}
			if raw, err := start(t, disk, self).ask(t.Context(), requestTo(t, step, self)); err != nil || !bytes.Equal(raw, given) {
				t.Fatalf("with the promise: %v", err)
			}
			name := fmt.Sprintf("%s/%s/%s/%s/p%020d-%020d.hfsp", promise.Directory, cluster, id(3), id(0x30), 2, 2)
			if err := disk.Rename(t.Context(), name, "aside"); err != nil {
				t.Fatal(err)
			}
			for _, l := range []record.Launch{self, launch(nodeC, life2)} {
				d = start(t, disk, l)
				for _, s := range steps {
					r := requestTo(t, s, l)
					if s == step {
						r = requestTo(t, s, self) // the stored one
					}
					if _, err := d.node.Handle(t.Context(), r); !errors.Is(err, ErrPromiseGone) {
						t.Fatalf("step %d of an attempt without its promise, higher %v: %v", s, higher, err)
					}
				}
			}
			r := requestTo(t, StepGate, launch(nodeC, life2))
			r.Key.Attempt = id(6)
			handle(t, d, r)
			if err := disk.Rename(t.Context(), "aside", name); err != nil {
				t.Fatal(err)
			}
			if raw, err := start(t, disk, self).ask(t.Context(), requestTo(t, step, self)); err != nil || !bytes.Equal(raw, given) {
				t.Fatalf("with the promise back: %v", err)
			}
		}
	}
}

// A damaged answer ends its attempt on this node and no other one.
func TestDamagedAnswerBlocksItsAttemptOnly(t *testing.T) {
	self := launch(nodeC, life1)
	disk := newDisk(t, 1, vfs.Lose)
	handle(t, start(t, disk, self), requestTo(t, StepGate, self))
	disk.badSector = answerDir() + "/" + fileName(StepGate)
	d := start(t, disk, self)
	for _, step := range steps {
		if _, err := d.node.Handle(t.Context(), requestTo(t, step, self)); !errors.Is(err, ErrBlocked) || d.closed() != 0 || d.ledger.calls != 0 {
			t.Fatalf("step %d of the blocked attempt: %v", step, err)
		}
	}
	for _, step := range steps {
		r := requestTo(t, step, self)
		r.Key.Attempt = id(10)
		for i, c := range r.Closes {
			if hasPromise(step) {
				r.Closes[i].Promise = promiseBytes(t, c.Predecessor, 10, 3)
			}
		}
		handle(t, d, r)
	}
	if d.closed() != 2 {
		t.Fatal("the next attempt closed nothing")
	}
}

func TestStepsSayNothingThere(t *testing.T) {
	self := launch(nodeC, life1)
	d := start(t, newDisk(t, 1, vfs.Lose), self)
	d.ledger.empty = true
	for _, r := range handle(t, d, requestTo(t, StepPreserve, self)).Results {
		if r.RAM != RAMEmpty || len(r.Frames) != 0 {
			t.Fatalf("D4: %+v", r)
		}
	}
	for _, r := range handle(t, d, requestTo(t, StepRights, self)).Results {
		if r.LastState != NoLast || r.Last != nil || len(r.Rights) == 0 {
			t.Fatalf("C2: %+v", r)
		}
	}
}

// A promise that is refused above the floor (here: a lower registry revision)
// is not SUPERSEDED: there is no answer, and nothing is stored.
func TestRefusedAboveTheFloorIsNoAnswer(t *testing.T) {
	self := launch(nodeC, life1)
	d := start(t, newDisk(t, 1, vfs.Lose), self)
	at := func(attempt byte, step uint16, revision, counter uint64) Request {
		r := requestTo(t, step, self)
		r.Key.Attempt = id(attempt)
		for i, c := range r.Closes {
			b, err := record.EncodeTransitionPromise(record.TransitionPromise{Transition: id(attempt), PredecessorAuthority: c.Predecessor, RegistryRevision: revision,
				Epoch: counter, Term: counter, Exclusions: []record.NormalRef{ref(nodeA, 1)}})
			if err != nil {
				t.Fatal(err)
			}
			r.Closes[i].Promise = b
		}
		return r
	}
	handle(t, d, at(8, StepPromise, 4, 2))
	for _, step := range []uint16{StepPromise, StepRights} {
		r := at(9, step, 3, 5)
		var why *Refusal
		if _, err := d.node.Handle(t.Context(), r); !errors.Is(err, ErrNever) || errors.Is(err, ErrNotYet) || !errors.As(err, &why) || why.Reason != ReasonRevision || why.Epoch != 2 || why.Term != 2 {
			t.Fatalf("step %d: %v", step, err)
		}
		if _, ok := d.node.store.get(r.Key); ok {
			t.Fatal("an answer was stored")
		}
	}
}

// The floor of another authority over the same volume rises while the node
// runs: Admit lets nothing in, and NewNode finds the same after a restart.
func TestAPromiseBindsEveryAuthorityOfItsVolume(t *testing.T) {
	self := launch(nodeC, life1)
	disk := newDisk(t, 1, vfs.Lose)
	d := start(t, disk, self)
	other := authority(0x20)
	other.ManifestVersion = 2 // another authority, the same volume
	h := hashOf(t, other)
	p, err := record.DecodeTransitionPromise(promiseBytes(t, h, 9, 2))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := d.promises.Promise(t.Context(), other, p, noGrants{}); err != nil || r.Outcome != promise.Accepted {
		t.Fatalf("%v, %v", r.Outcome, err)
	}
	if d.open() != 1 {
		t.Fatalf("%d rights open, want the one under the other volume", d.open())
	}
	if d = start(t, disk, launch(nodeC, life2)); d.open() != 1 {
		t.Fatalf("after a restart %d rights open", d.open())
	}
}

// floorSays is a promise store that gives one word on every authority.
type floorSays struct {
	overtaken
	word error
}

func (f *floorSays) Closed(record.NormalAuthority) error { return f.word }

// NewNode stops the rights of a closed predecessor for good, by the word of its
// own promise store. An incomplete floor is no word: Admit waits for it.
func TestNewNodeAsksThePromiseStore(t *testing.T) {
	self, a := launch(nodeA, life1), authority(0x20)
	for word, stopped := range map[error]bool{nil: false, promise.ErrIncomplete: false, promise.ErrClosed: true, promise.ErrQuarantined: true, promise.ErrRetired: true, promise.ErrFailed: true} {
		s, err := OpenStore(t.Context(), newDisk(t, 1, vfs.Lose), cluster, self.Node)
		if err != nil {
			t.Fatal(err)
		}
		c := Closure{Authority: a, Ledger: &ledger{node: nodeA}}
		for _, k := range Rights(a, hashOf(t, a), self) {
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: k}, Predecessor: a, Store: &overtaken{}, Flush: granted(0)})
			if err != nil {
				t.Fatal(err)
			}
			c.Rights = append(c.Rights, p)
		}
		if _, err := NewNode(Config{Self: self, Store: s, Promises: &floorSays{word: word}, Closures: []Closure{c}}); err != nil {
			t.Fatal(err)
		}
		for _, r := range c.Rights {
			if _, err := r.Admit(); stopped != errors.Is(err, fence.ErrGated) {
				t.Errorf("%v: %v", word, err)
			}
		}
	}
}

// sized changes the promises of r to n exclusions each.
func sized(t testing.TB, r Request, n ...int) Request {
	t.Helper()
	for i, c := range r.Closes {
		p, err := record.DecodeTransitionPromise(c.Promise)
		if err != nil {
			t.Fatal(err)
		}
		p.Exclusions = nil
		for seq := range n[i] {
			p.Exclusions = append(p.Exclusions, ref(nodeA, uint64(seq+1)))
		}
		if r.Closes[i].Promise, err = record.EncodeTransitionPromise(p); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// The largest request that is taken gets its answer at C1 and at C2, and the
// next larger one is refused before anything is stopped or promised.
func TestSizeIsCheckedBeforeTheFirstEffect(t *testing.T) {
	self := launch(nodeA, life1) // two rights and a last frame: the largest C2
	least := sized(t, requestTo(t, StepRights, self), 4096, 1)
	d := start(t, newDisk(t, 1, vfs.Lose), self)
	fixed := answerBytes + 2*(resultBytes+2*rightBytes+record.NormalRefSize) + len(least.Closes[0].Promise) + len(least.Closes[1].Promise)
	most := 1 + (maxRecordBytes-fixed)/record.NormalRefSize
	for _, step := range []uint16{StepPromise, StepRights} {
		_, err := d.node.Handle(t.Context(), sized(t, requestTo(t, step, self), 4096, most+1))
		var why *Refusal
		if !errors.As(err, &why) || why.Reason != ReasonSize || !errors.Is(err, ErrNever) || d.open() != 4 || d.closed() != 0 {
			t.Fatalf("step %d, too large: %v; %d open, %d closed", step, err, d.open(), d.closed())
		}
	}
	for _, step := range []uint16{StepPromise, StepRights} {
		handle(t, d, sized(t, requestTo(t, step, self), 4096, most))
	}
	resp, err := d.node.Handle(t.Context(), sized(t, requestTo(t, StepRights, self), 4096, most))
	if err != nil || len(resp.Answer) > maxRecordBytes || len(resp.Answer) != fixed+(most-1)*record.NormalRefSize {
		t.Fatalf("the size that was counted is not the size of the answer: %d, %v", len(resp.Answer), err)
	}

	// D4 by the limit of the ledger.
	d = start(t, newDisk(t, 1, vfs.Lose), self)
	limit := (maxRecordBytes - answerBytes - 2*resultBytes) / record.NormalRefSize / 2
	for _, more := range []int{limit - 2, 1 << 62, -4} {
		d.ledger.more = more
		if _, err := d.node.Handle(t.Context(), requestTo(t, StepPreserve, self)); !errors.Is(err, ErrNever) || d.open() != 4 || d.ledger.calls != 0 {
			t.Fatalf("D4 with up to %d frames: %v, %d open", d.ledger.MaxPending(), err, d.open())
		}
	}
	d.ledger.more = limit - 3
	handle(t, d, requestTo(t, StepPreserve, self))

	// What is counted is the size to the byte, when all of it is there.
	for _, step := range []uint16{StepRights, StepPreserve} {
		d = start(t, newDisk(t, 1, vfs.Lose), self)
		d.ledger.more = -1 // two of the three frames of Preserve are one
		r := requestTo(t, step, self)
		size, _, err := d.node.largest(r)
		resp, handled := d.node.Handle(t.Context(), r)
		if err := errors.Join(err, handled); err != nil || size != len(resp.Answer) {
			t.Fatalf("step %d: counted %d, the answer has %d bytes: %v", step, size, len(resp.Answer), err)
		}
	}
}

// Two large promises at the same counters do not fit into one answer. The
// refusal still says that it is a conflict.
func TestConflictTooLarge(t *testing.T) {
	self := launch(nodeC, life1)
	d := start(t, newDisk(t, 1, vfs.Lose), self)
	held := attemptAt(t, 8, StepPromise, self, 2)
	held.Closes = held.Closes[:1]
	handle(t, d, sized(t, held, 4096))
	r := requestTo(t, StepPromise, self)
	r.Closes = r.Closes[:1]
	var why *Refusal
	if _, err := d.node.Handle(t.Context(), sized(t, r, 4096)); !errors.As(err, &why) || why.Reason != ReasonConflict || why.Predecessor != r.Closes[0].Predecessor {
		t.Fatal(err)
	}
	r = requestTo(t, StepPromise, self) // small enough: an answer
	r.Closes = r.Closes[:1]
	if got := handle(t, d, r).Results[0]; got.Outcome != Conflict {
		t.Fatalf("%+v", got)
	}
}

// Each way to get no answer has its name, at C1 and at C2.
func TestRefusalsHaveNames(t *testing.T) {
	self := launch(nodeC, life1)
	for _, step := range []uint16{StepPromise, StepRights} {
		for name, c := range map[string]struct {
			result promise.Result
			err    error
			want   error
			reason Reason
		}{
			"etcd":       {promise.Result{Outcome: promise.WaitingCoordination}, nil, ErrNotYet, 0},
			"incomplete": {promise.Result{}, promise.ErrIncomplete, ErrNotYet, 0},
			"denied":     {promise.Result{}, promise.ErrGrantDenied, promise.ErrGrantDenied, 0},
			"bad grant":  {promise.Result{}, fmt.Errorf("%w: %w", promise.ErrIncomplete, promise.ErrGrantUnreadable), promise.ErrGrantUnreadable, 0},
			"revision":   {promise.Result{Outcome: promise.LowRevision, Epoch: 1, Term: 1}, nil, ErrNever, ReasonRevision},
			"exhausted":  {promise.Result{Outcome: promise.NeedsOperator}, nil, ErrNever, ReasonExhausted},
			"retired":    {promise.Result{}, promise.ErrRetired, ErrNever, ReasonRetired},
			"invalid":    {promise.Result{}, promise.ErrInvalid, ErrNever, ReasonInvalid},
			"damage":     {promise.Result{}, promise.ErrQuarantined, promise.ErrQuarantined, 0},
		} {
			a, says := authority(0x20), &promiseSays{result: c.result, err: c.err}
			s, err := OpenStore(t.Context(), newDisk(t, 1, vfs.Lose), cluster, self.Node)
			if err != nil {
				t.Fatal(err)
			}
			k := Rights(a, hashOf(t, a), self)[0]
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: k}, Predecessor: a, Store: says, Flush: granted(0)})
			if err != nil {
				t.Fatal(err)
			}
			n, err := NewNode(Config{Self: self, Store: s, Promises: says, Closures: []Closure{{Authority: a, Rights: []*fence.Participant{p}, Ledger: &ledger{node: nodeC}}}})
			if err != nil {
				t.Fatal(err)
			}
			r := requestTo(t, step, self)
			r.Closes = slices.DeleteFunc(r.Closes, func(c Close) bool { return c.Predecessor != hashOf(t, a) })
			_, err = n.Handle(t.Context(), r)
			var why *Refusal
			if !errors.Is(err, c.want) || errors.Is(err, ErrNever) != (c.reason != 0) || errors.Is(err, ErrNotYet) != (c.want == ErrNotYet) || errors.As(err, &why) && why.Reason != c.reason {
				t.Errorf("step %d, %s: %v", step, name, err)
			}
			if _, ok := s.get(r.Key); ok {
				t.Errorf("step %d, %s: stored", step, name)
			}
		}
	}
}

type promiseSays struct {
	overtaken
	result promise.Result
	err    error
}

func (p *promiseSays) Promise(context.Context, record.NormalAuthority, record.TransitionPromise, promise.GrantReader) (promise.Result, error) {
	return p.result, p.err
}
