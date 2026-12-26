package normalnode

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Slice 5b of r15 (part 10 of the transactions, item 3): the successor's view over a
// history with ordinary writes of other origins.

// recoverOthers recovers on A for the successor with the reading of the others' writes
// switched on. What the recovery asks to keep goes to w.kept, as a successor would keep it.
func (w *powerWorld) recoverOthers() (*runStart, error) {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	a := w.nodes[roleA].r.roles
	a.cfg.runs.othersWrites = true
	defer func() { a.cfg.runs.othersWrites = false }()
	return a.recoverRuns(w.t.Context(), a.cfg.Journals.(*SharedJournals).limits, w.authority, e)
}

// namesOf are the names in the first image of what start would serve, sorted.
func namesOf(start *runStart) []string {
	var names []string
	for _, x := range start.history.Images()[0].Image.Entries {
		names = append(names, x.Name)
	}
	slices.Sort(names)
	return names
}

// Answered writes of C are in the view that the successor begins with, each once, in the one
// order with the transaction between them. (Until slice 5b such a history was refused,
// fsservice.ErrOthersWritesRead.)
func TestTheSuccessorsViewHasAnAnsweredWriteOfAnotherOrigin(t *testing.T) {
	w := newPowerWorld(t, 580, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	if !w.work(1) {
		t.Fatal("no transaction behind C's write")
	}
	if _, effect := w.toldC(w.asksOfC("four")); !effect {
		t.Fatal("C's client was not answered for its second write")
	}
	w.cut(true)
	if without, err := w.recoverOwn(); err == nil {
		t.Fatalf("without the reading a successor begins over C's writes: %v", namesOf(without))
	}
	start, err := w.recoverOthers()
	if err != nil {
		t.Fatalf("the successor: %v", err)
	}
	names := namesOf(start)
	for _, name := range []string{"three", "four"} {
		if n := len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != name })); n != 1 {
			t.Fatalf("the view has C's write %q %d times: %v", name, n, names)
		}
	}
	// In the one order: the transaction stands between C's writes, as they were granted.
	r, err := origintxn.Recover(w.othersInput(true))
	if err != nil {
		t.Fatal(err)
	}
	effects := r.Effects()
	if len(effects) != 3 || effects[0].Other == nil || effects[1].Transaction == nil || effects[2].Other == nil {
		t.Fatalf("the effects are %+v, and the view has %v", effects, names)
	}
	for _, e := range []origintxn.Effect{effects[0], effects[2]} {
		if e.Other.Origin != w.nodes[roleC].launch || !e.Other.Commit {
			t.Fatalf("an effect of C: %+v", e.Other)
		}
	}
	if effects[0].Other.Serial >= effects[2].Other.Serial {
		t.Fatalf("C's writes are at serials %d and %d", effects[0].Other.Serial, effects[2].Other.Serial)
	}
}

// A retried write of another origin is not done a second time by the successor (part 10 of
// the transactions, item 3, as part 9 decided for own writes). C's write was answered, the
// power of A and B went, and the successor began with the reading on. Its view's ledger
// knows the operation as done, from the receipt of its slot in the recovered image, so the
// same request of C gets no second grant, which the journals show behind another cut. A
// new write of C behind it is granted and shown.
func TestARetriedWriteOfAnotherOriginIsNotDoneASecondTimeByTheSuccessor(t *testing.T) {
	w := newPowerWorld(t, 581, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	q, p := w.net.b.claim(roleC, "three")
	w.net.mu.Lock()
	w.net.plans[q.Operation] = p
	w.net.mu.Unlock()
	q.Document.Internal.Intent = createIntent(p)
	if err := w.net.send(roleC, roleA, q); err != nil {
		t.Fatal(err)
	}
	w.net.settle()
	if _, effect := w.toldC(q.Operation); !effect {
		t.Fatal("C's client was not answered")
	}
	w.cut(true)
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.othersWrites = true
	}
	if !w.begin() {
		t.Fatal("the successor does not begin")
	}
	if err := w.closure().view.PlanIdentity(t.Context(), q.Operation, fsapi.ObjectID{}); err == nil {
		t.Fatal("the ledger of the successor's view does not know C's operation")
	}
	if err := w.net.send(roleC, roleA, q); err != nil {
		t.Logf("the retried request: %v", err)
	}
	w.net.settle()
	if _, effect := w.toldC(w.asksOfC("four")); !effect {
		t.Fatal("a new write of C behind the retry was not answered")
	}
	if !w.shows("three") || !w.shows("four") {
		t.Fatal("the successor does not show both writes of C")
	}
	// What was granted is in the journals: behind another cut the recovery reads C's first
	// operation once, under the first authority, and the new one under the successor's.
	w.cut(true)
	r, err := origintxn.Recover(w.othersInput(true))
	if err != nil {
		t.Fatal(err)
	}
	got := r.OthersWrites()
	if len(got) != 2 || got[0].Operation != q.Operation || got[1].Operation == q.Operation || got[0].Authority == got[1].Authority || !got[0].Commit || !got[1].Commit {
		t.Fatalf("behind the retry the journals have %+v", got)
	}
}

