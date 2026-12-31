package normalnode

// Transactions under the rights of a node that serves (T6 slice 6f-2;
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md, "The transaction service").

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// runRights gives each launch of the role the rights of a node with ReplicationConfig.Takeover.
// store is asked for the floor.
func runRights(c *RoleConfig, store fence.PromiseStore) {
	var s *SessionCarrier
	switch at := c.Carrier.(type) {
	case *SessionCarrier:
		s = at
	case *watchedCarrier:
		s = at.SessionCarrier
	}
	rightsOf(c, s.repl.local, store)
}

func rightsOf(c *RoleConfig, self record.Launch, store fence.PromiseStore) {
	c.rights = func(a record.NormalAuthority, hash record.Hash) (out []*fence.Participant, err error) {
		self := self
		for _, l := range []record.Launch{a.Sequencer, a.OwnerPartner} { // a powerWorld starts nodes again
			if l.Node == self.Node {
				self = l
			}
		}
		for _, key := range participant.Rights(a, hash, self) {
			p, err := fence.NewParticipant(fence.ParticipantConfig{Domain: fence.Domain{Key: key}, Predecessor: a, Store: store, Flush: new(sequencer.Issued)})
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
		return out, nil
	}
}

func withRunRights(c *RoleConfig) { runRights(c, openFloor{}) }

// stopAll stops the rights of kinds at r and waits until their work has ended, which it must
// without any help.
func stopAll(t *testing.T, r *Replication, kinds ...fence.Kind) {
	t.Helper()
	for _, k := range kinds {
		rightOf(t, r, k).Stop()
	}
	for _, k := range kinds {
		drained(t, rightOf(t, r, k))
	}
}

func drained(t *testing.T, p *fence.Participant) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), gcWait)
	defer cancel()
	if err := p.Drain(ctx); err != nil {
		t.Fatalf("%s does not drain: %v", p.Domain().Key, err)
	}
}

var ofA = []fence.Kind{fence.SequencerGate, fence.OriginChoice}

// soon waits for an answer that nobody drives.
func soon[T fsapi.Reply[T]](t *testing.T, c *fsapi.Completion[T]) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), gcWait)
	defer cancel()
	out, err := c.Wait(ctx)
	if err != nil {
		t.Fatalf("nobody woke the one who waits: %v", err)
	}
	return out
}

// phases counts the messages about phase slots that role sent.
type phases struct {
	node record.UUID
	n    atomic.Int64
}

func (p *phases) saw(f transport.Frame) {
	if f.Source == p.node && f.Kind == transport.Data {
		p.n.Add(1)
	}
}

// stopLife is a first life of one rename in which stop is called at one step. Then nothing of the
// stopped node may move, the client hears nothing false, and the next authority goes on.
func (w *powerWorld) stopLife(reached func() bool, node int, kinds []fence.Kind, both bool) (out fsapi.TransactionOutcome, at bool) {
	w.t.Helper()
	r := w.nodes[roleA].r
	service := w.closure().runs.service
	q, err := fsapi.NewSessionRequest(w.session, roleOwner)
	if err != nil {
		w.t.Fatal(err)
	}
	session := answered(w.runWorld, service.RegisterSession(q))
	out = answered(w.runWorld, w.rename(1, "one", "two"))
	if !reached() {
		return out, false
	}
	stopAll(w.t, w.nodes[node].r, kinds...)
	w.net.settle()
	sent := &phases{node: w.nodes[node].launch.Node}
	w.net.lose.set(func(f transport.Frame) bool { sent.saw(f); return false })
	end := w.closure().serial.Next()
	switch {
	case out.State == fsapi.Committed, out.State == fsapi.Indeterminate:
	case node == roleB && out.State == fsapi.Rejected && out.Code == fsapi.AuthorityUnavailable: // it got no grant
	default:
		w.t.Fatalf("after a stop the client hears %+v, and the session %+v", out, session)
	}
	// Everything that could move it once more: the sweep, a repeat, a new request, a new session with B.
	later := []*fsapi.Completion[fsapi.TransactionOutcome]{w.rename(1, "one", "two"), w.rename(2, "two", "three")}
	w.net.open(roleA, roleB)
	for range 3 {
		if err := w.closure().checkHolder(time.Now, time.Hour); err != nil {
			w.t.Fatal(err)
		}
		w.net.settle()
	}
	for i, c := range later {
		got := soon(w.t, c)
		if got.State == fsapi.Committed && (i > 0 || out.State != fsapi.Committed) || node == roleA && got.State != fsapi.Indeterminate {
			w.t.Fatalf("request %d after the stop: %+v; before it %+v", i+1, got, out)
		}
	}
	if n := sent.n.Load(); n != 0 {
		w.t.Fatalf("%d messages about slots after Drain", n)
	}
	if next := w.closure().serial.Next(); node == roleA && next != end {
		w.t.Fatalf("A's stream went from %d to %d after Drain", end, next)
	}
	w.carriersWell()
	if node == roleA {
		_, _, reserved := service.Reserved()
		if status := r.RestartWait(); (status != nil) != reserved {
			w.t.Fatalf("a view that is reserved %v, and the status %v", reserved, status)
		}
	}
	w.net.lose.set(nil)
	w.lifeGoesOn(out, both)
	return out, true
}

