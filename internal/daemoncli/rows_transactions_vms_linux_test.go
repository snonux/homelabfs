package daemoncli

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// withVMTransactions are the keys of a node that can be taken over and decides transactions.
func withVMTransactions(c *Config, dir string) {
	withVMTakeover(c, dir)
	c.AllOriginCheckpoints, c.AllOriginRetirement, c.AllOriginTransactions = false, false, true
}

// The same row on a volume that decides transactions, which a person asks for at A, one behind the other (n15). B loses its power under them.
// Each has one final answer, which is the same at A behind the change and at C behind the takeover that follows.
func TestLabRowNewPartnerTransactionsThreeVMs(t *testing.T) {
	x := newRowVMsWith(t, withVMTransactions)
	rowNewPartner(x, newVMAsks(x))
}

// vmAsks is a person, or a script, who moves one file from name to name by homelabfs transaction, and asks with the same number again until
// the answer is final. Each move starts at the name that the one before left. So one that was done twice, or that was
// told and lost, ends the line. The methods do nothing on nil.
type vmAsks struct {
	x     *takeoverVMs
	said  []vmAsked
	moved int
	first string // the name that the file had, and keeps
	taken int    // how many were taken back

	mu   sync.Mutex // the count alone: one goroutine asks at a time
	done int
	stop chan struct{}
	over chan struct{}
}

type vmAsked struct {
	words  string
	answer admin.Transaction
	asked  int // how often
}

func newVMAsks(x *takeoverVMs) *vmAsks {
	x.t.Helper()
	a := &vmAsks{x: x, first: vmFile(x.letter(2), 0)}
	if s := a.ask(0, "link /"+a.first+" /moved0"); s.State != admin.TransactionCommitted {
		x.t.Fatalf("%+v", s)
	}
	return a
}

// ask gives the next number to a command, and repeats that until the answer is final.
func (a *vmAsks) ask(m int, words string) (got admin.Transaction) {
	n := len(a.said) + 1
	last, asked := "", 0
	for end := time.Now().Add(6 * vmTakeoverPatience); ; time.Sleep(2 * time.Second) {
		asked++
		var err error
		if got, err = a.once(m, n, words); err == nil && finalAnswer(got) {
			break
		}
		if is := fmt.Sprintf("%+v %v", got, err); is != last {
			last = is
			a.x.t.Logf("transaction %d is not decided: %.400s", n, strings.ReplaceAll(is, "\n", " "))
		}
		if time.Now().After(end) || a.x.t.Context().Err() != nil {
			a.x.t.Errorf("transaction %d has no answer", n)
			break
		}
	}
	a.said = append(a.said, vmAsked{words, got, asked})
	return got
}

// once is one run of the command. An answer that is not "committed" is an exit code too, and no error here.
func (a *vmAsks) once(m, n int, words string) (got admin.Transaction, _ error) {
	out, err := a.x.try(m, nil, a.x.program()+"transaction --config "+a.x.dir+"/config.json --volume "+a.x.volume.String()+" --number "+itoa(n)+" "+words)
	if e := json.Unmarshal(out, &got); e != nil {
		return got, fmt.Errorf("%w: %w", e, err)
	}
	return got, nil
}

// finalAnswer is one that this number keeps.
func finalAnswer(s admin.Transaction) bool {
	return s.State == admin.TransactionCommitted || s.State == admin.TransactionAborted || s.State == admin.TransactionRefused && s.Claimed
}

// moves is the next transaction. It is false if the line has ended.
func (a *vmAsks) moves(m int) bool {
	got := a.ask(m, "rename /moved"+itoa(a.moved)+" /moved"+itoa(a.moved+1))
	switch {
	case got.State == admin.TransactionCommitted && got.Object == a.said[0].answer.Object:
		a.moved++
		a.mu.Lock()
		a.done++
		a.mu.Unlock()
	case got.State == admin.TransactionAborted && a.taken < 2: // as it was under way when its authority ended, of which there are two here: nothing was done, and the next one goes from there
		a.taken++
	default:
		a.x.t.Errorf("transaction %d from moved%d: %+v", len(a.said), a.moved, got)
		return false
	}
	return true
}

// goesOn waits for n more that are done at node m.
func (a *vmAsks) goesOn(m, n int) {
	if a == nil {
		return
	}
	for want := a.moved + n; a.moved < want; {
		if !a.moves(m) {
			a.x.t.FailNow()
		}
	}
}

// begins asks for one after the other at node m until goesOnBehind.
func (a *vmAsks) begins(m int) {
	if a == nil {
		return
	}
	a.stop, a.over = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(a.over)
		for a.moves(m) {
			select {
			case <-a.stop:
				return
			case <-time.After(time.Second):
			}
		}
	}()
	time.Sleep(rowLives)
}

// goesOnBehind waits for n more of those, and lets the last one end.
func (a *vmAsks) goesOnBehind(n int) {
	if a == nil {
		return
	}
	count := func() int { a.mu.Lock(); defer a.mu.Unlock(); return a.done }
	want := count() + n
	a.x.until("transactions behind it", func() error {
		if is := count(); is < want {
			return fmt.Errorf("%d of %d", is, want)
		}
		return nil
	})
	close(a.stop)
	<-a.over
}

// again asks at node m for each one again, and holds the answer against the one that was told.
func (a *vmAsks) again(m int) {
	if a == nil {
		return
	}
	a.x.t.Helper()
	repeated := 0
	for i, s := range a.said {
		var got admin.Transaction
		a.x.until("transaction "+itoa(i+1)+" again at "+a.x.names[m], func() (err error) {
			if got, err = a.once(m, i+1, s.words); err == nil && !finalAnswer(got) {
				err = fmt.Errorf("%+v", got)
			}
			return err
		})
		if got != s.answer {
			a.x.t.Errorf("transaction %d, %s: told %+v, and now %+v", i+1, s.words, s.answer, got)
		}
		if s.asked > 1 {
			repeated++
		}
	}
	a.x.t.Logf("%s gives the same answer to each of %d transactions, %d of them taken back; %d had to be asked more than once. The file had %d names before", a.x.names[m], len(a.said), a.taken, repeated, a.moved)
}

// shows holds that the file has the name that the last move gave it and the one that it keeps, at node m, and no other one.
func (a *vmAsks) shows(m int) {
	if a == nil {
		return
	}
	a.x.t.Helper()
	ask := rowsShown{Names: []string{a.first}}
	for n := range a.moved + 3 {
		ask.Names = append(ask.Names, "moved"+itoa(n))
	}
	got, want := a.x.rowsAsk(m, ask).Names, []string{a.first, "moved" + itoa(a.moved)}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		a.x.t.Errorf("%s has the names %v, want %v", a.x.names[m], got, want)
	}
}
