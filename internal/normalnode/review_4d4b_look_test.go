package normalnode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 4d-4b (771c61ef), my own attacks. Report: REVIEW-r15-4d4b-look.md.

// lookRenameOn is runWorld.rename over a closure that the caller has, which may be released.
func lookRenameOn(r *runWorld, cl *closure, number uint64, from, to string) *fsapi.Completion[fsapi.TransactionOutcome] {
	r.t.Helper()
	at := func(name string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: r.authority.Volumes[0].Volume, View: r.view, Components: []string{name}}
	}
	o, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: r.session, Number: number}, Operation: fsapi.Rename, Source: at(from), Destination: at(to), Replacement: fsapi.NoReplace})
	if err != nil {
		r.t.Fatal(err)
	}
	q, err := fsapi.NewExecuteRequest(o, roleOwner)
	if err != nil {
		r.t.Fatal(err)
	}
	return cl.runs.service.Execute(q)
}

// lookBetweenAB reports whether f is a DATA frame between A and B.
func (r *runWorld) lookBetweenAB(f transport.Frame) bool {
	a, b := r.nodes[roleA].launch.Node, r.nodes[roleB].launch.Node
	return f.Kind == transport.Data && (f.Source == a && f.Destination == b || f.Source == b && f.Destination == a)
}

// A second install of the same authority in the middle of a run, behind each number of
// frames that went between A and B: by all three nodes, by A alone and by B alone. A keeps
// its service, B its roles, and B's End is a new one with an empty book. The frames that
// were lost on the old session never came. The run must end as COMMIT on the next session,
// and the one who asked hears it.
func TestLook4d4bASecondInstallInTheMiddleOfARun(t *testing.T) {
	who := map[string][]int{"all": {roleA, roleB, roleC}, "A": {roleA}, "B": {roleB}}
	for name, nodes := range who {
		t.Run(name, func(t *testing.T) {
			for cut := 0; ; cut++ {
				r := newRunWorld(t, 60)
				r.ready()
				var mu sync.Mutex
				passed, lost := 0, 0
				r.net.lose = func(f transport.Frame) bool {
					if !r.lookBetweenAB(f) {
						return false
					}
					mu.Lock()
					defer mu.Unlock()
					if passed < cut {
						passed++
						return false
					}
					lost++
					return true
				}
				c := r.rename(1, "one", "two")
				r.closure().drive(t.Context())
				r.net.settle()
				for _, i := range nodes {
					if err := r.nodes[i].r.Install(r.authority); err != nil {
						t.Fatalf("cut %d: install on %d: %v", cut, i, err)
					}
				}
				mu.Lock()
				wasLost := lost
				mu.Unlock()
				r.net.lose = nil
				r.net.open(roleA, roleB)
				r.net.open(roleA, roleC)
				if out := answered(r, c); out.State != fsapi.Committed || r.names() != "two" {
					t.Fatalf("cut %d (%d lost): %+v, %s", cut, wasLost, out, r.names())
				}
				if r.services != 1 {
					t.Fatalf("cut %d: %d services", cut, r.services)
				}
				// and the order goes on: a write of C, and a second run
				r.create("three")
				if out := answered(r, r.rename(2, "two", "one")); out.State != fsapi.Committed || r.names() != "one three" {
					t.Fatalf("cut %d: after it %+v, %s", cut, out, r.names())
				}
				for i, c := range r.net.carriers {
					if err := c.LastError(); err != nil && !errors.Is(err, origin.ErrNotSent) {
						t.Fatalf("cut %d: carrier %d: %v", cut, i, err)
					} else if err != nil {
						t.Logf("cut %d: carrier %d could not send on a session that the install ended: %v", cut, i, err)
					}
				}
				if wasLost == 0 {
					t.Logf("%d cuts", cut)
					break
				}
			}
		})
	}
}

