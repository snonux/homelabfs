package fencebroker_test

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	jr "git.buetow.org/homelabfs/internal/journal/record"
)

// machine is boot n of a machine.
func machine(host, n byte) fencebroker.Kernel {
	return fencebroker.Kernel{Host: jr.Hash{host}, Boot: jr.UUID{9, n}}
}

// rebooter is an asker whose broker runs on a machine that can start again. No guest is fenced at first.
type rebooter struct {
	*asker
	cold, later bool // what its questions take
}

func newRebooter(t *testing.T) *rebooter {
	t.Helper()
	r := &rebooter{asker: newAsker(t), cold: true}
	r.boots(machine(1, 1))
	return r
}

// boots is the start of the machine, or a broker process on another one.
func (r *rebooter) boots(k fencebroker.Kernel) {
	r.Machine(k)
	r.start(&lifeline{left: -1})
}

func (r *rebooter) starts(l codec.NodeLaunch) {
	r.t.Helper()
	if err := r.b.RecordStart(r.VM(0), l); err != nil {
		r.t.Fatal(err)
	}
}

// ended asks about l, with an inventory that looked at the guest in seen.
func (r *rebooter) ended(l, seen codec.NodeLaunch) (codec.RecordedStop, error) {
	r.t.Helper()
	r.Present(seen)
	if l == seen {
		r.Present(seen, r.Views()...)
	}
	q := r.question(l)
	q.HostBoot, q.LaterStart = r.cold, r.later
	answer, err := r.b.RecordedStop(r.t.Context(), q)
	if err != nil {
		if answer != nil {
			r.t.Error("an answer beside an error")
		}
		return codec.RecordedStop{}, err
	}
	s, err := r.verify(q, answer)
	if err != nil {
		r.t.Fatal("the node refuses it:", err)
	}
	return s, nil
}

func (r *rebooter) proves(what string, l, seen codec.NodeLaunch, ran, now fencebroker.Kernel) codec.RecordedStop {
	r.t.Helper()
	s, err := r.ended(l, seen)
	if err != nil || s.Succession.Ran != ran.Boot || s.Succession.Now != now.Boot || s.Succession.Host != now.Host || s.Proof != (jr.Hash{}) {
		r.t.Fatalf("%s: %+v, %v", what, s.Succession, err)
	}
	r.floor = s.Floor()
	return s
}

func (r *rebooter) denies(what string, l, seen codec.NodeLaunch, want error, says string) {
	r.t.Helper()
	if s, err := r.ended(l, seen); !errors.Is(err, want) || !strings.Contains(err.Error(), says) {
		r.t.Errorf("%s: %+v, %v, want %v with %q", what, s.Succession, err, want, says)
	}
}

// The case it is made for: a guest that was never fenced, a power cut that nobody saw, and a new launch of it in the next boot. The first
// launch is over, in every later boot too, and the present one never is.
func TestARestartOfTheHostEndsALaunch(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	old, next := r.Old(0), r.Fresh(1)
	r.starts(old)
	r.denies("in its own boot", old, old, fencebroker.ErrNotFound, "present boot")
	r.boots(machine(1, 2))
	r.proves("before anything starts", old, old, machine(1, 1), machine(1, 2))
	r.starts(next)
	r.proves("beside the next launch", old, next, machine(1, 1), machine(1, 2))
	r.denies("the launch that runs", next, next, fencebroker.ErrNotFound, "present boot")
	r.boots(machine(1, 3))
	r.proves("a boot later", old, next, machine(1, 1), machine(1, 3))
	r.proves("and the second one", next, next, machine(1, 2), machine(1, 3))
	if r.Stops() != 0 {
		t.Error("a guest was stopped")
	}
}

// Two launches of a guest in one boot of the host: neither is over in it, whatever came after, and both are in the next.
func TestTwoLaunchesInOneBoot(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	first, second := r.Old(0), r.Fresh(1)
	r.starts(first)
	r.starts(second)
	r.denies("the first", first, second, fencebroker.ErrNotFound, "present boot")
	r.denies("the second", second, second, fencebroker.ErrNotFound, "present boot")
	r.boots(machine(1, 2))
	r.proves("the first", first, second, machine(1, 1), machine(1, 2))
	r.proves("the second", second, second, machine(1, 1), machine(1, 2))
	r.denies("with a look from before the second", second, first, fencebroker.ErrCollateral, "started last")
}

// Without the question for it the broker says what it always said, and signs nothing new.
func TestOnlyAColdStartIsToldOfARestart(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	r.starts(r.Old(0))
	r.boots(machine(1, 2))
	r.refused("not asked for", r.Old(0), fencebroker.ErrNotFound)
}

