package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// newBelowWorld is a cutWorld whose A and B let their memory roles go, and whose A's view gives up what lies below
// an agreed start. The view has room for that many claims, and A's stream alone never makes a start due.
func newBelowWorld(t *testing.T, seed uint64, room int) *cutWorld {
	t.Helper()
	return newBelowWorldOver(newCutWorld(t, seed, vfs.Lose), room)
}

// newNamedWorld is newBelowWorld with both keys: each new object has the ID of its operation, and A's answers go once all nodes have them. Its
// ledger, and so that table, takes answers entries.
func newNamedWorld(t *testing.T, seed uint64, room, answers int) *cutWorld {
	t.Helper()
	w := newBelowWorldOver(newCutWorldWith(t, seed, vfs.Lose, func(c *RoleConfig) { shortInstances(c); c.NamelessEnd = true }), room)
	edit := w.edit
	w.edit = func(m int, s *startsConfig) { edit(m, s); w.nodes[m].r.roles.cfg.Limits.Ledger = answers }
	for m := range w.configs {
		w.configs[m].Limits.Ledger = answers
	}
	w.authority.ManifestSHA256 = record.RunsNamelessManifest()
	return w
}

func newBelowWorldOver(w *cutWorld, room int) *cutWorld {
	limits := func(l *logicalview.Limits) {
		l.Claims, l.Versions, l.Ledger, l.MaxSnapshotBytes = room, room+1, 1024, 256<<10
	}
	w.edit = func(m int, s *startsConfig) {
		s.frames = 1 << 30
		c := &w.nodes[m].r.roles.cfg
		c.holds = func(ctx context.Context, frames []record.NormalRef) error { return w.svc[m].holds(ctx, frames) }
		c.planner = resumingPlanner
		limits(&c.Limits)
	}
	for m := range w.configs { // a node that starts again recovers with them, before the world edits it
		limits(&w.configs[m].Limits)
	}
	return w
}

// serveBelow is serve, and then work for transactions, whose clients wait until all nodes looked for earlier data.
func (w *cutWorld) serveBelow(transactions int) {
	w.t.Helper()
	w.serve()
	w.readyChecked()
	if !w.work(transactions) {
		w.t.Fatal("dark")
	}
	w.rounds()
}

// room waits until A's view has at most claims left.
func (w *cutWorld) room(claims int) {
	w.t.Helper()
	w.until("room in A's view", func() bool { return len(w.closure().view.Claims()) <= claims })
}

// A's view has room for ten writes and takes thirty in each life, with a transaction, while the nodes trim. No start is
// due but by the view. What it gave up is in the starts: a recovery from the trimmed disks has the history of the full replay.
func TestAViewGivesUpWhatLiesBelowAnAgreedStart(t *testing.T) {
	w := newBelowWorld(t, 720, 10)
	for life := range 2 {
		w.serveBelow(life + 1)
		for n := range 15 {
			w.more()
			w.room(5)
			if frames := len(w.closure().frames.Refs()); frames > 130 {
				t.Fatalf("A keeps %d frames after %d pairs", frames, n+1)
			}
			if n%5 == 4 {
				for m := range w.nodes {
					if err := w.trim(m); err != nil && !errors.Is(err, errTrimNoStart) {
						t.Fatal(m, err)
					}
				}
			}
		}
		if gone := w.gone(roleA); gone[roleC] == 0 {
			t.Fatalf("A trimmed nothing of its copy of C's journal: %v", gone)
		}
		w.stop2()
		w.cut(true)
		got, whole := w.recovered()
		sameHistory(t, fmt.Sprintf("life %d", life), got, whole)
		w.stop()
	}
}

