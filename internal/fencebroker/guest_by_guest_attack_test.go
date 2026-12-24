package fencebroker_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// Attacks of the review of broker-end guest by guest (REVIEW-mb5-authorizer.md, eleventh part).

// accept stores one more request, as a broker that checks no conflict and is killed directly after it.
func (e *ending) accept(raw []byte) {
	e.t.Helper()
	s, err := filestore.OpenCopiedUnprivileged(e.dir, e.copyDir)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := errors.Join(s.Put(fmt.Sprintf("ops/%x/request.bin", sha256.Sum256(raw)), raw), s.Close()); err != nil {
		e.t.Fatal(err)
	}
}

// Finding Q1: one guest has a recorded exit without a proof and a second open operation. No broker of today accepts that, but the
// records pass every check. The look leaves the exit alone and takes the other one, and EndExpiredOf goes by guest, so
// it reaches the exit all the same. With a clock that goes back in that moment its proof is lost. When this
// fails the gap is closed: turn it round.
func TestKnownGapASecondOperationReachesTheExit(t *testing.T) {
	t.Parallel()
	for _, back := range []time.Duration{0, -time.Hour} {
		e := newEnding(killedAs(t, saysMissing))
		e.accept(e.RequestOn(0, e.Old(0), 0x77))
		if out, err := e.show(); strings.Contains(out, "FAIL") || !strings.Contains(out, "end 1 of 2") {
			t.Fatalf("%v\n%s", err, out)
		}
		e.InventoryGone()
		e.onKey = func() { e.Advance(back) }
		err := e.end()
		if !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), "asked for a guest, an inventory") {
			t.Errorf("%v: the exit was not reached, the gap is closed: %v", back, err)
		}
		if out, _ := e.show(); strings.Contains(out, saysMissing) != (back == 0) {
			t.Errorf("%v: the gap is closed\n%s", back, out)
		}
	}
}

// While one guest waits, the recorded exit of another is there all the time, and the clock does everything it can between a
// look and a call. The exit is not touched: not a byte of its operation changes, and its proof can still be made.
func TestNoClockReachesTheExitOfAnotherGuest(t *testing.T) {
	t.Parallel()
	_, left := both(t, saysMissing)
	for _, step := range []time.Duration{-time.Hour, time.Hour, 24 * time.Hour, -24 * time.Hour} {
		for _, when := range []int{0, 1, 5} { // in the first call, or after a wait
			s, _ := bothAt(t, left)
			e := newEnding(s)
			raw := s.RequestOn(1, s.Old(1), 0x31)
			op := filepath.Join(s.dir, fmt.Sprintf("ops/%x", sha256.Sum256(raw)))
			before := tree(t, op)
			name := fmt.Sprintf("%v at %d", step, when)
			e.InventoryGone()
			if when == 0 {
				e.onKey = func() { e.Advance(step) }
			} else {
				e.onSleep = func(n int) {
					if n == when {
						e.Advance(step)
					}
				}
			}
			if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || strings.Contains(err.Error(), "asked for a guest") {
				t.Errorf("%s: %v", name, err)
			}
			if tree(t, op) != before {
				t.Errorf("%s: the exit was touched", name)
			}
			if step < 0 {
				e.Advance(-step)
			}
			e.InventoryBack()
			if res, err := e.open(-1).Submit(t.Context(), raw); completed(res, err) != nil {
				t.Errorf("%s: the proof: %+v %v", name, res, err)
			}
			e.close()
		}
	}
}

// failingOnce refuses put number left and goes on.
type failingOnce struct {
	fencebroker.Store
	left *int
}

func (f failingOnce) Put(name string, data []byte) error {
	if *f.left--; *f.left == -1 {
		return errKilled
	}
	return f.Store.Put(name, data)
}

// One write of the run fails, whichever it is, and the store goes on. The guest of that write is named and the other one is still
// ended, after its whole time; what ended is said once, and the next run ends the rest. A stop is never counted twice.
func TestOneFailedWriteWhileAnotherGuestWaits(t *testing.T) {
	t.Parallel()
	_, proven := both(t, saysProven)
	failures := 0
	for n := range 5 {
		s, _ := bothAt(t, proven)
		e := newEnding(s)
		left, from := n, e.Now()
		e.wrap = func(s fencebroker.Store) fencebroker.Store { return failingOnce{s, &left} }
		err := e.end()
		if left >= 0 {
			if err != nil {
				t.Errorf("write %d: no failure: %v", n, err)
			}
			continue
		}
		failures++
		if !errors.Is(err, errKilled) || !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), "hfs-test") {
			t.Errorf("write %d: %v", n, err)
		}
		if took := e.Now().Sub(from); took < fencebroker.TotalBudget-time.Second {
			t.Errorf("write %d: the waiting guest had only %v", n, took)
		}
		e.wrap = nil
		if err := e.end(); err != nil {
			t.Errorf("write %d: the next run: %v", n, err)
		}
		e.nothingOpen(fmt.Sprintf("write %d", n))
		if out := e.out.String(); strings.Count(out, "ended UNKNOWN") != 1 || strings.Count(out, "ended COMPLETED") != 1 {
			t.Errorf("write %d:\n%s", n, out)
		}
		if res, err := e.open(-1).Submit(t.Context(), s.RequestOn(1, s.Old(1), 0x31)); completed(res, err) != nil {
			t.Errorf("write %d: the proof: %+v %v", n, res, err)
		}
		e.close()
	}
	if failures < 4 {
		t.Errorf("%d failures", failures)
	}
}

// The proof of a recorded exit is damaged, and no COMPLETED operation names it. It refuses for every guest, so the run ends nothing,
// though another guest is over; with the bytes back both end.
func TestADamagedProofNobodyNamesStopsTheRun(t *testing.T) {
	t.Parallel()
	s, _ := both(t, saysProven)
	names, err := filepath.Glob(filepath.Join(s.dir, "attest", "*.bin"))
	if err != nil || len(names) != 1 {
		t.Fatal(names, err)
	}
	good, err := os.ReadFile(names[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(names[0], good[1:], 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnding(s)
	e.Advance(time.Hour)
	e.refuses("damaged", "are damaged", "hfs-test0", "hfs-test1", "hfs-test2")
	if out, _ := e.show(); strings.Count(out, " FAIL: ") != 3 || !strings.Contains(out, "would refuse to start") {
		t.Errorf("%s", out)
	}
	if err := os.WriteFile(names[0], good, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.end(); err != nil {
		t.Error(err)
	}
	e.nothingOpen("with the bytes back")
}
