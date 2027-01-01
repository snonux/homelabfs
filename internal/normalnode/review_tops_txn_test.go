package normalnode

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of the ledger that keeps the highest ID of each row (docs/spec/Transactions/23-no-end-of-the-ledger.md).

func newReviewTopsWorld(t *testing.T, seed uint64, ledger int) *reviewNamelessWorld {
	t.Helper()
	w := &reviewNamelessWorld{begunWorld: &begunWorld{powerWorld: newPowerWorldWith(t, seed, vfs.Lose, func(c *RoleConfig) {
		shortInstances(c)
		c.NamelessEnd, c.Limits.Ledger = true, ledger
	}), given: []int{0, 1, 2}}, rng: rand.New(rand.NewPCG(seed, 23)), tally: map[string]int{}, ended: map[fsapi.ObjectID]bool{}} //nolint:gosec // a test
	w.authority.ManifestSHA256 = record.RunsNamelessManifest()
	look5cOn(w.powerWorld)
	w.d = newTakeoverDisks(w.powerWorld)
	if !w.begin() {
		t.Fatal("dark")
	}
	w.p = w.provers(w.d)
	for _, p := range w.p {
		p.frames, p.first.WithoutReceipts = w.ofRunning, true
	}
	w.hide = func(e *runEvidence) {
		e.Takeovers = w.d
		for _, p := range w.p {
			e.Starts = append(e.Starts, p.starts)
		}
	}
	w.launched()
	return w
}

func (w *reviewNamelessWorld) creates(role int, name string) fsapi.ObjectID {
	w.t.Helper()
	w.n++
	c := reviewLaterCreate(name)
	c.Parent = w.image().Root
	if !w.write(role, c, fsapi.ObjectID{}, nil) {
		w.t.Fatalf("no file %s", name)
	}
	for _, e := range w.image().Entries {
		if e.Name == name {
			return *e.Target
		}
	}
	w.t.Fatalf("%s is not there", name)
	return fsapi.ObjectID{}
}

// starts makes a start, has each node prove it, and has all agree.
func (w *reviewNamelessWorld) starts() madeStart {
	w.t.Helper()
	m := w.start()
	w.oneOfEachRow(m.Digest)
	w.agree(m, 0, 1, 2)
	return m
}

// again asks for the transaction number once more, as transact asked for it, and returns the answer.
func (w *reviewNamelessWorld) again(number uint64, from, to string) fsapi.TransactionOutcome {
	w.t.Helper()
	s, err := fsapi.NewSessionRequest(w.session, roleOwner)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, ok := ask(w.powerWorld, w.closure().runs.service.RegisterSession(s)); !ok {
		w.t.Fatal("dark")
	}
	at := func(c string) fsapi.Endpoint {
		return fsapi.Endpoint{Volume: w.authority.Volumes[0].Volume, View: w.view, Components: []string{c}}
	}
	r, err := fsapi.NewOriginalRequest(fsapi.TransactionSpec{Version: 1, ID: fsapi.TransactionID{Session: w.session, Number: number}, Operation: fsapi.Rename,
		Source: at(from), Destination: at(to), Replacement: fsapi.Replace})
	if err != nil {
		w.t.Fatal(err)
	}
	x, err := fsapi.NewExecuteRequest(r, roleOwner)
	if err != nil {
		w.t.Fatal(err)
	}
	out, ok := ask(w.powerWorld, w.closure().runs.service.Execute(x))
	if !ok {
		w.t.Fatal("dark")
	}
	return out
}

func (w *reviewNamelessWorld) retires(through uint64, ends bool) {
	w.t.Helper()
	s, err := fsapi.NewSessionRequest(w.session, roleOwner)
	if err != nil {
		w.t.Fatal(err)
	}
	r, err := fsapi.NewRetirementRequest(s, through, ends)
	if err != nil {
		w.t.Fatal(err)
	}
	if out, ok := ask(w.powerWorld, w.closure().runs.service.RetireSession(r)); !ok || out.State == fsapi.SessionRejected {
		w.t.Fatalf("retire: %t, %+v", ok, out)
	}
}