// A memory role that still holds a slot whose frames a trim took lets it go under the start, and only then.
func TestAStartCoversWhatATrimTook(t *testing.T) {
	w := newBelowWorld(t, 721, 24)
	edit := w.edit
	w.edit = func(m int, s *startsConfig) { edit(m, s); s.frames = 1 } // as in every other cutWorld
	w.serveBelow(1)
	ofC := w.svc[roleC].current().own.Stream()
	var all []record.NormalRef
	w.known(4)
	if err := eachFrame(t.Context(), CheckpointStream{Stream: ofC, Source: w.svc[roleC].current().own}, func(_ []byte, ref record.NormalRef) (bool, error) {
		all = append(all, ref)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, a := t.Context(), w.svc[roleA]
	w.until("copy of all that C wrote", func() bool { return a.holds(ctx, all[len(all)-1:]) == nil })
	w.trimmedAll(nil)
	low := w.gone(roleA)[roleC] + 1
	src, err := a.current().receiver.Copy(ofC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Read(ctx, all[0]); err == nil || low < 3 {
		t.Fatalf("nothing was trimmed: %v, the copy begins at %d", err, low)
	}
	if err := a.holds(ctx, all[:low-1]); err != nil {
		t.Errorf("frames below the start that a trim took: %v", err)
	}
	if err := a.holds(ctx, all[:low+1]); err != nil {
		t.Errorf("a slot of which the trim took a part: %v", err)
	}
	other := all[low-1]
	other.SHA256[0]++
	if a.holds(ctx, []record.NormalRef{other}) == nil || a.holds(ctx, []record.NormalRef{all[0], other}) == nil {
		t.Error("a frame that is there, and is another one, counts as covered")
	}
	agreed, _ := w.stores[roleA].Agreed()
	w.until("start of the present authority", func() bool { return len(a.beyondStart(a.current(), all[:1])) == 0 })
	hash := a.current().starts.hash
	a.current().starts.hash[0]++
	if a.holds(ctx, all[:1]) == nil {
		t.Error("a start of another authority covers a frame")
	}
	a.current().starts.hash = hash
	last := agreed.At(ofC)
	if cut := []record.NormalRef{*last}; len(a.beyondStart(a.current(), cut)) == 0 {
		t.Error("the frame at the cut, which stays at every trim, counts as trimmed")
	}
}

// A frame that is missing behind the cut of the start is a loss, and so is one that is still in the copy's range.
func TestOnlyFramesBelowTheStartCountAsTrimmed(t *testing.T) {
	at := func(n uint64) record.NormalRef { return record.NormalRef{Sequence: n} }
	frames := []record.NormalRef{at(3), at(4), at(5), at(6)}
	other := at(1)
	other.Stream.Epoch++
	for _, c := range []struct {
		cut, low uint64
		left     []record.NormalRef
	}{{5, 9, frames[2:]}, {9, 5, frames[2:]}, {3, 3, frames}, {9, 9, nil}} {
		if left := withoutTrimmed(append([]record.NormalRef{other}, frames...), at(c.cut), c.low); !slices.Equal(left, append([]record.NormalRef{other}, c.left...)) {
			t.Errorf("cut %d, copy from %d: %d frames are left", c.cut, c.low, len(left))
		}
	}
}

// unretired is an agreed start at the newest slot, with six writes that A's view does not give up by itself.
func (w *cutWorld) unretired() keepstore.KeptStart {
	w.t.Helper()
	for range 3 {
		w.more()
	}
	w.svc[roleA].current().starts.again = time.Now().Add(time.Hour)
	newest, _ := w.closure().published.Newest()
	return w.agreed(newest.Slot.Serial - 1)
}

// A transaction still rests on the slot before its session's, which may be a write that the view gave up long ago.
func TestATransactionGoesOnAboveWhatTheViewGaveUp(t *testing.T) {
	w := newBelowWorld(t, 725, 10)
	w.serve()
	w.readyChecked()
	w.more() // the session comes behind a write
	for n := 1; n < 4; n++ {
		if !w.work(n) {
			t.Fatal("dark")
		}
		for range 6 {
			w.more()
			w.room(5)
		}
	}
}

// A start that says something else than the view ends the retirement, and the starts, for as long as the authority lasts.
func TestAStartThatContradictsTheViewEndsIt(t *testing.T) {
	w := newBelowWorld(t, 722, 10)
	w.serveBelow(1)
	at := w.unretired()
	r := w.svc[roleA].current()
	start, images, ok, err := w.stores[roleA].LoadDigest(t.Context(), at.Digest)
	if err != nil || !ok {
		t.Fatal(err)
	}
	cl := w.closure()
	good, err := cl.below(start, images)
	if err != nil || len(good.claims) == 0 {
		t.Fatalf("%+v, %v", good, err)
	}

	file := slices.IndexFunc(images[0].Image.Entries, func(e storage.Entry) bool { return e.Name != "" })
	other := []storage.Snapshot{{Image: storage.CopyImage(images[0].Image), Data: images[0].Data}}
	other[0].Image.Entries[file].Name += "x"
	less := *start
	less.Checkpoint.Mixed.Identities = slices.DeleteFunc(slices.Clone(less.Checkpoint.Mixed.Identities), func(i record.MixedIdentity) bool { return i.Operation == good.claims[0].claim.Stage.Claim })
	for what, do := range map[string]func() (*belowStart, error){
		"another name":         func() (*belowStart, error) { return cl.below(start, other) },
		"no image":             func() (*belowStart, error) { return cl.below(start, nil) },
		"an operation lacks":   func() (*belowStart, error) { return cl.below(&less, images) },
		"files of a later one": func() (*belowStart, error) { return cl.below(atSlot(start, good.claims[0].slot()), images) },
	} {
		if b, err := do(); b != nil || !errors.Is(err, errContradiction) {
			t.Errorf("%s: %+v, %v", what, b, err)
		}
	}
	if b, err := cl.below(atSlot(start, 0), images); b != nil || err != nil {
		t.Errorf("a start below all versions of the view: %+v, %v", b, err)
	}

	before := len(cl.view.Claims())
	good.claims[0].answer.serial++ // now it is about another claim than the view's
	r.starts.again = time.Time{}
	w.until("contradiction", func() bool { return w.reported(roleA, errContradiction.Error()) })
	good.claims[0].answer.serial--
	r.starts.again = time.Time{} // it would go through now
	w.step2(20)
	if !errors.Is(r.starts.broken, errContradiction) {
		t.Errorf("the starts go on: %v", r.starts.broken)
	}
	if last, _ := w.stores[roleA].Last(); !w.reported(roleA, errContradiction.Error()) || last.Digest != at.Digest && last.Predecessor != at.Digest || len(cl.view.Claims()) != before {
		t.Fatal("A went on beside a contradiction")
	}
}

func atSlot(s *origintxn.Start, serial uint64) *origintxn.Start {
	out := *s
	out.Checkpoint.Manifest.Cut.Slot.Serial = serial
	return &out
}

// step2 steps every node n times, with what they send each other.
func (w *cutWorld) step2(n int) {
	w.t.Helper()
	i := 0
	w.until("steps", func() bool { i++; return i > n })
}

// The turn takes nothing if anything changed since the claims were compared.
func TestATurnBelowAStartTakesAllOrNothing(t *testing.T) {
	w := newBelowWorld(t, 723, 10)
	w.serveBelow(1)
	at := w.unretired()
	start, images, _, err := w.stores[roleA].LoadDigest(t.Context(), at.Digest)
	if err != nil {
		t.Fatal(err)
	}
	cl := w.closure()
	b, err := cl.below(start, images)
	if err != nil {
		t.Fatal(err)
	}
	turn := func(b *belowStart) error {
		return cl.serial.Sequence(t.Context(), func(ctx context.Context) error { return cl.giveUpBelow(ctx, b) })
	}
	before := len(cl.view.Claims())
	less, more := *b, *b
	less.claims = b.claims[1:]
	copied := *b.claims[0].answer
	more.claims = append([]leavingClaim{{claim: b.claims[0].claim, answer: &copied, grant: b.claims[0].grant}}, b.claims[1:]...)
	for what, b := range map[string]*belowStart{"a claim less": &less, "another answer": &more} {
		if err := turn(b); !errors.Is(err, errKept) || len(cl.view.Claims()) != before {
			t.Errorf("%s: %v, %d claims of %d", what, err, len(cl.view.Claims()), before)
		}
	}
	cl.source.fenced.Store(true)
	if err := cl.giveUpBelow(t.Context(), b); !errors.Is(err, errKept) {
		t.Errorf("a closure that was released: %v", err)
	}
	cl.source.fenced.Store(false)
	if err := cl.releasePublished(); err != nil {
		t.Fatal(err)
	}
	if err := turn(b); err != nil || len(cl.view.Claims()) != before-len(b.claims) {
		t.Fatalf("%v, %d claims", err, len(cl.view.Claims()))
	}
	if cl.trust.turn != nil {
		t.Error("the trust stays open behind the turn")
	}
}

// While node C does not answer, no start is agreed on, so a full view expects no room and says NO_SPACE. Before that,
// and once C is back, it says that the room is not there yet.
func TestAFullViewWaitsOnlyForAStartThatMayCome(t *testing.T) {
	w := newBelowWorld(t, 724, 6)
	w.serveBelow(1)
	hash := review6bHash(t, w.authority)
	a := w.nodes[roleA].r
	w.until("steps of A", func() bool { return a.roomBelowStarts(hash) })
	other := hash
	other[0]++
	if a.roomBelowStarts(other) {
		t.Error("room for a view of another authority")
	}
	w.more()
	w.more()
	w.until("start that B does not make", func() bool {
		return !a.roomBelowStarts(hash) && w.reported(roleA, "WAITING(start)")
	}, roleA, roleC)
	for n := 0; ; n++ {
		if s := w.asks(fmt.Sprint("more ", n)).status(); s.Denied == nil && n < 6 {
			continue
		} else if s.Denied == nil || fsapi.Errno(s.Denied.Code) != fsapi.NoSpace {
			t.Fatalf("a write into a full view: %+v", s)
		}
		break
	}
	gate := w.closure().runs.gate
	if err := gate.enter(origintxn.RunRequest{Slots: 1, Transaction: true}); !errors.Is(err, fsapi.NoSpace) || !errors.Is(err, logicalview.ErrFull) {
		t.Errorf("a transaction into a full view: %v", err)
	}
	gate.c.Later = func() bool { return true }
	if err := gate.enter(origintxn.RunRequest{Slots: 1, Transaction: true}); errors.Is(err, fsapi.NoSpace) || !errors.Is(err, fsapi.Unavailable) {
		t.Errorf("a transaction that room will come for: %v", err)
	}
	w.room(2)
	w.until("room to expect", func() bool { return a.roomBelowStarts(hash) })
	w.more()
}

type fullView struct {
	sequencer.View
	why error
}

func (v fullView) Stage(context.Context, logicalview.Stage) (record.Hash, error) {
	return record.Hash{}, v.why
}

// A write into a full view waits only if room will come, and only for room.
func TestAWriteWaitsForRoomThatAStartWillGive(t *testing.T) {
	yes, no := func() bool { return true }, func() bool { return false }
	other := errors.New("another reason")
	for _, c := range []struct {
		later  func() bool
		why    error
		waits  bool
		starts bool
	}{
		{yes, logicalview.ErrFull, true, false}, {no, logicalview.ErrFull, false, false}, {nil, logicalview.ErrFull, false, false}, {yes, other, false, false},
		// Only the receipts are in the way: a start comes for them, and no checkpoint of a producer without starts.
		{yes, logicalview.ErrReceipts, true, true}, {no, logicalview.ErrReceipts, false, true}, {yes, logicalview.ErrReceipts, false, false}, {yes, fsapi.NoSpace, false, true},
	} {
		v := publishingView{View: fullView{why: c.why}, later: c.later, starts: c.starts}
		if _, err := v.Stage(t.Context(), logicalview.Stage{}); errors.Is(err, sequencer.ErrLater) != c.waits || !c.waits && !errors.Is(err, c.why) {
			t.Errorf("%v: %v, not whether it waits: %v", c.why, err, c.waits)
		}
	}
}