// lookOpenHeld opens a session between x and y as memNet.open does, but its links do not
// deliver yet: both ends are in the handshake. start lets it go on.
func (r *runWorld) lookOpenHeld(x, y int) (id fsapi.UUID, start func()) {
	r.t.Helper()
	n, w := r.net, r.simWorld
	w.sessions++
	id = sim.UUID(w.seed, fmt.Sprintf("session/%d", w.sessions))
	conns := map[transport.Class]fsapi.UUID{transport.Control: sim.UUID(w.seed, fmt.Sprintf("conn/%d/c", w.sessions)), transport.Live: sim.UUID(w.seed, fmt.Sprintf("conn/%d/l", w.sessions))}
	links := [2]*memLink{{net: n, from: x, to: y, conns: conns}, {net: n, from: y, to: x, conns: conns}}
	n.links[id] = links
	for i, p := range [][2]int{{x, y}, {y, x}} {
		descriptor, err := w.nodes[p[1]].r.Authorizer().Advertise()
		if err != nil {
			r.t.Fatal(err)
		}
		if err := n.carriers[p[0]].Open(r.t.Context(), w.nodes[p[1]].identity(), id, descriptor, links[i]); err != nil {
			r.t.Fatalf("open: %v", err)
		}
	}
	return id, func() {
		r.t.Helper()
		for _, l := range links {
			if err := l.start(); err != nil {
				r.t.Fatal(err)
			}
		}
		n.b.sessions[[2]int{min(x, y), max(x, y)}] = id
		n.settle()
	}
}

// A phase grant that is made while the session with B is still in its handshake. Its send
// fails, for nothing leaves before the session is negotiated. The session is left alone,
// its READY comes, and B's word behind it brings the grant: the run ends on that session.
// With refused the link would fail as well, if it were asked.
func TestLook4d4bAPhaseMessageAtASessionInItsHandshake(t *testing.T) {
	for _, refused := range []bool{true, false} {
		t.Run(fmt.Sprintf("refused %v", refused), func(t *testing.T) {
			r := newRunWorld(t, 61)
			r.ready()
			c := r.rename(1, "one", "two") // nobody drives it yet
			id, start := r.lookOpenHeld(roleA, roleB)
			a := r.nodes[roleA].r
			if a.SessionReady(id) {
				t.Fatal("READY without a handshake")
			}
			failed := 0
			if refused {
				r.toB(func() error { failed++; return errors.New("the link is gone") })
			}
			r.closure().drive(t.Context())
			r.net.settle()
			l, err := r.net.carriers[roleA].link(r.nodes[roleB].launch)
			if err != nil || l.header.Session != id || a.Authorizer().Ready(id) || !r.closure().machine.Spent() {
				t.Fatalf("no phase grant was made for a session in its handshake: %v, spent %v", err, r.closure().machine.Spent())
			}
			// The grant did not leave: the Authorizer lets nothing out before the session is
			// negotiated, so the carrier's link is not even asked.
			if failed != 0 || r.net.carriers[roleA].LastError() != nil {
				t.Fatalf("the link was asked %d times; %v", failed, r.net.carriers[roleA].LastError())
			}
			r.net.refuse = nil
			start()
			if !a.SessionReady(id) {
				t.Fatalf("the session in its handshake was ended, or never came to READY: %v", r.net.carriers[roleA].LastError())
			}
			if out := answered(r, c); out.State != fsapi.Committed || r.names() != "two" {
				t.Fatalf("%+v, %s", out, r.names())
			}
			if !a.SessionReady(id) {
				t.Fatal("the run needed another session")
			}
		})
	}
}

// lookTokenRefused reports whether the ledger refused an install for its holder, and not
// for the frame, which is none.
func lookTokenRefused(err error) bool {
	return err != nil && strings.Contains(err.Error(), "outside its Sequence call")
}

