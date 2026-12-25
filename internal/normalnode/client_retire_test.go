package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c5d: A's view gives up the claims that its proven checkpoint holds
// (docs/design/Core-client-retirement.md, "The view retires").

// A pass retires all that its checkpoint holds, the next one what came since, and every
// checkpoint has every claim. A slot whose claim is gone is still answered.
func TestRetireAfterThePass(t *testing.T) {
	w := newRetireWorld(t, 9900, 3)
	w.fed(2)
	w.mustPass(w.p) // not due
	w.keeps("before the first checkpoint", 1, 2)
	w.fed(1)
	w.mustPass(w.p)
	w.keeps("the first checkpoint")
	if state, through, refused := w.status(); state != "OK" || through != 3 || len(refused) != 0 {
		t.Fatal(state, through, refused)
	}
	w.fed(4)
	w.keeps("newer slots", 4, 5, 6, 7)
	w.mustPass(w.p)
	w.keeps("the second")
	w.provenAt(w.p, w.disk, 7)
	for serial := uint64(1); serial <= 7; serial++ {
		if cut, ok := w.closureOfA().published.PublishedAt(serial); !ok || w.readAt(cut) != nil {
			t.Errorf("slot %d: a reader of its cut is refused", serial)
		}
	}
	w.answersAgain(w.judge(7, 3, 7).whole)
	w.crashed(7)
}

// Only the current checkpoint of a store that is certain, read back in this very pass, lets
// a claim go. Whatever is missing, nothing goes and no mark stays; the next pass does it.
func TestRetireOnlyProven(t *testing.T) {
	for i, k := range []struct {
		name  string
		spoil func(w *retireWorld, r *retirement)
	}{
		{"not read back in this pass", func(w *retireWorld, _ *retirement) { w.p.back = freshRead{} }},
		{"another cut", func(w *retireWorld, _ *retirement) { w.p.back.cut = w.r9Cut(2) }},
		{"another checkpoint", func(w *retireWorld, _ *retirement) { w.p.back.digest[0] ^= 1 }},
		{"claims not read in this pass", func(w *retireWorld, _ *retirement) { w.p.decoded.Pass() }},
		{"a frame not read in this pass", func(w *retireWorld, r *retirement) {
			for ref := range r.frames {
				r.frames[ref] = false
				break
			}
		}},
		{"a closure that was released", func(w *retireWorld, _ *retirement) { w.closureOfA().source.fenced.Store(true) }},
	} {
		t.Run(k.name, func(t *testing.T) {
			w := newRetireWorld(t, 9910+uint64(i), 3)
			w.fed(3)
			r := w.prepared()
			k.spoil(w, r)
			if err := w.finish(r); err != nil {
				t.Fatal(err)
			}
			w.keeps(k.name, 1, 2, 3)
			w.unmarked(k.name)
			if kept := w.p.observed().Kept; !errors.Is(kept, errKept) {
				t.Fatalf("it says %v", kept)
			}
			w.closureOfA().source.fenced.Store(false)
			w.again()
			w.mustPass(w.p)
			w.keeps("the next pass")
		})
	}
}

// uncertain lets a later publication fail between the rename of its pointer and the sync,
// after the pass read everything.
func (w *retireWorld) uncertain() {
	w.t.Helper()
	back, pointed := w.p.back, false
	fail := func(op string) error {
		if pointed {
			return errInjected
		}
		pointed = strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT")
		return nil
	}
	w.disk.step.Store(&fail)
	w.fed(3)
	err := w.p.pass(w.t.Context())
	w.disk.step.Store(nil)
	if _, _, now := w.p.store.Current(); !errors.Is(now, closurestore.ErrUncertain) {
		w.t.Fatalf("not uncertain: %v, %v", err, now)
	}
	w.p.back = back
}

