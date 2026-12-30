package normalnode

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// testDomain is a cache domain of A's view.
type testDomain struct {
	mu     sync.Mutex
	dirty  error
	proved int
	held   []fsservice.TransactionChange
	blocks chan struct{} // if set, Hold says here that it waits, and waits until its context ends
}

func (d *testDomain) clean(context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dirty
}

func (d *testDomain) set(dirty error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dirty = dirty
}

func (d *testDomain) Hold(ctx context.Context, c fsservice.TransactionChange) (record.Hash, error) {
	d.mu.Lock()
	d.held = append(d.held, c)
	d.mu.Unlock()
	if d.blocks != nil {
		close(d.blocks)
		<-ctx.Done()
		return record.Hash{}, ctx.Err()
	}
	return evidenceOfHold, nil
}

var evidenceOfHold = record.Hash(sha256.Sum256([]byte("nothing of it is cached")))

func (d *testDomain) heldFor(_ context.Context, _ record.TxnID, evidence record.Hash) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if evidence != evidenceOfHold {
		return fsapi.Stale
	}
	d.proved++
	return nil
}

// withFile is a baseline that has the empty file "one", for a view with a cache domain takes
// no ordinary write yet (G-08).
type withFile struct{ Committed }

func (b withFile) Baseline(ctx context.Context) (storage.Snapshot, storage.Limits, error) {
	s, limits, err := b.Committed.Baseline(ctx)
	if err != nil {
		return s, limits, err
	}
	root := s.Image.Root
	file := fsapi.ObjectID{Home: root.Home, Allocation: sim.UUID(1, "file")}
	s.Image.Objects = append(s.Image.Objects, storage.Object{Descriptor: storage.Descriptor{Object: file, Kind: fsapi.Regular, Creation: sim.UUID(1, "file/creation")},
		Attr: fsapi.Attr{Object: file, Kind: fsapi.Regular, Mode: 0o666, Nlink: 1, Revision: 1}, LedgerRevision: 1, References: []storage.Reference{{Parent: root, Name: "one", Revision: 1}}})
	s.Image.Entries = append(s.Image.Entries, storage.Entry{Parent: root, Name: "one", Revision: 1, Target: &file})
	s.Image.Payloads = append(s.Image.Payloads, storage.Payload{Object: file, SHA256: storage.PayloadDigest(nil)})
	s.Data = append(s.Data, []byte{})
	return s, limits, nil
}

func newDomainWorld(t *testing.T, seed uint64, d *testDomain) *runWorld {
	t.Helper()
	return newDomainWorldWith(t, seed, d, func(*RoleConfig) {})
}

func newDomainWorldWith(t *testing.T, seed uint64, d *testDomain, edit func(*RoleConfig)) *runWorld {
	t.Helper()
	r := newRunWorldWith(t, seed, func(_ int, c *RoleConfig) {
		c.Committed = withFile{c.Committed}
		c.runs.domains = []runDomain{{RunDomain: RunDomain{Domain: logicalview.Domain{ID: sim.UUID(seed, "domain"), Session: sim.UUID(seed, "domain/session")}, Clean: d.clean}, Barrier: d, Held: d.heldFor}}
		edit(c)
	})
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	if out := r.register(); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	return r
}

// The roles give one list of cache domains to the view, the gate and the service (D2). A
// transaction is refused by name while a domain is not clean, and the barrier in each is
// held before the change is seen.
func TestTheRolesGiveTheirCacheDomains(t *testing.T) {
	d := &testDomain{dirty: errors.New("two dirty pages")}
	r := newDomainWorld(t, 81, d)
	out := answered(r, r.rename(1, "one", "two"))
	if out.State != fsapi.Rejected || out.Code != fsapi.AuthorityUnavailable || r.names() != "one" {
		t.Fatalf("beside a dirty domain: %+v, %s", out, r.names())
	}
	if err := r.closure().runs.gate.Refused(); err == nil || !strings.Contains(err.Error(), "two dirty pages") {
		t.Fatalf("the gate says %v", err)
	}
	d.set(nil)
	if out = answered(r, r.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v, service %v", out, r.closure().runs.service.Err())
	}
	if r.names() != "two" || d.proved != 1 {
		t.Fatalf("%s, and the barrier's word was checked %d times", r.names(), d.proved)
	}
	if len(d.held) != 1 || len(d.held[0].Names) != 2 {
		t.Fatalf("the barrier was held for %+v", d.held)
	}
	r.carriersWell()
}