// Nothing is proven where a fact is missing: no record, as in a store of an older guard, another machine, a kernel that says nothing or
// something else than the broker was started for, an incident since, and an operation that is open.
func TestNoEndWithoutEachFact(t *testing.T) {
	t.Parallel()
	errKernel := errors.New("no such sysctl")
	for name, c := range map[string]struct {
		do   func(*rebooter)
		want error
		says string
	}{
		"no record of the start": {func(r *rebooter) { r.boots(machine(1, 2)) }, fencebroker.ErrNotFound, "no start of launch"},
		"another machine":        {func(r *rebooter) { r.starts(r.Old(0)); r.boots(machine(2, 2)) }, fencebroker.ErrHistory, "another machine"},
		"the kernel says nothing": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.Machine(machine(1, 2))
			r.Says(func() (fencebroker.Kernel, error) { return fencebroker.Kernel{}, errKernel })
			r.start(&lifeline{left: -1})
		}, errKernel, ""},
		"a broker that was made for another boot": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.Says(func() (fencebroker.Kernel, error) { return machine(1, 2), nil })
			r.start(&lifeline{left: -1})
		}, fencebroker.ErrConfig, "was started for boot"},
		"nobody asks the kernel": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.Machine(machine(1, 2))
			r.Says(nil)
			r.start(&lifeline{left: -1})
		}, fencebroker.ErrNotFound, "does not ask the kernel"},
		"an incident since": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.put(fencebroker.PutIncident(r.store, r.VM(0)))
			r.boots(machine(1, 2))
		}, fencebroker.ErrIncident, "after the start"},
		"an open operation": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.start(&lifeline{left: 5})
			_, _ = r.b.Submit(r.t.Context(), r.Request())
			r.boots(machine(1, 2))
		}, fencebroker.ErrConflict, "open operation"},
		"the launch in another guest": {func(r *rebooter) {
			r.put(fencebroker.PutStart(r.store, r.VM(1), r.Old(0), machine(1, 1)))
			r.boots(machine(1, 2))
		}, fencebroker.ErrHistory, "another one"},
		"one launch in two boots": {func(r *rebooter) {
			r.starts(r.Old(0))
			r.put(fencebroker.PutStart(r.store, r.VM(0), r.Old(0), machine(1, 2)))
			r.boots(machine(1, 3))
		}, fencebroker.ErrHistory, "another one"},
		"only another launch with its incarnation": {func(r *rebooter) {
			l := r.Fresh(1)
			l.Incarnation = r.Old(0).Incarnation
			r.starts(l)
			r.boots(machine(1, 2))
		}, fencebroker.ErrHistory, "another one"},
		"a proof of its stop that is lost": {func(r *rebooter) {
			r.starts(r.Old(0))
			ref := r.stop(r.Old(0), 1).Ref
			r.store.(*fencebroker.MemStore).Delete(fencebroker.AttestationPath(ref))
			r.boots(machine(1, 2))
		}, fencebroker.ErrIncident, "is missing"},
		"another launch with its incarnation": {func(r *rebooter) {
			r.starts(r.Old(0))
			l := r.Fresh(1)
			l.Incarnation = r.Old(0).Incarnation
			r.put(fencebroker.PutStart(r.store, r.VM(0), l, machine(1, 1)))
			r.boots(machine(1, 2))
		}, fencebroker.ErrHistory, "another one"},
	} {
		r := newRebooter(t)
		c.do(r)
		r.denies(name, r.Old(0), r.Old(0), c.want, c.says)
	}
}

