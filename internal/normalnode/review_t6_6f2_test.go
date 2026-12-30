package normalnode

import (
	"context"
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
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Review of T6 slice 6f-2 (9a0f42c8, then 2145cc81). "Shows" in a name: it passes while its finding is open.

// fates is what a successor that recovers now makes of each transaction, from the disks as they are
// and what B sealed: one line for each, and the hash of the whole history.
func (w *powerWorld) fates(sealed [][]byte) (names string, history record.Hash) {
	w.t.Helper()
	start, err := w.successor(sealed, true)
	if err != nil {
		w.t.Fatalf("the successor recovers nothing beside an old A that lives: %v", err)
	}
	for _, x := range start.history.Images()[0].Image.Entries {
		names += " " + x.Name
	}
	return names, start.history.Baseline()
}

// successor recovers for an authority whose A is the old B, while the old A lives. ofA hands in, under
// the name of the old A, that it holds nothing of B and C as their memory.
func (w *powerWorld) successor(sealed [][]byte, ofA bool) (*runStart, error) {
	w.t.Helper()
	last := w.lineage[len(w.lineage)-1]
	hash, err := record.NormalAuthorityHash(last)
	if err != nil {
		w.t.Fatal(err)
	}
	next := last
	next.RegistryRevision++
	next.ManifestVersion++
	next.Volumes = slices.Clone(last.Volumes)
	next.Volumes[0].Epoch++
	next.Sequencer = w.nodes[roleB].launch // another node is A; the old one lives
	next.OwnerPartner = w.nodes[roleC].launch
	e, err := w.evidence(w.t.Context(), next)
	if err != nil {
		w.t.Fatal(err)
	}
	e.Copies = append(e.Copies, origintxn.Equivalent{Authority: hash, Holder: w.nodes[roleB].launch, Missing: w.nodes[roleA].launch.Node, Frames: sealed})
	for _, role := range []int{roleB, roleC} {
		if ofA {
			e.Copies = append(e.Copies, origintxn.Equivalent{Authority: hash, Holder: w.nodes[roleA].launch, Missing: w.nodes[role].launch.Node})
		}
	}
	c := w.nodes[roleC].r.roles
	return c.recoverRuns(w.t.Context(), c.cfg.Journals.(*SharedJournals).limits, next, e)
}

// All three rights of the old authority are stopped at each step of a transaction, as D3 does it. The
// old A stays alive. From Drain on, what a successor recovers is fixed: whatever comes to the old A and
// the old B later, it recovers the same history. A client that heard COMMITTED finds its file there.
// The issued frontier is the highest serial of all grants in A's journal, phase grants too.
func TestReviewT66f2ASuccessorBesideAnOldAThatLives(t *testing.T) {
	for i, hook := range map[string]func(*powerWorld, func(int)){"sync": hookSyncs, "message": hookMessages} {
		t.Run(i, func(t *testing.T) {
			t.Parallel()
			states := map[fsapi.OutcomeState]int{}
			cuts(t, 3, func(at int) bool {
				w := newStopWorld(t, 9800)
				a, b := w.nodes[roleA].r, w.nodes[roleB].r
				rights := []*fence.Participant{rightOf(t, a, fence.OriginChoice), rightOf(t, b, fence.PartnerMemory), rightOf(t, a, fence.SequencerGate)}
				var seen atomic.Bool
				hook(w, func(n int) {
					if n == at && !seen.Swap(true) {
						for _, r := range rights {
							r.Stop()
						}
					}
				})
				w.register()
				out := answered(w.runWorld, w.rename(1, "one", "two"))
				if !seen.Load() {
					return false
				}
				for _, r := range rights {
					drained(t, r)
				}
				w.net.lose.set(nil)
				w.power[roleA].mu.Lock()
				w.power[roleA].each = nil
				w.power[roleA].mu.Unlock()
				frontier, err := rights[2].Flusher().Flush(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				highest := uint64(0)
				payloads, _ := w.journal()
				for _, p := range payloads {
					if g, ok := p.(record.NormalGrant); ok {
						highest = max(highest, g.Slot.Serial)
					} else if h, ok := record.PhaseGrant(p); ok {
						highest = max(highest, h.Slot.Serial)
					}
				}
				if frontier != highest {
					t.Fatalf("stop at %d: the frontier is %d and the highest grant %d", at, frontier, highest)
				}
				sealed, err := b.roles.partners.Seal(b.hash)
				if err != nil {
					t.Fatal(err)
				}
				fate, history := w.fates(sealed)
				if out.State == fsapi.Committed && !strings.Contains(fate, "two") {
					t.Fatalf("stop at %d: the client heard COMMITTED, and the successor has%s", at, fate)
				}
				if out.State != fsapi.Committed && out.State != fsapi.Indeterminate && (out.State != fsapi.Rejected || out.Code != fsapi.AuthorityUnavailable || strings.Contains(fate, "two")) {
					t.Fatalf("stop at %d: %+v, and the successor has%s", at, out, fate)
				}
				states[out.State]++
				service := w.closure().runs.service
				w.net.open(roleA, roleB)
				for n := range uint64(3) {
					if got := soon(t, w.rename(n+1, "one", "three")); got.State != fsapi.Indeterminate {
						t.Fatalf("%+v", got)
					}
					service.Resume()
					service.Advance()
					service.Recheck()
					_ = w.closure().checkHolder(time.Now, time.Hour)
					w.net.settle()
				}
				if _, again := w.fates(sealed); again != history {
					t.Fatalf("stop at %d: what the successor recovers changed after Drain", at)
				}
				return true
			})
			t.Logf("%v", states)
			if states[fsapi.Indeterminate] == 0 {
				t.Fatal("no stop came inside of the transaction")
			}
		})
	}
}

// The rights are stopped, twice, while clients ask, and beside that the same authority is installed
// again, another one is, and the node closes. Nothing hangs, every call is answered, and nobody hears
// ABORTED or a committed rename that A's view does not have.
func TestReviewT66f2AStopAmongInstallsAndAClose(t *testing.T) {
	for seed := range uint64(24) {
		d := newSilentDomain()
		r := newSilentWorldWith(t, 9820+seed, d, time.Hour, withRunRights)
		d.silent.Store(seed%3 == 0) // a domain that does not answer in Clean holds the stream lock
		a, b, cl := r.nodes[roleA].r, r.nodes[roleB].r, r.closure()
		rights := []*fence.Participant{rightOf(t, a, fence.SequencerGate), rightOf(t, a, fence.OriginChoice), rightOf(t, b, fence.PartnerMemory)}
		next := r.authority
		next.RegistryRevision++
		service := cl.runs.service
		calls := []*fsapi.Completion[fsapi.TransactionOutcome]{}
		var mu sync.Mutex
		ask := func(n uint64) {
			q := r.renameOn(service, n, "one", "two")
			mu.Lock()
			calls = append(calls, q)
			mu.Unlock()
		}
		steps := []func(){
			func() { ask(1) }, func() { ask(1) }, func() { ask(2) },
			func() { service.Recheck(); service.Advance() },
			func() { cl.drive(context.Background()) },
			func() { _ = cl.checkHolder(time.Now, time.Hour) },
			func() { _ = a.RestartWait() }, func() { _, _, _ = service.Reserved() },
			func() { _ = a.Install(r.authority) }, func() { _ = b.Install(r.authority) },
			func() { _ = a.Install(next) }, func() { _ = b.Install(next) },
		}
		if seed%2 == 0 {
			steps = append(steps, func() { _ = a.Close() }, func() { _ = b.Close() })
		}
		for _, p := range rights {
			steps = append(steps, p.Stop, p.Stop, func() { _ = p.Drain(context.Background()) })
		}
		var all sync.WaitGroup
		for i, step := range steps {
			all.Add(1)
			go func() {
				defer all.Done()
				time.Sleep(time.Duration((uint64(i)*7+seed*13)%29) * 100 * time.Microsecond)
				step()
			}()
		}
		over := make(chan struct{})
		go func() { all.Wait(); close(over) }()
		select {
		case <-over:
		case <-time.After(gcWait):
			t.Fatalf("seed %d: a deadlock", seed)
		}
		for _, p := range rights {
			drained(t, p)
		}
		for _, c := range calls {
			if out := soon(t, c); out.State == fsapi.Aborted {
				t.Fatalf("seed %d: %+v", seed, out)
			}
		}
		if got := soon(t, r.renameOn(service, 3, "one", "two")); got.State != fsapi.Indeterminate {
			t.Fatalf("seed %d: after all of it %+v", seed, got)
		}
	}
}

func (r *runWorld) renameOn(s *fsservice.TransactionService, number uint64, from, to string) *fsapi.Completion[fsapi.TransactionOutcome] {
	at := func(name string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: r.authority.Volumes[0].Volume, View: r.view, Components: []string{name}}
	}
	o, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: r.session, Number: number}, Operation: fsapi.Rename, Source: at(from), Destination: at(to), Replacement: fsapi.NoReplace})
	if err != nil {
		panic(err)
	}
	q, err := fsapi.NewExecuteRequest(o, roleOwner)
	if err != nil {
		panic(err)
	}
	return s.Execute(q)
}

