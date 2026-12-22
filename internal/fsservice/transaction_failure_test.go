package fsservice

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/txconformance"
)

type txFixture struct {
	*txHarness
	session fsapi.SessionRequest
}

// openTx builds a harness with a ready session.
func openTx(t testing.TB, view func(*logicalview.Config), service func(*TransactionConfig)) *txFixture {
	t.Helper()
	return openTxOn(t, txconformance.DefaultFixture(), view, service)
}

func openTxOn(t testing.TB, fx txconformance.Fixture, view func(*logicalview.Config), service func(*TransactionConfig)) *txFixture {
	t.Helper()
	h, err := newTxHarness(t, fx, view, service)
	if err != nil {
		t.Fatal(err)
	}
	session, err := fsapi.NewSessionRequest(fsapi.SessionID{Principal: fsapi.Principal{Realm: txconformance.Realm, Subject: "tester"}, Anchor: txconformance.AnchorVolume, Nonce: txconformance.SessionNonce}, txconformance.User)
	if err != nil {
		t.Fatal(err)
	}
	if out := wait(t, h.RegisterSession(session)); out.State != fsapi.SessionReady {
		t.Fatalf("session %+v", out)
	}
	h.idle()
	return &txFixture{txHarness: h, session: session}
}

func wait[T fsapi.Reply[T]](t testing.TB, c *fsapi.Completion[T]) T {
	t.Helper()
	out, err := c.Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *txFixture) endpoint(p txconformance.VolumePath) fsapi.Endpoint {
	v, _ := f.fx.Volume(p.Volume)
	return fsapi.Endpoint{Volume: p.Volume, View: v.RWView, Components: strings.Split(p.Path, "/")}
}

func (f *txFixture) request(number uint64, op fsapi.NamespaceOperation, from, to txconformance.VolumePath, cred fsapi.Cred, edit func(*fsapi.TransactionSpec)) fsapi.ExecuteRequest {
	f.t.Helper()
	spec := fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: f.session.Session(), Number: number}, Operation: op, Source: f.endpoint(from), Destination: f.endpoint(to), Replacement: fsapi.NoReplace}
	if edit != nil {
		edit(&spec)
	}
	original, err := fsapi.NewOriginalRequest(spec)
	if err != nil {
		f.t.Fatal(err)
	}
	r, err := fsapi.NewExecuteRequest(original, cred)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func one(p string) txconformance.VolumePath { return txconformance.Path(txconformance.VolumeOne, p) }
func two(p string) txconformance.VolumePath { return txconformance.Path(txconformance.VolumeTwo, p) }

func replace(s *fsapi.TransactionSpec) { s.Replacement = fsapi.Replace }

// move is the request every sweep uses: a cross-volume rename that replaces.
func (f *txFixture) move() fsapi.ExecuteRequest {
	return f.request(1, fsapi.Rename, one("d/f"), two("t/existing"), txconformance.User, replace)
}

// moved reports whether the visible view holds the whole effect of move; a
// half effect fails the test. shut is true when the gate admits no reader.
func (f *txFixture) effect(before txconformance.State) (done, shut bool) {
	f.t.Helper()
	now, err := f.Snapshot()
	if errors.Is(err, fsapi.Busy) {
		return false, true
	}
	if err != nil {
		f.t.Fatal(err)
	}
	object, old := before.Entries[one("d/f")], before.Entries[two("t/existing")]
	source, atSource := now.Entries[one("d/f")]
	target := now.Entries[two("t/existing")]
	switch {
	case atSource && source == object && target == old && len(now.Entries) == len(before.Entries):
		return false, false
	case !atSource && target == object && len(now.Entries) == len(before.Entries)-1:
		return true, false
	}
	f.t.Fatalf("half effect: source %v %v, target %v", atSource, source, target)
	return false, false
}

func (f *txFixture) before() txconformance.State {
	f.t.Helper()
	s, err := f.Snapshot()
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// messages counts the wire messages of one undisturbed move.
func messages(t *testing.T) (start, end int) {
	f := openTx(t, nil, nil)
	start = f.count
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.idle()
	return start, f.moved()
}

// Losing any single message between A and B stalls the request without an
// answer; the same request then finishes it, once.
func TestTransactionSurvivesTheLossOfEveryMessage(t *testing.T) {
	start, end := messages(t)
	if end-start < 40 {
		t.Fatalf("only %d messages", end-start)
	}
	for n := start + 1; n <= end; n++ {
		f := openTx(t, nil, nil)
		before := f.before()
		f.at = func(i int) bool { return i == n }
		first := f.Execute(f.move())
		// The barrier runs outside the wire, so wait for the loss itself.
		for f.moved() < n {
			runtime.Gosched()
		}
		f.idle()
		select {
		case <-first.Done():
			t.Fatalf("message %d: answered without the protected result", n)
		default:
		}
		if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
			t.Fatalf("message %d: %+v", n, out)
		}
		wait(t, first)
		f.idle()
		if done, _ := f.effect(before); !done || f.verifier.published != 1 || f.Err() != nil || f.verifyGraph() != nil || len(f.errs) != 0 {
			t.Fatalf("message %d: done %v, published %d, %v, %v, %v", n, done, f.verifier.published, f.Err(), f.verifyGraph(), f.errs)
		}
	}
}

