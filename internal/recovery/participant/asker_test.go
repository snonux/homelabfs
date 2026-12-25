package participant

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	registry "git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// controller is the one launch that may ask in these tests.
var controller = launch(nodeB, life1)

func askDoor(t testing.TB, d *Door, r Request) (Response, error) {
	t.Helper()
	return d.Ask(t.Context(), controller, r)
}

// reservedAll is an etcd in which attempt has the volumes of authority(0x20) and authority(0x30)
// reserved for controller, with both counters at counter.
type reservedAll struct {
	attempt record.UUID
	counter uint64
	edit    func(*coord.Attempt)      // of the record
	owner   map[fsapi.UUID]fsapi.UUID // of a reservation, if it is not attempt; zero: there is none
	err     error                     // of every read
	reading func()                    // before a reservation is told
	reads   []string
}

func (e *reservedAll) GetAttempt(_ context.Context, want fsapi.UUID) (coord.AttemptRecord, error) {
	e.reads = append(e.reads, "attempt "+want.String())
	if e.err != nil {
		return coord.AttemptRecord{}, e.err
	}
	if want != e.attempt {
		return coord.AttemptRecord{}, coord.ErrNotFound
	}
	a := coord.Attempt{Attempt: want, Trigger: coord.TriggerSequencer, Controller: coord.Launch{Node: controller.Node, Incarnation: controller.Incarnation}}
	for _, v := range []byte{0x20, 0x30} {
		h, err := record.NormalAuthorityHash(authority(v))
		if err != nil {
			return coord.AttemptRecord{}, err
		}
		a.Predecessors, a.Members = append(a.Predecessors, hex.EncodeToString(h[:])), append(a.Members, id(v))
		a.Reserved = append(a.Reserved, coord.MemberReservation{Volume: id(v), History: registry.History{Epoch: e.counter, CoordinatorTerm: e.counter}})
	}
	if e.edit != nil {
		e.edit(&a)
	}
	return coord.AttemptRecord{Attempt: a}, nil
}

func (e *reservedAll) GetReservation(_ context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	e.reads = append(e.reads, "reservation "+v.String())
	if e.reading != nil {
		e.reading()
	}
	owner, other := e.owner[v]
	switch {
	case e.err != nil:
		return coord.ReservationRecord{}, e.err
	case !other:
		owner = e.attempt
	case owner == fsapi.UUID{}:
		return coord.ReservationRecord{}, coord.ErrNotFound
	}
	return coord.ReservationRecord{Reservation: coord.Reservation{Volume: v, Attempt: owner}}, nil
}

