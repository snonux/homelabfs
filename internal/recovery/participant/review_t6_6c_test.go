package participant

// Independent review of T6 slice 6c, the refusals by name
// (docs/spec/Takeover/12-participant-messages.md). A test with "Shows" in its name passes while its
// finding is open. See REVIEW-ad5-t6.md.

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Finding 39, cured in slice 6d (C42): the bare refusal follows the look at etcd alone. While etcd
// is away everybody is told to wait, whatever the door would have found: a promise above or below
// the registry, another launch, a predecessor that is not known, a key that is answered.
func TestReviewT66cTheBareRefusalTellsNothing(t *testing.T) {
	self, a := launch(nodeA, life1), authority(0x20)
	d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{down: true}, a)
	const secret = 41_237
	d.node.revision = func() uint64 { return secret }
	away := nine()
	away.err = coord.ErrUnavailable
	door, err := NewDoor(noEmergency, away)
	if err != nil {
		t.Fatal(err)
	}
	door.node = d.node
	answered := requestTo(t, StepPreserve, self)
	answered.Closes = []Close{{Predecessor: hashOf(t, a)}}
	handle(t, d, answered)
	unknown := requestTo(t, StepGate, self)
	unknown.Closes = unknown.Closes[:1]
	unknown.Closes[0].Predecessor[0] ^= 1
	for name, r := range map[string]Request{
		"below the registry": onePredecessor(t, StepPromise, self, a, 9, secret, 2, 1), "above it": onePredecessor(t, StepPromise, self, a, 9, secret+1, 2, 1),
		"another launch": onePredecessor(t, StepPromise, launch(nodeA, life2), a, 9, 1, 2, 1), "an unknown predecessor": unknown,
		"an answered key": answered, "a key answered otherwise": requestTo(t, StepPreserve, self),
	} {
		for _, from := range []record.Launch{controller, launch(nodeC, life1)} {
			_, err := door.Ask(t.Context(), from, r)
			if err == nil {
				t.Fatalf("%s: answered while etcd is away", name)
			}
			if body, ok := (Refused{Err: err}).Reply(askOf(r)); !ok || body.Name() != "NOT_YET(not-shown)" {
				t.Fatalf("%s: %s", name, body.Name())
			}
		}
	}
}

// Finding 40: one predecessor refuses for the revision, and hides that no attempt can ever go on
// over the other. The operator stops all guests and raises the registry, and the next attempt is
// refused for good. Inside one predecessor promise.combine takes care of just this.
func TestReviewT66cShowsAHiddenEnd(t *testing.T) {
	self, x, y := launch(nodeC, life1), authority(0x20), authority(0x30)
	if h, g := hashOf(t, x), hashOf(t, y); slices.Compare(h[:], g[:]) > 0 {
		x, y = y, x // x is asked first
	}
	d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, x, y)
	handle(t, d, both(t, StepPromise, self, 7, 9, 2, x))
	handle(t, d, both(t, StepPromise, self, 8, 4, math.MaxUint64, y))
	r := both(t, StepPromise, self, 9, 4, 3, x, y)
	_, err := d.node.Handle(t.Context(), r)
	got := refusedAs(t, r, err, "NEVER(registry-revision)")
	if got.Kept != 9 || WayOut(got) == "" || strings.Contains(WayOut(got), "exhausted") {
		t.Fatalf("CURED? %+v", got)
	}
	r = both(t, StepPromise, self, 10, got.Kept, 4, x, y) // after the way out
	_, err = d.node.Handle(t.Context(), r)
	refusedAs(t, r, err, "NEVER(counters-exhausted)")
}

// Kept is exact, whatever was kept before: one less is refused, and with it the attempt is taken.
// So nobody gives up a takeover that is right, or raises the registry further than it has to.
func TestReviewT66cKeptIsExact(t *testing.T) {
	rng := rand.New(rand.NewPCG(6, 3))
	refused := 0
	for range 60 {
		self, auths := launch(nodeC, life1), []record.NormalAuthority{authority(0x20), authority(0x30), authority(0x40)}
		d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, &etcd{}, auths...)
		attempt, counter := byte(20), uint64(2)
		for range 1 + rng.IntN(5) { // whatever becomes of them
			some := slices.Clone(auths)
			rng.Shuffle(3, func(i, j int) { some[i], some[j] = some[j], some[i] })
			_, _ = d.node.Handle(t.Context(), both(t, StepPromise, self, attempt, 1+rng.Uint64N(9), counter, some[:1+rng.IntN(3)]...))
			attempt, counter = attempt+1, counter+1
		}
		r := both(t, StepPromise, self, attempt, 1, counter, auths...)
		_, err := d.node.Handle(t.Context(), r)
		if err == nil {
			continue
		}
		refused++
		kept := refusedAs(t, r, err, "NEVER(registry-revision)").Kept
		r = both(t, StepRights, self, attempt+1, kept-1, counter+1, auths...)
		_, err = d.node.Handle(t.Context(), r)
		if again := refusedAs(t, r, err, "NEVER(registry-revision)"); again.Kept != kept {
			t.Fatalf("kept %d, then %d", kept, again.Kept)
		}
		for _, res := range handle(t, d, both(t, StepPromise, self, attempt+2, kept, counter+2, auths...)).Results {
			if res.Outcome != Done {
				t.Fatalf("with revision %d: %+v", kept, res)
			}
		}
	}
	if refused < 30 {
		t.Fatal("hardly refused:", refused)
	}
}

