package takeover_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	. "git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// ticking is a clock on which an hour passes between two looks: an attempt here has no other way to let time pass.
type ticking struct{ *exclusiontest.Clock }

func (c ticking) Now() time.Time { c.Advance(time.Hour); return c.Clock.Now() }

// whole is a takeover from D1 to C4 with the real C3 and the state machine of the broker.
type whole struct {
	*Stage
	t     *testing.T
	rig   *exclusiontest.Rig
	runs  []exclusion.Run
	ended func(node record.UUID) ([]exclusion.Run, error) // of the nodes, nil: none is over
	disks map[record.UUID]*vfstest.Cut                    // of the floors of C, for a seat at B, and the other way round
	open  []func() error
}

func newWhole(t *testing.T) *whole {
	t.Helper()
	w := &whole{t: t, disks: map[record.UUID]*vfstest.Cut{}}
	w.Stage = NewStage(t, w.excludes)
	w.rig = exclusiontest.New(t, w.Authority.Cluster, IDOf(NodeA), IDOf(NodeB), IDOf(NodeC))
	w.rig.Volume = w.Authority.Volumes[0].Volume
	for i, l := range []record.Launch{LaunchOf(NodeA, LifeA), LaunchOf(NodeB, LifeB), LaunchOf(NodeC, LifeC)} {
		w.runs = append(w.runs, exclusion.Run{Daemon: l, Guest: w.rig.Guest(l.Node).Target, Generations: []record.UUID{IDOf(60 + byte(i))}})
		w.disks[l.Node] = NewStageDisk(t, 1)
	}
	return w
}

// excludes is C3 of one daemon launch. Its own floors are on its disk, those of the other node on another one.
func (w *whole) excludes(self record.Launch, disk *vfstest.Cut, asks *participant.AskStore) *Exclusion {
	w.t.Helper()
	w.shut()
	w.disks[self.Node] = disk
	floors := map[record.UUID]*participant.FloorStore{}
	for _, n := range []record.UUID{IDOf(NodeB), IDOf(NodeC)} {
		f, err := participant.OpenFloorStore(w.t.Context(), w.disks[n], w.Authority.Cluster, w.rig.Key.Public().(ed25519.PublicKey))
		if err != nil {
			w.t.Fatal(err)
		}
		floors[n], w.open = f, append(w.open, f.Close)
		for _, g := range w.rig.Guests {
			if _, err := f.Floor(w.t.Context(), g.Target.VM); errors.Is(err, participant.ErrFloorLost) {
				err = f.Settle(w.t.Context(), g.Target.VM, [2][]byte{})
				if err != nil {
					w.t.Fatal(err)
				}
			}
		}
	}
	e, err := exclusion.New(exclusion.Config{Asks: asks, Broker: w.rig.Client(), Allowlist: w.rig.Allowlist, Orders: w.rig, Clock: ticking{w.rig.Clock},
		Runs: func(context.Context, record.NormalAuthority, [2]record.Launch) ([]exclusion.Run, error) {
			return slices.Clone(w.runs), nil
		},
		Creators: func(context.Context, record.NormalAuthority) ([]record.Launch, error) { return nil, nil },
		Ended: func(_ context.Context, _ record.NormalAuthority, n record.UUID) ([]exclusion.Run, error) {
			if w.ended == nil {
				return nil, nil
			}
			return w.ended(n)
		},
		Floors: func(n record.UUID) (exclusion.Floors, error) { return floors[n], nil }})
	if err != nil {
		w.t.Fatal(err)
	}
	return e.Exclusion()
}

func (w *whole) shut() {
	for _, c := range w.open {
		_ = c()
	}
	w.open = nil
}

func (w *whole) stops(a, b, c int) {
	w.t.Helper()
	for i, n := range []int{a, b, c} {
		if got := w.rig.Stops(IDOf(NodeA + byte(i))); got != n {
			w.t.Fatalf("guest %d was stopped %d times, want %d", i, got, n)
		}
	}
}

