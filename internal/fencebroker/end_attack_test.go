package fencebroker_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// Attacks of the review of mb5-broker-end (REVIEW-mb5-authorizer.md, tenth part).

// Finding P2: the clock goes back after a look and before EndExpired. Below the start of the operation, the broker ends it
// UNKNOWN at once, long before its 120 s, and the run says only that it refuses: not that something ended.
// When this fails the gap is closed: turn it round.
func TestKnownGapAClockSetBackAfterTheLookEndsAnOperation(t *testing.T) {
	t.Parallel()
	e := newEnding(killedAs(t, saysWaits))
	e.onKey = func() { e.Advance(-time.Hour) }
	err := e.end()
	if !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), "behind the newest record") {
		t.Errorf("%v", err)
	}
	if out, _ := e.show(); !strings.Contains(out, "open        nothing") || e.sleeps != 0 {
		t.Errorf("the gap is closed: %d waits\n%s", e.sleeps, out)
	}
	if strings.Contains(e.out.String()+err.Error(), "UNKNOWN") {
		t.Errorf("it is said: the gap is closed\n%s%v", &e.out, err)
	}
	e.free("afterwards")
}

// The same moment with a smaller step: not below the start, so the broker does not see it, nothing ends, and the look
// after the call refuses.
func TestASmallStepBackAfterTheLookEndsNothing(t *testing.T) {
	t.Parallel()
	s := killedAs(t, saysWaits)
	s.Advance(time.Minute)
	e := newEnding(s)
	e.onKey = func() { e.Advance(-time.Second) }
	before := e.files()
	if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), "set back during the run") {
		t.Errorf("%v", err)
	}
	if e.files() != before {
		t.Error("something changed")
	}
}

// A stored proof is completed whatever the clock does in that moment, and it is good.
func TestAStoredProofSurvivesAnyClock(t *testing.T) {
	t.Parallel()
	for _, step := range []time.Duration{-time.Hour, time.Hour, -24 * 365 * time.Hour} {
		e := newEnding(killedAs(t, saysProven))
		e.onKey = func() { e.Advance(step) }
		err := e.end()
		if (step < 0) != errors.Is(err, brokerend.ErrRefused) {
			t.Errorf("%v: %v", step, err)
		}
		e.Advance(-step)
		if res, err := e.open(-1).Submit(t.Context(), e.Request()); completed(res, err) != nil || e.Verify(res) != nil {
			t.Errorf("%v: %+v %v", step, res, err)
		}
		e.close()
	}
}

// Finding P3: the clock is wrong by a year for that moment only. The start that the broker then stores is of next year, and
// no run ends anything of any guest until then; the flag that the text names is not built. When this fails the gap is
// closed: turn it round.
func TestKnownGapAClockAheadBlocksUntilItIsReached(t *testing.T) {
	t.Parallel()
	const year = 365 * 24 * time.Hour
	e := newEnding(killedAs(t, saysNoState))
	e.onKey = func() { e.Advance(year) }
	e.onSleep = func(int) { e.Advance(-year) }
	if err := e.end(); !errors.Is(err, brokerend.ErrRefused) {
		t.Fatal(err)
	}
	e.onKey, e.onSleep = nil, nil
	for range 5 {
		e.Advance(30 * 24 * time.Hour)
		e.refuses("months later", "behind the newest record")
	}
}

// puts notes the name of each write.
type puts struct {
	fencebroker.Store
	names *[]string
}

func (p puts) Put(name string, data []byte) error {
	*p.names = append(*p.names, name)
	return p.Store.Put(name, data)
}

