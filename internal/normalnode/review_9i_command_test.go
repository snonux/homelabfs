package normalnode

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// Attacks on the transaction command at A (107cfdfa0), over the real roles and carriers.

func ready9i(t *testing.T, seed uint64) *runWorld {
	t.Helper()
	r := newRunWorld(t, seed)
	r.net.open(roleA, roleB)
	r.net.open(roleA, roleC)
	r.create("one")
	return r
}

type said9i struct {
	got admin.Transaction
	err error
}

// begins9i runs the command at A with this much time, the margin included.
func (r *runWorld) begins9i(limit time.Duration, q admin.TransactionRequest) chan said9i {
	out := make(chan said9i, 1)
	ctx, cancel := context.WithTimeout(r.t.Context(), limit)
	n := &Node{repl: r.nodes[roleA].r}
	go func() {
		defer cancel()
		got, err := n.AdminTransaction(ctx, admin.Peer{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}, q)
		out <- said9i{got, err}
	}()
	return out
}

func (r *runWorld) ends9i(c chan said9i) admin.Transaction {
	r.t.Helper()
	for end := time.Now().Add(gcWait + 30*time.Second); ; time.Sleep(time.Millisecond) {
		select {
		case s := <-c:
			if s.err != nil {
				r.t.Fatal(s.err)
			}
			return s.got
		default:
		}
		if time.Now().After(end) {
			r.t.Fatal("the command does not end")
		}
		a := r.nodes[roleA].r
		a.mu.Lock()
		served := a.authority != nil
		a.mu.Unlock()
		if served {
			_ = r.closure().checkHolder(time.Now, time.Hour)
		}
		r.net.settle()
	}
}

func (r *runWorld) command9i(limit time.Duration, q admin.TransactionRequest) admin.Transaction {
	r.t.Helper()
	return r.ends9i(r.begins9i(limit, q))
}

func rename9i(n uint64, from, to string) admin.TransactionRequest {
	return admin.TransactionRequest{Number: n, Do: admin.TransactRename, From: from, To: to}
}

func do9i(n uint64, do string) admin.TransactionRequest {
	return admin.TransactionRequest{Number: n, Do: do}
}

func (r *runWorld) silentB9i() {
	b := r.nodes[roleB].launch.Node
	r.net.lose.set(func(f transport.Frame) bool { return f.Destination == b && f.Kind == transport.Data })
}

const long9i, short9i = 25 * time.Second, 1300 * time.Millisecond

// The same command again, while A cannot ask its service, must not say that nothing was done: the first run did it.
func TestReview9iTheSameCommandAgainWhileNothingCanBeAsked(t *testing.T) {
	for name, ends := range map[string]func(*runWorld){
		"the service ended": func(r *runWorld) { r.closure().runs.service.Close() },
		"no authority yet": func(r *runWorld) {
			a := r.nodes[roleA].r
			a.mu.Lock()
			a.authority = nil
			a.mu.Unlock()
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := ready9i(t, 901)
			if got := r.command9i(long9i, rename9i(1, "/one", "/two")); got.State != admin.TransactionCommitted || r.names() != "two" {
				t.Fatalf("%+v", got)
			}
			ends(r)
			got := r.command9i(short9i, rename9i(1, "/one", "/two"))
			t.Logf("again: %+v", got)
			if got.State == admin.TransactionRefused {
				t.Errorf("it was done, and the same command says %q, %q: nothing was done", got.State, got.Reason)
			}
			if got := r.command9i(short9i, do9i(1, admin.TransactStatus)); got.State != admin.TransactionUnknown {
				t.Errorf("status: %+v", got)
			}
		})
	}
}

// The first run ends without an answer, the transaction goes on. A second run beside an ended service says that nothing was done.
func TestReview9iAnOpenOneAndThenNoService(t *testing.T) {
	r := ready9i(t, 902)
	if got := r.command9i(long9i, do9i(1, admin.TransactStatus)); got.Reason != "never_asked" {
		t.Fatalf("%+v", got)
	}
	r.silentB9i()
	if got := r.command9i(short9i, rename9i(1, "/one", "/two")); got.State != admin.TransactionUnknown {
		t.Fatalf("%+v", got)
	}
	r.closure().runs.service.Close()
	if got := r.command9i(short9i, rename9i(1, "/one", "/two")); got.State == admin.TransactionRefused {
		t.Errorf("not decided, and the same command says %+v", got)
	}
}