func TestTransactionIgnoresDuplicateMessages(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	f.mu.Lock()
	f.twice = true
	f.mu.Unlock()
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.idle()
	if done, _ := f.effect(before); !done || f.verifier.published != 1 || f.Err() != nil || f.verifyGraph() != nil {
		t.Fatalf("done %v, published %d, %v", done, f.verifier.published, f.Err())
	}
}

// Stopping A at every message leaves the view whole: the old cut, the new cut,
// or shut. The caller never learns a result that is not protected.
func TestTransactionStopsWholeAtEveryMessage(t *testing.T) {
	start, end := messages(t)
	seen := map[string]int{}
	for n := start + 1; n <= end; n++ {
		f := openTx(t, nil, nil)
		before := f.before()
		f.at = func(i int) bool {
			if i == n {
				f.Close()
			}
			return i >= n
		}
		out := wait(t, f.Execute(f.move()))
		if out.State != fsapi.Indeterminate || out.Uncertainty != fsapi.MissingAuthority {
			t.Fatalf("message %d: %+v", n, out)
		}
		f.idle()
		done, shut := f.effect(before)
		seen[fmt.Sprint(done, shut)]++
		if done != (f.verifier.published == 1) {
			t.Fatalf("message %d: visible %v, published %d", n, done, f.verifier.published)
		}
		if again := wait(t, f.Execute(f.move())); again.State != fsapi.Indeterminate {
			t.Fatalf("message %d: a closed service answered %+v", n, again)
		}
	}
	for _, want := range []string{"false false", "false true", "true false"} {
		if seen[want] == 0 {
			t.Errorf("the sweep never reached (visible, shut) = %s: %v", want, seen)
		}
	}
}

// A failed sync at any point closes the service: nothing is written behind the
// unknown suffix, no message leaves, and no outcome is claimed.
func TestTransactionFailsClosedOnEverySyncFailure(t *testing.T) {
	f := openTx(t, nil, nil)
	start := f.log.syncs
	wait(t, f.Execute(f.move()))
	f.idle()
	end := f.log.syncs
	if end-start < 20 {
		t.Fatalf("only %d syncs", end-start)
	}
	for n := start + 1; n <= end; n++ {
		f := openTx(t, nil, nil)
		before := f.before()
		f.log.mu.Lock()
		f.log.fail = n
		f.log.mu.Unlock()
		out := wait(t, f.Execute(f.move()))
		// The last sync is the slot result of TxnResult: still no answer.
		if out.State != fsapi.Indeterminate || out.Uncertainty != fsapi.MissingAuthority || f.Err() == nil {
			t.Fatalf("sync %d: %+v, %v", n, out, f.Err())
		}
		f.idle()
		count := f.moved()
		if wait(t, f.Execute(f.move())).State != fsapi.Indeterminate || wait(t, f.TransactionService.Cancel(f.identity(1))).State != fsapi.Indeterminate {
			t.Fatalf("sync %d: a failed service answered", n)
		}
		f.idle()
		if f.moved() != count || f.log.appendsAfterFail != 0 {
			t.Fatalf("sync %d: %d messages and %d appends after the failure", n, f.moved()-count, f.log.appendsAfterFail)
		}
		if done, _ := f.effect(before); done != (f.verifier.published == 1) {
			t.Fatalf("sync %d: visible %v", n, done)
		}
	}
}