// A run writes states and audit records and nothing else: no request, no tombstone, no proof, no ordinal. So there is no
// Submit, no grant and no revocation in it, from any state that a kill leaves.
func TestARunWritesOnlyStatesAndAudits(t *testing.T) {
	t.Parallel()
	allowed := regexp.MustCompile(`^(ops/[0-9a-f]{64}/state|audit/[0-9]{20}\.bin)$`)
	total := 0
	for left := range 14 {
		s, ok := killedAt(t, left, 0)
		if !ok {
			continue
		}
		e, names := newEnding(s), []string{}
		e.wrap = func(s fencebroker.Store) fencebroker.Store { return puts{s, &names} }
		stops := s.Stops()
		_ = e.end()
		for _, n := range names {
			if !allowed.MatchString(n) {
				t.Errorf("kill %d: %s", left, n)
			}
		}
		if s.Stops() != stops {
			t.Errorf("kill %d: a stop was sent", left)
		}
		total += len(names)
	}
	if total < 10 {
		t.Errorf("%d writes", total)
	}
}

// bothAt leaves two operations: one of guest 0 without an exit, and one of guest 1 whose broker was killed at put number left.
func bothAt(t *testing.T, left int) (*shown, bool) {
	t.Helper()
	s, ok := killedAt(t, 3, 0)
	if !ok {
		t.Fatal("not killed")
	}
	s.Host(false, 0)
	_, err := s.open(left).Submit(t.Context(), s.RequestOn(1, s.Old(1), 0x31))
	s.close()
	return s, err != nil
}

// both is a bothAt with an operation of guest 1 for which broker-show says say, and its number.
func both(t *testing.T, say string) (*shown, int) {
	t.Helper()
	for left := range 14 {
		if s, ok := bothAt(t, left); ok {
			if out, _ := s.show(); strings.Count(out, "\nopen  ") == 2 && strings.Contains(out, say) {
				return s, left
			}
		}
	}
	t.Fatalf("no kill leaves %q", say)
	return nil, 0
}

// Two guests at once, killed at each write: the stored proof is completed at the first call and the other operation waits
// for its time. Wherever the run is killed, broker-show can read the store, the next run ends the rest, and the proof is good.
func TestTwoGuestsAndAKillAtEachWrite(t *testing.T) {
	t.Parallel()
	kills := 0
	_, proven := both(t, saysProven)
	for left := range 7 {
		for _, after := range []bool{false, true} {
			s, _ := bothAt(t, proven)
			e := newEnding(s)
			name := fmt.Sprintf("kill %d, after %v", left, after)
			e.wrap = func(s fencebroker.Store) fencebroker.Store { return &killer{Store: s, left: left, after: after} }
			err := e.end()
			if err != nil {
				kills++
				if !errors.Is(err, errKilled) {
					t.Fatalf("%s: %v", name, err)
				}
			}
			out, _ := e.show()
			if strings.Contains(out, "FAIL") || strings.Contains(out, "would refuse") {
				t.Errorf("%s:\n%s", name, out)
			}
			e.wrap = nil
			if err := e.end(); err != nil {
				t.Errorf("%s: the next run: %v", name, err)
			}
			e.nothingOpen(name)
			if res, err := e.open(-1).Submit(t.Context(), e.RequestOn(1, e.Old(1), 0x31)); completed(res, err) != nil {
				t.Errorf("%s: the proof: %+v %v", name, res, err)
			}
			e.close()
		}
	}
	if kills < 8 {
		t.Errorf("%d kills", kills)
	}
}

// Finding P4: guest 0 waits only for its operation to end UNKNOWN, and the exit of guest 1 waits for an Authorizer that nobody
// has built. broker-end refuses for both, for as long as that lasts. EndExpired by itself ends the one and
// keeps the exit, whose proof can still be made afterwards. When this fails the gap is closed: turn it round.
func TestKnownGapOneExitKeepsAnotherGuestDown(t *testing.T) {
	t.Parallel()
	s, _ := both(t, saysMissing)
	e := newEnding(s)
	e.Advance(time.Hour)
	e.refuses("both", "its proof is not stored")
	e.InventoryGone()
	b := e.open(-1)
	if err := b.EndExpired(t.Context()); !errors.Is(err, fencebroker.ErrStopped) {
		t.Fatalf("one call: %v", err)
	}
	e.close()
	if out, _ := e.show(); strings.Count(out, "\nopen  ") != 1 || !strings.Contains(out, saysMissing) {
		t.Errorf("guest 0 is not free, or the exit is gone\n%s", out)
	}
	e.InventoryBack()
	if res, err := e.open(-1).Submit(t.Context(), e.RequestOn(1, e.Old(1), 0x31)); completed(res, err) != nil {
		t.Errorf("the proof: %+v %v", res, err)
	}
	e.close()
}