// Every byte of a claim and of the files must be what the checkpoint has. Claim.Digest
// covers the stage alone. A difference is no matter of time: the producer ends.
func TestRetireComparesTheWholeClaim(t *testing.T) {
	flip := func(b []byte) []byte { b = slices.Clone(b); b[len(b)/2] ^= 1; return b }
	for i, k := range []struct {
		name string
		edit func(c *logicalview.Claim, e *logicalview.Evidence)
	}{
		{"result", func(_ *logicalview.Claim, e *logicalview.Evidence) { e.Result = flip(e.Result) }},
		{"certificate", func(_ *logicalview.Claim, e *logicalview.Evidence) { e.Proof = flip(e.Proof) }},
		{"evidence", func(_ *logicalview.Claim, e *logicalview.Evidence) {
			e.Acceptances = slices.Clone(e.Acceptances)
			e.Acceptances[1].SHA256[0] ^= 1
		}},
		{"source", func(_ *logicalview.Claim, e *logicalview.Evidence) {
			e.Sources = append(slices.Clone(e.Sources), record.SourceCoverage{Through: 1})
		}},
		{"outcome", func(_ *logicalview.Claim, e *logicalview.Evidence) { e.NoEffect = !e.NoEffect }},
		{"ID", func(c *logicalview.Claim, _ *logicalview.Evidence) { c.Stage.Claim[0] ^= 1 }},
	} {
		t.Run(k.name, func(t *testing.T) {
			w := newRetireWorld(t, 9920+uint64(i), 3)
			w.fed(3)
			r := w.prepared()
			claim := r.claims[1].claim
			evidence := *claim.Evidence
			claim.Evidence = &evidence
			k.edit(&claim, &evidence)
			r.claims[1].claim = claim
			w.contradicts(r, "slot 2")
		})
	}
	t.Run("files", func(t *testing.T) {
		w := newRetireWorld(t, 9930, 3)
		w.fed(3)
		r := w.prepared()
		w.p.back.files[0] ^= 1
		w.contradicts(r, "files after slot 3")
	})
}

// contradicts wants the end of the pass to find a difference that it names, and the
// producer to have ended for good, while clients go on.
func (w *retireWorld) contradicts(r *retirement, what string) {
	w.t.Helper()
	if err := w.finish(r); !errors.Is(err, errContradiction) || !strings.Contains(err.Error(), what) {
		w.t.Fatal(err)
	}
	w.keeps("a contradiction", 1, 2, 3)
	w.unmarked("a contradiction")
	if state, through, _ := w.status(); state != "STOPPED(contradiction)" || through != 0 {
		w.t.Fatal(state, through)
	}
	if o := w.p.observed(); o.Proven != (record.Hash{}) {
		w.t.Fatal("a checkpoint counts as proven that the view contradicts")
	}
	before := diskFiles(w.t, w.disk)
	w.fed(3)
	for range 2 {
		if err := w.p.pass(w.t.Context()); !errors.Is(err, errContradiction) {
			w.t.Fatal(err)
		}
	}
	w.keeps("later passes", 1, 2, 3, 4, 5, 6)
	if !maps.Equal(before, diskFiles(w.t, w.disk)) {
		w.t.Fatal("it published again")
	}
}

// A slot that disagrees with A's own answer for it is a contradiction as well.
func TestRetireContradictionStops(t *testing.T) {
	for i, edit := range []func(*answer){
		func(a *answer) { a.certificate.hash[0] ^= 1 },
		func(a *answer) { a.grant.hash[0] ^= 1 },
		func(a *answer) { a.result.hash[0] ^= 1 },
	} {
		w := newRetireWorld(t, 9935+uint64(i), 3)
		w.fed(3)
		w.changeAnswer(2, edit)
		w.contradicts(w.prepared(), "slot 2")
	}
}

// changeAnswer puts a changed copy into A's answers table and returns the entry before.
func (w *retireWorld) changeAnswer(serial uint64, edit func(*answer)) *answer {
	table := w.closureOfA().published
	table.mu.Lock()
	defer table.mu.Unlock()
	old := table.serials[serial]
	changed := *old
	edit(&changed)
	table.serials[serial] = &changed
	return old
}

