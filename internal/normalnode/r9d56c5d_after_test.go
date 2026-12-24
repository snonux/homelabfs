package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review of 9d5 slice 6c5d: the turn that is stopped halfway, and everything old that
// comes after a retirement.

// r9Stops ends after some questions for its error.
type r9Stops struct {
	context.Context
	left atomic.Int64
}

func (c *r9Stops) Err() error {
	if c.left.Add(-1) < 0 {
		return context.Canceled
	}
	return nil
}

// A turn that is stopped at any point, also between its marks and the retirement, takes all
// or none, and the next pass over the same checkpoint or a later one ends it.
func TestR9d56c5dStoppedInsideTheTurn(t *testing.T) {
	var none, marked, all int
	for n := range int64(9) {
		w := newRetireWorld(t, 52000+uint64(n), 3)
		w.fed(4)
		r := w.prepared()
		if err := w.p.compare(r); err != nil {
			t.Fatal(err)
		}
		ctx := &r9Stops{Context: t.Context()}
		ctx.left.Store(n)
		_, err := w.p.takeTurn(ctx, w.generation(), r)
		if live := w.live(); err == nil && len(live) == 0 {
			all++
			continue
		} else if err == nil || len(live) != 4 {
			t.Fatalf("stopped at %d: %v, claims of %v", n, err, live)
		}
		none++
		newest, _ := r.cl.published.Newest()
		if state, err := r.cl.view.CheckpointState(t.Context(), newest); err != nil {
			t.Fatal(err)
		} else if state.Frontiers.Installed != nil {
			marked++
		}
		if n%2 == 0 {
			w.fed(3) // the next pass has another cut
		}
		w.mustPass(w.p)
		w.keeps(fmt.Sprint("after a stop at ", n))
		w.crashed(w.published())
	}
	if none == 0 || marked == 0 || all == 0 {
		t.Fatalf("%d stopped, %d of them behind a mark, %d whole", none, marked, all)
	}
}

// r9Old are all of C's envelopes to A that are no part of the start of a session.
func (w *retireWorld) r9Old() (old []transport.Frame) {
	for _, f := range w.r9Sent(roleC, roleA) {
		if c, err := record.DecodeControl(f.Body); err == nil {
			switch c.Payload.(type) {
			case record.SessionManifest, record.SessionReady, record.ReadRequest:
				continue
			}
		}
		old = append(old, f)
	}
	return old
}

// r9Forget lets the network deliver a REQUEST that it has seen: memNet drops a second one.
func (w *retireWorld) r9Forget() {
	w.net.mu.Lock()
	defer w.net.mu.Unlock()
	clear(w.net.requested)
}

// r9Repeat sends old again, each on a session that lives, and returns what A says to each.
func (w *retireWorld) r9Repeat(old []transport.Frame) (said []string) {
	w.t.Helper()
	for _, f := range old {
		if !w.nodes[roleA].r.SessionReady(w.sessionOf(roleC)) {
			w.away(roleC, w.sessionOf(roleC))
			w.net.settle()
			w.net.open(roleA, roleC)
		}
		from := len(w.r9Sent(roleA, roleC))
		if c, err := record.DecodeControl(f.Body); err == nil {
			w.r9Forget()
			_ = w.net.send(roleC, roleA, c.Payload)
		} else {
			_ = w.net.carriers[roleC].Data(w.t.Context(), w.nodes[roleA].launch, f.Body)
		}
		w.net.settle()
		var answer []string
		for _, a := range w.r9Sent(roleA, roleC)[from:] {
			if c, err := record.DecodeControl(a.Body); err == nil {
				answer = append(answer, fmt.Sprintf("%T %+v", c.Payload, c.Payload))
			} else {
				answer = append(answer, fmt.Sprintf("%x", a.Body))
			}
		}
		said = append(said, strings.Join(answer, "; "))
	}
	return said
}

