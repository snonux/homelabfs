package normalnode

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/sim"
)

// These are the tests of condition B2 of the review of 4d-4d
// (docs/spec/Transactions/07-one-order-visible-cuts.md, item 8): a cache domain that is
// silent in Clean.

// silentDomain is a cache domain whose Clean does not answer while silent is set, whatever
// becomes of its context. Once the test lets such a call go it says that the domain is
// clean, as it was when it was asked. A call that did not wait says word.
type silentDomain struct {
	testDomain
	silent atomic.Bool
	word   atomic.Pointer[error] // what Clean says when it is not silent

	mu    sync.Mutex
	calls int
	ctxs  []context.Context
	in    chan struct{} // gets one value for each call that waits
	let   chan struct{} // each value lets one call go
}

func newSilentDomain() *silentDomain {
	return &silentDomain{in: make(chan struct{}, 16), let: make(chan struct{}, 16)}
}

func (d *silentDomain) clean(ctx context.Context) error {
	d.mu.Lock()
	d.calls++
	d.ctxs = append(d.ctxs, ctx)
	d.mu.Unlock()
	if d.silent.Load() {
		d.in <- struct{}{}
		<-d.let
		return nil
	}
	if err := d.word.Load(); err != nil {
		return *err
	}
	return nil
}

func (d *silentDomain) asked() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

// says sets what the domain answers from now on.
func (d *silentDomain) says(err error) {
	if err == nil {
		d.word.Store(nil)
		return
	}
	d.word.Store(&err)
}

// newSilentWorld is newDomainWorld with d as the one cache domain and limit as the gate's.
func newSilentWorld(t *testing.T, seed uint64, d *silentDomain, limit time.Duration) *runWorld {
	t.Helper()
	return newSilentWorldWith(t, seed, d, limit, func(*RoleConfig) {})
}

func newSilentWorldWith(t *testing.T, seed uint64, d *silentDomain, limit time.Duration, edit func(*RoleConfig)) *runWorld {
	t.Helper()
	r := newRunWorldWith(t, seed, func(_ int, c *RoleConfig) {
		c.Committed = withFile{c.Committed}
		c.runs.cleanLimit = limit
		c.runs.domains = []runDomain{{RunDomain: RunDomain{Domain: logicalview.Domain{ID: sim.UUID(seed, "domain"), Session: sim.UUID(seed, "domain/session")}, Clean: d.clean}, Barrier: d, Held: d.heldFor}}
		edit(c)
	})
	t.Cleanup(func() { // no call stays behind the test
		d.silent.Store(false)
		for range cap(d.let) {
			select {
			case d.let <- struct{}{}:
			default:
			}
		}
	})
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	if out := r.register(); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	return r
}

// silentGate is a gate of its own over the view of r, which nothing else asks.
func silentGate(t *testing.T, r *runWorld, d *silentDomain, limit time.Duration) *RunGate {
	t.Helper()
	view := r.closure().view
	var held phaseBytes
	gate, err := NewRunGate(RunGateConfig{View: view, Machine: &held, Limits: simLimits, CleanLimit: limit,
		Domains: []RunDomain{{Domain: view.Domains()[0], Clean: d.clean}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	return gate
}

var transactionRun = origintxn.RunRequest{Slots: 10, Bytes: 1 << 10, Transaction: true, Partner: true}

// enters asks the gate as a transaction does and gives its answer, or fails if the gate
// does not answer in the time of many limits.
func enters(t *testing.T, gate *RunGate) error {
	t.Helper()
	type answer struct {
		ok  bool
		err error
	}
	out := make(chan answer, 1)
	go func() {
		ok, err := gate.Enter(transactionRun)
		out <- answer{ok, err}
	}()
	select {
	case a := <-out:
		if a.ok != (a.err == nil) {
			t.Fatalf("the gate says %v with %v", a.ok, a.err)
		}
		if a.ok {
			gate.Leave(transactionRun)
		}
		return a.err
	case <-time.After(10 * time.Second):
		t.Fatal("the gate waits for a cache domain that is silent in Clean, beyond its limit")
		return nil
	}
}

// drivesUntilAsked drives A until the domain is in Clean, and returns what ends when the
// drive that is in it has ended.
func drivesUntilAsked(t *testing.T, r *runWorld, d *silentDomain) <-chan struct{} {
	t.Helper()
	cl, asked, driven := r.closure(), make(chan struct{}), make(chan struct{})
	go func() {
		<-d.in
		close(asked)
	}()
	go func() {
		defer close(driven)
		for deadline := time.Now().Add(gcWait); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			cl.drive(context.Background())
			select {
			case <-asked:
				return
			default:
			}
		}
	}()
	select {
	case <-asked:
	case <-driven:
		t.Fatal("Clean was not asked for the transaction")
	}
	return driven
}

// A domain that does not answer in the limit is not clean: the transaction is refused by
// name, before it has a slot. While the question is open the gate refuses at once and does
// not ask the domain a second time.
func TestADomainThatDoesNotAnswerIsNotClean(t *testing.T) {
	d := newSilentDomain()
	r := newSilentWorld(t, 111, d, 0)
	gate := silentGate(t, r, d, 50*time.Millisecond)
	if err := enters(t, gate); err != nil || d.asked() != 1 {
		t.Fatalf("a clean domain: %v, asked %d times", err, d.asked())
	}
	d.silent.Store(true)
	began := time.Now()
	err := enters(t, gate)
	if !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "WAITING(run-room)") || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("beside a silent domain: %v", err)
	}
	if waited := time.Since(began); waited < 50*time.Millisecond {
		t.Fatalf("the gate gave the domain %v only", waited)
	}
	if !errors.Is(gate.Refused(), fsapi.Unavailable) {
		t.Fatalf("the status: %v", gate.Refused())
	}
	for range 3 {
		if err := enters(t, gate); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "has not answered") {
			t.Fatalf("while the question is open: %v", err)
		}
	}
	if d.asked() != 2 {
		t.Fatalf("the silent domain was asked %d times, once is all", d.asked()-1)
	}
	// The context that the domain got ends with the gate.
	d.mu.Lock()
	ctx := d.ctxs[1]
	d.mu.Unlock()
	if ctx.Err() != nil {
		t.Fatal("the context ended with the limit; the question is still open")
	}
	gate.Close()
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the end of the gate does not end the context of Clean")
	}
	if err := enters(t, gate); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("after its end the gate says %v", err)
	}
}

