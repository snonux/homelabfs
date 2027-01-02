package daemoncli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// txnCluster is three real daemons on loopback with all_origin_transactions. Daemon 0 is A, 1 is
// B and 2 is C.
type txnCluster struct {
	*catchUpCluster
	session     fsapi.SessionID
	number      uint64
	at          int                     // the daemon that is A
	replacement fsapi.ReplacementPolicy // of each rename; zero is NoReplace
	generation  []string                // more flags of the command (commands)
}

// tells logs why the sessions of each daemon ended, and what the daemons said.
func (s *txnCluster) tells() {
	s.t.Helper()
	for m, r := range s.serves {
		if r != nil {
			s.t.Logf("daemon %d: the carrier: %v", m, r.node.Carrier().LastError())
		}
	}
	for m, l := range s.logs {
		s.t.Logf("daemon %d:\n%s", m, l.String())
	}
}

var txnSession = fsapi.SessionID{Principal: record.Principal{Realm: uuidN(21), Subject: "u"}, Anchor: uuidN(7), Nonce: uuidN(22)}

func withTransactions(c *Config) {
	withRetention(c)
	c.AllOriginClientIO, c.AllOriginTransactions = true, true
}

// patient gives the sessions more time with the race detector. The nodes take many times longer to agree on a start then, and a full view refuses each write
// meanwhile, so one of the two connections of a session carries nothing. A session ends when that takes too long, and the client of a write that is just
// on its way hears IO: nobody knows what became of it (docs/spec/Transport.md).
func patient(o *serveOptions) {
	if proofRace {
		o.timeout = time.Minute
	}
}

// waitsLonger is patient for the test itself.
func (s *catchUpCluster) waitsLonger() {
	if proofRace { // a write in a full view waits for up to three starts, and on a loaded machine one takes over a minute (2027-01-01)
		s.limit = max(s.limit, 10*time.Minute)
	}
}

// inDoubt: a session ended while the write was on its way, which only a machine with the race detector is slow enough for (patient). Or B needed
// more than the minute that A gives it for a start (startPause), and a full view then says NO_SPACE until the start is there. Each write here can be done again.
func inDoubt(err error) bool {
	return proofRace && (errors.Is(err, fsapi.IO) || errors.Is(err, fsapi.NoSpace))
}

func txnServeOptions() serveOptions {
	o := retentionServeOptions
	patient(&o)
	return o
}

func newTxnCluster(t *testing.T) *txnCluster {
	t.Helper()
	s := newCatchUpCluster(t)
	for m := range s.configs {
		withTransactions(&s.configs[m])
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	t.Cleanup(func() {
		for m, l := range s.logs {
			if t.Failed() {
				t.Logf("daemon %d:\n%s", m, l.String())
			}
		}
	})
	s.published, s.settings = true, record.RunsManifest()
	s.waitsLonger()
	return &txnCluster{catchUpCluster: s, session: txnSession}
}

func (s *txnCluster) service() fsapi.TransactionService {
	s.t.Helper()
	service, err := s.serves[s.at].node.Transactions()
	if err != nil {
		s.t.Fatal(err)
	}
	return service
}

func waitFor[T fsapi.Reply[T]](s *txnCluster, c *fsapi.Completion[T]) T {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), 30*time.Second)
	defer cancel()
	out, err := c.Wait(ctx)
	if err != nil {
		s.t.Fatalf("no answer: %v; the carriers: %v, %v", err, s.serves[0].node.Carrier().LastError(), s.serves[1].node.Carrier().LastError())
	}
	return out
}

// register makes the session. A node that just began refuses it until B gave its word.
func (s *txnCluster) register() {
	s.t.Helper()
	s.await("a session for transactions", func() bool {
		q, err := fsapi.NewSessionRequest(s.session, clientRoot)
		if err != nil {
			s.t.Fatal(err)
		}
		return waitFor(s, s.service().RegisterSession(q)).State == fsapi.SessionReady
	})
}