func (f *txFixture) identity(number uint64) fsapi.IdentityRequest {
	r, err := fsapi.NewIdentityRequest(f.session, number)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

// B losing its RAM ends progress: no answer, no effect, no local failure.
func TestTransactionStallsWhenTheMemoryHolderForgets(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	start := f.moved()
	f.at = func(i int) bool {
		if i == start+20 {
			f.memory.Lose()
		}
		return false
	}
	c := f.Execute(f.move())
	for range 3 {
		f.Execute(f.move())
		f.idle()
	}
	select {
	case <-c.Done():
		t.Fatal("answered without the memory holder")
	default:
	}
	if out := wait(t, f.TransactionService.GetStatus(f.identity(1))); out.State != fsapi.Pending || !out.Claimed {
		t.Fatalf("%+v", out)
	}
	if done, shut := f.effect(before); done || shut {
		t.Fatalf("visible %v, shut %v", done, shut)
	}
}

// A failing cache domain keeps a protected COMMIT invisible and pending; the
// same request tries the barrier again.
func TestTransactionBarrierFailureAndRetry(t *testing.T) {
	for name, set := range map[string]func(*txBarrier){
		"error":       func(b *txBarrier) { b.set(func(context.Context) error { return errors.New("cache lost") }, false) },
		"no evidence": func(b *txBarrier) { b.set(nil, true) },
	} {
		t.Run(name, func(t *testing.T) {
			f := openTx(t, nil, nil)
			before := f.before()
			set(f.barriers[1])
			for range 2 {
				if out := wait(t, f.Execute(f.move())); out.State != fsapi.Pending || out.Stage != fsapi.Installing || !out.Claimed {
					t.Fatalf("%+v", out)
				}
				if out := wait(t, f.TransactionService.Cancel(f.identity(1))); out.State != fsapi.Pending {
					t.Fatalf("cancel after the decision: %+v", out)
				}
				if _, shut := f.effect(before); !shut || f.verifier.published != 0 {
					t.Fatal("the view opened without every domain")
				}
			}
			f.barriers[1].set(nil, false)
			if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
				t.Fatalf("%+v", out)
			}
			if done, _ := f.effect(before); !done || f.verifier.published != 1 {
				t.Fatal("not published once")
			}
			// Each domain was told the exact stale objects and names.
			change := f.barriers[0].calls()[0]
			names := []TransactionName{{Parent: before.Entries[one("d")], Name: "f"}, {Parent: before.Entries[two("t")], Name: "existing"}}
			for _, n := range names {
				if !slices.Contains(change.Names, n) {
					t.Errorf("name %+v missing in %+v", n, change)
				}
			}
			for _, p := range []txconformance.VolumePath{one("d"), one("d/f"), two("t"), two("t/existing")} {
				if !slices.Contains(change.Objects, before.Entries[p]) {
					t.Errorf("object %s missing in %+v", p.Path, change)
				}
			}
		})
	}
}