// A slot without a whole answer keeps every claim: nothing else could answer for it.
func TestRetireNeedsTheWholeAnswer(t *testing.T) {
	w := newRetireWorld(t, 9938, 3)
	w.fed(3)
	whole := w.changeAnswer(2, func(a *answer) { a.complete = false })
	w.mustPass(w.p)
	w.keeps("no whole answer", 1, 2, 3)
	w.unmarked("no whole answer")
	if kept := w.p.observed().Kept; !errors.Is(kept, errKept) || !strings.Contains(kept.Error(), "slot 2 has no whole answer") {
		t.Fatal(kept)
	}
	w.changeAnswer(2, func(a *answer) { *a = *whole })
	w.mustPass(w.p)
	w.keeps("a whole answer")
}

// The claim of a slot stays while the memory role holds the slot, and so do all others. No
// newer slot and no new checkpoint is needed afterwards.
func TestRetireWaitsForTheMemoryRole(t *testing.T) {
	w := newRetireWorld(t, 9940, 3)
	w.fed(3)
	w.without(func() {
		w.mustPass(w.p)
		if _, kept := w.p.decoded.ClaimIn(w.p.back.ranges, 1); kept {
			t.Fatal("the hashes of a pass are kept after it, and nobody counts them")
		}
		w.provenAt(w.p, w.disk, 3)
		w.keeps("held", 1, 2, 3)
		w.unmarked("held")
		if kept := w.p.observed().Kept; kept == nil || !strings.Contains(kept.Error(), "still holds slot 1") {
			t.Fatal(kept)
		}
	})
	w.mustPass(w.p) // it releases by itself, right before the turn
	w.keeps("released")
	if len(w.held()) != 0 {
		t.Fatal("still held")
	}
}

// A slot that is open for long keeps nobody's claim but its own.
func TestRetireBesideAnOpenSlot(t *testing.T) {
	w := newRetireWorld(t, 9945, 3)
	w.fed(3)
	w.without(func() { w.mustPass(w.p) })
	at := w.lost(w.ac, 3)
	r, err := w.create(roleC, "slow")
	if err != nil {
		t.Fatal(err)
	}
	<-at
	if w.quiescent() {
		t.Fatal("no slot is open")
	}
	w.mustPass(w.p)
	if live := w.live(); len(live) > 0 && live[0] <= 3 {
		t.Fatalf("the claims of %v stay: %v", live, w.p.observed().Kept)
	}
	w.away(roleC, w.ac)
	_ = w.code(r)
	w.net.settle()
	w.net.lose.set(nil)
	w.net.open(roleA, roleC)
	w.until("the slot ends", w.quiescent)
	w.copies.feedAll()
	w.writes(roleC, "after")
}

// A reader that began before the turn keeps its version and reads it to the end.
func TestRetireKeepsTheReadersVersion(t *testing.T) {
	w := newRetireWorld(t, 9950, 3)
	w.fed(3)
	view, second := w.closureOfA().view, w.r9Cut(2)
	r := w.prepared()
	pin, err := view.PinVersion(&second)
	if err != nil {
		t.Fatal(err)
	}
	read, err := view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := w.finish(r); err != nil {
		t.Fatal(err)
	}
	w.keeps("beside a reader")
	if _, _, ok := view.Retirable(second); !ok {
		t.Fatal("the pinned version is gone")
	}
	if _, _, ok := view.Retirable(w.r9Cut(1)); ok {
		t.Fatal("a version that nobody needs stays")
	}
	if _, err := read.Stat(t.Context(), w.rootOf(roleB)); err != nil {
		t.Fatal(err)
	}
	pin.Release()
	if err := read.Close(); err != nil {
		t.Fatal(err)
	}
}

// The memory role still holds the slots of one origin: no claim goes, of the other either.
// With a part gone the view would drop the version at the cut, and the rest could never go.
func TestRetireAllOrNothing(t *testing.T) {
	w := newRetireWorld(t, 9955, 3)
	w.fed(4)
	other := copiesFor(w.clientWorld) // its catch-up is A's now; the producer reads w.copies
	if err := other.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	w.mustPass(w.p)
	if held := w.held(); len(held) != 2 {
		t.Fatalf("held: %v", held)
	}
	w.keeps("a part is held", 1, 2, 3, 4)
	w.unmarked("a part is held")
	if err := other.feed(roleB, nil); err != nil {
		t.Fatal(err)
	}
	w.mustPass(w.p)
	w.keeps("all released")
}