// lifeGoesOn: the next authority, after new launches of A and with both of B, answers the request
// of the first life as it was answered, and does the rest of the script once.
func (w *powerWorld) lifeGoesOn(out fsapi.TransactionOutcome, both bool) {
	w.t.Helper()
	w.asked = []asked{{1, 0}}
	if out.State == fsapi.Committed {
		w.told[1] = out
	}
	w.cut(both)
	w.finish()
}

// newStopWorld is a power world whose nodes have rights, with its first authority installed.
func newStopWorld(t *testing.T, seed uint64) *powerWorld {
	t.Helper()
	w := newPowerWorldWith(t, seed, vfs.Lose, withRunRights)
	if !w.begin() {
		t.Fatal("no power")
	}
	return w
}

// both rights of A are stopped at a step of a whole transaction in turn: at a sync of its disk, or
// at a message between A and B. What runs then goes on to its end. After Drain A writes and sends
// nothing, whoever waits is told COMMITTED only of what is so, and Recover goes on from the disks,
// with B's copies or without.
func TestAStoppedServiceAtEveryPoint(t *testing.T) {
	for i, x := range []struct {
		name string
		both bool
		hook func(w *powerWorld, stop func(int))
	}{
		{"sync", false, func(w *powerWorld, stop func(int)) { hookSyncs(w, stop) }},
		{"sync, B too", true, func(w *powerWorld, stop func(int)) { hookSyncs(w, stop) }},
		{"message", false, hookMessages},
	} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			states := map[fsapi.OutcomeState]int{}
			reserved := 0
			cuts(t, 2*i, func(at int) bool {
				w := newStopWorld(t, 9700+uint64(i))
				a, seen := w.nodes[roleA].r, atomic.Bool{}
				rights := []*fence.Participant{rightOf(t, a, fence.SequencerGate), rightOf(t, a, fence.OriginChoice)}
				x.hook(w, func(n int) {
					if n == at && !seen.Swap(true) {
						for _, r := range rights {
							r.Stop()
						}
					}
				})
				service := w.closure().runs.service
				out, ok := w.stopLife(seen.Load, roleA, ofA, x.both)
				if ok {
					states[out.State]++
					if _, _, why := service.Left(); why != nil && errors.Is(why, ErrGateStopped) {
						if id, _, _ := service.Left(); id != (record.TxnID{}) {
							reserved++
						}
					}
				}
				return ok
			})
			t.Logf("%v, %d with a reserved view", states, reserved)
			if states[fsapi.Indeterminate] == 0 || reserved == 0 {
				t.Fatal("no stop came inside of the transaction")
			}
		})
	}
}

// hookSyncs calls stop with the number of each sync of A since now, before it.
func hookSyncs(w *powerWorld, stop func(int)) {
	p := w.power[roleA]
	p.mu.Lock()
	defer p.mu.Unlock()
	first := p.syncs
	p.each = func(n int) { stop(n - first) }
}