// runLedger takes a frame without a token while somebody holds the stream, whoever that
// is. This holds what it takes and what it refuses: nobody holds, a writer that is no
// Sequence holds (Place), a call names another call, and the role is released.
func TestLook4d4bWhatTheLedgerOfRunsTakes(t *testing.T) {
	r := newRunWorld(t, 62)
	r.ready()
	cl := r.closure()
	ledger := runLedger{serialLedger{cl.serial}}
	bare := serialLedger{cl.serial}
	try := func(ctx context.Context) error { return ledger.Install(ctx, record.NormalRef{}, []byte("no frame")) }

	if err := try(t.Context()); !lookTokenRefused(err) {
		t.Fatalf("nobody holds the stream: %v", err)
	}
	cl.serial.mu.Lock() // as Place: the lock, and no holder
	err := try(t.Context())
	cl.serial.mu.Unlock()
	if !lookTokenRefused(err) {
		t.Fatalf("a writer without a holder has the stream: %v", err)
	}

	var stale context.Context
	_ = cl.serial.Sequence(t.Context(), func(ctx context.Context) error { stale = ctx; return nil })
	holds, leave := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- cl.serial.Sequence(context.Background(), func(context.Context) error {
			close(holds)
			<-leave
			return nil
		})
	}()
	<-holds
	// This goroutine does not hold the stream. Another one does.
	foreign := try(t.Context())
	old := try(stale)
	plain := bare.Install(t.Context(), record.NormalRef{}, []byte("no frame"))
	close(leave)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !lookTokenRefused(old) || !lookTokenRefused(plain) {
		t.Fatalf("a call that names another call: %v; the ledger without runs: %v", old, plain)
	}
	if foreign == nil || lookTokenRefused(foreign) {
		t.Fatalf("a frame without a token beside a foreign holder: %v", foreign)
	}
	t.Logf("beside a foreign holder the token is not asked; the frame itself was refused: %v", foreign)

	lock := streamLock{cl.serial}
	lock.Lock()
	err = try(t.Context())
	lock.Unlock()
	if err == nil || lookTokenRefused(err) {
		t.Fatalf("under the service's lock: %v", err)
	}

	// The role goes. Its ledger takes nothing more, with a holder or without.
	next := r.authority
	next.RegistryRevision++
	if err := r.nodes[roleA].r.Install(next); err == nil {
		t.Fatal("a second view beside published claims")
	}
	before := cl.serial.Next()
	if err := try(t.Context()); !lookTokenRefused(err) {
		t.Fatalf("released, nobody holds: %v", err)
	}
	_ = cl.serial.Sequence(t.Context(), func(ctx context.Context) error {
		if err := try(context.Background()); err == nil {
			t.Error("a released role's ledger took a frame")
		}
		return nil
	})
	if cl.serial.Next() != before {
		t.Fatalf("the stream of a released role moved from %d to %d", before, cl.serial.Next())
	}
}