// The host is asked last before the answer is signed, and each word of it counts. A guest that is there is right only if the guard started one in this
// boot. A permit or an open configuration is right never, also beside a guest that is.
func TestTheHostHasToShowThatTheGuestIsGone(t *testing.T) {
	t.Parallel()
	errHost := errors.New("no way to the host")
	type standing = fencebroker.Standing
	word := func(f func(*standing)) func(standing) (standing, error) {
		return func(s standing) (standing, error) { f(&s); return s, nil }
	}
	for name, c := range map[string]struct {
		do     func(*rebooter)
		always bool // also beside a start in this boot
		says   string
	}{
		"nothing at all":       {func(r *rebooter) { r.Stands(word(func(s *standing) { *s = standing{} })) }, true, "boot"},
		"another boot":         {func(r *rebooter) { r.Stands(word(func(s *standing) { s.HostBoot = machine(1, 1).Boot })) }, true, "is of boot"},
		"a permit":             {func(r *rebooter) { r.Stands(word(func(s *standing) { s.NoPermit = false })) }, true, "permit"},
		"an open guest":        {func(r *rebooter) { r.Stands(word(func(s *standing) { s.Closed = false })) }, true, "not closed"},
		"a process":            {func(r *rebooter) { r.Stands(word(func(s *standing) { s.NoProcess = false })) }, false, "went round"},
		"a vmm context":        {func(r *rebooter) { r.Stands(word(func(s *standing) { s.NoContext = false })) }, false, "went round"},
		"a guest":              {func(r *rebooter) { r.Runs(0, true) }, false, "went round"},
		"no answer":            {func(r *rebooter) { r.Stands(func(standing) (standing, error) { return standing{}, errHost }) }, true, errHost.Error()},
		"a late answer":        {func(r *rebooter) { r.Slow(fencebroker.RPCBudget + 1) }, true, "after its time"},
		"a clock set back":     {func(r *rebooter) { r.Slow(-1) }, true, "went back"},
		"a host with no words": {func(r *rebooter) { r.Mute(); r.start(&lifeline{left: -1}) }, true, "cannot be asked"},
	} {
		r := newRebooter(t)
		old, next := r.Old(0), r.Fresh(1)
		r.starts(old)
		r.boots(machine(1, 2))
		c.do(r)
		r.denies(name, old, old, fencebroker.ErrStanding, c.says)
		r.starts(next)
		if c.always {
			r.denies(name+", beside a start", old, next, fencebroker.ErrStanding, c.says)
			continue
		}
		r.proves(name+", beside a start", old, next, machine(1, 1), machine(1, 2))
	}
}

// Another guest is no reason, and nobody asks a host for a recorded stop or for what is refused anyway.
func TestTheHostIsAskedOnlyForARestart(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	old := r.Old(0)
	r.starts(old)
	r.denies("in its own boot", old, old, fencebroker.ErrNotFound, "present boot")
	r.boots(machine(1, 2))
	r.denies("an old look", old, r.Fresh(2), fencebroker.ErrCollateral, "started last")
	if r.Looks() != 0 {
		t.Fatal("asked", r.Looks())
	}
	r.Runs(1, true)
	r.proves("beside another guest", old, old, machine(1, 1), machine(1, 2))
	if r.Looks() != 1 {
		t.Fatal("asked", r.Looks())
	}
	r.stop(old, 1)
	r.Runs(0, true) // a recorded stop rests on what was seen at the stop
	if s, err := r.ended(old, old); err != nil || s.Proof == (jr.Hash{}) || r.Looks() != 1 {
		t.Errorf("%+v, %v, asked %d", s, err, r.Looks())
	}
}

func (r *rebooter) put(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// A launch belongs to one boot of one machine: its identities start nothing in another one, also under a grant that still stands. So one
// store that was put back can never make a guest that runs look like one of an earlier boot.
func TestALaunchStartsInOneBootOnly(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	old := r.Old(0)
	r.starts(old)
	r.starts(old) // a start that failed is made again
	for _, k := range []fencebroker.Kernel{machine(1, 2), machine(2, 1), machine(2, 3)} {
		r.boots(k)
		mixed := r.Fresh(3)
		mixed.Incarnation = old.Incarnation
		for _, l := range []codec.NodeLaunch{old, mixed} {
			if err := r.b.RecordStart(r.VM(0), l); !errors.Is(err, fencebroker.ErrInhibited) {
				t.Errorf("%v in %v: %v", l.Launch, k, err)
			}
		}
	}
	r.boots(machine(1, 1))
	r.stop(old, 1)
	granted := r.Fresh(1)
	r.grant(granted)
	r.starts(granted)
	r.boots(machine(1, 2))
	if err := r.b.CheckLaunch(r.VM(0), granted); err != nil {
		t.Fatal("the grant is gone:", err)
	}
	if err := r.b.RecordStart(r.VM(0), granted); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Errorf("a grant from before the restart: %v", err)
	}
	r.denies("the granted launch, looked at in another", granted, r.Fresh(2), fencebroker.ErrCollateral, "started last")
	r.proves("the granted launch", granted, granted, machine(1, 1), machine(1, 2))
	r.grant(r.Fresh(2)) // the way on
	r.starts(r.Fresh(2))
	r.proves("beside its successor", granted, r.Fresh(2), machine(1, 1), machine(1, 2))
}