// leftover is a world with four claims that a proven checkpoint holds and the view still has.
func leftover(t *testing.T, seed uint64) *retireWorld {
	w := newRetireWorld(t, seed, 3)
	w.fed(4)
	w.without(func() { w.mustPass(w.p) })
	w.keeps("left over", 1, 2, 3, 4)
	return w
}

// What a turn left makes the next pass due without a new slot. That pass reads checkpoint
// and streams again and writes nothing.
func TestLeftoverClaimsMakeAPassDue(t *testing.T) {
	t.Run("whole", func(t *testing.T) {
		w := leftover(t, 9960)
		w.fed(2) // two more slots, and no checkpoint is due for them
		before := diskFiles(t, w.disk)
		w.mustPass(w.p)
		w.keeps("the pass", 5, 6)
		if !maps.Equal(before, diskFiles(t, w.disk)) || w.p.observed().Published != 1 {
			t.Fatal("something was published")
		}
		if w.p.back = (freshRead{}); w.p.pass(t.Context()) != nil || w.p.back.digest != (record.Hash{}) {
			t.Fatal("a pass with nothing left reads the checkpoint")
		}
		w.p.back.digest[0] = 1
		if err := w.p.pass(t.Context()); err != nil || w.p.back.digest != (record.Hash{}) {
			t.Fatal("what an earlier pass read counts in this one", err)
		}
	})
	t.Run("a new lifetime", func(t *testing.T) {
		w := leftover(t, 9961)
		w.again()
		w.mustPass(w.p)
		w.keeps("the pass")
	})
}

// What is damaged by the next pass keeps the claims that were left over, until it is whole.
func TestLeftoverClaimsStayOverDamage(t *testing.T) {
	t.Run("a damaged checkpoint is healed first", func(t *testing.T) {
		w := leftover(t, 9962)
		whole := diskFiles(t, w.disk)
		for _, part := range []string{"/artifact-", "/manifest-"} {
			if damage(t, w.disk.Simulator, part, nil) == 0 {
				t.Fatal("nothing is damaged")
			}
		}
		w.mustPass(w.p)
		w.keeps("the pass")
		for name, data := range whole {
			if diskFiles(t, w.disk)[name] != data {
				t.Errorf("%s is not whole", name)
			}
		}
	})
	t.Run("a damaged checkpoint that nobody can heal", func(t *testing.T) {
		w := leftover(t, 9963)
		if damage(t, w.disk.Simulator, "/artifact-", nil) == 0 {
			t.Fatal("nothing is damaged")
		}
		fail := func(string) error { return errInjected }
		w.disk.step.Store(&fail)
		if err := w.p.pass(t.Context()); !errors.Is(err, errNotProven) {
			t.Fatal(err)
		}
		if w.p.back = (freshRead{digest: record.Hash{1}}); w.p.prove(t.Context(), w.authority, w.p.store) == nil || w.p.back.digest != (record.Hash{}) {
			t.Fatal("an earlier reading counts after one that failed")
		}
		w.keeps("not proven", 1, 2, 3, 4)
		w.disk.step.Store(nil)
		w.mustPass(w.p)
		w.keeps("healed")
	})
	t.Run("a damaged copy", func(t *testing.T) {
		w := leftover(t, 9964)
		if damage(t, w.copies.disk.Simulator, "/s0", nil) == 0 {
			t.Fatal("nothing is damaged")
		}
		if err := w.p.pass(t.Context()); err == nil {
			t.Fatal("a pass over a damaged copy")
		}
		w.keeps("a damaged copy", 1, 2, 3, 4)
		w.unmarked("a damaged copy")
	})
}

