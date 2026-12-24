package fencebroker_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/brokershow"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	jr "git.buetow.org/homelabfs/internal/journal/record"
)

// ending is a run of broker-end over the files of a shown, with what a test does meanwhile.
type ending struct {
	*shown
	out                 bytes.Buffer
	plans               []fencebroker.Plan
	opens, keys, sleeps int
	synced              func() error
	onOpen              func()                                    // before the lock is taken
	onKey               func()                                    // under the lock, before the first call of EndExpired
	onSleep             func(n int)                               // after sleep number n
	wrap                func(fencebroker.Store) fencebroker.Store // around the locked store
}

func newEnding(s *shown) *ending {
	return &ending{shown: s, plans: s.Plans(), synced: func() error { return nil }}
}

func (e *ending) Now() time.Time { return e.StoreRig.Now() }
func (e *ending) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.Advance(d)
	if e.sleeps++; e.onSleep != nil {
		e.onSleep(e.sleeps)
	}
	return nil
}

type wrapped struct {
	fencebroker.Store
	close func() error
}

func (w wrapped) Close() error { return w.close() }

func (e *ending) end() error { return e.endWith(e.t.Context()) }
func (e *ending) endWith(ctx context.Context) error {
	return brokerend.Run{Out: &e.out, Clock: e, Synchronized: func() error { return e.synced() }, Plans: e.plans,
		Read: func() (fencebroker.Reader, error) { return filestore.ReadUnprivileged(e.dir, e.copyDir) },
		Open: func() (brokerend.Store, error) {
			if e.opens++; e.onOpen != nil {
				e.onOpen()
			}
			s, err := filestore.OpenCopiedUnprivileged(e.dir, e.copyDir)
			if err != nil {
				return nil, err
			}
			if e.wrap != nil {
				return wrapped{e.wrap(s), s.Close}, nil
			}
			return s, nil
		},
		Key: func() (ed25519.PrivateKey, error) {
			if e.keys++; e.onKey != nil {
				e.onKey()
			}
			return e.Key(), nil
		},
	}.End(ctx)
}

// refuses runs and fails unless it refuses, sends nothing, says why, changes nothing and lets go of the lock.
func (e *ending) refuses(what string, say ...string) {
	e.t.Helper()
	before, stops := e.files(), e.Stops()
	err := e.end()
	if !errors.Is(err, brokerend.ErrRefused) || e.Stops() != stops {
		e.t.Errorf("%s: %v", what, err)
		return
	}
	for _, s := range say {
		if !strings.Contains(err.Error(), s) {
			e.t.Errorf("%s: no %q in: %v", what, s, err)
		}
	}
	if e.files() != before {
		e.t.Errorf("%s: something changed", what)
	}
	e.free(what)
}

// free fails unless nobody holds the store.
func (e *ending) free(what string) {
	e.t.Helper()
	x, err := filestore.ExcludeUnprivileged(e.dir, e.copyDir)
	if err != nil {
		e.t.Errorf("%s: the lock is not free: %v", what, err)
		return
	}
	if err := x.Close(); err != nil {
		e.t.Error(err)
	}
}

func (e *ending) nothingOpen(what string) {
	e.t.Helper()
	if out, err := e.show(); err != nil || !strings.Contains(out, "open        nothing") {
		e.t.Errorf("%s: %v\n%s", what, err, out)
	}
}

// killedAt is a store whose broker was killed at put number left of a stop, later ago; false if there is no such put.
func killedAt(t *testing.T, left int, later time.Duration) (*shown, bool) {
	t.Helper()
	s := newShown(t)
	_, err := s.open(left).Submit(t.Context(), s.Request())
	s.close()
	s.Advance(later)
	return s, err != nil
}

// killedAs is a store of killedAt of which broker-show says say.
func killedAs(t *testing.T, say string) *shown {
	t.Helper()
	for left := range 14 {
		if s, ok := killedAt(t, left, 0); ok {
			if out, _ := s.show(); strings.Contains(out, say) {
				return s
			}
		}
	}
	t.Fatalf("no kill leaves %q", say)
	return nil
}

const (
	saysProven  = "only the last step is missing"
	saysMissing = "its proof is missing"
	saysNoState = "stores its start"
	saysWaits   = "waits for the rest of its time"
)