// shownByA is the image of the first volume that A's view shows now, settled.
func (w *powerWorld) shownByA() storage.Image {
	w.t.Helper()
	view := w.closure().view
	at := view.Frontiers().Visible
	if at == nil {
		w.t.Fatal("A's view shows nothing")
	}
	state, err := view.CheckpointState(w.t.Context(), *at)
	if err != nil {
		w.t.Fatal(err)
	}
	return storage.CopyImage(state.Versions[0].Images[0].Image)
}

// The view that the successor begins with is, bit by bit, what the old A showed last:
// objects, entries, pins, retired descriptors, payloads and every other field, and the
// receipts with their sequences and operations, after writes of C before, between and
// behind a transaction. Only the position's epoch and with it the receipts' digests are
// the successor's own. A's power goes behind the last answer; B's too.
func TestTheSuccessorsViewIsWhatTheOldAShowed(t *testing.T) {
	w := newPowerWorld(t, 582, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	for i, name := range []string{"three", "", "four", "five"} {
		if name == "" {
			if !w.work(1) {
				t.Fatal("no transaction")
			}
			continue
		}
		if _, effect := w.toldC(w.asksOfC(name)); !effect {
			t.Fatalf("C's client was not answered for write %d", i)
		}
	}
	old := w.shownByA()
	w.cut(true)
	start, err := w.recoverOthers()
	if err != nil {
		t.Fatalf("the successor: %v", err)
	}
	sameImage(t, storage.CopyImage(start.history.Images()[0].Image), old, 4)
}

// sameImage holds got, the image a successor begins with, against old, what the old A
// showed. A receipt's digest is that of its operation with its position, and the successor
// replays each at its own epoch: sequence and operation are compared, the digest is the
// successor's own. Everything else is the same bit by bit.
func sameImage(t *testing.T, got, old storage.Image, receipts int) {
	t.Helper()
	if got.Position.Sequence != old.Position.Sequence || got.Position.Epoch <= old.Position.Epoch {
		t.Fatalf("the successor's image is at %+v, the old A's at %+v", got.Position, old.Position)
	}
	if len(got.Receipts) != len(old.Receipts) || len(got.Receipts) != receipts {
		t.Fatalf("%d receipts, the old A had %d", len(got.Receipts), len(old.Receipts))
	}
	for i := range got.Receipts {
		if got.Receipts[i].Sequence != old.Receipts[i].Sequence || got.Receipts[i].ID != old.Receipts[i].ID {
			t.Fatalf("receipt %d is %+v, the old A's %+v", i, got.Receipts[i], old.Receipts[i])
		}
	}
	got.Position, got.Receipts = old.Position, old.Receipts
	if reflect.DeepEqual(got, old) {
		return
	}
	for name, same := range map[string]bool{
		"objects": reflect.DeepEqual(got.Objects, old.Objects), "entries": reflect.DeepEqual(got.Entries, old.Entries),
		"pins": reflect.DeepEqual(got.Pins, old.Pins), "retired": reflect.DeepEqual(got.Retired, old.Retired),
		"payloads": reflect.DeepEqual(got.Payloads, old.Payloads),
	} {
		if !same {
			t.Errorf("the %s differ", name)
		}
	}
	t.Fatal("the successor's image is not what the old A showed")
}

// B1 of part 10: the successor's base is not below the highest serial that any frame of a
// predecessor speaks of, also where the last slot is a grant to another origin. The
// recovered generation is not above the base.
func TestTheSuccessorsBaseIsNotBelowAGrantToAnotherOrigin(t *testing.T) {
	w := newPowerWorld(t, 583, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	w.cut(true)
	in := w.othersInput(true)
	highest := uint64(0)
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if g, ok := r.Payload.(record.NormalGrant); ok {
				highest = max(highest, g.Slot.Serial)
			}
		}
	}
	start, err := w.recoverOthers()
	if err != nil {
		t.Fatalf("the successor: %v", err)
	}
	others := start.history.OthersWrites()
	if len(others) != 1 || others[0].Serial != highest {
		t.Fatalf("C's write is %+v, and the highest grant has serial %d", others, highest)
	}
	if start.base < highest || start.history.Generation() > start.base {
		t.Fatalf("the base is %d, the highest serial %d, the recovered generation %d", start.base, highest, start.history.Generation())
	}
}