// A copy that ends before what the checkpoint has of it is refused by name.
func TestLeftoverClaimsStayOverAShorterCopy(t *testing.T) {
	w := leftover(t, 9965)
	_, refs := w.framesOf(1)
	result := resultOf(t, refs)
	short, whole, host := copiesFor(w.clientWorld), w.copies.rcv, w.hosts[roleA]
	if err := errors.Join(short.feed(roleB, &result), short.feed(roleC, nil)); err != nil {
		t.Fatal(err)
	}
	w.copies.rcv = short.rcv
	if err := w.p.pass(t.Context()); err == nil || !strings.Contains(err.Error(), "it ends at") {
		t.Fatal(err)
	}
	w.keeps("a shorter copy", 1, 2, 3, 4)
	if state, _, refused := w.status(); state != "WARNING(one-disk)" || len(refused) != 1 || !strings.Contains(refused[0], w.nodes[roleB].launch.Node.String()) {
		t.Fatal(state, refused)
	}
	w.copies.rcv = whole
	host.catchUp.Store(&CatchUp{round: &catchUpRound{receiver: whole}})
	w.mustPass(w.p)
	w.keeps("the whole copy")
}

// The status names the last retired slot and when the copies were read, and an origin whose
// copy is refused at once, without a new slot or a pass. It never speaks of two copies.
func TestStatusNamesTheOnlyDisk(t *testing.T) {
	w := newRetireWorld(t, 9970, 3)
	a := w.nodes[roleA].r
	w.fed(4)
	if s := a.adminRetirement(nil); s.State != "OK" || s.Through != 0 || s.CopiesRead != "" {
		t.Fatalf("before any pass: %+v", s)
	}
	before := time.Now().Truncate(time.Second)
	w.mustPass(w.p)
	s := a.adminRetirement(w.copies.rcv.Refused())
	if at, err := time.Parse(time.RFC3339, s.CopiesRead); err != nil || at.Before(before) || at.After(time.Now()) || s.State != "OK" || s.Through != 4 {
		t.Fatalf("%+v: %v", s, err)
	}
	w.copies.ingestsAnother()
	state, through, refused := w.status()
	if state != "WARNING(one-disk)" || through != 4 || len(refused) != 1 || !strings.Contains(refused[0], w.nodes[roleC].launch.Node.String()) || !strings.Contains(refused[0], "conflict") {
		t.Fatal(state, through, refused)
	}
	for _, i := range []int{roleB, roleC} {
		if w.nodes[i].r.adminRetirement(nil) != nil {
			t.Fatal("a status on a node that is not A")
		}
	}
	w.withoutKey(func() {
		if a.adminRetirement(nil) != nil {
			t.Fatal("a status without the key")
		}
	})
}

// A copy that the disk gives with other bytes is named after the pass that read it.
func TestStatusNamesADamagedCopy(t *testing.T) {
	w := newRetireWorld(t, 9971, 3)
	w.fed(3)
	w.mustPass(w.p)
	damage(t, w.copies.disk.Simulator, "/s0", nil)
	w.more(3)
	w.net.settle()
	if err := w.p.pass(t.Context()); err == nil {
		t.Fatal("a pass over a damaged copy")
	}
	if state, through, refused := w.status(); state != "WARNING(one-disk)" || through != 3 || len(refused) == 0 || !strings.Contains(refused[len(refused)-1], "origin ") {
		t.Fatal(state, through, refused)
	}
}

// A copy that goes bad between the reading and the release in the same pass keeps the claims,
// and the status names it.
func TestStatusNamesACopyDamagedBeforeTheRelease(t *testing.T) {
	w := newRetireWorld(t, 9972, 3)
	w.fed(3)
	r := w.prepared()
	damage(t, w.copies.disk.Simulator, "/s0", nil)
	if err := w.finish(r); !errors.Is(err, errKept) {
		t.Fatal(err)
	}
	w.keeps("a damaged copy", 1, 2, 3)
	if s := w.nodes[roleA].r.adminRetirement(nil); s.State != "WARNING(one-disk)" || len(s.Refused) != 1 {
		t.Fatalf("%+v", s)
	}
}