// Behind a wait that ended: retire waits, status and another command say what is true, and the same command joins and has it done once.
func TestReview9iBehindAWaitThatEnded(t *testing.T) {
	r := ready9i(t, 903)
	if got := r.command9i(long9i, do9i(5, admin.TransactStatus)); got.Reason != "never_asked" || got.Claimed {
		t.Fatalf("%+v", got)
	}
	r.silentB9i()
	if got := r.command9i(short9i, rename9i(5, "/one", "/two")); got.State != admin.TransactionUnknown {
		t.Fatalf("%+v", got)
	}
	if got := r.command9i(short9i, do9i(5, admin.TransactRetire)); got.State != admin.TransactionPending || got.RetiredThrough != 0 {
		t.Fatalf("retire: %+v", got)
	}
	if got := r.command9i(short9i, do9i(5, admin.TransactStatus)); got.State != admin.TransactionUnknown && got.State != admin.TransactionPending {
		t.Fatalf("status: %+v", got)
	}
	if got := r.command9i(short9i, rename9i(5, "/one", "/three")); got.State == admin.TransactionCommitted || got.State == admin.TransactionRefused && got.Reason != "number_taken" {
		t.Fatalf("another: %+v", got)
	}
	r.net.lose.set(nil)
	first := r.command9i(long9i, rename9i(5, "/one", "/two"))
	if first.State != admin.TransactionCommitted || r.names() != "two" {
		t.Fatalf("%+v, %s", first, r.names())
	}
	if got := r.command9i(long9i, rename9i(5, "/one", "/three")); got.Reason != "number_taken" || r.names() != "two" {
		t.Fatalf("another: %+v", got)
	}
	for _, q := range []admin.TransactionRequest{do9i(5, admin.TransactStatus), do9i(5, admin.TransactCancel), rename9i(5, "/one", "/two")} {
		if got := r.command9i(long9i, q); got != first {
			t.Fatalf("%s: %+v, it was %+v", q.Do, got, first)
		}
	}
	if got := r.command9i(long9i, do9i(5, admin.TransactRetire)); got.State != admin.TransactionRetired || got.RetiredThrough != 5 {
		t.Fatalf("%+v", got)
	}
	if got := r.command9i(long9i, rename9i(3, "/two", "/one")); got.State != admin.TransactionRetired || r.names() != "two" {
		t.Fatalf("a number below: %+v", got)
	}
	r.carriersWell()
}

// Numbers far above the floor are taken, and no retire reaches them.
func TestReview9iFarNumbers(t *testing.T) {
	r := ready9i(t, 904)
	const now = 1798700000 // date +%s
	if got := r.command9i(long9i, rename9i(now, "/one", "/two")); got.State != admin.TransactionCommitted {
		t.Skipf("refused: %+v", got)
	}
	got := r.command9i(long9i, do9i(now, admin.TransactRetire))
	t.Errorf("number %d is taken, and retire says %+v; %d calls would give it up", now, got, now/1024)
}

// A code or doubt without a word would be an answer without a reason.
func TestReview9iEachCodeHasAWord(t *testing.T) {
	seen := map[string]bool{}
	for c := fsapi.InvalidInput; c <= fsapi.AbortRequested; c++ {
		if w := transactReasons[c]; w == "" || seen[w] {
			t.Errorf("code %d: %q", c, w)
		}
		seen[transactReasons[c]] = true
	}
	for u := fsapi.MissingAuthority; u <= fsapi.DecisionUnresolved; u++ {
		if transactDoubts[u] == "" {
			t.Errorf("doubt %d", u)
		}
	}
}

// Each path that the socket takes is one for the service.
func TestReview9iAPathOfManyComponents(t *testing.T) {
	path := strings.Repeat("/a", fsapi.MaxPathComponents+1)
	if _, err := admin.TransactionPath(path); err != nil {
		return
	}
	ask := transactAsk{r: rename9i(1, path, "/b")}
	id := fsapi.UUID{6: 0x40, 8: 0x80}
	if _, err := ask.request(transactSession(id, id, id), id); err != nil {
		t.Errorf("the socket takes %d components, the service does not: %v", fsapi.MaxPathComponents+1, err)
	}
}