// hookMessages calls stop with the number of each message between A and B since now.
func hookMessages(w *powerWorld, stop func(int)) {
	var mu sync.Mutex
	n, a, b := 0, w.nodes[roleA].launch.Node, w.nodes[roleB].launch.Node
	w.net.lose.set(func(f transport.Frame) bool {
		if f.Source == a && f.Destination == b || f.Source == b && f.Destination == a {
			mu.Lock()
			defer mu.Unlock()
			n++
			stop(n)
		}
		return false
	})
}

// The right of B is stopped at a message between A and B in turn. B keeps what it has and says that
// it accepts nothing more; A tells its client at once, and the sessions stay. D4 at B says that the
// RAM is lost if B kept anything. The next authority goes on, from what B sealed too.
func TestAStoppedMemoryAtEveryMessage(t *testing.T) {
	states, lost := map[fsapi.OutcomeState]int{}, 0
	cuts(t, 1, func(at int) bool {
		w := newStopWorld(t, 9710)
		b, seen := w.nodes[roleB].r, atomic.Bool{}
		right := rightOf(t, b, fence.PartnerMemory)
		hookMessages(w, func(n int) {
			if n == at && !seen.Swap(true) {
				right.Stop()
			}
		})
		var ram participant.RAM
		out, ok := w.stopLife(func() bool {
			if !seen.Load() {
				return false
			}
			drained(t, right)
			ledger := partnerLedger{streamLedger{b.roles.cfg.Journals.(*SharedJournals), w.authority, b.local.Node, b.roles.cfg.Journal}, &b.roles.partners}
			var refs []record.NormalRef
			var err error
			refs, ram, err = ledger.Preserve(t.Context())
			if held := b.roles.partners.Holds(b.hash); err != nil || len(refs) != 0 || held != (ram == participant.RAMLost) || !held && ram != participant.RAMEmpty {
				t.Fatalf("D4 at a B that kept something %v: %v, %d frames, %v", held, ram, len(refs), err)
			}
			return true
		}, roleB, []fence.Kind{fence.PartnerMemory}, false)
		if ok {
			states[out.State]++
			if ram == participant.RAMLost {
				lost++
			}
		}
		return ok
	})
	t.Logf("%v, %d times lost", states, lost)
	if states[fsapi.Indeterminate] == 0 || lost == 0 {
		t.Fatal("no stop came inside of the transaction")
	}
}

// runsBlocked asks A's machine under the stream lock, as the carrier's goroutine changes it.
func (c *closure) runsBlocked() (why error) {
	_ = c.serial.quiet(func() error { why = c.machine.RunsBlocked(); return nil })
	return why
}