// rename asks again while A says that it can not take the transaction now, as with a view that is
// full until the nodes agree on the next start.
func (s *txnCluster) rename(from, to string) fsapi.TransactionOutcome {
	s.t.Helper()
	s.number++
	return s.asks(s.number, from, to)
}

func (s *txnCluster) request(number uint64, from, to string) fsapi.ExecuteRequest {
	s.t.Helper()
	at := func(name string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: uuidN(7), View: s.serves[s.at].roles.PermissionView, Components: []string{name}}
	}
	o, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: s.session, Number: number}, Operation: fsapi.Rename, Source: at(from), Destination: at(to), Replacement: cmp.Or(s.replacement, fsapi.NoReplace)})
	if err != nil {
		s.t.Fatal(err)
	}
	q, err := fsapi.NewExecuteRequest(o, clientRoot)
	if err != nil {
		s.t.Fatal(err)
	}
	return q
}

// asks is rename under a number of its own, which may have been used.
func (s *txnCluster) asks(number uint64, from, to string) fsapi.TransactionOutcome {
	s.t.Helper()
	q := s.request(number, from, to)
	for end := time.Now().Add(max(s.limit, 20*time.Second)); ; time.Sleep(20 * time.Millisecond) {
		out := waitFor(s, s.service().Execute(q))
		if again := !out.Claimed && (out.Code == fsapi.AuthorityUnavailable || proofRace && out.Code == fsapi.ResourceLimit); !again || time.Now().After(end) {
			return out
		}
	}
}

// file writes a file at node m, and shows reads it at node m by its name.
func (s *txnCluster) file(m int, name, body string) {
	s.t.Helper()
	made := s.must(m, createCommand(s.root(m), name))
	s.must(m, fsapi.Command{Operation: fsapi.Write, Object: made.Attr.Object, Data: []byte(body)})
}

func (s *txnCluster) shows(m int, name, body string) {
	s.t.Helper()
	found := s.must(m, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(m), Name: name})
	if got := s.must(m, fsapi.Command{Operation: fsapi.Read, Object: found.Attr.Object, Size: 100}); !bytes.Equal(got.Data, []byte(body)) {
		s.t.Fatalf("daemon %d reads %q from %s", m, got.Data, name)
	}
}

// Three daemons with the key: B and C write, A decides transactions between those writes, and B and
// C read what they did. (A takes no client calls yet, with the key or without.)
func TestThreeDaemonsDecideTransactions(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	for round := range 4 {
		writer, n := 1+round%2, strconv.Itoa(round)
		s.file(writer, "from"+n, "of "+n)
		if out := s.rename("from"+n, "to"+n); out.State != fsapi.Committed {
			t.Fatalf("round %d: %+v", round, out)
		}
		for reader := 1; reader < 3; reader++ {
			s.shows(reader, "to"+n, "of "+n)
			if _, err := s.call(reader, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(reader), Name: "from" + n}); !errors.Is(err, fsapi.NotFound) {
				t.Fatalf("daemon %d still has from%d: %v", reader, round, err)
			}
		}
		s.file(3-writer, "after"+n, "x")
	}
	if out := s.rename("nothing", "elsewhere"); out.State == fsapi.Committed {
		t.Fatalf("a rename of nothing: %+v", out)
	}
	for m := 1; m < 3; m++ {
		if _, err := s.serves[m].node.Transactions(); !errors.Is(err, fsapi.Unsupported) {
			t.Fatalf("daemon %d offers transactions: %v", m, err)
		}
	}
	s.stop()
}