// A broker is killed at each write of a stop. broker-end then refuses exactly if broker-show says that a run would, and
// else ends everything: nothing is sent, nobody is asked, and nothing ends before its 120 s.
func TestEndDoesWhatShowSays(t *testing.T) {
	t.Parallel()
	met := map[string]int{}
	for left := range 14 {
		for _, later := range []time.Duration{0, fencebroker.TotalBudget - time.Second, fencebroker.TotalBudget, -time.Hour} {
			s, ok := killedAt(t, left, later)
			if !ok {
				continue
			}
			e, name := newEnding(s), fmt.Sprintf("kill %d, %v later", left, later)
			out, _ := s.show()
			if strings.Contains(out, "a run       would refuse to start") {
				met["refused"]++
				e.refuses(name)
				if e.opens+e.keys != 0 {
					t.Errorf("%s: the lock or the key was taken", name)
				}
				continue
			}
			s.InventoryGone()
			stops, before := s.Stops(), s.Now()
			if err := e.end(); err != nil {
				t.Errorf("%s: %v\n%s", name, err, out)
				continue
			}
			e.nothingOpen(name)
			e.free(name)
			took, want := s.Now().Sub(before), time.Duration(0)
			switch {
			case strings.Contains(out, saysWaits):
				met["waited"]++
				want = fencebroker.TotalBudget - later
			case strings.Contains(out, saysNoState):
				met["no state"]++
				want = fencebroker.TotalBudget
			case strings.Contains(out, saysProven):
				met["proven"]++
				if res, err := s.open(-1).Submit(t.Context(), s.Request()); completed(res, err) != nil || s.Verify(res) != nil {
					t.Errorf("%s: the proof: %+v %v", name, res, err)
				}
				s.close()
			case strings.Contains(out, "open        nothing"):
				met["nothing"]++
				if e.opens+e.keys != 0 {
					t.Errorf("%s: the lock or the key was taken for nothing", name)
				}
			default:
				met["over"]++
			}
			if took < want || took >= want+10*time.Second || s.Stops() != stops {
				t.Errorf("%s: %v, want %v; %d stops", name, took, want, s.Stops()-stops)
			}
		}
	}
	for _, k := range []string{"refused", "waited", "no state", "proven", "nothing", "over"} {
		if met[k] == 0 {
			t.Errorf("never met: %s in %v", k, met)
		}
	}
}

// broker-end itself is killed before and after each of its writes. The next run ends what is left, once, and the
// records agree at each time.
func TestEndIsKilledAtEachWrite(t *testing.T) {
	t.Parallel()
	for _, say := range []string{saysNoState, saysWaits, saysProven} {
		kills := 0
		for left := 0; ; left++ {
			again := false
			for _, after := range []bool{false, true} {
				s := killedAs(t, say)
				name := fmt.Sprintf("%s: kill %d, after %v", say, left, after)
				e := newEnding(s)
				e.wrap = func(s fencebroker.Store) fencebroker.Store { return &killer{Store: s, left: left, after: after} }
				stops := s.Stops()
				if err := e.end(); err == nil {
					continue // no write left to kill
				} else if !errors.Is(err, errKilled) {
					t.Fatalf("%s: %v", name, err)
				}
				again = true
				kills++
				e.free(name)
				if out, err := s.show(); err != nil && !errors.Is(err, brokershow.StatusOpen) {
					t.Errorf("%s: %v\n%s", name, err, out)
				}
				e.wrap = nil
				if err := e.end(); err != nil {
					t.Errorf("%s: the next run: %v", name, err)
				}
				e.nothingOpen(name)
				if s.Stops() != stops {
					t.Errorf("%s: something was sent", name)
				}
				if res, err := s.open(-1).Submit(t.Context(), s.Request()); err != nil || (res.Outcome == fencebroker.Completed) != (say == saysProven) {
					t.Errorf("%s: %+v %v", name, res, err)
				}
				s.close()
			}
			if !again {
				break
			}
		}
		if kills < 4 { // a state and its audit record, before and after
			t.Errorf("%s: %d kills", say, kills)
		}
	}
}

// While a run waits, a second one, a launch guard and any other broker are refused and change nothing, and
// broker-show still answers. Afterwards the store is free.
func TestTwoRunsAndAGuardAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnding(killedAs(t, saysWaits))
	seen := 0
	e.onSleep = func(int) {
		seen++
		second := newEnding(e.shown)
		before := e.files()
		if err := second.end(); !errors.Is(err, filestore.ErrLocked) || !errors.Is(err, brokerend.ErrRefused) || second.keys != 0 {
			t.Errorf("a second run: %v, %d keys", err, second.keys)
		}
		if _, err := filestore.ExcludeUnprivileged(e.dir, e.copyDir); !errors.Is(err, filestore.ErrLocked) {
			t.Errorf("a guard: %v", err)
		}
		if out, err := e.show(); !errors.Is(err, brokershow.StatusOpen) {
			t.Errorf("a look: %v\n%s", err, out)
		}
		if e.files() != before {
			t.Error("something changed")
		}
	}
	if err := e.end(); err != nil || seen < 10 {
		t.Errorf("%d looks: %v", seen, err)
	}
	e.nothingOpen("at the end")
	e.free("at the end")

	// The other way round: a guard that holds the store keeps the run out.
	e = newEnding(killedAs(t, saysWaits))
	x, err := filestore.ExcludeUnprivileged(e.dir, e.copyDir)
	if err != nil {
		t.Fatal(err)
	}
	before := e.files()
	if err := e.end(); !errors.Is(err, filestore.ErrLocked) || e.keys != 0 || e.files() != before {
		t.Errorf("beside a guard: %v", err)
	}
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
}