// A round that begins anew knows only what it finds on the disk. The status names what is not
// there at once, without a new slot or a pass, and no longer once it is back.
func TestStatusNamesACopyThatIsGone(t *testing.T) {
	w := newRetireWorld(t, 9973, 3)
	w.fed(4)
	w.mustPass(w.p)
	w.keeps("the pass")
	whole, b := w.copies.rcv, w.nodes[roleB].launch.Node.String()
	fresh := copiesFor(w.clientWorld)
	w.copies.rcv = fresh.rcv
	if state, through, refused := w.status(); state != "WARNING(one-disk)" || through != 4 || len(refused) != 2 {
		t.Fatalf("no copy: %s through %d, refused %q", state, through, refused)
	}
	first, err := record.NormalReference(w.copies.journal(roleB)[0])
	if err != nil || fresh.feed(roleB, &first) != nil || fresh.feed(roleC, nil) != nil {
		t.Fatal("the copies are not fed")
	}
	if state, _, refused := w.status(); state != "WARNING(one-disk)" || len(refused) != 1 || !strings.Contains(refused[0], b) || !strings.Contains(refused[0], "ends at 1,") {
		t.Fatalf("a copy that ends too early: %s, refused %q", state, refused)
	}
	w.copies.rcv = whole
	if state, _, refused := w.status(); state != "OK" || len(refused) != 0 {
		t.Fatal(state, refused)
	}
	fresh.feedAll()
	damage(t, fresh.disk.Simulator, "/s0", nil)
	fresh.reopen()
	w.copies.rcv = fresh.rcv
	if state, _, refused := w.status(); state != "WARNING(one-disk)" || len(refused) != 2 || strings.Contains(fmt.Sprint(refused), "ends at") {
		t.Fatalf("copies that do not open are named once: %s, %q", state, refused)
	}
}

// Before anything is retired it is the pass that finds out: a stream that the checkpoint has
// is not there any more.
func TestStatusNamesACopyThatTheCheckpointHas(t *testing.T) {
	w := newRetireWorld(t, 9974, 3)
	w.without(func() {
		w.fed(4)
		w.mustPass(w.p)
	})
	w.keeps("a memory role that releases nothing", 1, 2, 3, 4)
	w.copies.rcv = copiesFor(w.clientWorld).rcv
	if state, _, _ := w.status(); state != "WARNING(claims-kept)" {
		t.Fatal(state)
	}
	if err := w.p.pass(t.Context()); err == nil {
		t.Fatal("a pass without a copy")
	}
	if state, through, refused := w.status(); state != "WARNING(one-disk)" || through != 0 || len(refused) != 1 {
		t.Fatal(state, through, refused)
	}
}

// A new store and a new producer over the same disk go on from where the old ones were.
func TestRetireAfterReopenedStore(t *testing.T) {
	w := newRetireWorld(t, 9975, 2)
	for n := range 4 {
		w.fed(2)
		if n%2 == 0 {
			w.again()
		} else if err := w.p.closeStore(); err != nil {
			t.Fatal(err)
		}
		w.mustPass(w.p)
		w.keeps(fmt.Sprint("round ", n))
	}
	w.judge(8, 2, 4, 6, 8)
}