// What a domain says after the limit is thrown away, a clean word too: it is about a time
// before. The next transaction asks anew, and what the domain says then counts.
func TestALateWordOfADomainIsThrownAway(t *testing.T) {
	d := newSilentDomain()
	r := newSilentWorld(t, 112, d, 0)
	gate := silentGate(t, r, d, 50*time.Millisecond)
	d.silent.Store(true)
	if err := enters(t, gate); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("beside a silent domain: %v", err)
	}
	// It answers now, late, that it is clean; and from then on it is dirty.
	dirty := errors.New("two dirty pages")
	d.silent.Store(false)
	d.let <- struct{}{}
	var err error
	for deadline := time.Now().Add(10 * time.Second); d.asked() < 2; time.Sleep(time.Millisecond) {
		d.says(dirty)
		if err = enters(t, gate); err == nil {
			t.Fatal("the late word of the domain was taken as clean")
		}
		if time.Now().After(deadline) {
			t.Fatalf("the gate does not ask the domain again: %v", err)
		}
	}
	if !strings.Contains(err.Error(), "two dirty pages") {
		t.Fatalf("the second answer: %v", err)
	}
	d.says(nil)
	if err := enters(t, gate); err != nil || d.asked() != 3 {
		t.Fatalf("a domain that is clean again: %v, asked %d times", err, d.asked())
	}
}

// An install of another authority beside a domain that is silent in Clean, and that does
// not keep its context: the install does not wait for it, and neither does anything else
// that needs the lock of the Replication. The one who asked for the transaction hears that
// it was refused, and nothing changed. The limit is an hour, so only the end of the roles
// can have ended the wait.
func TestAnInstallDoesNotWaitForADomainThatIsSilentInClean(t *testing.T) {
	d := newSilentDomain()
	r := newSilentWorld(t, 113, d, time.Hour)
	a := r.nodes[roleA].r
	d.silent.Store(true)
	c := r.rename(1, "one", "two")
	driven := drivesUntilAsked(t, r, d)
	next := r.authority
	next.RegistryRevision++
	installed := make(chan error, 1)
	go func() { installed <- a.Install(next) }()
	select {
	case err := <-installed:
		// The disk holds what the authority before wrote, and nobody handed evidence in.
		if !errors.Is(err, ErrEarlierData) {
			t.Fatalf("the install: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the install waits for the domain that is silent in Clean")
	}
	locked := make(chan struct{})
	go func() {
		_ = a.SessionReady(fsapi.UUID{}) // anything that needs the Replication's lock
		close(locked)
	}()
	for _, wait := range []<-chan struct{}{locked, driven, c.Done()} {
		select {
		case <-wait:
		case <-time.After(10 * time.Second):
			t.Fatal("the lock of the Replication, A's stream lock or the one who asked still waits for the domain")
		}
	}
	out, err := c.Wait(t.Context())
	if err != nil || out.State == fsapi.Committed {
		t.Fatalf("the one who asked heard %+v, %v", out, err)
	}
	if d.asked() != 1 || len(d.held) != 0 {
		t.Fatalf("the domain was asked %d times and its barrier held %d times", d.asked(), len(d.held))
	}
}