// lateDomain keeps its barrier for as long as the test wants, whatever its context says, and then
// says that all is well.
type lateDomain struct {
	testDomain
	in, let chan struct{}
}

func (d *lateDomain) Hold(context.Context, fsservice.TransactionChange) (record.Hash, error) {
	close(d.in)
	<-d.let
	return evidenceOfHold, nil
}

// The service wakes after the stop: a domain answers the barrier of a decided COMMIT only after Drain,
// and says that all is well. A writes and sends nothing on that word, and shows nothing.
func TestReviewT66f2ABarrierThatEndsAfterTheDrain(t *testing.T) {
	d := &lateDomain{in: make(chan struct{}), let: make(chan struct{})}
	const seed = 9850
	r := newRunWorldWith(t, seed, func(_ int, c *RoleConfig) {
		c.Committed = withFile{c.Committed}
		c.runs.domains = []runDomain{{RunDomain: RunDomain{Domain: logicalview.Domain{ID: sim.UUID(seed, "domain"), Session: sim.UUID(seed, "domain/session")}, Clean: d.clean}, Barrier: d, Held: d.heldFor}}
		withRunRights(c)
	})
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	if out := r.register(); out.State != fsapi.SessionReady {
		t.Fatalf("%+v", out)
	}
	c := r.rename(1, "one", "two")
	for deadline, in := time.Now().Add(gcWait), false; !in; {
		if err := r.closure().checkHolder(time.Now, time.Hour); err != nil {
			t.Fatal(err)
		}
		r.net.settle()
		select {
		case <-d.in:
			in = true
		default:
			if time.Now().After(deadline) {
				t.Fatal("no barrier")
			}
		}
	}
	stopAll(t, r.nodes[roleA].r, ofA...)
	end, sent := r.closure().serial.Next(), &phases{node: r.nodes[roleA].launch.Node}
	r.net.lose.set(func(f transport.Frame) bool { sent.saw(f); return false })
	r.closure().runs.service.Recheck() // it has heard of the stop
	close(d.let)
	r.closure().runs.service.Close() // waits for the barrier's goroutine
	r.net.settle()
	if next := r.closure().serial.Next(); next != end || sent.n.Load() != 0 {
		t.Fatalf("after Drain A wrote %d frames and sent %d", next-end, sent.n.Load())
	}
	if out := soon(t, c); out.State != fsapi.Indeterminate {
		t.Fatalf("%+v", out)
	}
	if d.proved != 0 {
		t.Fatal("the view took the late word")
	}
	if status := r.nodes[roleA].r.RestartWait(); status == nil || !strings.Contains(status.Error(), "its COMMIT is decided,") {
		t.Fatalf("%v", status)
	}
}