// The trust lets exactly the turn under way through, and no slot of A's own: its proof would
// be on A's disk alone. Everything else is asked where it always was.
func TestRetireNotForA(t *testing.T) {
	w := newRetireWorld(t, 9980, 3)
	w.fed(3)
	r := w.prepared()
	stage := &r.claims[2].claim.Stage
	stage.Origin.Origin = w.nodes[roleA].launch.Node
	if err := r.cl.releasePublished(); err != nil {
		t.Fatal(err)
	}
	err := r.cl.serial.Sequence(t.Context(), func(ctx context.Context) error { return w.p.giveUp(ctx, r) })
	if !errors.Is(err, errKept) || !strings.Contains(err.Error(), "slot 3 is A's own") {
		t.Fatal(err)
	}
	w.keeps("A's own slot", 1, 2, 3)
	w.unmarked("A's own slot")

	b, c := w.nodes[roleB].launch.Node, w.nodes[roleC].launch.Node
	turn := retireTurn{cut: w.r9Cut(3), digest: record.Hash{1}, claims: []fsapi.UUID{id(1), id(2)}, origins: []record.UUID{b, c}}
	good := logicalview.Check{Phase: logicalview.Retirement, Authority: w.authority,
		Evidence: logicalview.Evidence{Selected: turn.cut, Proof: slices.Clone(turn.digest[:]), Claims: slices.Clone(turn.claims)}}
	trust := &retireTrust{inner: refuseChecks{}}
	ask := func(edit func(*logicalview.Check)) error {
		check := good
		edit(&check)
		return trust.Check(t.Context(), check)
	}
	same := func(*logicalview.Check) {}
	if ask(same) == nil {
		t.Fatal("yes outside a turn")
	}
	err = trust.during(turn, func() error {
		for name, edit := range map[string]func(*logicalview.Check){
			"another cut":   func(c *logicalview.Check) { c.Evidence.Selected = w.r9Cut(2) },
			"another proof": func(c *logicalview.Check) { c.Evidence.Proof = []byte("another") },
			"fewer claims":  func(c *logicalview.Check) { c.Evidence.Claims = turn.claims[:1] },
			"other claims":  func(c *logicalview.Check) { c.Evidence.Claims = []fsapi.UUID{id(1), id(3)} },
			"another phase": func(c *logicalview.Check) { c.Phase = logicalview.Publication },
			"a domain":      func(c *logicalview.Check) { c.Domains = make([]logicalview.Domain, 1) },
			"A's own slot":  func(c *logicalview.Check) { c.Authority.Sequencer.Node = b },
		} {
			if ask(edit) == nil {
				t.Errorf("yes to %s", name)
			}
		}
		marks := ask(func(c *logicalview.Check) { c.Phase, c.Evidence.Claims = logicalview.BackingDurable, nil })
		return errors.Join(ask(same), marks)
	})
	if err != nil || ask(same) == nil {
		t.Fatalf("in the turn: %v, or yes after it", err)
	}
}

type refuseChecks struct{}

func (refuseChecks) Check(context.Context, logicalview.Check) error { return fsapi.Permission }

// The turn compares again under A's stream lock what the pass saw before it.
func TestRetireLooksAgainInTheTurn(t *testing.T) {
	for i, k := range []struct {
		name, want string
		spoil      func(w *retireWorld, cl *closure)
	}{
		{"another answer", "the answer for slot 2", func(w *retireWorld, cl *closure) {
			cl.published.mu.Lock()
			defer cl.published.mu.Unlock()
			again := *cl.published.serials[2]
			cl.published.serials[2] = &again
		}},
		{"a claim is gone", "are not those that were compared", func(w *retireWorld, _ *closure) {
			w.copies.releases("all", false)
			if err := w.r9Turn(w.r9Cut(3), 2); err != nil {
				w.t.Fatal(err)
			}
		}},
		{"an uncertain store", "is not certain", func(w *retireWorld, _ *closure) { w.uncertain() }},
	} {
		w := newRetireWorld(t, 9985+uint64(i), 3)
		w.fed(3)
		r := w.prepared()
		if err := w.p.compare(r); err != nil {
			t.Fatal(err)
		}
		k.spoil(w, r.cl)
		if _, err := w.p.takeTurn(t.Context(), w.generation(), r); !errors.Is(err, errKept) || !strings.Contains(err.Error(), k.want) {
			t.Errorf("%s: %v", k.name, err)
		}
		if live := w.live(); len(live) < 2 {
			t.Errorf("%s: only %v are left", k.name, live)
		}
	}
}

func (w *retireWorld) generation() uint64 { return generationOf(w.clientWorld) }

func generationOf(c *clientWorld) uint64 {
	_, _, g, _ := c.nodes[roleA].r.installedAt()
	return g
}

// Another install between the reading and the turn: nothing goes.
func TestRetireNotAfterAnotherInstall(t *testing.T) {
	w := newRetireWorld(t, 9990, 3)
	w.fed(3)
	r := w.prepared()
	if _, err := w.p.takeTurn(t.Context(), w.generation()-1, r); err == nil {
		t.Fatal("it retired")
	}
	w.keeps("another install", 1, 2, 3)
}