// From the command to the end behind C4: A runs, and nothing but the broker stops it. Each request is named by an INTENT on
// the disk before it leaves.
func TestARealC3BringsTheAttemptToC4(t *testing.T) {
	for _, self := range []record.Launch{LaunchOf(NodeB, LifeB), LaunchOf(NodeC, LifeC)} {
		w := newWhole(t)
		disk := NewStageDisk(t, 2)
		s := w.Sit(self, disk)
		a, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		w.rig.Before = func(call string, sent any) error {
			if call == "submit" {
				named, err := Intents(t.Context(), disk, a.ID(), self)
				if err != nil || !slices.Contains(named, sha256.Sum256(sent.([]byte))) {
					t.Errorf("sent before an INTENT names it: %v", err)
				}
			}
			return nil
		}
		w.rig.Guest(IDOf(NodeA)).Hangs = true
		w.rig.After = func(_ string, raw []byte, err error) ([]byte, error) {
			if len(w.rig.Sent) == 1 { // the first one ends UNKNOWN, so there is a further INTENT after that too
				w.rig.Guest(IDOf(NodeA)).Hangs = false
			}
			return raw, err
		}
		if got := s.Run(a); got != AtC4 || len(w.rig.Sent) != 2 {
			t.Fatal(got, len(w.rig.Sent))
		}
		w.stops(2, 0, 0)
		if f := s.Fenced(t, a); len(f) != 3 || !f[LaunchOf(NodeA, LifeA)] || f[LaunchOf(NodeB, LifeB)] || f[LaunchOf(NodeC, LifeC)] {
			t.Fatal(f)
		}
	}
}

// A launch that a node told of behind D1 holds the attempt until C3 covers it, and it does once its join record is there. One that was
// told before is held against the records by the command: with the volume open that is no wait but a refusal.
func TestC3CoversALaunchThatWasTold(t *testing.T) {
	w := newWhole(t)
	later := LaunchOf(NodeA, 40)
	w.TellsBehindD1(IDOf(NodeC), later)
	s := w.Sit(LaunchOf(NodeB, LifeB), NewStageDisk(t, 2))
	a, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Waits(a); got != "WAITING(discovery)" {
		t.Fatal(got)
	}
	w.stops(0, 0, 0)
	w.runs = append(w.runs, exclusion.Run{Daemon: later, Guest: w.runs[0].Guest, Generations: []record.UUID{IDOf(70)}})
	if got := s.Run(a); got != AtC4 {
		t.Fatal(got)
	}
	w.stops(1, 0, 0)
	if f := s.Fenced(t, a); len(f) != 4 || !f[later] || !f[LaunchOf(NodeA, LifeA)] {
		t.Fatal(f)
	}
}

// The same launch told before the command: refused as long as its record is not there, and no node is stopped. Then all of it goes on.
func TestALaunchThatWasToldBeforeTheCommand(t *testing.T) {
	w := newWhole(t)
	later := LaunchOf(NodeA, 40)
	w.Tells(IDOf(NodeC), later)
	s := w.Sit(LaunchOf(NodeB, LifeB), NewStageDisk(t, 2))
	for range 2 {
		_, err := s.Begin()
		if got := refusals(err); !slices.Equal(got, []string{BlockDiscovery}) || w.Stopped() != 0 {
			t.Fatal(got, err, w.Stopped())
		}
	}
	w.runs = append(w.runs, exclusion.Run{Daemon: later, Guest: w.runs[0].Guest, Generations: []record.UUID{IDOf(70)}})
	a, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Run(a); got != AtC4 {
		t.Fatal(got)
	}
	w.stops(1, 0, 0)
	if f := s.Fenced(t, a); len(f) != 4 || !f[later] {
		t.Fatal(f)
	}
}

// Behind D2 every node is closed, and such a launch refuses no command any more: the next attempt waits for its record as this one did.
func TestALaunchWithoutARecordBehindTheReservation(t *testing.T) {
	w := newWhole(t)
	later := LaunchOf(NodeA, 40)
	w.TellsBehindD1(IDOf(NodeC), later)
	s := w.Sit(LaunchOf(NodeC, LifeC), NewStageDisk(t, 2))
	a, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Waits(a); got != "WAITING(discovery)" || w.Stopped() != 2 {
		t.Fatal(got, w.Stopped())
	}
	b, err := s.Begin(a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Waits(b); got != "WAITING(discovery)" {
		t.Fatal(got)
	}
	w.runs = append(w.runs, exclusion.Run{Daemon: later, Guest: w.runs[0].Guest})
	if got := s.Run(b); got != AtC4 {
		t.Fatal(got)
	}
}

func refusals(err error) (out []string) {
	if r := new(Refused); errors.As(err, &r) {
		for _, l := range r.Lines {
			out = append(out, l.Name)
		}
	}
	return out
}

// While the broker is away the attempt waits by the name of the node. No time and no other command brings it further.
func TestNoBrokerNoTakeover(t *testing.T) {
	w := newWhole(t)
	s := w.Sit(LaunchOf(NodeC, LifeC), NewStageDisk(t, 2))
	w.rig.Before = func(string, any) error { return errors.New("no answer") }
	a, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if got := s.Waits(a); got != "WAITING(close:"+IDOf(NodeA).String()+")" {
			t.Fatal(got)
		}
	}
	w.stops(0, 0, 0)
	w.rig.Before = nil
	if got := s.Run(a); got != AtC4 {
		t.Fatal(got)
	}
}