// An install takes the role away while the service waits in the barrier of a committed
// transaction: for a cache domain, or for a reader of the old cut. It has the locks of the
// Replication and of the roles then, and Close waits for the service's goroutine (C1).
//
// The install is refused each time (errHeld), and so is every later one of this process, also
// once the reader or the domain is gone: the view stays reserved for the transaction, whose
// COMMIT is decided and which nobody here can finish any more. Neither the reader nor the
// domain holds it, and nothing that comes later gives it back. Only a new launch goes on,
// with an authority that recovers the transaction from the disks.
func TestAnInstallEndsTheServiceInItsBarrier(t *testing.T) {
	for _, reader := range []bool{false, true} {
		name := map[bool]string{false: "a domain that does not answer", true: "a reader that stays"}[reader]
		t.Run(name, func(t *testing.T) {
			d := &testDomain{}
			gone := func() error { return nil } // the domain's barrier ends with its context
			if !reader {
				d.blocks = make(chan struct{})
			}
			r := newDomainWorld(t, 82, d)
			a, cl := r.nodes[roleA].r, r.closure()
			if reader {
				o, err := cl.view.Begin(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				gone = o.Close
			}
			c := r.rename(1, "one", "two")
			waits := func() bool {
				if reader { // the gate of the view is shut
					o, err := cl.view.Begin(t.Context())
					if err == nil {
						_ = o.Close()
					}
					return err != nil
				}
				select {
				case <-d.blocks:
					return true
				default:
					return false
				}
			}
			for deadline := time.Now().Add(gcWait); !waits(); {
				if time.Now().After(deadline) {
					t.Fatal("the transaction never came to its barrier")
				}
				if err := cl.checkHolder(time.Now, time.Hour); err != nil {
					t.Fatal(err)
				}
				r.net.settle()
			}
			next := r.authority
			next.RegistryRevision++
			installed := make(chan error, 1)
			go func() { installed <- a.Install(next) }()
			select {
			case err := <-installed:
				if !errors.Is(err, errHeld) {
					t.Fatalf("the install beside the transaction: %v", err)
				}
			case <-time.After(gcWait):
				t.Fatal("the install waits for ever")
			}
			out, err := c.Wait(t.Context())
			if err != nil || out.State != fsapi.Indeterminate {
				t.Fatalf("%+v, %v", out, err)
			}
			if !reader && len(d.held) != 1 || a.order.end.Load() == cl.runs.end {
				t.Fatalf("the barrier was asked %d times, or the End stayed", len(d.held))
			}
			if err := gone(); err != nil {
				t.Fatal(err)
			}
			later := next
			later.RegistryRevision++
			later.Volumes = slices.Clone(later.Volumes)
			later.Volumes[0].Epoch++
			for name, x := range map[string]record.NormalAuthority{"the same": next, "one of a new epoch": later, "the first": r.authority} {
				err := a.Install(x)
				if !errors.Is(err, errHeld) || !errors.Is(a.Ready(), ErrNotReady) {
					t.Fatalf("%s, after the reader or the domain has gone: %v, ready %v", name, err, a.Ready())
				}
				r.saysRestart(err, "its COMMIT is decided,")
			}
			if err := cl.view.Close(); !errors.Is(err, fsapi.Busy) {
				t.Fatalf("the view gave the decided transaction up: %v", err)
			}
		})
	}
}

// saysRestart wants the status WAITING(restart) for the first request of the session, with
// what it says of the decision, and the refused install err to say all of it too.
func (r *runWorld) saysRestart(err error, decision string) {
	r.t.Helper()
	status := r.nodes[roleA].r.RestartWait()
	if status == nil || err == nil || !strings.Contains(err.Error(), status.Error()) {
		r.t.Fatalf("the install says %v, and the status %v", err, status)
	}
	for _, word := range []string{"WAITING(restart)", "transaction 1 of session " + r.session.Nonce.String(), decision, "no later install", "Start the node again", "recovers the transaction from the disks"} {
		if !strings.Contains(status.Error(), word) {
			r.t.Fatalf("the status lacks %q: %v", word, status)
		}
	}
}

// undecided is a run world whose first rename has the view and is not decided: B heard the
// first phases of it, and none after them.
func undecided(t *testing.T, seed uint64) (*runWorld, *fsapi.Completion[fsapi.TransactionOutcome]) {
	t.Helper()
	for through := 1; ; through++ {
		r := newDomainWorld(t, seed, &testDomain{})
		if status := r.nodes[roleA].r.RestartWait(); status != nil {
			t.Fatal(status)
		}
		var heard atomic.Int64
		r.net.lose.set(func(f transport.Frame) bool {
			return f.Destination == r.nodes[roleB].launch.Node && f.Kind == transport.Data && heard.Add(1) > int64(through)
		})
		c := r.rename(1, "one", "two")
		r.closure().drive(t.Context())
		r.net.settle()
		_, commit, ok := r.closure().runs.service.Reserved()
		if commit || through > 64 {
			t.Fatalf("no step at which the transaction has the view and is not decided (%d)", through)
		}
		if ok {
			return r, c
		}
	}
}

// The status WAITING(restart) is for a view that a transaction keeps, and for nothing else.
// One that was not decided when its service ended keeps the view too, and the status does
// not call it decided. A closure that is held for its published claims alone says what it
// said before: a retirement can give that one back.
func TestTheStatusNamesAViewThatStaysReserved(t *testing.T) {
	t.Run("a transaction before its decision", func(t *testing.T) {
		r, c := undecided(t, 85)
		a := r.nodes[roleA].r
		next := r.authority
		next.RegistryRevision++
		err := a.Install(next)
		if !errors.Is(err, errHeld) {
			t.Fatal(err)
		}
		if r.saysRestart(err, "was not told whether its COMMIT is decided"); strings.Contains(err.Error(), "COMMIT is decided,") {
			t.Fatal(err)
		}
		if out, err := c.Wait(t.Context()); err != nil || out.State != fsapi.Indeterminate {
			t.Fatalf("%+v, %v", out, err)
		}
	})
	t.Run("published claims alone", func(t *testing.T) {
		r := newRunWorld(t, 86)
		r.ready()
		a := r.nodes[roleA].r
		next := r.authority
		next.RegistryRevision++
		if err := a.Install(next); !errors.Is(err, errHeld) || strings.Contains(err.Error(), "WAITING(restart)") || a.RestartWait() != nil {
			t.Fatalf("the install says %v, and the status %v", err, a.RestartWait())
		}
	})
	t.Run("without roles", func(t *testing.T) {
		r, err := NewReplication(record.Launch{Node: sim.UUID(87, "node"), Incarnation: sim.UUID(87, "incarnation")}, nil)
		if err != nil || r.RestartWait() != nil {
			t.Fatal(err, r.RestartWait())
		}
	})
}

// The service's log is A's journal, which has every other frame of A too. Only phase frames
// are a history, and with one no fresh chain is built over that journal.
func TestTheLogKnowsAHistoryOfTransactions(t *testing.T) {
	r := newRunWorld(t, 83)
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	r.create("one")
	cl, a := r.closure(), r.nodes[roleA].r
	src, err := ownSource(cl.source)
	if err != nil {
		t.Fatal(err)
	}
	log := runLog{own: src}
	if empty, err := log.Empty(); err != nil || !empty || src.Next() == 1 {
		t.Fatalf("a journal with an ordinary write alone, next %d: %v, %v", src.Next(), empty, err)
	}
	if out := r.register(); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	for name, l := range map[string]runLog{"its own": log, "an earlier lifetime's": {own: emptySource(t, cl.serial.Stream()), earlier: append(log.earlier, src)}} {
		if empty, err := l.Empty(); err != nil || empty {
			t.Fatalf("%s: a run is no history: %v", name, err)
		}
		mine, err := l.Holds(a.hash)
		other, err2 := l.Holds(record.Hash{1})
		if !mine || other || err != nil || err2 != nil {
			t.Fatalf("%s: %v, %v; another authority %v, %v", name, mine, err, other, err2)
		}
	}
	held := cl.machine.HeldBy(context.Background)
	config := fsservice.TransactionConfig{View: cl.view, Authority: r.authority, Carrier: cl.runs, Order: held, Room: cl.runs.gate, Place: held.PlaceFrame, Lock: &streamLock{s: cl.serial},
		Journals: func(node, _ record.UUID) record.OriginStream {
			return originStream(r.authority, node, a.roles.cfg.Journal)
		},
		Views: []fsservice.TransactionView{{ID: r.view, Volume: r.authority.Volumes[0].Volume}}}
	_, err = a.roles.newChain(r.authority, src, config)
	if !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "holds a history") {
		t.Fatalf("a fresh chain over a history: %v", err)
	}
	// The next lifetime has a new journal, and finds the history in the earlier one.
	later := &roleState{cfg: a.roles.cfg, local: a.roles.local}
	later.cfg.Journal = sim.UUID(83, "the next journal")
	next, err := later.cfg.Journals.(*SharedJournals).Journal(t.Context(), originStream(r.authority, later.local.Node, later.cfg.Journal))
	if err != nil {
		t.Fatal(err)
	}
	_, err = later.newChain(r.authority, next.OriginSource, config)
	if !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "holds a history") {
		t.Fatalf("a fresh chain over an earlier journal with a history: %v", err)
	}
	// The log takes a frame that the journal has, as it is, and no other.
	raw, ok := cl.runs.Frame(cl.machine.Last().Certificate)
	before := src.Next()
	if !ok || log.Append(raw) != nil || src.Next() != before {
		t.Fatal("a frame that the Machine wrote was refused, or written again")
	}
	again, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	again.Sequence = before
	frame, err := record.EncodeNormal(again)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(frame); !errors.Is(err, fsapi.IO) || src.Next() != before {
		t.Fatalf("a frame around the Machine: %v", err)
	}
}