// Every message that C ever sent comes again after the retirement, with a CANCEL for each
// operation: A says what it said to the same repeat before the retirement, and no slot, name,
// byte, claim or place in the ledger changes.
func TestR9d56c5dEverythingAgain(t *testing.T) {
	w := newRetireWorld(t, 52100, 3)
	file := w.file(roleC, "file")
	w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("first")})
	w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("second")})
	w.writes(roleB, "of B")
	w.net.settle()
	w.copies.feedAll()
	old := w.r9Old()
	var cancels []record.Cancel
	for _, f := range old {
		if c, err := record.DecodeControl(f.Body); err == nil {
			if q, ok := c.Payload.(record.Request); ok {
				cancels = append(cancels, record.Cancel{Operation: q.Operation})
			}
		}
	}
	repeat := func() (said []string) {
		said = w.r9Repeat(old)
		for _, c := range cancels {
			from := len(w.r9Sent(roleA, roleC))
			if err := w.net.send(roleC, roleA, c); err != nil {
				t.Fatal(err)
			}
			for _, a := range w.r9Sent(roleA, roleC)[from:] {
				if m, err := record.DecodeControl(a.Body); err == nil {
					said = append(said, fmt.Sprintf("%T %+v", m.Payload, m.Payload))
				}
			}
		}
		return said
	}
	w.copies.releases("all", false) // the memory role's part is the business of 6c3
	before := repeat()
	if n := len(w.live()); n != 4 || len(cancels) != 3 {
		t.Fatalf("%d claims, %d requests", n, len(cancels))
	}
	w.mustPass(w.p)
	w.keeps("the pass")
	use, next := w.use(), w.closureOfA().serial.Next()
	after := repeat()
	if !slices.Equal(before, after) {
		for i := range min(len(before), len(after)) {
			if before[i] != after[i] {
				t.Errorf("message %d: %s\nthen %s", i, before[i], after[i])
			}
		}
		t.Errorf("%d and %d answers", len(before), len(after))
	}
	w.keeps("everything again")
	if w.published() != 4 || w.use() != use || w.closureOfA().serial.Next() != next {
		t.Fatalf("slot %d, ledger %+v then %+v, A's stream %d then %d", w.published(), use, w.use(), next, w.closureOfA().serial.Next())
	}
	if r := w.done(roleB, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 64}); r.Code != fsapi.OK || string(r.Data) != "second" {
		t.Fatalf("%v %q", r.Code, r.Data)
	}
	all, kinds := strings.Join(after, "; "), map[string]int{}
	for _, kind := range []string{"record.Published", "record.RequestReply", "record.CancelReply"} {
		kinds[kind] = strings.Count(all, kind)
	}
	// A repeated REQUEST, fragment or choice is refused, before and after.
	if kinds["record.Published"] != 3 || kinds["record.CancelReply"] != 3 {
		t.Errorf("too few answers to compare: %v", kinds)
	}
	t.Logf("%d messages and %d cancels; answers %v", len(old), len(cancels), kinds)
}

// The view is full of claims that a proven checkpoint has and the memory role kept. No write
// goes. Once the copies come, one pass empties it without a new slot, and writes go on. The
// same at the end of the ledger: there no new write goes, and still all retires.
func TestR9d56c5dFullViewAndFullLedger(t *testing.T) {
	limits := ledgerLimits(1000)
	limits.MaxSnapshotBytes = 512 << 10
	v := newClientWorldLimited(t, 52200, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}, limits)
	w := &retireWorld{claimWorld: &claimWorld{clientWorld: v, disk: newStoreDisk(t, vfs.Config{Seed: 52200, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})}, copies: copiesFor(v), every: 16}
	w.copies.asInventory()
	w.p = w.producerAt(roleA, w.disk, w.every)
	made := 0
	for ; made < 80; made++ {
		r, err := w.create([]int{roleB, roleC}[made%2], fmt.Sprint("file ", made))
		if err != nil || w.code(r) != fsapi.OK {
			break
		}
	}
	if made < 60 || made >= 64 {
		t.Fatalf("full after %d", made)
	}
	w.net.settle()
	w.copies.feedAll()
	w.without(func() { w.mustPass(w.p) })
	if len(w.live()) != made {
		t.Fatalf("%d claims", len(w.live()))
	}
	w.mustPass(w.p)
	w.keeps("the full view")
	w.writes(roleB, "more of B")
	w.writes(roleC, "more of C")
	w.net.settle()
	w.crashed(uint64(made))

	c := newClientWorldLimited(t, 52210, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}, ledgerLimits(12))
	f := &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{})}, copies: copiesFor(c), every: 2}
	f.copies.asInventory()
	f.p = f.producerAt(roleA, f.disk, f.every)
	t.Cleanup(func() { stopProducer(t, f.p) })
	for made = 0; made < 20; made++ {
		r, err := f.create([]int{roleB, roleC}[made%2], fmt.Sprint("file ", made))
		if err != nil || f.code(r) != fsapi.OK {
			break
		}
	}
	if made < 3 || made >= 12 {
		t.Fatalf("the ledger is full after %d", made)
	}
	f.net.settle()
	f.copies.feedAll()
	f.mustPass(f.p)
	if live := f.live(); len(live) > 0 && live[0] <= uint64(made) {
		t.Fatalf("claims of %v stay", live)
	}
	if r, err := f.create(roleB, "one more"); err == nil && f.code(r) == fsapi.OK {
		t.Fatal("the retirement made room in the permanent ledger")
	}
	t.Logf("the ledger was full after %d", made)
}