// Each write around the request, the answer and the records of the closes fails, and the process lives: one stop, one end.
func TestC3WithAWriteThatFails(t *testing.T) {
	late := 0
	for at := 60; ; at++ { // what comes before is in other tests
		w := newWhole(t)
		disk := NewStageDisk(t, uint64(at))
		s := w.Sit(LaunchOf(NodeC, LifeC), disk)
		disk.Left, disk.Part = at, 1
		a, _ := s.Begin()
		if a == nil {
			t.Fatalf("write %d was before the attempt", at)
		}
		_ = s.Waits(a) // for a floor that cannot be written, if it does not end
		if !disk.Hit {
			break
		}
		if disk.Left = -1; len(w.rig.Asked) > 0 {
			late++
		}
		if got := s.Run(a); got != AtC4 {
			t.Fatalf("write %d: %s", at, got)
		}
		w.stops(1, 0, 0)
		if f := s.Fenced(t, a); len(f) != 3 || !f[LaunchOf(NodeA, LifeA)] {
			t.Fatal(at, f)
		}
		s.Close()
		w.shut()
	}
	if late < 30 {
		t.Fatalf("only %d writes in C3 and C4", late)
	}
}

// The power of C goes at each of these writes. C comes back in a new launch of its guest, and the launch before had rights.
// Only a stop of it that the broker recorded closes it, or the start of the new one if the launch guard recorded that. An older guard did
// not, and then A is not touched. A is stopped once.
func TestC3AfterAPowerCut(t *testing.T) {
	late := 0
	for at := 60; ; at++ {
		w := newWhole(t)
		disk := NewStageDisk(t, uint64(at))
		first, second := LaunchOf(NodeC, LifeC), LaunchOf(NodeC, 90)
		s := w.Sit(first, disk)
		disk.Left, disk.Part = at, 1
		a, _ := s.Begin()
		if a == nil {
			t.Fatalf("write %d was before the attempt", at)
		}
		_ = s.Waits(a)
		if !disk.Hit {
			break
		}
		if disk.Left = -1; len(w.rig.Asked) > 0 {
			late++
		}
		stopped := w.rig.Stops(IDOf(NodeA))
		s.Close()
		w.shut()
		disk.Crash()
		fenced, proven := at%2 == 0, at%4 != 1
		if fenced {
			w.rig.Fence(IDOf(NodeC), oldAuthority(w.Authority))
		}
		w.rig.OldGuard = !proven
		w.rig.Boot(IDOf(NodeC), 41, fenced)
		w.runs = append(w.runs, exclusion.Run{Daemon: second, Guest: w.rig.Guest(IDOf(NodeC)).Target})
		next := w.Sit(second, disk)
		b, err := next.Begin(a.ID())
		if err != nil {
			t.Fatal(at, err)
		}
		if !proven {
			if got := next.Waits(b); got != "WAITING(close:"+IDOf(NodeC).String()+")" || w.rig.Stops(IDOf(NodeA)) != stopped {
				t.Fatalf("write %d: %s, %d stops", at, got, w.rig.Stops(IDOf(NodeA)))
			}
		} else {
			w.closesBoth(next, b, first, second, fenced)
		}
		next.Close()
		w.shut()
	}
	if late < 30 {
		t.Fatalf("only %d writes in C3 and C4", late)
	}
}

// closesBoth: the attempt of C's second launch closes A and C's first launch by proofs, and itself by its answers.
func (w *whole) closesBoth(s Seat, a *Attempt, first, second record.Launch, fenced bool) {
	w.t.Helper()
	if got := s.Run(a); got != AtC4 {
		w.t.Fatal(got)
	}
	ofC := 0
	if fenced {
		ofC = 1
	}
	w.stops(1, 0, ofC)
	if f := s.Fenced(w.t, a); len(f) != 4 || !f[first] || f[second] {
		w.t.Fatal(f)
	}
}