// More changes than A's view holds claims: what the nodes agreed on lets it give them up.
func TestTransactionsGoOnOverAgreedStarts(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	s.file(1, "a", "x")
	name := "a"
	file := s.must(1, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(1), Name: name}).Attr.Object
	for n := range 3 * serveViewLimits.Claims {
		began := time.Now()
		if n%8 == 0 {
			to := "n" + strconv.Itoa(n)
			if out := s.rename(name, to); out.State != fsapi.Committed {
				t.Fatalf("change %d: %+v", n, out)
			}
			name = to
		} else {
			s.await("write "+itoa(n), func() bool { // a view that is full before the nodes agreed on the next start says "not yet"; with -race it is
				_, err := s.call(1+n%2, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(strconv.Itoa(n))})
				if err != nil && !errors.Is(err, fsapi.Unavailable) && !inDoubt(err) {
					s.tells()
					t.Fatal(n, err)
				}
				return err == nil
			})
		}
		if d := time.Since(began); d > time.Second {
			t.Logf("change %d took %v", n, d)
		}
	}
	s.shows(2, name, strconv.Itoa(int(3*serveViewLimits.Claims)-1))
	s.stop()
}

// So many files that the receipts of the changes would not fit into the view beside them: a start has none, and the
// view gives them up, so the changes go on.
func TestTransactionsGoOnWithManyFiles(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	again := func(m int, c fsapi.Command) (r fsapi.Result) { // the receipts since the last start take room until the next one
		s.t.Helper()
		s.await("room", func() bool {
			var err error
			r, err = s.call(m, clientRoot, c)
			return err == nil
		})
		return r
	}
	var file fsapi.ObjectID
	for n := range 47 {
		file = again(1, createCommand(s.root(1), "f"+strconv.Itoa(n))).Attr.Object
	}
	for n := range 70 {
		again(1+n%2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(strconv.Itoa(n))})
	}
	if out := s.rename("f46", "g"); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	s.shows(2, "g", "69")
	s.stop()
}

// A and B decide transactions while node C is away. (A node that is started again has no session with
// A before the next authority, with the key or without: A keeps to C's first launch.)
func TestTransactionsWithoutNodeC(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	s.file(2, "one", "1")
	s.stopOne(2)
	s.file(1, "of B", "2")
	if out := s.rename("one", "two"); out.State != fsapi.Committed {
		t.Fatalf("without C: %+v", out)
	}
	s.shows(1, "two", "1")
	// Far more changes than A's view has room for: A and B alone agree on what it gives up.
	name := "two"
	file := s.must(1, fsapi.Command{Operation: fsapi.Lookup, Unreferenced: true, Parent: s.root(1), Name: name}).Attr.Object
	for n := range 3 * serveViewLimits.Claims {
		if n%8 == 0 {
			to := "n" + strconv.Itoa(n)
			if out := s.rename(name, to); out.State != fsapi.Committed {
				t.Fatalf("change %d without C: %+v", n, out)
			}
			name = to
			continue
		}
		s.await("room", func() bool {
			_, err := s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(strconv.Itoa(n))})
			if err != nil && !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("change %d without C: %v", n, err)
			}
			return err == nil
		})
	}
	s.shows(1, name, strconv.Itoa(int(3*serveViewLimits.Claims)-1))
	s.stop()
}

// A node without the key has no session with those that have it, and A grants no write.
func TestTransactionsNeedTheKeyOnEveryNode(t *testing.T) {
	s := newTxnCluster(t)
	s.configs[2].AllOriginTransactions = false
	writeAllOrigin(t, configName(s.configs[2]), s.configs[2])
	s.settings = record.Hash{} // else C refuses the authority itself
	s.start(txnServeOptions())
	s.install(0, 1)
	node := func(m int) *normalnode.Replication { return s.serves[m].node.Replication() }
	s.await("A and B with a session", func() bool {
		_, ok := node(0).SessionWith(s.serves[1].node.Identity().Node)
		return ok
	})
	time.Sleep(500 * time.Millisecond) // 25 tries of C
	if _, ok := node(0).SessionWith(s.serves[2].node.Identity().Node); ok || node(0).FirstWriteWait() == nil {
		t.Fatalf("a session with a node without the key: %v; the first write waits for %v", ok, node(0).FirstWriteWait())
	}
	s.stop()
}

