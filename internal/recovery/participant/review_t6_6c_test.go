package participant

// Independent review of T6 slice 6c, the refusals by name
// (docs/spec/Takeover/12-participant-messages.md). A test with "Shows" in its name passes while its
// finding is open. See REVIEW-ad5-t6.md.

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Finding 39: the refusal without the right follows the error of the door. The table says
// NOT_YET(not-shown) while etcd does not answer. Whoever then hands the door's error on, as the
// comment of Refused says ("of the Door"), tells an asker that nobody checked which launch lives
// here and, by halving, the registry revision; and tells the true controller PERSON, not a wait.
func TestReviewT66cShowsTheBareRefusalTellsMore(t *testing.T) {
	self, a := launch(nodeA, life1), authority(0x20)
	grants := &etcd{down: true}
	d, _ := startOver(t, newDisk(t, 1, vfs.Lose), self, grants, a)
	const secret = 41_237
	d.node.revision = func() uint64 { return secret }
	door, err := NewDoor(noEmergency)
	if err != nil {
		t.Fatal(err)
	}
	door.node = d.node
	tells := func(r Request) uint8 {
		_, err := door.Ask(t.Context(), r)
		if err == nil {
			t.Fatal("answered while etcd is away")
		}
		body, ok := Refused{Err: err}.Reply(askOf(r))
		if !ok {
			t.Fatal(err)
		}
		return body.Verdict
	}
	low, high, asks := uint64(1), uint64(1<<20), 0
	for low < high {
		mid := (low + high + 1) / 2
		if tells(onePredecessor(t, StepPromise, self, a, 9, mid, 2, 1)) == record.StepNotYet {
			low = mid
		} else {
			high = mid - 1
		}
		asks++
	}
	other := onePredecessor(t, StepPromise, launch(nodeA, life2), a, 9, 1, 2, 1)
	if low != secret || tells(other) != record.StepPerson {
		t.Fatalf("CURED? found %d, another launch %d", low, tells(other))
	}
	t.Logf("%d bare refusals told the registry revision %d", asks, low)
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
		door, err := NewDoor(noEmergency)
		if err != nil {
			t.Fatal(err)
		}
		door.node = d.node
		disk.set(func(int, string, string) error { return nil }) // it counts the writes
		r := both(t, step, self, 9, 6, 2, auths...)
		for range 3 {
			_, err := door.Ask(t.Context(), r)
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
		if _, err := door.Ask(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
}

// Finding 41: what the function tells the operator leaves out four things that the text of part 12
// or its rule 1 has: to read Kept at every node first, that at the last revision this works only
// once, and what to do if the promise and not the node is wrong. And it begins with the third step.
func TestReviewT66cShowsTheWayOutLeavesOut(t *testing.T) {
	kept := func(n uint64) string {
		return WayOut(record.StepRefusal{Verdict: record.StepNever, Reason: record.StepNeverRevision, Kept: n})
	}
	ahead := WayOut(record.StepRefusal{Verdict: record.StepPerson, Reason: record.StepPersonRevisionAhead, Own: 5})
	last := strings.ReplaceAll(kept(math.MaxUint64), "18446744073709551615", "9")
	switch {
	case last != kept(9):
		t.Fatal("CURED? the last revision has words of its own")
	case strings.Contains(kept(9), "highest"), strings.Contains(kept(9), "every node's"):
		t.Fatal("CURED? it asks for the highest of all nodes")
	case !strings.HasPrefix(kept(9), "Raise the registry"):
		t.Fatal("CURED? it does not begin with the third step")
	case strings.Contains(ahead, "not behind"), strings.Contains(ahead, "Else"), strings.Contains(ahead, "controller"):
		t.Fatal("CURED? it says what to do if the node is right")
	}
}

// No refusal of the node itself ends the session, which the asker could not tell from a lost one: only
// a request that no controller sends does, and that is seen before anything of the node is looked at.
func TestReviewT66cOnlyBadRequestsEndTheSession(t *testing.T) {
	d := start(t, newDisk(t, 1, vfs.Lose), launch(nodeA, life1))
	bad := requestTo(t, StepGate, launch(nodeA, life1))
	bad.Closes = nil
	_, err := d.node.Handle(t.Context(), bad)
	if _, ok := (Refused{Err: err, Shown: true}).Reply(askOf(bad)); ok || !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	// A result that this node could not encode is its own fault.
	good := requestTo(t, StepGate, launch(nodeA, life1))
	_, err = d.node.store.put(t.Context(), Answer{Cluster: cluster, Key: good.Key, Launch: launch(nodeA, life1)})
	refusedAs(t, good, err, "PERSON(other)")
}