// An open reader keeps the old cut readable and the commit invisible.
func TestTransactionWaitsForOpenReaders(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	o, err := f.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c := f.Execute(f.move())
	for { // the gate shuts at the protected COMMIT
		extra, err := f.view.Begin(t.Context())
		if errors.Is(err, fsapi.Busy) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = extra.Close()
	}
	// Give a barrier that does not wait time to show itself. The length only
	// matters for catching a defect; correct code passes with any.
	for range 50 {
		time.Sleep(time.Millisecond)
		if len(f.barriers[0].calls()) != 0 {
			t.Fatal("a cache was flushed while an old reply could still reach it")
		}
	}
	if _, err := o.Stat(t.Context(), before.Entries[two("t/existing")]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Done():
		t.Fatal("committed under an open reader")
	default:
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if out := wait(t, c); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	// The replaced object keeps its bytes by identity; nothing reclaims it.
	if o, err = f.view.Begin(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = o.Close() }()
	b := make([]byte, 3)
	if n, err := o.Read(t.Context(), before.Entries[two("t/existing")], b, 0); err != nil || string(b[:n]) != "old" {
		t.Fatalf("replaced object: %q %v", b[:n], err)
	}
}

// A refused publication is not answered as COMMITTED, and its TxnResult never
// leaves: the view stays shut and the service closed.
func TestTransactionPublicationRefusedClosesTheService(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	f.verifier.mu.Lock()
	f.verifier.refuse = logicalview.TransactionPublished
	f.verifier.mu.Unlock()
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Indeterminate || !errors.Is(f.Err(), fsapi.Unavailable) {
		t.Fatalf("%+v %v", out, f.Err())
	}
	f.idle()
	if _, shut := f.effect(before); !shut {
		t.Fatal("the view reopened")
	}
}

func TestTransactionRefusals(t *testing.T) {
	stale := func(set func(*fsapi.TransactionSpec, fsapi.ExpectedRevision)) func(*fsapi.TransactionSpec) {
		return func(s *fsapi.TransactionSpec) { set(s, fsapi.ExpectedRevision{Set: true, Value: 99}) }
	}
	group := fsapi.Cred{UID: 3000, GID: 3000, Groups: []uint32{7, 1000, 7}}
	cases := []struct {
		name string
		op   fsapi.NamespaceOperation
		from txconformance.VolumePath
		to   txconformance.VolumePath
		cred fsapi.Cred
		edit func(*fsapi.TransactionSpec)
		code fsapi.TransactionCode
	}{
		{"link of a file the caller may only read", fsapi.Link, one("d/f"), two("t/g"), txconformance.Other, nil, fsapi.AccessDenied},
		{"link of a file the caller may not read", fsapi.Link, one("d/foreign"), two("t/g"), txconformance.User, nil, fsapi.AccessDenied},
		{"group without write on the parents", fsapi.Rename, one("d/f"), two("t/g"), group, nil, fsapi.AccessDenied},
		{"stale source name", fsapi.Rename, one("d/f"), two("t/g"), txconformance.User, stale(func(s *fsapi.TransactionSpec, r fsapi.ExpectedRevision) { s.SourceName = r }), fsapi.RevisionConflict},
		{"stale source parent", fsapi.Rename, one("d/f"), two("t/g"), txconformance.User, stale(func(s *fsapi.TransactionSpec, r fsapi.ExpectedRevision) { s.SourceParent = r }), fsapi.RevisionConflict},
		{"stale destination name", fsapi.Rename, one("d/f"), two("t/g"), txconformance.User, stale(func(s *fsapi.TransactionSpec, r fsapi.ExpectedRevision) { s.DestinationName = r }), fsapi.RevisionConflict},
		{"stale destination parent", fsapi.Rename, one("d/f"), two("t/g"), txconformance.User, stale(func(s *fsapi.TransactionSpec, r fsapi.ExpectedRevision) { s.DestinationParent = r }), fsapi.RevisionConflict},
		{"directory under itself", fsapi.Rename, one("d"), one("d/sub/d"), txconformance.User, nil, fsapi.CycleOrRoot},
	}
	f := openTx(t, nil, nil)
	before := f.before()
	for i, c := range cases {
		out := wait(t, f.Execute(f.request(uint64(i+1), c.op, c.from, c.to, c.cred, c.edit)))
		if out.State != fsapi.Rejected || out.Code != c.code || !out.Claimed {
			t.Errorf("%s: %+v, want code %d", c.name, out, c.code)
		}
	}
	if done, shut := f.effect(before); done || shut || f.verifier.published != 0 {
		t.Fatal("a refusal had an effect")
	}
	// Each refusal released the view: the next request commits.
	if out := wait(t, f.Execute(f.request(100, fsapi.Rename, one("d/f"), two("t/g"), txconformance.User, nil))); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
}

// Every bound refuses before a decision exists.
func TestTransactionCapacity(t *testing.T) {
	t.Run("view versions", func(t *testing.T) {
		// The baseline and one transaction fill the retained versions.
		f := openTx(t, func(c *logicalview.Config) { c.Limits.Versions = 2 }, nil)
		if out := wait(t, f.Execute(f.request(2, fsapi.Link, one("d/f"), two("t/g"), txconformance.User, nil))); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
		out := wait(t, f.Execute(f.move()))
		if out.State != fsapi.Rejected || out.Code != fsapi.ResourceLimit || !out.Claimed {
			t.Fatalf("%+v", out)
		}
		s, err := f.Snapshot()
		if err != nil || s.Entries[one("d/f")] != s.Entries[two("t/g")] || f.verifier.published != 1 || f.Err() != nil {
			t.Fatalf("effect of a refused request: %v %v", err, f.Err())
		}
	})
	t.Run("requests", func(t *testing.T) {
		f := openTx(t, nil, func(c *TransactionConfig) { c.Requests = 1 })
		if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
		out := wait(t, f.Execute(f.request(2, fsapi.Rename, one("d/sub"), two("t/s"), txconformance.User, nil)))
		if out.State != fsapi.Rejected || out.Code != fsapi.ResourceLimit || out.Claimed {
			t.Fatalf("%+v", out)
		}
		if again := wait(t, f.Execute(f.move())); again.State != fsapi.Committed {
			t.Fatalf("a known request is still answered: %+v", again)
		}
	})
}

// Concurrent requests serialize, and every reader sees each file exactly once.
func TestTransactionsAndReadersConcurrently(t *testing.T) {
	f := openTx(t, nil, nil)
	object := f.before().Entries[one("d/f")]
	stop := make(chan struct{})
	var readers, writers sync.WaitGroup
	readers.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			s, err := f.Snapshot()
			if errors.Is(err, fsapi.Busy) {
				continue
			}
			names := 0
			for _, id := range s.Entries {
				if id == object {
					names++
				}
			}
			if err != nil || names != 1 {
				t.Errorf("reader saw %d names, %v", names, err)
				return
			}
		}
	})
	// Four racing requests for one source: exactly one moves it. Each is sent
	// twice, and both callers get the same outcome.
	var mu sync.Mutex
	states := map[fsapi.OutcomeState]int{}
	for i := range 4 {
		r := f.request(uint64(i+1), fsapi.Rename, one("d/f"), two(fmt.Sprintf("t/r%d", i)), txconformance.User, nil)
		for range 2 {
			writers.Go(func() {
				out, err := f.Execute(r).Wait(t.Context())
				if err != nil {
					t.Error(err)
				}
				mu.Lock()
				defer mu.Unlock()
				states[out.State]++
			})
		}
	}
	writers.Wait()
	close(stop)
	readers.Wait()
	if states[fsapi.Committed] != 2 || states[fsapi.Rejected] != 6 || f.verifier.published != 1 || f.Err() != nil {
		t.Fatalf("%v, published %d, %v", states, f.verifier.published, f.Err())
	}
}