// Between two runs a stopped B takes no more of them, and the writes of others go on.
func TestAStoppedMemoryLeavesTheWritesOfOthers(t *testing.T) {
	r := newRunWorldWith(t, 9720, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	stopAll(t, r.nodes[roleB].r, fence.PartnerMemory)
	for deadline := time.Now().Add(gcWait); r.closure().runsBlocked() == nil; r.net.settle() { // B says it by itself
		if time.Now().After(deadline) {
			t.Fatal("A does not hear that B is stopped")
		}
	}
	for n := uint64(1); n < 3; n++ {
		if out := answered(r, r.rename(n, "one", "two")); out.State != fsapi.Rejected || out.Code != fsapi.AuthorityUnavailable {
			t.Fatalf("%+v", out)
		}
	}
	r.net.open(roleA, roleB) // B says it again on a new session
	r.net.settle()
	r.carriersWell()
	if !r.nodes[roleB].r.roles.partners.kept[r.nodes[roleB].r.hash].Known().Lost {
		t.Fatal("B did not take its word back")
	}
	frames, err := r.nodes[roleB].r.roles.partners.Seal(r.nodes[roleB].r.hash)
	if err != nil || len(frames) == 0 {
		t.Fatalf("what B kept of the session: %d frames, %v", len(frames), err)
	}
	before := r.closure().serial.Next()
	r.create("three")
	if got := r.names(); !strings.Contains(got, "three") || r.closure().serial.Next() == before {
		t.Fatalf("the write of C: %s", got)
	}
}

// Drain waits for a B that is sending an acceptance: what a D3 has answered for is out or never goes.
func TestDrainWaitsForAnAcceptanceOfB(t *testing.T) {
	r := newRunWorldWith(t, 9727, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	right, b := rightOf(t, r.nodes[roleB].r, fence.PartnerMemory), r.nodes[roleB].launch.Node
	var once sync.Once
	var early atomic.Bool
	r.net.lose.set(func(f transport.Frame) bool {
		if f.Source == b && f.Kind == transport.Data {
			once.Do(func() {
				right.Stop()
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				defer cancel()
				early.Store(right.Drain(ctx) == nil)
			})
		}
		return false
	})
	if out := answered(r, r.rename(1, "one", "two")); out.State != fsapi.Indeterminate {
		t.Fatalf("%+v", out)
	}
	drained(t, right)
	if early.Load() {
		t.Fatal("B was drained while its acceptance was on its way")
	}
}

// A stop at B outlives a second install of the authority: the role that is kept stays stopped, and
// the new End says so.
func TestAStoppedMemoryStaysStoppedOverAnInstall(t *testing.T) {
	r := newRunWorldWith(t, 9725, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	b := r.nodes[roleB].r
	stopAll(t, b, fence.PartnerMemory)
	if err := b.Install(r.authority); err != nil {
		t.Fatal(err)
	}
	r.net.open(roleA, roleB)
	r.net.settle()
	if !b.roles.partners.kept[b.hash].Known().Lost {
		t.Fatal("the install gave B its word again")
	}
	if out := answered(r, r.rename(1, "one", "two")); out.State == fsapi.Committed || r.names() != "one" {
		t.Fatalf("%+v, %s", out, r.names())
	}
}

// A decided transaction waits in its barrier for a cache domain that does not answer, or for a
// reader. The stop does not wait for them, wakes the client, and says WAITING(restart) before any
// install; the install that comes says the same.
func TestAStopInTheBarrier(t *testing.T) {
	d := &testDomain{blocks: make(chan struct{})}
	r := newRightsDomainWorld(t, 9730, d)
	a := r.nodes[roleA].r
	c := r.rename(1, "one", "two")
	for deadline := time.Now().Add(gcWait); ; {
		if err := r.closure().checkHolder(time.Now, time.Hour); err != nil {
			t.Fatal(err)
		}
		r.net.settle()
		select {
		case <-d.blocks:
		default:
			if time.Now().After(deadline) {
				t.Fatal("the transaction never came to its barrier")
			}
			continue
		}
		break
	}
	if status := a.RestartWait(); status != nil {
		t.Fatal("before the stop:", status)
	}
	end := r.closure().serial.Next()
	stopAll(t, a, ofA...)
	if out := soon(t, c); out.State != fsapi.Indeterminate {
		t.Fatalf("%+v", out)
	}
	status := a.RestartWait()
	if status == nil || !strings.Contains(status.Error(), "WAITING(restart)") || !strings.Contains(status.Error(), "its COMMIT is decided,") {
		t.Fatalf("the status says %v", status)
	}
	if next := r.closure().serial.Next(); next != end {
		t.Fatalf("A wrote %d frames", next-end)
	}
	next := r.authority
	next.RegistryRevision++
	err := a.Install(next)
	r.saysRestart(err, "its COMMIT is decided,")
	if !errors.Is(err, errHeld) {
		t.Fatal(err)
	}
}

func newRightsDomainWorld(t *testing.T, seed uint64, d *testDomain) *runWorld {
	t.Helper()
	return newDomainWorldWith(t, seed, d, withRunRights)
}

// The question whether a domain is clean is asked in a step, so Drain waits for it. The stop ends
// the wait long before the gate's own limit, and the transaction gets no slot.
func TestAStopWhileADomainIsSilentInClean(t *testing.T) {
	d := newSilentDomain()
	r := newSilentWorldWith(t, 9740, d, time.Hour, withRunRights)
	d.silent.Store(true)
	var c *fsapi.Completion[fsapi.TransactionOutcome]
	begun := make(chan struct{})
	go func() { defer close(begun); c = r.rename(1, "one", "two") }()
	select {
	case <-d.in:
	case <-begun:
		drivesUntilAsked(t, r, d)
	}
	end := r.closure().serial.Next()
	stopAll(t, r.nodes[roleA].r, ofA...)
	<-begun
	if out := soon(t, c); out.State == fsapi.Committed || out.State == fsapi.Aborted {
		t.Fatalf("%+v", out)
	}
	if next := r.closure().serial.Next(); next != end {
		t.Fatalf("a transaction whose domain is not clean wrote %d frames", next-end)
	}
	if status := r.nodes[roleA].r.RestartWait(); status != nil {
		t.Fatal("no transaction has the view:", status)
	}
}

// Each of the two rights alone ends the service, and so does a floor that nobody told it of, at the
// next look of the sweep. A session that is opened afterwards is not.
func TestEachRightEndsTheService(t *testing.T) {
	for name, stop := range map[string]func(*testing.T, *runWorld, *atomic.Bool){
		"the gate":   func(t *testing.T, r *runWorld, _ *atomic.Bool) { stopAll(t, r.nodes[roleA].r, fence.SequencerGate) },
		"the choice": func(t *testing.T, r *runWorld, _ *atomic.Bool) { stopAll(t, r.nodes[roleA].r, fence.OriginChoice) },
		"the floor": func(t *testing.T, r *runWorld, closed *atomic.Bool) {
			closed.Store(true)
			if err := r.closure().checkHolder(time.Now, time.Hour); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			var closed atomic.Bool
			r := newRunWorldWith(t, 9750, func(_ int, c *RoleConfig) { runRights(c, closedFloor{closed: &closed}) })
			r.ready()
			service, end := r.closure().runs.service, r.closure().serial.Next()
			stop(t, r, &closed)
			for deadline := time.Now().Add(gcWait); service.Err() == nil; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the service goes on")
				}
			}
			if err := service.Err(); !errors.Is(err, ErrGateStopped) || name == "the floor" && !errors.Is(err, promise.ErrIncomplete) {
				t.Fatal(err)
			}
			other := r.session
			other.Nonce[0] ^= 1
			q, err := fsapi.NewSessionRequest(other, roleOwner)
			if err != nil {
				t.Fatal(err)
			}
			if s := soon(t, service.RegisterSession(q)); s.State != fsapi.SessionIndeterminate {
				t.Fatalf("%+v", s)
			}
			if out := soon(t, r.rename(1, "one", "two")); out.State != fsapi.Indeterminate {
				t.Fatalf("%+v", out)
			}
			if r.closure().serial.Next() != end {
				t.Fatal("A wrote after the stop")
			}
		})
	}
}

