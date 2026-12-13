package handoff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

func fill[T record.UUID | record.Hash](b byte) (v T) {
	switch p := any(&v).(type) {
	case *record.UUID:
		copy(p[:], bytes.Repeat([]byte{b}, 16))
	case *record.Hash:
		copy(p[:], bytes.Repeat([]byte{b}, 32))
	}
	return v
}

var (
	testCluster  = fill[record.UUID](0x10)
	testAttempt  = fill[record.UUID](0x20)
	testClosure  = fill[record.UUID](0x21)
	otherClosure = fill[record.UUID](0x22)
	volA         = fill[record.UUID](0x31)
	volB         = fill[record.UUID](0x32)
	nodeA        = fill[record.UUID](0x41)
	nodeB        = fill[record.UUID](0x42)
	nodeC        = fill[record.UUID](0x43)
	nodeW        = fill[record.UUID](0x44)
	ctl1         = record.Launch{Node: nodeA, Incarnation: fill[record.UUID](0x51)}
	ctl2         = record.Launch{Node: nodeA, Incarnation: fill[record.UUID](0x52)}
	errCrash     = errors.New("injected crash")
)

func launchOf(n record.UUID, b byte) record.Launch {
	return record.Launch{Node: n, Incarnation: fill[record.UUID](b)}
}

func testRounds() []Round {
	var out []Round
	for i := range uint64(3) {
		r := Round{Round: 7 + i, Last: 100 + i, Winner: nodeC}
		for j := range 4 {
			r.Summaries = append(r.Summaries, fill[record.Hash](byte(0x70+j)))
		}
		r.Counts = []HostCount{{Node: nodeA, Requests: 10}, {Node: nodeB, Requests: 5}, {Node: nodeC, Requests: 200}, {Node: nodeW, Requests: 300}}
		out = append(out, r)
	}
	return out
}

func testHeader() Header {
	return Header{Rounds: testRounds(), Predecessor: fill[record.Hash](0x61), Members: []record.UUID{volA, volB},
		Source: launchOf(nodeA, 0x81), Partner: launchOf(nodeB, 0x82), Target: launchOf(nodeC, 0x83), TargetPartner: launchOf(nodeB, 0x82),
		Reservation: fill[record.Hash](0x62), ReservationRevision: 9, Epoch: 2, Term: 2, ReserveBytes: 1 << 20, ReserveRecords: 64, PartnerBytes: 1 << 20}
}

// script is a per-phase answer queue; each Perform pops one answer and the
// last answer repeats. An empty script answers the phase's evidence.
type script []Outcome

// fake stands for every phase's participants. Its effects survive a
// controller crash (they are other nodes' durable state).
type fake struct {
	mu        sync.Mutex
	t         *testing.T
	scripts   map[Phase]script
	performs  map[Phase]int
	forbidden map[Phase]bool
	attempts  map[record.UUID]bool
	verifyBad map[Phase]bool
	// verifyFail answers false to that many verifications of a phase.
	verifyFail map[Phase]int
	order      []Phase
	// onDisk reports whether the control root already holds the phase's
	// INTENT.
	onDisk     func(Phase) bool
	reconciled bool
}

func newFake(t *testing.T) *fake {
	return &fake{t: t, scripts: map[Phase]script{}, performs: map[Phase]int{}, forbidden: map[Phase]bool{}, attempts: map[record.UUID]bool{},
		verifyBad: map[Phase]bool{}, verifyFail: map[Phase]int{}, reconciled: true}
}

func body(r Request, i int) []byte {
	return fmt.Appendf(nil, "%x/%d/%d", r.Attempt, r.Phase, i)
}