func oldAuthority(a record.NormalAuthority) record.Authority {
	v := a.Volumes[0]
	return record.Authority{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Owner: a.Sequencer.Node, Partner: a.OwnerPartner.Node, Members: v.Replicas,
		CoordinatorTerm: 1, OwnerIncarnation: a.Sequencer.Incarnation, PartnerIncarnation: a.OwnerPartner.Incarnation}
}

// What C3 could never do is a refusal of the command: no node is stopped, and nothing is reserved. A node that does not answer now
// is a wait and not that end.
func TestWhatCannotBeFencedStopsNobody(t *testing.T) {
	for what, x := range map[string]struct {
		set  func(*whole)
		want string
	}{
		"A has no join record":     {func(w *whole) { w.runs[0].Guest = codec.Target{} }, BlockCannotFence},
		"nobody knows who ran":     {func(w *whole) { w.runs = w.runs[1:] }, BlockDiscovery},
		"C ran in this guest once": {func(w *whole) { r := w.runs[2]; r.Daemon = LaunchOf(NodeC, 40); w.runs = append(w.runs, r) }, BlockCannotFence},
	} {
		w := newWhole(t)
		x.set(w)
		_, err := w.Sit(LaunchOf(NodeC, LifeC), NewStageDisk(t, 2)).Begin()
		refused := new(Refused)
		if !errors.As(err, &refused) || len(refused.Lines) != 1 || refused.Lines[0].Name != x.want {
			t.Errorf("%s: %v", what, err)
		}
		w.stops(0, 0, 0)
	}
}

// How a launch ended in a guest that was started again since, only the broker knows. The operator can say that it has the record.
func TestTheOperatorKnowsOfTheRecordedStops(t *testing.T) {
	for _, says := range []bool{false, true} {
		w := newWhole(t)
		r := w.runs[2]
		r.Daemon, r.Guest.Launch.Launch = LaunchOf(NodeC, 40), record.UUID{15: 40}
		w.runs = append(w.runs, r)
		s := w.Sit(LaunchOf(NodeC, LifeC), NewStageDisk(t, 2))
		if says {
			if _, err := s.BeginRecorded(); err != nil {
				t.Errorf("with that word: %v", err)
			}
			continue
		}
		_, err := s.Begin()
		refused := new(Refused)
		if !errors.As(err, &refused) || len(refused.Lines) != 1 || refused.Lines[0].Name != BlockCannotFence || !strings.Contains(refused.Lines[0].Needs, "--stops-recorded") {
			t.Errorf("without a word: %v", err)
		}
	}
}

// A daemon of B and one of C from before the takeover ran in the guests in which the pair lives. The answer of the later launch to C2 closes the
// earlier one too, once its node says that it is over: no guest of the pair is stopped, and each close is in the log as an answer. A node that
// goes away before C4 is waited for.
func TestALaunchThatEndedBeforeThePairIsClosedByIt(t *testing.T) {
	for _, self := range []record.Launch{LaunchOf(NodeB, LifeB), LaunchOf(NodeC, LifeC)} {
		w := newWhole(t)
		olderB, olderC := LaunchOf(NodeB, 40), LaunchOf(NodeC, 41)
		w.runs = append(w.runs, exclusion.Run{Daemon: olderB, Guest: w.runs[1].Guest, Generations: []record.UUID{IDOf(70)}},
			exclusion.Run{Daemon: olderC, Guest: w.runs[2].Guest, Generations: []record.UUID{IDOf(71)}})
		away := false
		w.ended = func(n record.UUID) (out []exclusion.Run, _ error) {
			if away {
				return nil, errors.New("no answer")
			}
			for _, r := range w.runs[3:] {
				if r.Daemon.Node == n {
					out = append(out, r)
				}
			}
			return out, nil
		}
		s := w.Sit(self, NewStageDisk(t, 2))
		a, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		away = true
		if got := s.Waits(a); got != "WAITING(discovery)" {
			t.Fatal(got)
		}
		w.stops(0, 0, 0)
		away = false
		if got := s.Run(a); got != AtC4 {
			t.Fatal(got)
		}
		w.stops(1, 0, 0)
		f := s.Fenced(t, a)
		if len(f) != 5 || !f[LaunchOf(NodeA, LifeA)] || f[olderB] || f[olderC] {
			t.Fatal(f)
		}
	}
}