// Finding P5, closed: a damaged proof of an operation that was COMPLETED long ago refuses the launch of its own guest and of
// no other one. The operation names that file, so it is known to which guest it belongs. A damaged file that no such
// operation names refuses every guest.
func TestAnOldDamagedProofStopsOnlyItsGuest(t *testing.T) {
	t.Parallel()
	s := newShown(t)
	if err := completed(s.open(-1).Submit(t.Context(), s.Request())); err != nil {
		t.Fatal(err)
	}
	fresh := s.Fresh(1)
	if err := s.Authorize(fresh); err != nil {
		t.Fatal(err)
	}
	s.close()
	permit := func() (errs [2]error) {
		r, err := filestore.ReadUnprivileged(s.dir, s.copyDir)
		if err != nil {
			t.Fatal(err)
		}
		return [2]error{fencebroker.PermitLaunch(r, s.VM(0), fresh), fencebroker.PermitLaunch(r, s.VM(1), s.Old(1))}
	}
	if errs := permit(); errs != [2]error{} {
		t.Fatal(errs)
	}
	names, err := filepath.Glob(filepath.Join(s.dir, "attest", "*.bin"))
	if err != nil || len(names) != 1 {
		t.Fatal(names, err)
	}
	if err := os.WriteFile(names[0], []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if errs := permit(); !errors.Is(errs[0], fencebroker.ErrDamagedProof) || errs[1] != nil {
		t.Errorf("%v", errs)
	}
	before := s.files()
	b := s.open(-1)
	if _, err := b.Submit(t.Context(), s.RequestOn(0, fresh, 2)); !errors.Is(err, fencebroker.ErrDamagedProof) {
		t.Errorf("its guest: %v", err)
	}
	if s.files() != before {
		t.Error("a damaged proof was recorded")
	}
	if err := completed(b.Submit(t.Context(), s.RequestOn(1, s.Old(1), 3))); err != nil {
		t.Errorf("another guest: %v", err)
	}
	s.close()
	stray := filepath.Join(s.dir, fencebroker.AttestationPath(sha256.Sum256([]byte("a"))))
	if err := os.WriteFile(stray, []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, err := range permit() {
		if !errors.Is(err, fencebroker.ErrDamagedProof) {
			t.Errorf("a file that nobody names, guest %d: %v", i, err)
		}
	}
}

// Beside a broker that works and lets go: whenever a run gets the lock it ends what it finds, and else it refuses. It never
// takes a request away from the broker, and nothing is recorded as an incident.
func TestARunBesideAWorkingBroker(t *testing.T) {
	t.Parallel()
	s := newShown(t)
	launch, refused := s.Old(0), 0
	for n := range byte(5) {
		s.Host(false, 0)
		b := s.open(-1)
		for _, when := range []string{"before", "after"} {
			if err := newEnding(s).end(); err != nil { // nothing is open, so it asks for no lock
				t.Errorf("%s: %v", when, err)
			}
			if when == "before" {
				if err := completed(b.Submit(t.Context(), s.RequestOn(0, launch, n+1))); err != nil {
					t.Error(err)
				}
			}
		}
		launch = s.Fresh(n)
		if err := s.Authorize(launch); err != nil {
			t.Error(err)
		}
	}
	// Killed in the middle, but its process still holds the lock.
	if _, err := s.open(3).Submit(t.Context(), s.RequestOn(0, launch, 9)); err == nil {
		t.Fatal("not killed")
	}
	before := s.files()
	if err := newEnding(s).end(); errors.Is(err, filestore.ErrLocked) {
		refused++
	}
	if refused != 1 || s.files() != before {
		t.Errorf("%d refused", refused)
	}
	s.close()
	if err := newEnding(s).end(); err != nil {
		t.Error(err)
	}
}