// A journal whose beginning was trimmed cannot say that there was no transaction.
func TestATrimmedLogDoesNotKnowItsHistory(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	log := runLog{own: f.src}
	if empty, err := log.Empty(); err != nil || !empty {
		t.Fatalf("before the trim: %v, %v", empty, err)
	}
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	if empty, err := log.Empty(); empty || !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("after the trim: %v, %v", empty, err)
	}
	if held, err := log.Holds(record.Hash{1}); held || !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("after the trim: %v, %v", held, err)
	}
}

// No run begins before every node said that its disk holds no earlier data, as no write does.
func TestNoRunBeforeEveryNodeLooked(t *testing.T) {
	r := newRunWorld(t, 84)
	a := r.nodes[roleA].r
	a.roles.cfg.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner { return p } // as the client path has it
	ids := []fsapi.UUID{r.net.open(roleA, roleB), r.net.open(roleA, roleC)}
	if out := r.register(); out.State != fsapi.SessionRejected || out.Code != fsapi.AuthorityUnavailable {
		t.Fatalf("before any node looked: %+v", out)
	}
	if err := r.closure().runs.gate.Refused(); err == nil || !strings.Contains(err.Error(), "BLOCKED(missing-report)") {
		t.Fatalf("the gate says %v", err)
	}
	a.selfChecked(a.hash)
	for i, id := range ids {
		if out := r.register(); out.State != fsapi.SessionRejected {
			t.Fatalf("with %d of 3 nodes: %+v", i+1, out)
		}
		if err := a.peerChecked(id, earlierRuleClients|earlierRulePhaseSlots); err != nil {
			t.Fatal(err)
		}
	}
	if out := r.register(); out.State != fsapi.SessionReady {
		t.Fatalf("after every node looked: %+v", out)
	}
	if err := a.everyNodeLooked(record.Hash{1}); !errors.Is(err, ErrNotReady) {
		t.Fatalf("for another authority: %v", err)
	}
}

// emptySource is a journal of stream that nothing was written to.
func emptySource(t *testing.T, stream record.OriginStream) *segment.OriginSource {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := NewSharedJournals(disk, segment.OriginLimits{}).Journal(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	return j.OriginSource
}