// The lock of the service names no holder without the rights, so a caller that asks nobody writes
// nothing either: the journal refuses its frame.
func TestTheLockWithoutTheRightsNamesNoHolder(t *testing.T) {
	r := newRunWorldWith(t, 9760, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.ready()
	cl := r.closure()
	lock := &streamLock{s: cl.serial, rights: cl.runs.rights}
	lock.Lock()
	if _, ok := lock.context().Value(holderKey{}).(*holderToken); !ok || lock.stopped() != nil {
		t.Fatal("no holder with both rights")
	}
	lock.Unlock()
	for _, right := range cl.runs.rights {
		drained(t, right) // Unlock gave them back
	}
	cl.runs.rights[1].Stop()
	lock.Lock()
	err := cl.serial.Ledger().Install(lock.context(), record.NormalRef{}, nil)
	why := lock.stopped()
	lock.Unlock()
	if err == nil || !strings.Contains(err.Error(), "outside its Sequence call") || !errors.Is(why, ErrGateStopped) {
		t.Fatalf("%v, %v", err, why)
	}
	drained(t, cl.runs.rights[0]) // the one that it had is not kept
}

// The rights change nothing while they stand: the same messages and the same frames in A's stream.
func TestTheRightsChangeNoTransaction(t *testing.T) {
	life := func(edit func(*RoleConfig)) (said, wrote []string) {
		r := newRunWorldWith(t, 9770, func(_ int, c *RoleConfig) { edit(c) })
		var mu sync.Mutex
		r.net.lose.set(func(f transport.Frame) bool {
			if f.Kind == transport.Data {
				mu.Lock()
				defer mu.Unlock()
				said = append(said, fmt.Sprintf("%v %s", f.Source == r.nodes[roleA].launch.Node, bodyName(f.Body)))
			}
			return false
		})
		r.ready()
		for i, x := range script {
			if out := answered(r, r.rename(uint64(i+1), x[0], x[1])); out.State != fsapi.Committed {
				t.Fatalf("%+v", out)
			}
		}
		payloads, order := r.journal()
		for _, ref := range order {
			wrote = append(wrote, fmt.Sprintf("%d %T", ref.Sequence, payloads[ref]))
		}
		mu.Lock()
		defer mu.Unlock()
		slices.Sort(said) // two nodes write at once
		return said, wrote
	}
	said, wrote := life(func(*RoleConfig) {})
	saidWith, wroteWith := life(withRunRights)
	if !slices.Equal(wrote, wroteWith) || !slices.Equal(said, saidWith) || len(wrote) < 50 {
		t.Fatalf("%d frames and %d messages without rights, %d and %d with them", len(wrote), len(said), len(wroteWith), len(saidWith))
	}
}

// Who calls the service, or has to do with B's roles. The service asks for the rights with its lock,
// at each call, so whoever calls it needs no more; B's roles are stepped by the End alone, which has
// the right, and by who ends them.
func TestWhoRunsTheService(t *testing.T) {
	compareUses(t, uses(t, func(x, name string) bool {
		switch x {
		case "service", "partners", "Partner", "Phases()":
			return true
		}
		switch name {
		case "partnerOf", "ownStep", "answerOwn":
			return true
		case "asserted", "Seal":
			return x == "p" // a KeptPartner; the closure and others have methods of these names
		}
		return name == "service" || name == "Partner" || name == "partners" || name == "Writes" || name == "Phases"
	}), map[string][]string{
		"under the rights, by the lock": {
			"run_roles.go closure.deliverPhase: service.Deliver",
			"run_roles.go closure.drive: service.Advance",
			"run_roles.go roleState.machineWithRuns: service.Recheck",
			"serving_runs.go closureRuns.watchRights: service.Recheck",
		},
		"gives it to a caller in this process, whose calls ask for the rights with the lock": {
			"run_key.go Node.transactions: runs.service",
		},
		"asks as such a caller, for the command (r15)": {
			"run_command.go transactAsk.once: service.Cancel",
			"run_command.go transactAsk.once: service.Execute",
			"run_command.go transactAsk.once: service.GetStatus",
			"run_command.go transactAsk.once: service.RegisterSession",
			"run_command.go transactAsk.once: service.RetireSession",
		},
		"ends it, or tells": {
			"run_retire.go CatchUp.takeBelow: service.Before",    // reads its memory
			"run_retire.go closure.forgetPhases: service.Forget", // its memory below an agreed start, under its own lock
			"run_roles.go closureRuns.Frame: r.service",
			"run_roles.go closureRuns.Frame: service.Frames",
			"run_roles.go closureRuns.ResultAcceptance: r.service",
			"run_roles.go closureRuns.ResultAcceptance: service.Frames",
			"run_roles.go closureRuns.close: r.service",
			"run_roles.go closureRuns.close: service.End",
			"run_roles.go closureRuns.reserved: r.service",
			"run_roles.go closureRuns.reserved: service.Reserved",
			"run_roles.go roleState.machineWithRuns: r.service",
			"serving_runs.go roleState.stoppedWait: service.Left",
		},
		"A checks ordinary B frames held in its own ledger under Sequence, without calling B's service": {
			"published_install.go RestartSeal.publishedTip: h.Partner",
			"published_seal.go closure.publishedEvidence: h.Partner",
			"published_seal.go onlyPublished: h.Partner",
			"published_seal.go closure.retainedReport: h.Partner",
			"serial_seal.go closure.retainedHistory: h.Partner",
		},
		"Restart compares the partner launch in coordination records without opening a service": {
			"restart_hint.go activationHint: Partner.Node",
			"restart_hint.go activationHint: x.Partner",
			"restart_hint.go sameVector: x.Partner",
			"restart_hint.go sameVector: y.Partner",
		},
		"The choice of a successor compares the partner's launch with etcd, or with the kept activation, and opens no service": {
			"successor_activated.go sameActivation: x.Partner",
			"successor_activated.go sameActivation: y.Partner",
			"successor_choice.go SuccessorFiles.Choose: x.Partner",
		},
		"The authority of a rollback compares the partner's launch with etcd, and opens no service": {
			"restored.go namedInEtcd: x.Partner",
		},
		"V1 compares the partner's launch with etcd and with its own launch, and opens no service": {
			"successor_replica.go SuccessorFiles.keepsFollowed: now.Partner",
			"successor_serve.go successorServer.activated: a.Partner",
			"successor_serve.go successorServer.activated: x.Partner",
			"successor_serve.go successorServer.mine: Partner.Node",
			"successor_serve.go successorServer.mine: x.Partner",
		},
		"The manifest of a takeover names the partner's launch, and an ask of I2 or I3 says whether to write; both open no service": {
			"takeover_install.go nodeReport.against: m.Partner",
			"takeover_install.go nodeReport.installedOn: q.Writes",
			"successor_prepare.go nodeReport.prepares: q.Writes",
		},
		"A plan of a takeover asks how much B's roles keep, under their lock, and steps none": {
			"takeover_plan_runs.go Node.planRuns: partners.keeps",
			"takeover_plan_runs.go Node.planRuns: partners.of",
		},
		"B's roles, which the End steps under PartnerMemory": {
			"run_partners.go KeptPartners.For: p.Partner",
			"run_partners.go a declaration: origintxn.Partner",
			"run_roles.go roleState.joinOrder: p.Partner",
			"run_roles.go roleState.joinOrder: partners.For",
		},
		"B's ordinary role, in a step of ownStep, which has PartnerMemory until the answer is sent": {
			"run_partner_writes.go KeptPartner.asserted: p.Writes",
			"run_partner_writes.go Replication.ownStep: r.answerOwn",
			"run_partner_writes.go Replication.partnerData: p.Writes",
			"run_partner_writes.go Replication.partnerData: p.asserted",
			"run_partner_writes.go Replication.partnerData: r.ownStep",
			"run_partner_writes.go Replication.partnerData: r.partnerOf",
			"run_partner_writes.go Replication.partnerDurable: p.asserted",
			"run_partner_writes.go Replication.partnerDurable: r.ownStep",
			"run_partner_writes.go Replication.partnerDurable: r.partnerOf",
			"run_partner_writes.go Replication.partnerOf: partners.of",
		},
		"B's ordinary role lets a slot go: forget has PartnerMemory and B's lock; release reads the role and B's disk, and changes nothing": {
			"run_partner_release.go KeptPartner.forget: p.Writes",
			"run_partner_release.go KeptPartner.release: p.Writes",
			"run_partner_release.go Replication.releaseOwn: partners.of",
		},
		"B's roles forget the slots below an agreed start, with PartnerMemory and B's lock, and not once sealed": {
			"run_partner_release.go Replication.partnerForget: Phases().Forget",
			"run_partner_release.go Replication.partnerForget: p.Phases",
			"run_partner_release.go Replication.partnerForget: partners.of",
		},
		"B's pin of its copy of A's stream: it reads the receipts under B's lock and without B's right, for a stopped or sealed B must keep what it released; it only makes a trim keep more": {
			"run_partner_pin.go Replication.partnerPinsWithin: partners.of",
		},
		"B reads its own receipts under B's lock and without B's right, for a view of its own that serves nobody; it changes nothing": {
			"replica_history.go KeptPartner.given: p.Writes",
			"replica_history.go Replication.receiptsGiven: partners.of",
		},
		"B's roles, ended or asked what they hold": {
			"takeover_report.go Node.newReport: partners.of", // S1 at a B that never had roles
			"takeover_report.go Node.newReport: partners.never",
			"run_partner_journal.go nodeReport.keepsOf: partners.forReport", // S1, once every right of this launch has stopped
			"run_partners.go KeptPartners.sealWithin: p.Seal",               // S1: both roles
			"takeover_ledger.go Node.ledgerFor: roles.partners",
			"takeover_report.go Node.newReport: roles.partners",
		},
	})
}