// A stop that proves nothing, as a grant came before anybody saw the end, is no obstacle; one that proves the end is what the answer names.
func TestARecordedStopComesFirst(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	old := r.Old(0)
	r.starts(old)
	res := r.stop(old, 1)
	r.boots(machine(1, 2))
	s, err := r.ended(old, old)
	if err != nil || s.Proof != res.Ref || s.Succession != (codec.Succession{}) {
		t.Fatalf("%+v %v", s, err)
	}
	r.floor = s.Floor()

	late := r.Fresh(1)
	r.boots(machine(1, 1))
	r.grant(late)
	r.starts(late)
	r.Host(true, 0) // it hangs, and ends UNKNOWN
	if res, err := r.b.Submit(t.Context(), r.RequestOn(0, late, 2)); err != nil || res.Outcome != fencebroker.Unknown {
		t.Fatal(res, err)
	}
	r.denies("a stop that ended UNKNOWN", late, late, fencebroker.ErrNotFound, "present boot")
	r.boots(machine(1, 2))
	if s := r.proves("behind it", late, late, machine(1, 1), machine(1, 2)); s.Guard.Revision != 3 {
		t.Errorf("guard revision %d", s.Guard.Revision)
	}
}

// The end of a launch was seen only after another one had been granted, so its recorded stop proves nothing. Then a restart of the host is the
// way out, and only for a question that takes it.
func TestARestartIsTheWayOutOfALateProof(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	old, later := r.Old(0), r.Fresh(1)
	r.starts(old)
	r.Host(true, 0)
	if res, err := r.b.Submit(t.Context(), r.RequestOn(0, old, 1)); err != nil || res.Outcome != fencebroker.Unknown {
		t.Fatal(res, err)
	}
	r.put(r.b.GiveUpProof(t.Context(), r.VM(0), old, "a person"))
	r.grant(later)
	r.stop(old, 2) // behind the start of the later one it is refused
	r.starts(later)
	r.denies("in the same boot", old, later, fencebroker.ErrHistory, "a later launch")
	r.boots(machine(1, 2))
	r.refused("not asked for", old, fencebroker.ErrHistory)
	r.proves("behind the restart", old, later, machine(1, 1), machine(1, 2))
}

// The floor of a guest without a tombstone is the history alone, and it holds: a store from before it says nothing any more.
func TestAStoreFromBeforeTheAnswerIsRefused(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	r.starts(r.Old(0))
	before := copyOf(t, r.store)
	r.boots(machine(1, 2))
	r.starts(r.Fresh(1))
	r.proves("first", r.Old(0), r.Fresh(1), machine(1, 1), machine(1, 2))
	r.store = before
	r.start(&lifeline{left: -1})
	r.denies("put back", r.Old(0), r.Old(0), fencebroker.ErrHistory, "does not hold")
	r.starts(r.Fresh(2)) // as long as the lost one, and longer
	r.starts(r.Fresh(3))
	r.denies("put back and gone on", r.Old(0), r.Fresh(3), fencebroker.ErrHistory, "does not hold")
	r.floor = codec.Floor{}
	r.denies("a node without a floor, that looked at the launch that is lost", r.Old(0), r.Fresh(1), fencebroker.ErrCollateral, "started last")
}

func copyOf(t *testing.T, s fencebroker.Store) fencebroker.Store {
	t.Helper()
	names, err := s.List("")
	files := map[string][]byte{}
	for _, n := range names {
		if err == nil {
			files[n], err = s.Get(n)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return memStore(t, files)
}

// A start is no word about any operation, so all that the broker does goes on beside it, and nobody starts without a boot.
func TestAStartIsRecordedBeforeItIsPermitted(t *testing.T) {
	t.Parallel()
	r := newRebooter(t)
	r.start(&lifeline{left: 0})
	if err := r.b.RecordStart(r.VM(0), r.Old(0)); !errors.Is(err, errKilled) {
		t.Error("a start whose record did not land:", err)
	}
	r.start(&lifeline{left: -1})
	for name, k := range map[string]fencebroker.Kernel{"no machine": {Boot: jr.UUID{1}}, "no boot": {Host: jr.Hash{1}}, "nothing": {}} {
		if err := fencebroker.RecordStart(r.store, r.VM(0), r.Old(0), k); !errors.Is(err, fencebroker.ErrConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	names, err := r.store.List("audit/")
	if err != nil || len(names) != 0 {
		t.Fatal(names, err)
	}
	r.starts(r.Old(0))
	r.stop(r.Old(0), 1)
	r.grant(r.Fresh(1))
	r.starts(r.Fresh(1))
	if err := r.b.RecordStart(r.VM(0), r.Old(0)); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Error("a fenced launch starts:", err)
	}
	if err := fencebroker.CheckRecords(r.reader(), r.VM(0)); err != nil {
		t.Error(err)
	}
}
