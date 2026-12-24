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
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// Attacks of the review of mb5-broker-end (REVIEW-mb5-authorizer.md, tenth part).

// Finding P2, closed: the clock goes back after a look and before EndExpired. Below the start of the operation, the broker ends it
// UNKNOWN at once, long before its 120 s. The run refuses afterwards, and it says what ended.
func TestAClockSetBackAfterTheLookEndsAnOperationAndItIsSaid(t *testing.T) {
	t.Parallel()
	e := newEnding(killedAs(t, saysWaits))
	e.onKey = func() { e.Advance(-time.Hour) }
	err := e.end()
	if !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), "behind the newest record") {
		t.Errorf("%v", err)
	}
	if out, _ := e.show(); !strings.Contains(out, "open        nothing") || e.sleeps != 0 {
		t.Errorf("%d waits\n%s", e.sleeps, out)
	}
	if strings.Count(e.out.String(), "ended UNKNOWN") != 1 {
		t.Errorf("not said, or not once:\n%s", &e.out)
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

// Finding P4, closed: guest 0 waits only for its operation to end UNKNOWN, and the exit of guest 1 waits for an Authorizer that
// nobody has built. The run ends the one, however long it waits, and leaves the other alone: its proof can still
// be made afterwards.
func TestOneExitKeepsNoOtherGuestDown(t *testing.T) {
	t.Parallel()
	for _, over := range []bool{true, false} {
		s, _ := both(t, saysMissing)
		e := newEnding(s)
		if over {
			e.Advance(time.Hour)
		}
		e.InventoryGone()
		for range 3 { // the next runs find nothing that they can end
			if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), "its proof is not stored") || !strings.Contains(err.Error(), "hfs-test1") {
				t.Errorf("over %v: %v", over, err)
			}
			e.Advance(time.Hour)
		}
		if n := strings.Count(e.out.String(), " ended "); n != 1 || e.opens != 1 || (e.sleeps == 0) != over {
			t.Errorf("over %v: %d locks, %d waits\n%s", over, e.opens, e.sleeps, &e.out)
		}
		if out, _ := e.show(); strings.Count(out, "\nopen  ") != 1 || !strings.Contains(out, saysMissing) {
			t.Errorf("over %v: guest 0 is not free, or the exit is gone\n%s", over, out)
		}
		e.InventoryBack()
		if res, err := e.open(-1).Submit(t.Context(), e.RequestOn(1, e.Old(1), 0x31)); completed(res, err) != nil {
			t.Errorf("over %v: the proof: %+v %v", over, res, err)
		}
		e.close()
	}
}

// Other obstacles of guest 1: a lost plan, and records that contradict each other. broker-show says how many
// a run would end, guest 0 is freed, and nothing about guest 1 changes.
func TestNoObstacleKeepsAnotherGuestDown(t *testing.T) {
	t.Parallel()
	guard := fencebroker.TombstonePath(fencebroker.NewStoreRig(t).VM(1))
	for name, c := range map[string]struct {
		change func(*ending)
		say    string
		shown  bool // broker-show has no plans file
	}{
		"lost plan": {func(e *ending) { e.plans[0].Run[1] ^= 1 }, "not approved", false},
		"contradicting records": {func(e *ending) {
			if err := errors.Join(os.Remove(filepath.Join(e.dir, guard)), os.Remove(filepath.Join(e.copyDir, guard))); err != nil {
				t.Error(err)
			}
		}, "has no tombstone", true},
	} {
		s, _ := both(t, saysProven)
		e := newEnding(s)
		c.change(e)
		if out, _ := e.show(); strings.Contains(out, "and end 1 of 2") != c.shown {
			t.Errorf("%s:\n%s", name, out)
		}
		if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), c.say) {
			t.Errorf("%s: %v", name, err)
		}
		if n := strings.Count(e.out.String(), "ended UNKNOWN"); n != 1 {
			t.Errorf("%s: %d ended\n%s", name, n, &e.out)
		}
		before := e.files()
		if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || e.files() != before || e.opens != 1 {
			t.Errorf("%s, once more: %v, %d locks", name, err, e.opens)
		}
	}
}

// Guest 1 has an operation that was accepted under another allowlist, or by a build with another policy. It stays as it is,
// and guest 0 is freed.
func TestAnotherAllowlistOfOneGuestKeepsNoOtherDown(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*codec.Request){
		"another allowlist": func(r *codec.Request) { r.AllowlistSHA256[0] ^= 1 },
		"another policy":    func(r *codec.Request) { r.PolicySHA256[0] ^= 1 },
	} {
		e := newEnding(killedAs(t, saysWaits))
		req, err := codec.DecodeRequest(e.RequestOn(1, e.Old(1), 9), codec.Form1)
		if err != nil {
			t.Fatal(err)
		}
		change(&req)
		raw, err := codec.EncodeRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		s, err := filestore.OpenCopiedUnprivileged(e.dir, e.copyDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(s.Put(fmt.Sprintf("ops/%x/request.bin", sha256.Sum256(raw)), raw), s.Close()); err != nil {
			t.Fatal(err)
		}
		if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
		if out, _ := e.show(); strings.Count(e.out.String(), "ended UNKNOWN") != 1 || strings.Count(out, "\nopen  ") != 1 || !strings.Contains(out, "no step stored") {
			t.Errorf("%s:\n%s\n%s", name, &e.out, out)
		}
	}
}

// The writes about one guest fail. That guest is left alone, the other one is still ended, and what failed is in the error.
func TestAFailureOfOneGuestIsNoneOfTheOther(t *testing.T) {
	t.Parallel()
	s, _ := both(t, saysProven)
	e := newEnding(s)
	d := sha256.Sum256(s.RequestOn(1, s.Old(1), 0x31))
	e.wrap = func(s fencebroker.Store) fencebroker.Store { return failing{s, fmt.Sprintf("ops/%x/state", d)} }
	if err := e.end(); !errors.Is(err, errKilled) || e.sleeps == 0 {
		t.Errorf("%d waits: %v", e.sleeps, err)
	}
	if out, _ := e.show(); strings.Count(e.out.String(), "ended UNKNOWN") != 1 || strings.Count(out, "\nopen  ") != 1 || !strings.Contains(out, saysProven) {
		t.Errorf("%s\n%s", &e.out, out)
	}
	e.wrap = nil
	if err := e.end(); err != nil || !strings.Contains(e.out.String(), "ended COMPLETED") {
		t.Errorf("the next run: %v\n%s", err, &e.out)
	}
}

// failing refuses each write of one name.
type failing struct {
	fencebroker.Store
	name string
}

func (f failing) Put(name string, data []byte) error {
	if name == f.name {
		return errKilled
	}
	return f.Store.Put(name, data)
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