// Without the key nothing is wired, asked or shown, and every claim stays.
func TestRetirementKeyOff(t *testing.T) {
	c := newClientWorld(t, 9995, time.Second)
	copiesFor(c).feedAll()
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	for n := range 3 {
		c.writes([]int{roleB, roleC}[n%2], fmt.Sprint("slot ", n+1))
		c.mustPass(p)
	}
	cl := c.closureOfA()
	if len(c.claims()) != 3 || cl.trust != nil || c.nodes[roleA].r.adminRetirement(nil) != nil || p.back.digest != (record.Hash{}) || p.observed().Kept != nil {
		t.Fatalf("%d claims, trust %v, %+v", len(c.claims()), cl.trust, p.back)
	}
	state, err := cl.view.CheckpointState(t.Context(), c.claims()[2].Evidence.Selected)
	if err != nil || state.Frontiers.Installed != nil || state.Frontiers.Durable != nil {
		t.Fatal(err, state.Frontiers)
	}

	// A copy that ends before the checkpoint's coverage of it is judged as before, by the manifest.
	e, err := p.gather(t.Context(), c.authority, generationOf(c))
	if err != nil {
		t.Fatal(err)
	}
	r := e.reader(clientCut{SnapshotCut: SnapshotCut{Cut: c.claims()[2].Evidence.Selected}})
	r.covered[e.others[0].Stream] = 1 << 20
	if _, _, err := e.readStreams(t.Context(), r, 2); err != nil && strings.Contains(err.Error(), "it ends at") {
		t.Fatal(err)
	}
}

// Without the ledger, that is without checkpoints of version 2, nothing is asked for either.
func TestRetireNotWithoutTheLedger(t *testing.T) {
	w := newRetireWorld(t, 9997, 3)
	w.fed(3)
	cut := w.r9Cut(3)
	if w.p.leaving(w.closureOfA(), cut) == nil {
		t.Fatal("nothing to retire")
	}
	w.withoutKey(func() {
		if w.p.leaving(w.closureOfA(), cut) != nil {
			t.Fatal("a retirement")
		}
	})
}

// Only the very frame that was read counts, not another one at its place.
func TestRetireCountsTheFramesThatWereRead(t *testing.T) {
	a, b := record.NormalRef{Sequence: 1}, record.NormalRef{Sequence: 2}
	other := a
	other.SHA256[0] = 1
	r := &streamReader{wanted: map[record.NormalRef]bool{a: false, b: false}}
	r.took(other)
	r.took(b)
	if !maps.Equal(r.wanted, map[record.NormalRef]bool{a: false, b: true}) {
		t.Fatal(r.wanted)
	}
}

// What a pass holds for one claim that may go is in its reserve.
//
// It is measured as what 200 rounds keep, after a collection. The rounds read the frames below
// the cut again each time and leave about 520 KiB of garbage a round, thirty times what they
// keep; the highest heap seen meanwhile counted whatever of that no collection had taken yet,
// up to twice the reserve in 1 run of 40 (task zl5). The garbage is that of one pass in the
// daemon, and the next round's is not held beside it.
func TestLeavingBytes(t *testing.T) {
	w := newRetireWorld(t, 9996, 3)
	w.fed(3)
	cut := w.r9Cut(3)
	const rounds = 200
	kept := make([]*retirement, rounds)
	size := held(func() {
		for i := range kept {
			kept[i] = w.p.leaving(w.closureOfA(), cut)
			kept[i].old = kept[i].cl.framesBelow(cut.Slot)
		}
	})
	if per := size / (3 * rounds); per == 0 || per > leavingBytes {
		t.Fatalf("%d bytes for a claim, %d are reserved", per, leavingBytes)
	} else {
		t.Logf("%d bytes for a claim", per)
	}
	if len(kept[0].claims) != 3 {
		t.Fatal(len(kept[0].claims))
	}
}