// asked is a daemon behind a door that asks etcd.
func asked(t *testing.T, etcd *reservedAll) (*faultFS, daemon, *Door) {
	t.Helper()
	root := newDisk(t, 1, vfs.Lose)
	d := start(t, root, launch(nodeA, life1))
	door, err := NewDoor(noEmergency, etcd, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	door.node = d.node
	return root, d, door
}

func nine() *reservedAll { return &reservedAll{attempt: id(9), counter: 2} }

var fourSteps = []uint16{StepGate, StepPreserve, StepPromise, StepRights}

// Each row of "Who may ask", at each step: the reply by its name, for the node's own log and for
// the asker, and nothing of the node has changed.
func TestWhoMayAsk(t *testing.T) {
	self := launch(nodeA, life1)
	volume := func(r Request, n int) fsapi.UUID { // of the n-th predecessor of the request
		if r.Closes[n].Predecessor == hashOf(t, authority(0x20)) {
			return id(0x20)
		}
		return id(0x30)
	}
	if uint8(transition.TriggerSequencer) != uint8(coord.TriggerSequencer) || uint8(transition.TriggerCold) != uint8(coord.TriggerCold) {
		t.Fatal("the triggers have other numbers in etcd")
	}
	for name, c := range map[string]struct {
		edit      func(*reservedAll, Request)
		log, told string
		cause     int  // the predecessor that a NEVER names
		promise   bool // only at C1 and C2
	}{
		"no attempt":     {func(e *reservedAll, _ Request) { e.attempt = id(8) }, "PERSON(attempt-unknown)", "PERSON(refused)", 0, false},
		"etcd away":      {func(e *reservedAll, _ Request) { e.err = coord.ErrUnavailable }, "NOT_YET(coordination)", "NOT_YET(not-shown)", 0, false},
		"denied":         {func(e *reservedAll, _ Request) { e.err = coord.ErrDenied }, "PERSON(coordination-denied)", "PERSON(refused)", 0, false},
		"certificate":    {func(e *reservedAll, _ Request) { e.err = fmt.Errorf("x: %w", coord.RefusedTLS("y")) }, "PERSON(coordination-denied)", "PERSON(refused)", 0, false},
		"damaged":        {func(e *reservedAll, _ Request) { e.err = errors.New("invalid stored closure attempt") }, "PERSON(coordination-unreadable)", "PERSON(refused)", 0, false},
		"another record": {func(e *reservedAll, _ Request) { e.edit = func(a *coord.Attempt) { a.Attempt = id(7) } }, "PERSON(coordination-unreadable)", "PERSON(refused)", 0, false},
		"another node":   {func(e *reservedAll, _ Request) { e.edit = func(a *coord.Attempt) { a.Controller.Node = id(nodeC) } }, "PERSON(other)", "PERSON(refused)", 0, false},
		"another launch": {func(e *reservedAll, _ Request) {
			e.edit = func(a *coord.Attempt) { a.Controller.Incarnation = id(life2) }
		}, "PERSON(other)", "PERSON(refused)", 0, false},
		"trigger": {func(e *reservedAll, _ Request) { e.edit = func(a *coord.Attempt) { a.Trigger = coord.TriggerCold } }, "NEVER(attempt-differs)", "", 0, false},
		"predecessor": {func(e *reservedAll, r Request) {
			e.edit = func(a *coord.Attempt) { a.Predecessors = []string{hex.EncodeToString(r.Closes[0].Predecessor[:])} }
		}, "NEVER(attempt-differs)", "", 1, false},
		"member": {func(e *reservedAll, r Request) {
			e.edit = func(a *coord.Attempt) { a.Members = []fsapi.UUID{volume(r, 0)} }
		}, "NEVER(attempt-differs)", "", 1, false},
		"nothing reserved": {func(e *reservedAll, r Request) { e.edit = func(a *coord.Attempt) { a.Reserved = nil } }, "NEVER(attempt-differs)", "", 0, false},
		"epoch": {func(e *reservedAll, r Request) {
			e.edit = func(a *coord.Attempt) { reservedOf(a, volume(r, 1)).Epoch++ }
		}, "NEVER(attempt-differs)", "", 1, true},
		"term": {func(e *reservedAll, r Request) {
			e.edit = func(a *coord.Attempt) { reservedOf(a, volume(r, 1)).CoordinatorTerm-- }
		}, "NEVER(attempt-differs)", "", 1, true},
		"no reservation":     {func(e *reservedAll, r Request) { e.owner = map[fsapi.UUID]fsapi.UUID{volume(r, 1): {}} }, "NEVER(not-reserved)", "", 1, false},
		"of another attempt": {func(e *reservedAll, r Request) { e.owner = map[fsapi.UUID]fsapi.UUID{volume(r, 0): id(8)} }, "NEVER(not-reserved)", "", 0, false},
		"away in between":    {func(e *reservedAll, _ Request) { e.reading = func() { e.err = coord.ErrUnavailable } }, "NOT_YET(coordination)", "", 0, false},
		"denied in between":  {func(e *reservedAll, _ Request) { e.reading = func() { e.err = coord.ErrDenied } }, "PERSON(coordination-denied)", "", 0, false},
	} {
		for _, step := range fourSteps {
			r, etcd := requestTo(t, step, self), nine()
			c.edit(etcd, r)
			root, d, door := asked(t, etcd)
			open := d.open()
			root.set(func(int, string, string) error { return nil }) // it counts
			_, err := askDoor(t, door, r)
			if c.promise && !hasPromise(step) {
				if err != nil {
					t.Fatalf("%s, step %d, which has no promise: %v", name, step, err)
				}
				continue
			}
			if err == nil {
				t.Fatalf("%s, step %d: answered", name, step)
			}
			ask := askOf(r)
			log, ok := Refused{Err: err}.Named(ask)
			told, _ := Refused{Err: err}.Reply(ask)
			told = sent(t, ask, told, r.To)
			want := c.told
			if want == "" {
				want = c.log
			}
			if !ok || log.Name() != c.log || told.Name() != want {
				t.Fatalf("%s, step %d: %s in the log and %s sent, want %s and %s: %v", name, step, log.Name(), told.Name(), c.log, want, err)
			}
			if told.Verdict == record.StepNever && told.Predecessor != r.Closes[c.cause].Predecessor {
				t.Fatalf("%s, step %d: not the predecessor that is the cause", name, step)
			}
			if root.n != 0 || d.open() != open || d.ledger.calls != 0 || len(d.node.store.gates.stopped) != 0 {
				t.Fatalf("%s, step %d: a refused ask had an effect", name, step)
			}
			if c.log == "NEVER(attempt-differs)" {
				continue // the record never changes
			}
			// What failed is asked again, and then it goes through.
			*etcd = *nine()
			if _, err := askDoor(t, door, r); err != nil {
				t.Fatalf("%s, step %d, again: %v", name, step, err)
			}
			if len(etcd.reads) == 0 {
				t.Fatalf("%s, step %d: a check that failed was kept", name, step)
			}
		}
	}
}

func reservedOf(a *coord.Attempt, v fsapi.UUID) *registry.History {
	return &a.Reserved[slices.IndexFunc(a.Reserved, func(m coord.MemberReservation) bool { return m.Volume == v })].History
}

// Whoever has no right gets the same bytes after the same reads of etcd, whatever the state of the
// node is, and nothing of the node is looked at: not its gate, its disk or its place.
func TestAnAskerWithoutTheRightLearnsNothing(t *testing.T) {
	self := launch(nodeA, life1)
	later := launch(nodeB, life2)
	states := map[string]func(t *testing.T, root *faultFS, d *daemon, door *Door, r Request){
		"fresh":    func(*testing.T, *faultFS, *daemon, *Door, Request) {},
		"no steps": func(_ *testing.T, _ *faultFS, _ *daemon, door *Door, _ Request) { door.node = nil },
		"installing": func(t *testing.T, _ *faultFS, _ *daemon, door *Door, _ Request) {
			if _, err := door.Shut(record.Hash{}); err != nil {
				t.Fatal(err)
			}
		},
		"busy": func(t *testing.T, _ *faultFS, _ *daemon, door *Door, r Request) {
			if _, err := door.place.enter(r.Key); err != nil {
				t.Fatal(err)
			}
		},
		"an install waits": func(_ *testing.T, _ *faultFS, _ *daemon, door *Door, _ Request) {
			now := time.Now()
			door.place.marks[waiter{by: record.Hash{1}}] = mark{now, now.Add(time.Hour)}
		},
		"answered": func(t *testing.T, _ *faultFS, _ *daemon, door *Door, r Request) {
			if _, err := askDoor(t, door, r); err != nil {
				t.Fatal(err)
			}
		},
		"answered otherwise": func(t *testing.T, _ *faultFS, d *daemon, _ *Door, r Request) {
			r.Closes = r.Closes[:1]
			handle(t, *d, r)
		},
		"damaged answer": func(t *testing.T, root *faultFS, d *daemon, door *Door, r Request) {
			handle(t, *d, r)
			overwrite(t, root, d.node.store.dir()+"/"+r.Key.Attempt.String()+"/"+fileName(r.Key.Code), []byte("damaged"))
			*d = start(t, root, self)
			door.node = d.node
		},
		"another launch": func(t *testing.T, root *faultFS, d *daemon, door *Door, _ Request) {
			*d = start(t, root, launch(nodeA, life2))
			door.node = d.node
		},
		"registry behind": func(_ *testing.T, _ *faultFS, d *daemon, _ *Door, _ Request) {
			d.node.revision = func() uint64 { return 0 }
		},
		"knows no predecessor": func(_ *testing.T, _ *faultFS, d *daemon, _ *Door, _ Request) { clear(d.node.closures) },
	}
	for name, c := range map[string]struct {
		from record.Launch
		edit func(*reservedAll)
		told string
	}{
		"another node":           {launch(nodeC, life1), nil, "PERSON(refused)"},
		"the node itself":        {self, nil, "PERSON(refused)"},
		"the next launch":        {later, nil, "PERSON(refused)"},
		"nobody":                 {record.Launch{}, nil, "PERSON(refused)"},
		"an attempt that is not": {controller, func(e *reservedAll) { e.attempt = id(8) }, "PERSON(refused)"},
		"while etcd is away":     {later, func(e *reservedAll) { e.err = coord.ErrUnavailable }, "NOT_YET(not-shown)"},
		"while etcd denies":      {later, func(e *reservedAll) { e.err = coord.ErrDenied }, "PERSON(refused)"},
	} {
		for _, step := range fourSteps {
			for state, make := range states {
				etcd := nine()
				root, d, door := asked(t, etcd)
				r := requestTo(t, step, self)
				make(t, root, &d, door, r)
				if name == "an attempt that is not" && state == "answered" {
					continue // this launch knows it
				}
				etcd.reads = nil
				if c.edit != nil {
					c.edit(etcd)
				}
				door.barred = func() error { t.Error("the gate was asked"); return nil }
				root.set(func(int, string, string) error { return nil })
				open, stored := d.open(), len(d.node.store.gates.stopped)
				_, err := door.Ask(t.Context(), c.from, r)
				if err == nil {
					t.Fatalf("%s, step %d, %s: answered", name, step, state)
				}
				ask := askOf(r)
				want := record.StepRefusal{Ask: ask.Ask, Attempt: ask.Attempt, Step: step, Verdict: record.StepPerson, Reason: record.StepPersonRefused}
				if c.told != "PERSON(refused)" {
					want.Verdict, want.Reason = record.StepNotYet, record.StepNotShown
				}
				got, ok := Refused{Err: err}.Reply(ask)
				if !ok || !reflect.DeepEqual(sent(t, ask, got, r.To), want) {
					t.Fatalf("%s, step %d, %s: %+v", name, step, state, got)
				}
				if reads := []string{"attempt " + r.Key.Attempt.String()}; !slices.Equal(etcd.reads, reads) {
					t.Fatalf("%s, step %d, %s: read %v", name, step, state, etcd.reads)
				}
				if root.n != 0 || d.open() != open || len(d.node.store.gates.stopped) != stored {
					t.Fatalf("%s, step %d, %s: an effect", name, step, state)
				}
			}
		}
	}
}

// After the first check the controller needs no etcd, for no step and no repeat, while the launch
// that asks is compared each time. A new launch of the node asks etcd again, also before it hands on
// what is stored.
func TestTheStepsGoOnWithoutEtcd(t *testing.T) {
	self, etcd := launch(nodeA, life1), nine()
	root, _, door := asked(t, etcd)
	first, err := askDoor(t, door, requestTo(t, StepGate, self))
	if err != nil || len(etcd.reads) != 3 {
		t.Fatalf("%v, read %v", err, etcd.reads)
	}
	etcd.reads, etcd.err = nil, coord.ErrUnavailable
	for _, step := range fourSteps {
		if _, err := askDoor(t, door, requestTo(t, step, self)); err != nil || len(etcd.reads) != 0 {
			t.Fatalf("step %d: %v, read %v", step, err, etcd.reads)
		}
	}
	other := requestTo(t, StepGate, self)
	other.Trigger = transition.TriggerCold
	other.Key.Code = StepPreserve // a key that is answered, for other bytes
	if _, err := askDoor(t, door, other); !errors.Is(err, ErrOtherRequest) {
		t.Fatalf("%v", err)
	}
	if _, err := door.Ask(t.Context(), launch(nodeB, life2), requestTo(t, StepGate, self)); !errors.Is(err, ErrNotYet) || len(etcd.reads) != 1 {
		t.Fatalf("the next launch of the controller: %v", err)
	}

	again, err := NewDoor(noEmergency, etcd, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	again.node = start(t, root, launch(nodeA, life2)).node
	if resp, err := askDoor(t, again, requestTo(t, StepGate, self)); !errors.Is(err, ErrNotYet) || resp.Answer != nil {
		t.Fatalf("a new launch while etcd is away: %v", err)
	}
	etcd.err = nil
	if resp, err := askDoor(t, again, requestTo(t, StepGate, self)); err != nil || string(resp.Answer) != string(first.Answer) || resp.By != launch(nodeA, life2) {
		t.Fatalf("a new launch: %v", err)
	}
}

// A request that has only some of the predecessors asks for the reservations of these, and a later
// one for the others.
func TestEachReservationIsReadOnce(t *testing.T) {
	self, etcd := launch(nodeA, life1), nine()
	_, _, door := asked(t, etcd)
	r := requestTo(t, StepGate, self)
	one := r
	one.Closes = r.Closes[:1]
	if _, err := askDoor(t, door, one); err != nil || len(etcd.reads) != 2 {
		t.Fatalf("%v, %v", err, etcd.reads)
	}
	etcd.reads = nil
	if _, err := askDoor(t, door, requestTo(t, StepPreserve, self)); err != nil || len(etcd.reads) != 1 || !strings.HasPrefix(etcd.reads[0], "reservation") {
		t.Fatalf("%v, %v", err, etcd.reads)
	}
}

// An emergency that begins while etcd is read refuses the step before its first effect.
func TestAnEmergencyWhileEtcdIsRead(t *testing.T) {
	self := launch(nodeA, life1)
	for _, step := range fourSteps {
		etcd := nine()
		root, d, door := asked(t, etcd)
		var barred error
		door.barred = func() error { return barred }
		etcd.reading = func() { barred = errors.New("declared") }
		root.set(func(int, string, string) error { return nil })
		open := d.open()
		if _, err := askDoor(t, door, requestTo(t, step, self)); !errors.Is(err, ErrEmergency) || root.n != 0 || d.open() != open {
			t.Fatalf("step %d: %v, %d open", step, err, d.open())
		}
	}
}

// Whoever waits no longer is told to ask again, whatever word the client of etcd has for it.
func TestTheAskersTimeEndsWhileEtcdIsRead(t *testing.T) {
	etcd := nine()
	_, _, door := asked(t, etcd)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	etcd.err = context.Canceled
	r := requestTo(t, StepGate, launch(nodeA, life1))
	_, err := door.Ask(ctx, controller, r)
	if got, _ := (Refused{Err: err}).Reply(askOf(r)); got.Name() != "NOT_YET(not-shown)" {
		t.Fatalf("%s: %v", got.Name(), err)
	}
}

// A request that no controller sends ends the session before etcd is asked, whoever sent it, and a
// refusal has a name only if the door says that the right was shown.
func TestInvalidBeforeEtcd(t *testing.T) {
	etcd := nine()
	_, _, door := asked(t, etcd)
	r := requestTo(t, StepGate, launch(nodeA, life1))
	r.Closes = nil
	_, err := askDoor(t, door, r)
	if _, ok := (Refused{Err: err}).Reply(askOf(r)); ok || !errors.Is(err, ErrInvalid) || len(etcd.reads) != 0 {
		t.Fatalf("%v, read %v", err, etcd.reads)
	}
	if err := door.askers.may(t.Context(), requestTo(t, StepGate, launch(nodeA, life1)), nil); !errors.Is(err, errNotController) {
		t.Fatalf("an attempt that nobody has shown: %v", err)
	}
	if _, err := NewDoor(noEmergency, nil, time.Minute); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	r = requestTo(t, StepGate, launch(nodeA, life1))
	if got, _ := (Refused{Err: promise.ErrQuarantined}).Reply(askOf(r)); got.Name() != "NOT_YET(not-shown)" {
		t.Fatal(got.Name())
	}
}
