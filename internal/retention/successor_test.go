package retention_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

var simScenes = []scene{
	{name: "A goes on", goOn: true},
	{name: "restart"},
	{name: "power cut at A", powerA: true},
	{name: "power cut at B", powerB: true},
	{name: "power cut at both", powerA: true, powerB: true},
	{name: "new disk at A", newA: true, powerB: true},
	{name: "new disk at B", newB: true, powerA: true},
}

// simCase is one world but for the steps of the cut and the return.
type simCase struct {
	copyOfA, early, power bool
	scene                 scene
}

func (c simCase) String() string {
	return fmt.Sprintf("copy=%v early=%v powerC=%v %s", c.copyOfA, c.early, c.power, c.scene.name)
}

// play runs one world to its end.
func (c simCase) play(t *testing.T, undone rule, cut, back int) *simWorld {
	t.Helper()
	w, err := newSimWorld(c.copyOfA, undone)
	if err != nil {
		t.Fatalf("%v: setup: %v", c, err)
	}
	w.scene, w.early, w.power, w.cutAt, w.backAt = c.scene, c.early, c.power, cut, back
	w.run()
	w.finish()
	return w
}

// length is the number of steps up to the last unlink of an undisturbed trim.
// Without rule 1 already that one can lose something: then it returns the world.
func (c simCase) length(t *testing.T, undone rule) (int, *simWorld) {
	t.Helper()
	w, err := newSimWorld(c.copyOfA, undone)
	if err != nil {
		t.Fatal(err)
	}
	w.early, w.armed = c.early, true
	for w.missing < simSealed && w.bad == nil && w.steps < 1000 {
		w.round()
	}
	if w.bad == nil && w.missing < simSealed {
		t.Fatalf("%v: an undisturbed trim is not done after %d steps", c, w.steps)
	}
	return w.steps, w
}

// returns are the steps at which C comes back after a cut: with
// HFS_SUCCESSOR_FULL=1 all of them (about 100,000 worlds, 20 minutes on 4
// cores), else one that wanders with the cut.
func returns(cut, n int) (out []int) {
	if os.Getenv("HFS_SUCCESSOR_FULL") != "1" {
		return []int{cut + 7*cut%(n+3-cut)}
	}
	for back := cut; back <= n+2; back++ {
		out = append(out, back)
	}
	return out
}

func simCases() (out []simCase) {
	for _, s := range simScenes {
		for i := range 8 {
			out = append(out, simCase{copyOfA: i&1 != 0, early: i&2 != 0, power: i&4 != 0, scene: s})
		}
	}
	return out
}

// With all rules no order of cut, successor and return loses a frame that
// somebody counts on, nobody waits for C, and C can finish afterwards.
func TestSuccessorBesideCutOffNode(t *testing.T) {
	for _, c := range simCases() {
		t.Run(c.String(), func(t *testing.T) {
			t.Parallel()
			late, worlds := 0, 0
			n, _ := c.length(t, "")
			for cut := 1; cut <= n; cut++ {
				for _, back := range returns(cut, n) {
					w := c.play(t, "", cut, back)
					if w.bad != nil {
						t.Fatalf("cut at %d of %d, back at %d: %v", cut, n, back, w.bad)
					}
					worlds++
					if w.late {
						late++
					}
				}
			}
			if late == 0 {
				t.Fatal("C never let a frame go after the others had begun: nothing was tested")
			}
			t.Logf("%d steps, %d worlds, in %d C let a frame go after the others had begun", n, worlds, late)
		})
	}
}