func (f *fake) Perform(_ context.Context, r Request) (Outcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.forbidden[r.Phase] {
		f.t.Errorf("completed side effect of %s repeated", r.Phase)
	}
	if f.onDisk != nil && !f.onDisk(r.Phase) {
		f.t.Errorf("side effect of %s before its INTENT is on disk", r.Phase)
	}
	f.attempts[r.Attempt] = true
	f.performs[r.Phase]++
	f.order = append(f.order, r.Phase)
	if s := f.scripts[r.Phase]; len(s) > 0 {
		out := s[0]
		if len(s) > 1 {
			f.scripts[r.Phase] = s[1:]
		}
		if out.Hold != Running || out.Lost != "" || out.Superseded != nil || out.Evidence != nil {
			return out, nil
		}
	}
	return Outcome{Evidence: [][]byte{body(r, 1), body(r, 0)}}, nil
}

func (f *fake) Verify(_ context.Context, r Request, ev [][]byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.verifyBad[r.Phase] {
		return false, nil
	}
	if f.verifyFail[r.Phase] > 0 {
		f.verifyFail[r.Phase]--
		return false, nil
	}
	for _, b := range ev {
		if string(b) == string(body(r, 0)) {
			return true, nil
		}
	}
	return false, nil
}

func (f *fake) Reconcile(context.Context, Request) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reconciled, nil
}

type world struct {
	t     *testing.T
	disk  *vfs.Simulator
	clock *skipClock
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
	w := &world{t: t, disk: disk, clock: &skipClock{now: time.Unix(1_700_000_000, 0)}, fake: newFake(t)}
	w.fake.onDisk = w.intentOnDisk
	w.open()
	return w
}

// intentOnDisk reads the attempt's log straight from the control root.
func (w *world) intentOnDisk(p Phase) bool {
	s := &Store{backend: w.disk, cluster: testCluster}
	recs, _, err := s.readLog(context.Background(), s.attemptDir(testAttempt), testClosure, testAttempt)
	if err != nil {
		w.t.Fatalf("log: %v", err)
	}
	for _, r := range recs {
		if r.Type == TypeIntent && r.Phase == p {
			return true
		}
	}
	return false
}

func (w *world) open() {
	s, err := NewStore(w.disk, testCluster)
	if err != nil {
		w.t.Fatal(err)
	}
	w.store = s
}

func (w *world) config(log *Log) Config {
	return Config{Log: log, Reserver: w.fake, Closer: w.fake, Transferer: w.fake, Installer: w.fake, Reopener: w.fake,
		Reconciler: w.fake, Clock: w.clock, Backoff: Backoff{Initial: time.Second, Max: 4 * time.Second, Retries: 8},
		Failpoint: func(p string) error {
			if p == w.fail {
				w.fail = ""
				return errCrash
			}
			return nil
		}}
}

func (w *world) begin() *Controller {
	w.t.Helper()
	log, err := w.store.Create(context.Background(), testAttempt, testClosure, ctl1, testHeader())
	if err != nil {
		w.t.Fatal(err)
	}
	c, err := New(w.config(log))
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

// crash drops every unsynced byte and loads the attempt under a new
// controller launch. Phases whose COMPLETE survived must not run again.
func (w *world) crash() *Controller {
	w.t.Helper()
	w.disk.Crash()
	w.open()
	log, err := w.store.Load(context.Background(), testAttempt, testClosure, ctl2)
	if err != nil {
		w.t.Fatal(err)
	}
	w.fake.mu.Lock()
	for _, r := range log.Records() {
		if r.Type == TypeComplete {
			w.fake.forbidden[r.Phase] = true
		}
	}
	w.fake.mu.Unlock()
	c, err := New(w.config(log))
	if err != nil {
		w.t.Fatal(err)
	}
	return c
}

func digest(b []byte) record.Hash { return sha256.Sum256(b) }

// skipClock fires every timer at once and counts the waits.
type skipClock struct {
	now   time.Time
	waits int
}

type firedTimer struct{ c chan time.Time }

func (t firedTimer) C() <-chan time.Time { return t.c }
func (firedTimer) Stop() bool            { return false }

func (c *skipClock) Now() time.Time { return c.now }

func (c *skipClock) NewTimer(d time.Duration) transport.Timer {
	c.waits++
	c.now = c.now.Add(d)
	t := firedTimer{make(chan time.Time, 1)}
	t.c <- c.now
	return t
}

func (c *skipClock) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}