// T1 of the review of slice 5b1: the check of the cut against a kept place is needed where
// A has no certificate. A's power is cut at each sync while a session and a transaction
// run; what was not synced is lost. At a cut whose last chosen slot has no certificate of A
// in A's journal (it was never synced), a place one serial before that slot, as an earlier
// recovery over older disks would have kept it, must refuse the recovery: by the name of
// the cut, with the way on (R1). Without the check it would go on from another history.
func TestAChosenSlotBehindAPlaceWithoutACertificateIsRefused(t *testing.T) {
	found := 0
	for at := 1; ; at++ {
		w := newPowerWorld(t, 584, vfs.Lose)
		if !w.begin() {
			t.Fatal("dark")
		}
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		w.work(1)
		cut := w.dark()
		w.net.lose.set(nil)
		w.cut(true)
		in := w.othersInput(true)
		if whole, err := origintxn.Recover(in); err == nil {
			found += refusedBehindAPlace(t, at, in, whole.Volatile())
		}
		if !cut {
			break
		}
	}
	if found == 0 {
		t.Fatal("no cut left a chosen slot without a certificate of A at the end")
	}
	t.Logf("%d cuts end in a chosen slot without a certificate of A; each is refused by the cut", found)
}

// refusedBehindAPlace reports 1 if the last slot of the cut that kept has no certificate of
// A in in, having asked that a place one serial before it refuses the recovery by the cut.
func refusedBehindAPlace(t *testing.T, at int, in origintxn.RecoverInput, kept []origintxn.Equivalent) int {
	t.Helper()
	i := slices.IndexFunc(kept, func(e origintxn.Equivalent) bool { return e.EndsAt != nil })
	if i < 0 || *kept[i].EndsAt == 0 {
		return 0
	}
	last := *kept[i].EndsAt
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if s, ok := r.Payload.(record.SlotSelection); ok && s.Slot.Serial == last {
				return 0
			}
		}
	}
	before := last - 1
	place := kept[i]
	place.EndsAt = &before
	later := in
	later.Equivalents = append(slices.Clone(in.Equivalents), place)
	_, err := origintxn.Recover(later)
	want := fmt.Sprintf("the journals have chosen slots up to serial %d, behind the place where an earlier recovery ended this authority (serial %d): its successor began without them. The way on is the evidence of that recovery: hand in the disks as they were then", last, before)
	if !errors.Is(err, origintxn.ErrContradiction) || !strings.Contains(err.Error(), want) {
		t.Fatalf("cut %d: a place at serial %d before a chosen slot without a certificate: %v", at, before, err)
	}
	return 1
}

// With the reading on every recovery keeps something (the place where it ended), so one
// that has no keeper is refused by name before a successor begins, also over a history
// without any write of another origin. No daemon has a keeper: slice 5b builds none, and
// the one that comes owes V1 of the review of slice 5b1 (a power cut between each two of
// its writes, a reader in between). Until then this refusal holds every daemon back.
func TestWithoutAKeeperNoSuccessorBeginsWithTheReading(t *testing.T) {
	w := newPowerWorld(t, 585, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.cut(true)
	w.hide = func(e *runEvidence) { e.Keep = nil }
	_, err := w.recoverOthers()
	if !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "evidence that exists in RAM only must be kept first") {
		t.Fatalf("without a keeper: %v", err)
	}
	w.hide = nil
	if _, err := w.recoverOthers(); err != nil {
		t.Fatalf("with a keeper: %v", err)
	}
}