// The clock: not synchronized or behind the records at the start, under the lock and during the run, or set back during
// the run. It refuses each time and ends nothing, and with the clock right again the next run ends it.
func TestEndRefusesABadClock(t *testing.T) {
	t.Parallel()
	bad := errors.New("not synchronized")
	calls := 0
	after := func(n int) func(*ending) {
		return func(e *ending) {
			calls = 0
			e.synced = func() error {
				if calls++; calls > n {
					return bad
				}
				return nil
			}
		}
	}
	for _, c := range []struct {
		name  string
		say   string
		opens int
		back  time.Duration // how far the clock went back in all
		set   func(*ending)
	}{
		{"not synchronized", "not synchronized", 0, 0, after(0)},
		{"not under the lock", "not synchronized", 1, 0, after(1)},
		{"not after the first call", "not synchronized", 1, 0, after(2)},
		{"not during the run", "not synchronized", 1, 0, after(5)},
		{"behind", "behind the newest record", 0, time.Hour, func(e *ending) { e.Advance(-time.Hour) }},
		{"behind under the lock", "behind the newest record", 1, time.Hour, func(e *ending) { e.onOpen = func() { e.Advance(-time.Hour) } }},
		{"behind during the run", "behind the newest record", 1, time.Hour, func(e *ending) {
			e.onSleep = func(n int) {
				if n == 3 {
					e.Advance(-time.Hour)
				}
			}
		}},
		{"set back, not behind", "set back during the run", 1, 15 * time.Second, func(e *ending) {
			e.onSleep = func(n int) {
				if n == 3 {
					e.Advance(-15 * time.Second)
				}
			}
		}},
	} {
		e := newEnding(killedAs(t, saysWaits))
		c.set(e)
		e.refuses(c.name, c.say)
		if e.opens != c.opens {
			t.Errorf("%s: %d locks", c.name, e.opens)
		}
		if out, _ := e.show(); !strings.Contains(out, "STOPPING") && !strings.Contains(out, "GUARDED") && !strings.Contains(out, "ACCEPTED") {
			t.Errorf("%s: not open any more\n%s", c.name, out)
		}
		e.Advance(c.back)
		again := newEnding(e.shown)
		if err := again.end(); err != nil {
			t.Errorf("%s: afterwards: %v", c.name, err)
		}
	}
}

// A recorded exit without a stored proof comes between step 2 and the lock. The run refuses under the lock and
// makes no broker, so its 120 s do not begin: long after it, the exit still gets its proof.
func TestAnExitThatComesBeforeTheLock(t *testing.T) {
	t.Parallel()
	// goOn is another broker that goes on with the stop and is killed at put number left.
	goOn := func(s *shown, left int) bool {
		_, _ = s.open(left).Submit(t.Context(), s.Request())
		s.close()
		out, _ := s.show()
		return strings.Contains(out, saysMissing)
	}
	left := 0
	for ; left < 14 && !goOn(killedAs(t, saysWaits), left); left++ {
	}
	e := newEnding(killedAs(t, saysWaits))
	e.onOpen = func() {
		if !goOn(e.shown, left) {
			t.Error("no exit came")
		}
	}
	if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), "its proof is not stored") || e.opens != 1 || e.keys != 0 || e.sleeps != 0 {
		t.Errorf("%v: %d locks, %d keys", err, e.opens, e.keys)
	}
	e.onOpen = nil
	for range 3 {
		e.Advance(time.Hour)
		e.refuses("the exit before the lock", "its proof is not stored")
	}
	if e.opens != 1 {
		t.Errorf("%d locks", e.opens)
	}
	if err := completed(e.shown.open(-1).Submit(t.Context(), e.Request())); err != nil {
		t.Errorf("the proof is lost: %v", err)
	}
	e.close()
}

// The stored proof disappears after the last look and before EndExpired. The broker asks for the inventory, gets no
// answer, and the run ends at once with the exit still open.
func TestAProofThatDisappearsIsNotGivenUp(t *testing.T) {
	t.Parallel()
	e := newEnding(killedAs(t, saysProven))
	names, err := filepath.Glob(filepath.Join(e.dir, "attest", "*.bin"))
	if err != nil || len(names) != 1 {
		t.Fatal(names, err)
	}
	aside := filepath.Join(t.TempDir(), "proof")
	e.onKey = func() {
		if err := os.Rename(names[0], aside); err != nil {
			t.Error(err)
		}
	}
	if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), "asked for a guest, an inventory") || e.sleeps != 0 {
		t.Errorf("%d waits: %v", e.sleeps, err)
	}
	if out, _ := e.show(); !strings.Contains(out, saysMissing) {
		t.Errorf("the exit is gone\n%s", out)
	}
	if err := os.Rename(aside, names[0]); err != nil {
		t.Fatal(err)
	}
	e.onKey = nil
	if err := e.end(); err != nil {
		t.Errorf("with the proof back: %v", err)
	}
	e.nothingOpen("with the proof back")
}