// Each rule is needed: without it some order loses a frame, or blocks. Two are
// needed only where a pass outlives the cut and waits for confirmations under
// its lease (waits). The daemon's pass uses those from before its lease, and a
// power cut ends every pass.
func TestSuccessorRulesAreNeeded(t *testing.T) {
	for _, c := range []struct {
		undone rule
		scene  string
		waits  bool
		want   string
	}{
		{ruleArchive, "restart", false, "lost: "},
		{ruleConfirmed, "restart", false, "lost: "},
		{ruleSameAuth, "restart", true, "lost: "},
		{ruleReleases, "power cut at both", false, "lost: "},
		{ruleRemember, "A goes on", true, "lost: "},
		{ruleNoWait, "restart", false, "blocked: "},
		{ruleResync, "new disk at A", false, "lost: "},
		{ruleResyncedGone, "new disk at A", false, "lost: "},
	} {
		t.Run(string(c.undone), func(t *testing.T) {
			t.Parallel()
			for _, s := range simCases() {
				if s.scene.name != c.scene {
					continue
				}
				got := s.firstViolation(t, c.undone)
				switch {
				case got == "" && (!c.waits || !s.early && !s.power):
					t.Errorf("%v: undone, and no order shows it", s)
				case got != "" && c.waits && (s.early || s.power):
					t.Errorf("%v: not expected: %s", s, got)
				case got != "" && !strings.Contains(got, c.want):
					t.Errorf("%v: another failure: %s", s, got)
				}
				t.Logf("%v: %s", s, got)
			}
		})
	}
}

func (c simCase) firstViolation(t *testing.T, undone rule) string {
	t.Helper()
	n, w := c.length(t, undone)
	if w.bad != nil {
		return fmt.Sprintf("not even cut off: %v", w.bad)
	}
	for cut := 1; cut <= n; cut++ {
		for _, back := range returns(cut, n) {
			if w := c.play(t, undone, cut, back); w.bad != nil {
				return fmt.Sprintf("cut at %d, back at %d: %v", cut, back, w.bad)
			}
		}
	}
	return ""
}

// A trims its copy of C's stream too, and with it the frame that says what C
// released of another stream. After a restart nothing but the archive tells A
// what may be gone at C.
func TestSuccessorAfterTrimOfCopyWithRelease(t *testing.T) {
	for _, undone := range []rule{"", ruleTrimmedCopy} {
		w, err := newSimWorld(true, undone)
		if err != nil {
			t.Fatal(err)
		}
		w.armed = true
		for range 3 {
			w.round()
		}
		if w.bad != nil || w.missing != simSealed {
			t.Fatalf("the trim at C: %v, %d frames", w.bad, w.missing)
		}
		if err := w.trimReleaseAtA(); err != nil {
			t.Fatal(err)
		}
		w.renew(w.a(), true, false)
		w.begin(w.a())
		w.check()
		if (w.bad != nil) != (undone != "") {
			t.Fatalf("undone %q: %v", undone, w.bad)
		}
	}
}

// trimReleaseAtA lets C write on, archives C's stream, and trims A's copy of it
// past the release. That the others confirmed A's own release is taken as given.
func (w *simWorld) trimReleaseAtA() error {
	a, c := w.a(), w.c()
	if err := c.write(2 * simFrames); err != nil {
		return err
	}
	if err := w.deliver(); err != nil {
		return err
	}
	if err := w.distribute(w.target, c.stream); err != nil {
		return err
	}
	through := a.archived(c.stream)
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	grant := retention.Grant{Lease: simID(99), Authority: record.Hash{1}, Checkpoint: w.digest,
		Streams: []retention.StreamGrant{{Stream: c.stream, Checkpoint: through, Floors: floors}}}
	all := retention.DischargeFunc(func(context.Context, record.NormalRef) ([]record.Launch, error) { return nil, nil })
	return a.rcv.TrimCopy(context.Background(), c.stream, func(src *segment.OriginSource, copies segment.Backend) (bool, error) {
		res, err := retention.Trim(context.Background(), retention.TrimConfig{Self: a.launch, Own: a.own, OwnStream: a.stream, Target: src, TargetStream: c.stream,
			Backend: copies, Intents: a.b, IntentDir: simIntents, Leases: simGiven{grant}, Discharge: all, Through: through})
		if err == nil && res.Through != through {
			err = fmt.Errorf("A trimmed its copy to %d, want %d", res.Through, through)
		}
		return res.Changed, err
	})
}

// simGiven is a lease that somebody holds already.
type simGiven struct{ g retention.Grant }

func (l simGiven) Acquire(context.Context, record.UUID) (retention.Lease, error) { return l, nil }
func (l simGiven) Grant() retention.Grant                                        { return l.g }
func (l simGiven) Release() error                                                { return nil }
