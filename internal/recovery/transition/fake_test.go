package transition

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

var (
	testCluster = fill[record.UUID](0x10)
	testAttempt = fill[record.UUID](0x20)
	volA        = fill[record.UUID](0x31)
	volB        = fill[record.UUID](0x32)
	nodeX       = fill[record.UUID](0x41)
	nodeY       = fill[record.UUID](0x42)
	launch1     = record.Launch{Node: nodeX, Incarnation: fill[record.UUID](0x51)}
	launch2     = record.Launch{Node: nodeX, Incarnation: fill[record.UUID](0x52)}
	errCrash    = errors.New("injected crash")
)

func testHeader(t Trigger) AttemptHeader {
	return AttemptHeader{Trigger: t, Members: []record.UUID{volA, volB}, Predecessors: []record.Hash{fill[record.Hash](0x61)}}
}

type key struct {
	attempt  record.UUID
	code     uint16
	instance record.UUID
}

func keyOf(r Request) key {
	k := key{attempt: r.Attempt, code: r.Step.Code}
	if r.Instance != nil {
		k.instance = *r.Instance
	}
	return k
}

// script is a per-step answer queue; each Perform pops one answer, the last
// answer repeats.
type script []Outcome

// fake is one participant-side world shared by all six actions. Its effects
// map stands for participants' durable state, which survives a controller
// crash.
type fake struct {
	mu        sync.Mutex
	t         *testing.T
	scripts   map[string]script
	performs  map[key]int
	effects   map[key]bool
	forbidden map[key]bool
	attempts  map[record.UUID]bool
	verifyBad map[string]bool
	order     []string
}

func newFake(t *testing.T) *fake {
	return &fake{t: t, scripts: map[string]script{}, performs: map[key]int{}, effects: map[key]bool{}, forbidden: map[key]bool{},
		attempts: map[record.UUID]bool{}, verifyBad: map[string]bool{}}
}

func (f *fake) Participants(_ context.Context, r Request) ([]record.UUID, error) {
	switch r.Step.ID {
	case "M2":
		return []record.UUID{nodeX}, nil
	case "M3":
		return []record.UUID{nodeY}, nil
	}
	return []record.UUID{nodeY, nodeX}, nil // unsorted on purpose
}

func (f *fake) Perform(_ context.Context, r Request) (Outcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := keyOf(r)
	if f.forbidden[k] {
		f.t.Errorf("completed side effect repeated: %s %v", r.Step.ID, r.Instance)
	}
	f.attempts[r.Attempt] = true
	f.performs[k]++
	f.effects[k] = true
	f.order = append(f.order, r.Step.ID)
	if s := f.scripts[r.Step.ID]; len(s) > 0 {
		out := s[0]
		if len(s) > 1 {
			f.scripts[r.Step.ID] = s[1:]
		}
		if out.Hold != Running || out.Superseded || out.Evidence != nil || out.Members != nil {
			return out, nil
		}
	}
	return f.evidence(r), nil
}

// evidence answers with one item of the step's first class, bound to the key.
func (f *fake) evidence(r Request) Outcome {
	out := Outcome{Members: r.Header.Members}
	class := ClassAcknowledge
	if len(r.Step.Classes) > 0 {
		class = r.Step.Classes[0]
	}
	out.Evidence = []Evidence{{Class: class, Digest: digestOf(keyOf(r))}}
	return out
}

func digestOf(k key) record.Hash {
	return sha256.Sum256(fmt.Appendf(nil, "%x/%d/%x", k.attempt, k.code, k.instance))
}

func (f *fake) Verify(_ context.Context, r Request, ev []Evidence) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.verifyBad[r.Step.ID] {
		return false, nil
	}
	want := digestOf(keyOf(r))
	return len(ev) == 0 || slices.ContainsFunc(ev, func(e Evidence) bool { return e.Digest == want }), nil
}

type world struct {
	t     *testing.T
	disk  *vfs.Simulator
	clock *sim.Clock
	fake  *fake
	store *Store
	fail  string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, disk: disk, clock: sim.NewClock(), fake: newFake(t)}
	w.open()
	return w
}

func (w *world) open() {
	s, err := NewStore(w.disk, testCluster)
	if err != nil {
		w.t.Fatal(err)
	}
	w.store = s
}

func (w *world) config(log *Log) Config {
	return Config{Log: log, Discoverer: w.fake, Closer: w.fake, Surveyor: w.fake, Selector: w.fake, Materializer: w.fake, Installer: w.fake,
		Clock: w.clock.Transport(), Backoff: Backoff{Initial: 1e9, Max: 4e9, Retries: 8},
		Failpoint: func(p string) error {
			if p == w.fail {
				w.fail = ""
				return errCrash
			}
			return nil
		}}
}

func (w *world) begin(trigger Trigger) *Controller {
	w.t.Helper()
	log, err := w.store.Create(context.Background(), testAttempt, launch1, testHeader(trigger))
	if err != nil {
		w.t.Fatal(err)
	}
	c, err := New(w.config(log))
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

// crash drops every unsynced byte, reopens the store and loads the attempt
// under a new controller launch.
func (w *world) crash() *Controller {
	w.t.Helper()
	w.disk.Crash()
	w.open()
	log, err := w.store.Load(context.Background(), testAttempt, launch2)
	if err != nil {
		w.t.Fatal(err)
	}
	w.fake.mu.Lock()
	for _, r := range log.Records() {
		if r.Type == TypeComplete {
			k := key{attempt: r.Attempt, code: r.Step}
			if r.Instance != nil {
				k.instance = *r.Instance
			}
			w.fake.forbidden[k] = true
		}
	}
	w.fake.mu.Unlock()
	c, err := New(w.config(log))
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}