// The role goes while a run waits, and then everything that still has the closure or its
// End calls: the carrier with an answer of B, B's word, a READY, the look at the holder, a
// new request, and a second release. Nothing may wait for ever, write, or pin again.
func TestLook4d4bCallsAfterTheRoleWent(t *testing.T) {
	r := newRunWorld(t, 63)
	r.ready()
	r.create("three")
	a, cl := r.nodes[roleA].r, r.closure()
	end, stream := a.order.end.Load(), cl.serial.Stream()
	r.net.lose = func(f transport.Frame) bool { return r.lookBetweenAB(f) && f.Source == r.nodes[roleB].launch.Node }
	waits := r.rename(1, "one", "two")
	cl.drive(t.Context())
	r.net.settle()
	if !cl.machine.Spent() {
		t.Fatal("the run has no grant")
	}
	next := r.authority
	next.RegistryRevision++
	if err := a.Install(next); err == nil {
		t.Fatal("a second view beside published claims")
	}
	if a.order.end.Load() != nil || len(a.order.certificates.pins(stream)) != 0 {
		t.Fatal("the role left its End or a pin")
	}
	before := cl.serial.Next()
	finished := make(chan string, 1)
	go func() {
		ctx := context.Background()
		b := r.nodes[roleB].launch
		l, err := r.net.carriers[roleA].link(b)
		s := orderSender{r.net.carriers[roleA], l}
		var out []string
		note := func(what string, err error) { out = append(out, fmt.Sprintf("%s: %v", what, err)) }
		note("link", err)
		note("ready B", end.Ready(ctx, b, s))
		note("ready C", end.Ready(ctx, r.nodes[roleC].launch, s))
		note("ahead", end.Ahead(ctx, s))
		note("word", end.Control(ctx, b, record.OrderKnown{}, s))
		note("frame", end.Frame(ctx, b, []byte("no frame"), s))
		note("holder", cl.checkHolder(time.Now, time.Nanosecond))
		cl.drive(ctx)
		cl.runs.release()
		note("released twice", nil)
		_ = cl.release()
		cl.drive(ctx)
		finished <- strings.Join(out, "\n")
	}()
	select {
	case out := <-finished:
		t.Log(out)
	case <-time.After(time.Minute):
		t.Fatal("a call after the role went waits for ever")
	}
	late := lookRenameOn(r, cl, 2, "three", "four")
	for name, c := range map[string]*fsapi.Completion[fsapi.TransactionOutcome]{"before": waits, "after": late} {
		select {
		case <-c.Done():
		case <-time.After(time.Minute):
			t.Fatalf("who asked %s the release waits for ever", name)
		}
		out, err := c.Wait(t.Context())
		if err == nil && out.State == fsapi.Committed {
			t.Fatalf("%s: a released role committed: %+v", name, out)
		}
		t.Logf("%s the release: %+v, %v", name, out.State, err)
	}
	if cl.serial.Next() != before {
		t.Fatalf("the stream of a released role moved from %d to %d", before, cl.serial.Next())
	}
	if pins := a.order.certificates.pins(stream); len(pins) != 0 {
		t.Fatalf("a released role pins again: %+v", pins)
	}
}

// The release of a Machine's pins is two steps: it drops what the Machine left, and then
// it marks the Machine as gone. closureRuns.release calls it without the stream lock, after
// the service was closed and before the closure is fenced, so a step of the Machine (a
// carrier's worker with a write of C, or B's word) may set its pin between the two. This
// test counts how often such a pin stays behind a role that went: nothing takes it away
// then, and the trim of that stream stops there (T1 again, through a narrow window).
func TestLook4d4bAPinThatIsSetWhileTheRoleGoes(t *testing.T) {
	volume := sim.UUID(64, "volume")
	stream := record.OriginStream{Volume: volume, Origin: sim.UUID(64, "origin"), Journal: sim.UUID(64, "journal")}
	const rounds = 20000
	stayed := 0
	for range rounds {
		var stop CertificateStop
		set, release := stop.Stop(func(record.UUID) record.OriginStream { return stream })
		set(map[record.UUID]uint64{volume: 3})
		begin, done := make(chan struct{}), make(chan struct{})
		go func() {
			<-begin
			set(map[record.UUID]uint64{volume: 7}) // a step of the Machine
			close(done)
		}()
		close(begin)
		release()
		<-done
		if len(stop.pins(stream)) != 0 {
			stayed++
		}
		set(map[record.UUID]uint64{volume: 9})
		if pins := stop.pins(stream); stayed == 0 && len(pins) != 0 {
			t.Fatalf("a released Machine pins: %+v", pins)
		}
	}
	// Not an assertion: the window is a few instructions wide, and a run may not hit it.
	t.Logf("in %d of %d rounds a pin stayed behind the release", stayed, rounds)
}