// B is stopped at each message of a transaction, then installs the authority again, twice, and gets
// new sessions between. It stays stopped, D4 says each time what it said before the installs, A knows that B
// is lost, B sends no acceptance, and Seal gives the same frames as without any install.
func TestReviewT66f2AStoppedBOverInstallsUntilSeal(t *testing.T) {
	lost, empty, copies := 0, 0, 0
	cuts(t, 4, func(at int) bool {
		var want int
		for _, again := range []bool{false, true} {
			w := newStopWorld(t, 9860)
			b, seen := w.nodes[roleB].r, atomic.Bool{}
			right := rightOf(t, b, fence.PartnerMemory)
			hookMessages(w, func(n int) {
				if n == at && !seen.Swap(true) {
					right.Stop()
				}
			})
			w.register()
			out := answered(w.runWorld, w.rename(1, "one", "two"))
			if !seen.Load() {
				return false
			}
			if out.State == fsapi.Aborted {
				t.Fatalf("%+v", out)
			}
			drained(t, right)
			ledger := partnerLedger{streamLedger{b.roles.cfg.Journals.(*SharedJournals), w.authority, b.local.Node, b.roles.cfg.Journal}, &b.roles.partners}
			_, before, err := ledger.Preserve(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			sent := &phases{node: w.nodes[roleB].launch.Node}
			w.net.lose.set(func(f transport.Frame) bool { sent.saw(f); return false })
			for range 2 {
				if !again {
					break
				}
				if err := b.Install(w.authority); err != nil {
					t.Fatal(err)
				}
				if rightOf(t, b, fence.PartnerMemory) != right {
					t.Fatal("the install made a new right")
				}
				w.net.open(roleA, roleB)
				w.net.settle()
				if _, ram, err := ledger.Preserve(t.Context()); err != nil || ram != before {
					t.Fatalf("stop at %d: D4 says %d, and %d after an install; %v", at, before, ram, err)
				}
			}
			for deadline := time.Now().Add(gcWait); w.closure().runsBlocked() == nil; w.net.settle() {
				if time.Now().After(deadline) {
					t.Fatalf("stop at %d: A does not hear of it", at)
				}
			}
			if sent.n.Load() != 0 {
				t.Fatalf("stop at %d: B sent %d acceptances after Drain", at, sent.n.Load())
			}
			frames, err := b.roles.partners.Seal(b.hash)
			if err != nil {
				t.Fatal(err)
			}
			if len(frames) > 0 && before != participant.RAMLost {
				t.Fatalf("stop at %d: D4 says %d and Seal gives %d frames", at, before, len(frames))
			}
			if !again {
				want = len(frames)
				copies += want
				if before == participant.RAMLost {
					lost++
				} else {
					empty++
				}
			} else if len(frames) != want {
				t.Fatalf("stop at %d: %d frames after two installs, %d without", at, len(frames), want)
			}
		}
		return true
	})
	t.Logf("%d times lost, %d times nothing pending, %d frames sealed", lost, empty, copies)
}

// A B that learned certificates and admitted no slot has nothing: D4 says so, before and after a stop.
func TestReviewT66f2ABThatOnlyLearned(t *testing.T) {
	r := newRunWorldWith(t, 9870, func(_ int, c *RoleConfig) { withRunRights(c) })
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	r.create("one")
	r.create("three")
	r.closure().drive(t.Context())
	r.net.settle()
	b := r.nodes[roleB].r
	p := b.roles.partners.kept[b.hash]
	stopAll(t, b, fence.PartnerMemory)
	ledger := partnerLedger{streamLedger{b.roles.cfg.Journals.(*SharedJournals), r.authority, b.local.Node, b.roles.cfg.Journal}, &b.roles.partners}
	if _, ram, err := ledger.Preserve(t.Context()); err != nil || ram != participant.RAMEmpty || p.Holds() {
		t.Fatalf("D4 says %d, %v", ram, err)
	}
	if frames, err := b.roles.partners.Seal(b.hash); err != nil || len(frames) != 0 {
		t.Fatalf("%d frames, %v", len(frames), err)
	}
}

// Finding 57: part 14 says that whoever waits at the stop is never told "refused". One whose transaction
// waits for the word of a domain is: the stop closes the gate, and the run is refused inside its step.
// Nothing was granted, so the answer is true.
func TestReviewT66f2ShowsARefusalOfTheStop(t *testing.T) {
	d := newSilentDomain()
	r := newSilentWorldWith(t, 9880, d, time.Hour, withRunRights)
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
	if out := soon(t, c); out.State != fsapi.Rejected || out.Code != fsapi.AuthorityUnavailable {
		t.Fatalf("%+v; turn this test round", out)
	}
	if r.closure().serial.Next() != end {
		t.Fatal("the refused transaction has a frame")
	}
}

// Finding 58: a service that failed before the stop, with a transaction in its view, is as dead as one
// that the stop ended. Cured with C60 (slice 6h) and turned round: the status says so from the stop on,
// and not before.
func TestReviewT66f2TheStatusOfAServiceThatFailedFirst(t *testing.T) {
	shown := 0
	for at := 40; at < 100; at += 6 {
		w := newStopWorld(t, 9890)
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		q, err := fsapi.NewSessionRequest(w.session, roleOwner)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := ask(w, w.closure().runs.service.RegisterSession(q)); !ok {
			continue
		}
		c := w.rename(1, "one", "two")
		if _, ok := ask(w, c); ok && !w.dark() {
			break
		}
		service := w.closure().runs.service
		if service.Err() == nil {
			continue
		}
		if status := w.nodes[roleA].r.RestartWait(); status != nil {
			t.Fatal("before the stop:", status)
		}
		stopAll(t, w.nodes[roleA].r, ofA...)
		service.Recheck()
		if _, _, reserved := service.Reserved(); !reserved {
			continue
		}
		if status := w.nodes[roleA].r.RestartWait(); status == nil || !strings.Contains(status.Error(), "WAITING(restart)") {
			t.Fatalf("the status says %v", status)
		}
		shown++
	}
	if t.Logf("%d times", shown); shown == 0 {
		t.Fatal("no journal failed while a transaction had the view")
	}
}

// Finding 59: the old A was stopped with a transaction in its view and lives. Part 14 says that another
// node can be A at once. The recovery refuses that: the old A is the memory of the grants of B and C, so
// it asks for the end of the launch. Nothing in the code seals it, for a seal is made of B's kept roles
// alone. Turned round with C61: the refusal said "do not stop it", and the status of the old A "Start the
// node again"; now both say the latter. With an empty seal, at the caller's word, the recovery goes on.
func TestReviewT66f2ShowsARecoveryThatWaitsForTheOldA(t *testing.T) {
	w := newStopWorld(t, 9895)
	a, b := w.nodes[roleA].r, w.nodes[roleB].r
	w.register()
	if out := answered(w.runWorld, w.rename(1, "one", "two")); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	stopAll(t, b, fence.PartnerMemory)
	stopAll(t, a, ofA...)
	sealed, err := b.roles.partners.Seal(b.hash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.roles.partners.Seal(a.hash); !errors.Is(err, origintxn.ErrLost) {
		t.Fatalf("A has a seal: %v; turn this test round", err)
	}
	if _, err := w.successor(sealed, false); !errors.Is(err, origintxn.ErrWaiting) || !strings.Contains(err.Error(), "start that node again") || strings.Contains(err.Error(), "do not stop it") {
		t.Fatal(err)
	}
	if names, _ := w.fates(sealed); !strings.Contains(names, "two") {
		t.Fatal(names)
	}
}

// B is sending an answer, of its ordinary role or of the phase role, when the takeover stops its right,
// and the send hangs. Drain waits as long as its request and no longer. An install of the same authority
// at B and a D4 beside the hanging send do not hang with it. When the send ends, Drain ends too, and nothing
// goes behind it.
func TestReviewT66f2ASendOfBThatHangs(t *testing.T) {
	for _, own := range []bool{true, false} {
		r := newOwnWorld(t, 9900)
		b := r.nodes[roleB].r
		right := rightOf(t, b, fence.PartnerMemory)
		begin := func(ctx context.Context) error {
			r.rename(1, "one", "two")
			r.closure().drive(ctx)
			return nil
		}
		if own {
			step := ownPlaces["the fragment"](t, r)
			begin = func(ctx context.Context) error { return step(ctx, b) }
		}
		hangs, let := make(chan struct{}), make(chan struct{})
		var once sync.Once
		sent := r.answersOfB(func() { once.Do(func() { close(hangs); <-let }) })
		done := make(chan error, 1)
		go func() { done <- begin(t.Context()) }()
		select {
		case <-hangs:
		case <-time.After(gcWait):
			t.Fatal("B sends nothing")
		}
		right.Stop()
		for range 2 {
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			drained := make(chan error, 1)
			go func() { drained <- right.Drain(ctx) }()
			select { // a Drain that waits for the send never ends
			case err := <-drained:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("own %v: Drain beside a send that hangs: %v", own, err)
				}
			case <-time.After(gcWait):
				t.Fatalf("own %v: Drain waits for a send that hangs", own)
			}
			cancel()
		}
		beside := make(chan error, 1)
		go func() {
			err := b.Install(r.authority)
			_, ram, err2 := partnerLedger{streamLedger{b.roles.cfg.Journals.(*SharedJournals), r.authority, b.local.Node, b.roles.cfg.Journal}, &b.roles.partners}.Preserve(context.Background())
			if ram != participant.RAMLost {
				err = errors.Join(err, errors.New("D4 does not say lost"))
			}
			beside <- errors.Join(err, err2)
		}()
		select {
		case err := <-beside:
			if err != nil {
				t.Fatalf("own %v: %v", own, err)
			}
		case <-time.After(gcWait):
			t.Fatalf("own %v: an install of B waits for the send that hangs", own)
		}
		close(let)
		if err := <-done; err != nil {
			t.Logf("own %v: the step ended with %v", own, err)
		}
		drained(t, right)
		n := sent.Load()
		r.net.open(roleA, roleB)
		r.net.settle()
		_ = r.closure().checkHolder(time.Now, time.Hour)
		r.net.settle()
		if sent.Load() != n {
			t.Fatalf("own %v: %d answers behind Drain", own, sent.Load()-n)
		}
	}
}

// B has prepared a slot of A's own, and then its right is stopped. The slot stays open: the choice gets no
// answer, on a new session neither, and after an install of B neither. No session ends for it, B does not
// repeat its word for ever, D4 says lost, and a write of C behind the slot waits: it is not done and not told
// that it is. The stop of A ends that wait.
func TestReviewT66f2APreparedSlotStaysOpen(t *testing.T) {
	r := newOwnWorld(t, 9910)
	a, b := r.nodes[roleA].r, r.nodes[roleB].r
	step := ownPlaces["the DURABLE of the choice"](t, r)
	h, held := r.lastSlot()
	if !held || len(h.Accepted) != 1 {
		t.Fatalf("B did not prepare the slot: %+v", h)
	}
	var words atomic.Int64
	sent := r.answersOfB(nil)
	count := r.net.lose.get()
	r.net.lose.set(func(f transport.Frame) bool {
		if f.Source == b.local.Node && f.Kind == transport.NormalControl {
			words.Add(1)
		}
		return count(f)
	})
	stopAll(t, b, fence.PartnerMemory)
	if err := step(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	r.create("three")
	for range 3 {
		if err := b.Install(r.authority); err != nil {
			t.Fatal(err)
		}
		r.net.open(roleA, roleB)
		r.net.settle()
		if err := r.closure().checkHolder(time.Now, time.Hour); err != nil {
			t.Fatal(err)
		}
		r.net.settle()
	}
	r.carriersWell()
	if n := words.Load(); n > 60 {
		t.Fatalf("B sent %d control messages", n)
	}
	h, held = r.lastSlot()
	if sent.Load() != 0 || !held || len(h.Accepted) != 1 || !b.roles.partners.Holds(b.hash) {
		t.Fatalf("B sent %d answers and holds %v %+v", sent.Load(), held, h)
	}
	if got := r.names(); got != "one" {
		t.Fatalf("behind the open slot A shows %q", got)
	}
	if frames, err := b.roles.partners.Seal(b.hash); err != nil || slices.ContainsFunc(frames, func(f []byte) bool {
		rec, err := record.DecodeNormal(f)
		c, ok := rec.Payload.(record.OriginChoice)
		return err != nil || ok && c.Grant == h.Grant
	}) {
		t.Fatalf("the seal: %v", err)
	}
	stopAll(t, a, ofA...)
	if err := r.closure().checkHolder(time.Now, time.Hour); err != nil {
		t.Fatal(err)
	}
	r.net.settle()
	if r.names() != "one" {
		t.Fatal(r.names())
	}
}