// A exits after its passes retired everything: the view closes, no second one starts over the
// data, and the producer that is still there writes nothing any more.
func TestR9d56c5dExitAndSecondInstall(t *testing.T) {
	w := newRetireWorld(t, 52300, 3)
	w.fed(4)
	w.mustPass(w.p)
	w.fed(1) // one claim is left
	a := w.nodes[roleA].r
	if err := a.Install(another(w.authority)); err == nil || !strings.Contains(err.Error(), errHeld.Error()) {
		t.Fatalf("over a claim: %v", err)
	}
	before := diskFiles(t, w.disk)
	_ = w.p.pass(t.Context())
	if !maps.Equal(before, diskFiles(t, w.disk)) {
		t.Fatal("the store changed")
	}

	w = newRetireWorld(t, 52310, 3)
	w.fed(4)
	w.mustPass(w.p)
	a = w.nodes[roleA].r
	for range 2 {
		if err := a.Install(another(w.authority)); err == nil || !strings.Contains(err.Error(), errGone.Error()) {
			t.Fatalf("a second view: %v", err)
		}
	}
	if err := a.Close(); err != nil {
		t.Fatalf("the exit: %v", err)
	}
	w.crashed(4)
}

// Names and bytes that are ordinary for a client. Whatever A accepts is proven, compared and
// retired, and never a contradiction.
func TestR9d56c5dOrdinaryNamesAndBytes(t *testing.T) {
	every := make([]byte, 256)
	for i := range every {
		every[i] = byte(i)
	}
	for i, name := range []string{"caf\xe9", "\xff\xfe", "<&>\u2028\"\\", "a\x01b", "new\nline", strings.Repeat("n", 255), "e\u0301", "\u00e9", " ", "\ufffd"} {
		t.Run(fmt.Sprintf("%.20q", name), func(t *testing.T) {
			t.Parallel()
			w := newRetireWorld(t, 52400+uint64(i), 1)
			r, err := w.create(roleC, name)
			if err != nil {
				t.Skipf("not admitted: %v", err)
			}
			result, err := r.Completion().Wait(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if result.Code != fsapi.OK {
				t.Skipf("refused: %v", result.Code)
			}
			w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: result.Attr.Object, Data: every})
			w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: result.Attr.Object, Offset: 1000, Data: every[:1]})
			w.writes(roleB, "of B")
			w.net.settle()
			w.copies.feedAll()
			if err := w.p.pass(t.Context()); err != nil {
				t.Fatalf("accepted, and no pass: %v", err)
			}
			w.keeps("the pass")
			w.crashed(4)
			k := w.newest()
			if got := bySlot(k.state.Claims)[0].Stage.Operations[0].Entries[0].After.Name; got != name {
				t.Errorf("the checkpoint's claim has the name %q", got)
			}
			found := false
			for _, e := range k.files.Image.Entries {
				found = found || e.Name == name
			}
			if !found {
				t.Errorf("the checkpoint's files do not have the name: %+v", k.files.Image.Entries)
			}
		})
	}
}

// The key goes away over a store whose claims are gone from the view, and comes back.
func TestR9d56c5dKeyAwayAndBack(t *testing.T) {
	w := newRetireWorld(t, 52500, 2)
	w.fed(4)
	w.mustPass(w.p)
	w.fed(2)
	before := diskFiles(t, w.disk)
	w.withoutKey(func() {
		for range 2 {
			w.again()
			if err := w.p.pass(t.Context()); !errors.Is(err, errRetirementKey) {
				t.Fatal(err)
			}
		}
		if a := w.nodes[roleA].r; a.adminRetirement(nil) != nil || a.adminLedger() == nil {
			t.Fatal("the status")
		}
	})
	if !maps.Equal(before, diskFiles(t, w.disk)) {
		t.Fatal("something was written")
	}
	w.keeps("without the key", 5, 6)
	w.again() // the key needs a new start
	w.mustPass(w.p)
	w.keeps("with the key")
	w.crashed(6)
}

// S1 of the review: the status was too good in two cases. The test was written to hold what
// it said then; since the correction (6c5e) it wants the warning.
func TestR9d56c5dStatusTooGood(t *testing.T) {
	t.Run("damage beside a turn that goes through", func(t *testing.T) {
		w := newRetireWorld(t, 52600, 3)
		w.fed(4)
		r := w.prepared()
		w.copies.releases("up to the cut", false)
		whole := diskFiles(t, w.copies.disk)
		w.fed(2)
		if damage(t, w.copies.disk.Simulator, "/s0", whole) == 0 {
			t.Fatal("nothing is damaged")
		}
		found := r.cl.releasePublished()
		if err := w.finish(r); err != nil || found == nil {
			t.Fatalf("the turn: %v; the release: %v", err, found)
		}
		w.keeps("the turn", 5, 6)
		if state, through, refused := w.status(); state != "WARNING(one-disk)" || through != 4 || len(refused) != 1 {
			t.Fatalf("%s through %d, refused %q", state, through, refused)
		}
	})
	t.Run("a new round finds no copy", func(t *testing.T) {
		w := newRetireWorld(t, 52610, 3)
		w.fed(4)
		w.mustPass(w.p)
		empty := copiesFor(w.clientWorld)
		w.copies.rcv = empty.rcv
		w.more(3)
		if err := w.p.pass(t.Context()); err == nil {
			t.Fatal("a pass without a copy")
		}
		if state, through, refused := w.status(); state != "WARNING(one-disk)" || through != 4 || len(refused) != 3 {
			t.Fatalf("%s through %d, refused %q", state, through, refused)
		}
	})
}