// The lock order between an install and A's stream lock. An install has the lock of the
// Replication and of the roles while closure.release closes the service, which takes the
// stream lock. Meanwhile a run is under way: one goroutine asks and drives, one drives and
// looks at the holder, one offers B certificates, B's carrier answers, and B is told to say
// its word. The install is one of another authority, which releases the role. Nobody may
// wait for ever, and everybody who asked gets an answer.
func TestLook4d4bAnInstallBesideARunThatIsDriven(t *testing.T) {
	for round := range 8 {
		r := newRunWorld(t, 70+uint64(round))
		r.ready()
		a, cl := r.nodes[roleA].r, r.closure()
		ctx, stop := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		var mu sync.Mutex
		var asked []*fsapi.Completion[fsapi.TransactionOutcome]
		wg.Add(3)
		go func() {
			defer wg.Done()
			names := []string{"one", "two"}
			for n := uint64(1); ctx.Err() == nil; n++ {
				c := lookRenameOn(r, cl, n, names[(n+1)%2], names[n%2])
				mu.Lock()
				asked = append(asked, c)
				mu.Unlock()
				for range 4 {
					cl.drive(ctx)
				}
			}
		}()
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				cl.drive(ctx)
				_ = cl.checkHolder(time.Now, time.Hour)
			}
		}()
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				_ = r.a.CertificatesAhead(ctx, r.nodes[roleB].launch)
				r.net.carriers[roleB].TellOrder()
				time.Sleep(2 * time.Millisecond) // a B that says its word without a pause starves the run
			}
		}()
		time.Sleep(time.Duration(round) * 25 * time.Millisecond)
		next := r.authority
		next.RegistryRevision++
		installed := make(chan error, 1)
		go func() { installed <- a.Install(next) }()
		select {
		case err := <-installed:
			if round == 0 {
				t.Logf("the install of another authority: %v", err)
			}
		case <-time.After(time.Minute):
			t.Fatalf("round %d: the install waits for ever beside a run that is driven", round)
		}
		stop()
		quiet := make(chan struct{})
		go func() { wg.Wait(); close(quiet) }()
		select {
		case <-quiet:
		case <-time.After(time.Minute):
			t.Fatalf("round %d: who drove the run waits for ever behind the install", round)
		}
		late := lookRenameOn(r, cl, 1<<20, "one", "two")
		states := map[string]int{}
		for i, c := range append(asked, late) {
			select {
			case <-c.Done():
			case <-time.After(time.Minute):
				t.Fatalf("round %d: request %d of %d has no answer behind the release", round, i, len(asked)+1)
			}
			if out, err := c.Wait(t.Context()); err == nil {
				states[fmt.Sprint(out.State)]++
			}
		}
		if pins := a.order.certificates.pins(cl.serial.Stream()); len(pins) != 0 || a.order.end.Load() != nil {
			t.Errorf("round %d: behind the release: pins %+v, End %v", round, pins, a.order.end.Load() != nil)
		}
		t.Logf("round %d: %d requests, answers %v", round, len(asked)+1, states)
	}
}

// The roles give the gate the disk room that the other writers of A ask, which only the
// client path builds (RoleConfig.room). Without it the install with runs succeeds, and the
// gate asks no disk at all: a full A is then held by the journal's reserve alone. This
// holds the fact for 4d-4c, which must refuse runs without that room, or give the gate one.
func TestLook4d4bTheGateWithoutTheRoomOfTheClientPath(t *testing.T) {
	var gate *RunGate
	w, _ := newCarrierWorldWith(t, 65, true, func(_ int, c *RoleConfig) {
		c.Limits = logicalview.Limits{MaxSnapshotBytes: 64 << 10, MaxClaimBytes: 64 << 10, Versions: 64, Claims: 64, Handles: 8, Readers: 8, Dependencies: 64, Identities: 128}
		disk, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		c.Journals = NewSharedJournals(disk, segment.OriginLimits{})
		c.runs = &runsConfig{now: time.Now, over: func(tc fsservice.TransactionConfig) (*fsservice.TransactionService, error) {
			gate = tc.Room.(*RunGate)
			tc.Log, tc.FreshHistory, tc.Gate = emptyRunLog{}, true, emptyRunLog{}
			return fsservice.NewTransactionService(tc)
		}}
	})
	if w.nodes[roleA].r.roles.cfg.room != nil {
		t.Fatal("this world has the room of the client path")
	}
	w.install()
	if gate == nil || gate.disk != nil {
		t.Fatalf("the gate of roles without a disk room: %+v", gate)
	}
	if ok, err := gate.Enter(origintxn.RunRequest{Slots: 1 << 20, Bytes: 1 << 20}); !ok || err != nil {
		t.Fatalf("a run of any size on a disk that nobody asked: %v, %v", ok, err)
	}
	gate.Leave(origintxn.RunRequest{})
}