// No list has a transaction any more. Each that took effect is asked for again, in the life that did it and in two later ones, behind starts
// below which the journals are trimmed: its session gives the old answer, says that the number is retired, or that it is closed, and no file moves.
func TestReviewTopsNoTransactionComesAgain(t *testing.T) {
	w := newReviewTopsWorld(t, 2350, 64)
	w.creates(roleC, "a")
	name, other := "a", "b"
	type asked struct{ from, to string }
	var all []asked
	tally := map[string]int{}
	repeat := func(when string) {
		t.Helper()
		for i, q := range all {
			before := w.image().Position
			out := w.again(uint64(i+1), q.from, q.to) //nolint:gosec // small
			if now := w.image(); now.Position != before || len(now.Entries) == 0 {
				t.Fatalf("%s: transaction %d acted again: %+v", when, i+1, out)
			}
			if out.State != fsapi.Committed && out.State != fsapi.RetiredID {
				t.Fatalf("%s: transaction %d: %+v", when, i+1, out)
			}
			tally[fmt.Sprintf("%v", out.State)]++
		}
	}
	for life := range 3 {
		for i := range 4 {
			if ok, alive := w.transact(fsapi.Rename, []string{name}, []string{other}); !ok || !alive {
				t.Fatal("no rename")
			}
			all = append(all, asked{name, other})
			name, other = other, name
			w.creates(roleC, fmt.Sprintf("c%d%d", life, i))
			w.creates(roleC, fmt.Sprintf("e%d%d", life, i))
			w.creates(roleA, fmt.Sprintf("a%d%d", life, i))
		}
		repeat(fmt.Sprintf("life %d", life))
		if life == 1 {
			w.retires(uint64(len(all)-2), false) //nolint:gosec // small
		}
		w.creates(roleC, fmt.Sprintf("d%d", life))
		m := w.starts()
		repeat(fmt.Sprintf("life %d, behind a start", life))
		s := w.loaded(m)
		w.cut(true)
		w.trimAt(s, life == 1)
		look5cOn(w.powerWorld)
		if !w.begin() {
			t.Fatal("dark")
		}
		w.launched()
		repeat(fmt.Sprintf("behind life %d", life))
	}
	w.retires(uint64(len(all)), true) //nolint:gosec // small
	repeat("behind the end of the session")
	for i := range 6 {
		w.creates(roleC, fmt.Sprint("last", i))
	}
	m := w.starts()
	w.cut(true)
	w.trimAt(w.loaded(m), false)
	look5cOn(w.powerWorld)
	if !w.begin() {
		t.Fatal("dark")
	}
	repeat("behind the end of the session and a takeover")
	t.Log(tally)
	if tally[fmt.Sprintf("%v", fsapi.RetiredID)] == 0 || tally[fmt.Sprintf("%v", fsapi.Committed)] == 0 {
		t.Error("one of the two answers never came")
	}
}

// A number below one that took effect, which comes late, is denied before it takes a slot, and the writing goes on; a repeat of the one
// that took effect too. Behind a takeover from a start the same.
func TestReviewTopsALateNumberIsDenied(t *testing.T) {
	w := newReviewTopsWorld(t, 2351, 64)
	root := w.image().Root
	create := func(role int, id record.UUID, name string) (effect bool, denied *record.RequestReply) {
		t.Helper()
		w.n++
		q, p := w.net.b.claim(role, fmt.Sprint("late", w.n))
		q.Operation = id
		c := reviewLaterCreate(name)
		c.Parent = root
		at := w.image().Position
		effect = w.writeAs(role, q, p, c, fsapi.ObjectID{}, nil)
		s, _ := w.toldAt(role, id)
		if !effect && w.image().Position != at {
			t.Fatalf("%s: no effect, and a slot", name)
		}
		return effect, s.Denied
	}
	for life := range 2 {
		for _, role := range []int{roleC, roleA} {
			var ids [6]record.UUID
			for i := range ids {
				ids[i], _ = w.rows[role].next()
			}
			for i, n := range []int{2, 1, 4, 0, 3, 5} {
				effect, denied := create(role, ids[n], fmt.Sprintf("f%d-%d-%d", life, role, n))
				want := []bool{true, false, true, false, false, true}[i]
				if effect != want || !want && role == roleA && (denied == nil || fsapi.Errno(denied.Code) != fsapi.Stale) { // the net asks for C without its origin
					t.Fatalf("life %d, role %d, number %d: %t, %+v", life, role, n, effect, denied)
				}
			}
		}
		m := w.starts()
		for role := range w.p {
			if s, _, ok, err := w.p[role].starts.LoadDigest(t.Context(), m.Digest); err != nil || !ok || len(s.Checkpoint.Mixed.Identities) != 2*(life+1) {
				t.Fatalf("life %d: %d operations, %t, %v", life, len(s.Checkpoint.Mixed.Identities), ok, err)
			}
		}
		w.cut(true)
		w.trimAt(w.loaded(m), false)
		look5cOn(w.powerWorld)
		if !w.begin() {
			t.Fatal("dark")
		}
		w.launched()
	}
}

// The table of A's answers has an entry for each transaction too, and here no start lets one go. Its room in the budget is that of the
// ledger's limit (reserveAnswers), so the view has to stop there. It does not count them.
func TestReviewTopsAnswersOfTransactionsAreWithinTheirRoom(t *testing.T) {
	const limit = 16
	w := newReviewTopsWorld(t, 2352, limit)
	w.creates(roleC, "a")
	names := []string{"a", "b"}
	n := 0
	for ; n < 3*limit; n++ {
		if err := w.closure().view.RoomForTransaction(); err != nil {
			t.Logf("behind %d transactions: %v", n, err)
			break
		}
		if ok, alive := w.transact(fsapi.Rename, []string{names[n%2]}, []string{names[(n+1)%2]}); !ok || !alive {
			break
		}
	}
	p := &w.closure().published.answers
	p.mu.Lock()
	entries := len(p.serials)
	p.mu.Unlock()
	use := w.closure().view.Ledger()
	t.Logf("%d transactions, %d answers, the ledger says %+v (%s)", n, entries, use, LedgerState(use))
	if entries > limit {
		t.Errorf("%d answers, and room for %d", entries, limit)
	}
}