// Plans: a stored proof needs its own one, and what has no recorded exit any one. A plan that a broker would not take is
// refused before the lock.
func TestEndNeedsThePlanOfAnExit(t *testing.T) {
	t.Parallel()
	other := func(p fencebroker.Plan) []fencebroker.Plan {
		p.Run = jr.UUID{0: 1, 15: 1}
		return []fencebroker.Plan{p}
	}
	e := newEnding(killedAs(t, saysProven))
	own := e.plans
	digest := own[0]
	digest.PlanSHA256[0] ^= 1
	unknown := own[0]
	unknown.Targets = []fencebroker.PlanTarget{{VM: jr.UUID{1}, Collateral: unknown.Targets[0].Collateral}}
	for name, plans := range map[string][]fencebroker.Plan{"lost": other(own[0]), "another digest": {digest}, "none": nil, "a guest that is not enrolled": {unknown}} {
		e.plans = plans
		e.refuses(name)
	}
	if e.opens != 0 {
		t.Errorf("%d locks", e.opens)
	}
	e.plans = append(other(own[0]), own...)
	if err := e.end(); err != nil {
		t.Error(err)
	}
	e = newEnding(killedAs(t, saysWaits))
	for name, plans := range map[string][]fencebroker.Plan{"no exit, no plan": nil, "no exit, a guest that is not enrolled": {unknown}} {
		e.plans = plans
		e.refuses(name)
	}
	if e.opens != 0 {
		t.Errorf("no exit: %d locks", e.opens)
	}
	e.plans = other(own[0])
	if err := e.end(); err != nil {
		t.Errorf("no exit, any plan: %v", err)
	}
	e.nothingOpen("no exit, any plan")
}

// Another allowlist, records that contradict each other, a damaged proof, and a store and a copy that differ, each before
// the start and between step 2 and the lock.
func TestEndRefusesABadStore(t *testing.T) {
	t.Parallel()
	guard := fencebroker.TombstonePath(fencebroker.NewStoreRig(t).VM(0))
	remove := func(s *shown, dirs ...string) {
		for _, d := range dirs {
			if err := os.Remove(filepath.Join(d, guard)); err != nil {
				s.t.Error(err)
			}
		}
	}
	for name, c := range map[string]struct {
		change func(*shown)
		say    string
	}{
		"another allowlist": {func(s *shown) { s.otherAllowlist(func(a *codec.Allowlist) { a.HostKeySHA256 = jr.Hash{0xee} }) }, "another allowlist"},
		"no tombstone":      {func(s *shown) { remove(s, s.dir, s.copyDir) }, "hfs-test0"},
		"copy differs":      {func(s *shown) { remove(s, s.copyDir) }, "store-check"},
		"damaged proof": {func(s *shown) {
			names, err := filepath.Glob(filepath.Join(s.dir, "attest", "*.bin"))
			if err != nil || len(names) != 1 {
				s.t.Error(names, err)
				return
			}
			if err := os.WriteFile(names[0], []byte("x"), 0o600); err != nil {
				s.t.Error(err)
			}
		}, "proof"},
	} {
		e := newEnding(killedAs(t, saysProven))
		e.onOpen = func() { c.change(e.shown) }
		if err := e.end(); !errors.Is(err, brokerend.ErrRefused) || !strings.Contains(err.Error(), c.say) || e.opens != 1 || e.keys != 0 {
			t.Errorf("%s, before the lock: %v, %d keys", name, err, e.keys)
		}
		e.onOpen = nil
		e.refuses(name, c.say)
		if e.opens != 1 {
			t.Errorf("%s: %d locks", name, e.opens)
		}
	}
}

// Somebody ends the run while it waits. The operation stays open, the lock is free, and the next run goes on.
func TestEndIsInterrupted(t *testing.T) {
	t.Parallel()
	e := newEnding(killedAs(t, saysWaits))
	ctx, cancel := context.WithCancel(t.Context())
	e.onSleep = func(n int) {
		if n == 3 {
			cancel()
		}
	}
	if err := e.endWith(ctx); !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "the next run goes on") {
		t.Error(err)
	}
	e.free("interrupted")
	e.onSleep = nil
	if err := e.end(); err != nil {
		t.Error(err)
	}
	e.nothingOpen("the next run")
}
