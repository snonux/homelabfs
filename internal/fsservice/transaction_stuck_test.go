package fsservice

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// stuckTx is an open rename whose holder is Stuck: its grant is held on the wire.
func stuckTx(t *testing.T) (f *txFixture, first *fsapi.Completion[fsapi.TransactionOutcome], stuck *atomic.Bool) {
	t.Helper()
	stuck = new(atomic.Bool)
	f = openTx(t, nil, func(c *TransactionConfig) {
		c.Stuck = func() error {
			if stuck.Load() {
				return errors.New("B is lost")
			}
			return nil
		}
	})
	f.HoldApply()
	first = f.Execute(f.move())
	f.idle()
	if out := wait(t, f.GetStatus(f.identity(1))); out.State != fsapi.Pending {
		t.Fatalf("before: %+v", out)
	}
	select {
	case <-first.Done():
		t.Fatal("answered before")
	default:
	}
	return f, first, stuck
}

func isUncertain(out fsapi.TransactionOutcome) bool {
	return out.State == fsapi.Indeterminate && out.Uncertainty == fsapi.MissingAuthority
}

// L2: a holder that may never end is no outcome. Everybody who waits for it is told
// INDETERMINATE, so is who asks later; nothing is applied, and the service does not fail.
func TestStuckIsIndeterminate(t *testing.T) {
	f, first, stuck := stuckTx(t)
	before := f.before()
	stuck.Store(true)
	f.Recheck()
	if out := wait(t, first); !isUncertain(out) {
		t.Fatalf("the waiter got %+v", out)
	}
	for name, c := range map[string]*fsapi.Completion[fsapi.TransactionOutcome]{
		"status": f.GetStatus(f.identity(1)), "again": f.Execute(f.move()), "cancel": f.Cancel(f.identity(1)),
		"behind it": f.Execute(f.request(2, fsapi.Rename, one("d/f"), two("t/other"), txconformance.User, nil)),
	} {
		if out := wait(t, c); !isUncertain(out) {
			t.Errorf("%s: %+v", name, out)
		}
	}
	if done, _ := f.effect(before); done {
		t.Fatal("it was applied")
	}
	if err := f.Err(); err != nil {
		t.Fatalf("the service failed: %v", err)
	}
}

// The proof comes after all: then the outcome is what was proved, for everybody who asks.
func TestStuckAndProvedAfterAll(t *testing.T) {
	f, first, stuck := stuckTx(t)
	stuck.Store(true)
	f.Recheck()
	if out := wait(t, first); !isUncertain(out) {
		t.Fatalf("%+v", out)
	}
	f.release()
	for deadline := time.Now().Add(time.Minute); isUncertain(wait(t, f.GetStatus(f.identity(1)))); { // the barrier runs beside
		if time.Now().After(deadline) {
			t.Fatal("the proof does not come")
		}
		time.Sleep(time.Millisecond)
	}
	for name, c := range map[string]*fsapi.Completion[fsapi.TransactionOutcome]{"status": f.GetStatus(f.identity(1)), "again": f.Execute(f.move())} {
		if out := wait(t, c); out.State != fsapi.Committed {
			t.Errorf("%s: %+v", name, out)
		}
	}
}

// Nobody is Stuck: Recheck changes nothing.
func TestRecheckOfAHealthyHolder(t *testing.T) {
	f, first, _ := stuckTx(t)
	f.Recheck()
	if out := wait(t, f.GetStatus(f.identity(1))); out.State != fsapi.Pending {
		t.Fatalf("%+v", out)
	}
	f.release()
	if out := wait(t, first); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
}