// The key goes with what it was tried with, and says what it lacks.
func TestTheKeyOfTransactions(t *testing.T) {
	good := newServeCluster(t).configs[0]
	withTransactions(&good)
	if err := checkW1Keys(good, true); err != nil {
		t.Fatal(err)
	}
	if r := serveReplication(good, nil, nil); r.Transactions == nil || !r.Client.Retirement || r.Client.Checkpoints != nil {
		t.Fatalf("%+v", r)
	}
	for name, change := range map[string]func(*Config){
		"no clients":     func(c *Config) { c.AllOriginClientIO = false },
		"checkpoints":    func(c *Config) { c.AllOriginCheckpoints = true },
		"retirement":     func(c *Config) { c.AllOriginCheckpoints, c.AllOriginRetirement = true, true },
		"snapshots":      func(c *Config) { c.AllOriginSnapshotHolder, c.AllOriginSnapshotCheckpoints = testHolder, true },
		"an M1 export":   func(c *Config) { withLabNFS(c, "127.0.0.1:20490") },
		"C's restart":    func(c *Config) { withLabMount(c, "127.0.0.1:20490"); c.AllOriginNFSLabRestart = true },
		"a large volume": func(c *Config) { withLabMount(c, "127.0.0.1:20490"); c.AllOriginNFSLabLarge = true },
		"a mount over a takeover without the keys of one": func(c *Config) { withLabMount(c, "127.0.0.1:20490"); c.AllOriginNFSLabTakeover = true },
		"a transition":                        func(c *Config) { c.AllOriginReadiness, c.AllOriginTransition = true, true },
		"accepted loss":                       func(c *Config) { c.AllOriginAcceptLoss = true },
		"placement":                           func(c *Config) { c.AllOriginPlacement = true },
		"inspection":                          func(c *Config) { c.AllOriginReplicaInspect = true },
		"trim":                                func(c *Config) { c.Trim = true },
		"a rollback without the gate in etcd": func(c *Config) { c.AllOriginRestored = true },
		"a replica fetch":                     func(c *Config) { c.AllOriginReplicaResync = true },
	} {
		c := good
		change(&c)
		if err := checkW1Keys(c, true); err == nil {
			t.Errorf("%s: taken", name)
		}
		c.AllOriginTransactions = false
		if err := checkTransactions(c); err != nil {
			t.Errorf("%s without the key: %v", name, err)
		}
	}
	ends := good // the rule that a file ends with its last name goes with it (docs/spec/Transactions/22-removed-files.md)
	ends.AllOriginNamelessEnd = true
	if err := checkW1Keys(ends, true); err != nil {
		t.Fatal(err)
	}
	if r := serveReplication(ends, nil, nil); r.Transactions == nil || r.Client.Checkpoints != nil {
		t.Fatalf("%+v", r)
	}
	sets := good // what a set takes in place of a checkpoint is in docs/spec/Transactions/24-a-set-with-transactions.md
	sets.AllOriginSnapshotHolder = testHolder
	if err := checkW1Keys(sets, true); err != nil {
		t.Fatal(err)
	}
	if r := serveReplication(sets, nil, nil); r.Transactions == nil || !r.SnapshotGate || r.Client.Checkpoints != nil {
		t.Fatalf("%+v", r)
	}
	mount := good
	withLabMount(&mount, "127.0.0.1:20490")
	if err := checkW1Keys(mount, true); err != nil {
		t.Fatal(err)
	}
	if r := serveReplication(mount, nil, nil); r.Transactions == nil || !r.Client.Barriers || !r.Client.LabMount || r.Client.Numbered || !r.Client.LabTakeover {
		t.Fatalf("%+v", r.Client)
	}
}

// A transaction on a volume where nobody writes does not wait for the next look at the clock, which comes twice in a second.
func TestATransactionWaitsForNoTick(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.register()
	s.file(1, "a", "x")
	name, late := "a", 0
	for n := range 20 {
		to, began := "n"+strconv.Itoa(n), time.Now()
		if out := s.rename(name, to); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
		if name = to; time.Since(began) > 400*time.Millisecond {
			late++
		}
	}
	if late > 5 && !proofRace { // without the wake it is about half of them
		t.Errorf("%d of 20 took as long as a tick", late)
	}
	s.stop()
}