// A promise above the node's own revision has no effect on any of several predecessors, also behind
// the door, and the same attempt goes on once the registry rose.
func TestReviewT66cAheadOverSeveral(t *testing.T) {
	self, auths := launch(nodeA, life1), []record.NormalAuthority{authority(0x20), authority(0x30)}
	for _, step := range []uint16{StepPromise, StepRights} {
		disk := newDisk(t, 1, vfs.Lose)
		d, _ := startOver(t, disk, self, &etcd{}, auths...)
		own, open := uint64(5), d.open()
		d.node.revision = func() uint64 { return own }
		door, err := NewDoor(noEmergency, &reservedAll{attempt: id(9), counter: 2})
		if err != nil {
			t.Fatal(err)
		}
		door.node = d.node
		disk.set(func(int, string, string) error { return nil }) // it counts the writes
		r := both(t, step, self, 9, 6, 2, auths...)
		for range 3 {
			_, err := askDoor(t, door, r)
			if got := refusedAs(t, r, err, "PERSON(revision-ahead)"); got.Own != 5 {
				t.Fatalf("%+v", got)
			}
		}
		for _, a := range auths {
			f, err := d.promises.Floor(promise.Lineage{Cluster: cluster, Generation: id(3), Volume: a.Volumes[0].Volume})
			if err != nil || f.Promise != nil || d.promises.Closed(a) != nil {
				t.Fatalf("a floor: %+v, %v", f, err)
			}
		}
		if disk.n != 0 || d.open() != open || d.ledger.calls != 0 || len(d.node.store.gates.stopped) != 0 || len(d.node.store.answers) != 0 {
			t.Fatalf("%d writes, %d of %d open", disk.n, d.open(), open)
		}
		own = 6
		if _, err := askDoor(t, door, r); err != nil {
			t.Fatal(err)
		}
	}
}

// Finding 41, cured (C44). The way out is a list in the order in which it is done: the promise is
// looked at first, Kept is read at every node, the guests stop before the registry is raised, and it
// says that the last revision works only once.
func TestReviewT66cTheWayOutInOrder(t *testing.T) {
	inOrder := func(text string, parts ...string) {
		t.Helper()
		at := 0
		for _, p := range parts {
			i := strings.Index(text[at:], p)
			if i < 0 {
				t.Fatalf("%q is not there, or too early, in:\n%s", p, text)
			}
			at += i + len(p)
		}
	}
	rest := []string{"Stop all guests", "Raise the registry", "cannot be taken back", "restarts every daemon", "own exclusion", "18446744073709551615 this works only once", "Start the guests", "COLD attempt", "Never edit"}
	for _, n := range []uint64{9, math.MaxUint64} {
		kept := WayOut(record.StepRefusal{Verdict: record.StepNever, Reason: record.StepNeverRevision, Kept: n})
		inOrder(kept, append([]string{fmt.Sprintf("revision %d ", n), "Raise nothing yet", "every node", "the highest"}, rest...)...)
		if strings.Count(kept, "Raise the registry") != 1 {
			t.Fatal(kept)
		}
	}
	ahead := WayOut(record.StepRefusal{Verdict: record.StepPerson, Reason: record.StepPersonRevisionAhead, Own: 5})
	inOrder(ahead, append([]string{"controller's promise", "registry revision 5.", "Raise nothing yet", "Look at the promise", "the same as here", "the promise is wrong", "raise nothing", "Only if this node is behind",
		"every node", "the highest"}, rest...)...)
}

// No refusal of the node itself ends the session, which the asker could not tell from a lost one: only
// a request that no controller sends does, and that is seen before anything of the node is looked at.
func TestReviewT66cOnlyBadRequestsEndTheSession(t *testing.T) {
	d := start(t, newDisk(t, 1, vfs.Lose), launch(nodeA, life1))
	bad := requestTo(t, StepGate, launch(nodeA, life1))
	bad.Closes = nil
	_, err := d.node.Handle(t.Context(), bad)
	if _, ok := (Refused{Err: &shownError{err}}).Reply(askOf(bad)); ok || !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	// A result that this node could not encode is its own fault.
	good := requestTo(t, StepGate, launch(nodeA, life1))
	_, err = d.node.store.put(t.Context(), Answer{Cluster: cluster, Key: good.Key, Launch: launch(nodeA, life1)})
	refusedAs(t, good, err, "PERSON(other)")
}