func TestNewTransactionServiceRefusesAWrongBinding(t *testing.T) {
	cases := map[string]func(*TransactionConfig){
		"history not asserted fresh": func(c *TransactionConfig) { c.FreshHistory = false },
		"another authority":          func(c *TransactionConfig) { c.Authority.RegistryRevision++ },
		"no view":                    func(c *TransactionConfig) { c.View = nil },
		"no closure gate":            func(c *TransactionConfig) { c.Gate = nil },
		"no carrier":                 func(c *TransactionConfig) { c.Carrier = nil },
		"a view of another volume":   func(c *TransactionConfig) { c.Views[0].Volume = uid(999) },
		"a view twice":               func(c *TransactionConfig) { c.Views[1].ID = c.Views[0].ID },
		"a domain without a barrier": func(c *TransactionConfig) { c.Caches = c.Caches[:1] },
		"a nil barrier":              func(c *TransactionConfig) { c.Caches[0].Barrier = nil },
		"one domain twice":           func(c *TransactionConfig) { c.Caches[1] = c.Caches[0] },
		"another domain session":     func(c *TransactionConfig) { c.Caches[0].Domain.Session = uid(999) },
		"a used log":                 func(c *TransactionConfig) { c.Log.(*txLog).durable = [][]byte{{1}} },
		"an unsynced frame":          func(c *TransactionConfig) { c.Log.(*txLog).volatile = [][]byte{{1}} },
		"an unreadable log":          func(c *TransactionConfig) { c.Log.(*txLog).unreadable = errors.New("disk") },
	}
	for name, edit := range cases {
		if _, err := newTxHarness(t, txconformance.DefaultFixture(), nil, edit); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A view that a transaction already advanced has history the new chain lacks.
	f := openTx(t, nil, nil)
	wait(t, f.Execute(f.move()))
	c := f.config
	c.Log = &txLog{}
	if _, err := NewTransactionService(c); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("second service over an advanced view: %v", err)
	}
	// The same log under a fresh view would commit request 1 a second time.
	view, _, _, err := txView(f.fx, nil)
	if err != nil {
		t.Fatal(err)
	}
	c = f.config
	c.View = view
	if _, err := NewTransactionService(c); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("second service over a used log: %v", err)
	}
	// The refusal claimed nothing.
	c.Log = &txLog{}
	if _, err := NewTransactionService(c); err != nil {
		t.Fatal(err)
	}
}

// Deliver takes only the memory holder's answers.
func TestTransactionDeliverRefusesOtherRoles(t *testing.T) {
	f := openTx(t, nil, nil)
	a, b := f.config.Authority.Sequencer, f.config.Authority.OwnerPartner
	for name, m := range map[string]origintxn.Message{
		"from a stranger":     {Kind: origintxn.MsgPrepared, From: record.Launch{Node: uid(9), Incarnation: uid(9)}, To: a},
		"to another launch":   {Kind: origintxn.MsgPrepared, From: b, To: b},
		"a grant":             {Kind: origintxn.MsgGrant, From: b, To: a},
		"a selection":         {Kind: origintxn.MsgSelection, From: b, To: a},
		"a barrier request":   {Kind: origintxn.MsgDomain, From: b, To: a},
		"an unknown grant":    {Kind: origintxn.MsgResultAccept, From: b, To: a},
		"a malformed prepare": {Kind: origintxn.MsgPrepared, From: b, To: a, Frames: [][]byte{{1}}},
	} {
		if err := f.Deliver(m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed || f.Err() != nil {
		t.Fatalf("%+v %v", out, f.Err())
	}
}
