package fsservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// The attacks of the third review of the resume part and of the publication's
// verifier (REVIEW-r15-resume-3.md).

// cutJournal takes the last lost frames off the journal of node.
func cutJournal(in *TransactionRecovery, node fsapi.UUID, lost int) (left int) {
	in.Evidence.Journals = slices.Clone(in.Evidence.Journals)
	for i, j := range in.Evidence.Journals {
		if j.Node == node {
			left = max(0, len(j.Frames)-lost)
			in.Evidence.Journals[i].Frames = j.Frames[:left:left]
		}
	}
	sealDisks(&in.Evidence)
	return left
}

func hasResult(t testing.TB, in TransactionRecovery, node fsapi.UUID) bool {
	t.Helper()
	for _, j := range in.Evidence.Journals {
		for _, raw := range j.Frames {
			rec, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := rec.Payload.(record.NormalResult); ok && j.Node == node {
				return true
			}
		}
	}
	return false
}

// Question 1: at every crash point and for every length of A's journal the
// honest copy is enough, and the durable COMMIT stands. So the two new refusals
// make no sound recovery wait.
func TestThirdReviewHonestCopyNeverWaits(t *testing.T) {
	start, end := messages(t)
	recovered := 0
	for n := start + 1; n <= end; n += 3 {
		f := crashedTx(t, n, nil)
		_, in := f.recovery(uid(6), uid(8))
		var chosen bool
		for _, e := range in.Evidence.Equivalents {
			found, err := origintxn.Survey(e.Frames)
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range found {
				chosen = chosen || x.Chosen[record.TxnDecisionKind]
			}
		}
		for lost := 0; ; lost++ {
			short := in
			left := cutJournal(&short, uid(6), lost)
			h, err := RecoverTransactions(t.Context(), short)
			if err != nil {
				t.Fatalf("message %d, %d frames lost: %v", n, lost, err)
			}
			for _, x := range h.recovered.Transactions() {
				if chosen && !x.Commit && x.Outcome == nil {
					t.Fatalf("message %d, %d frames lost: the COMMIT that B holds is gone", n, lost)
				}
			}
			recovered++
			if left == 0 {
				break
			}
		}
	}
	t.Logf("%d recoveries", recovered)
}

// Question 1: what one recovery kept is accepted by the next one unchanged,
// alone, with the journal, and twice.
func TestThirdReviewKeptCopiesAreAFixpoint(t *testing.T) {
	start, end := messages(t)
	for n := start + 1; n <= end; n += 4 {
		f := crashedTx(t, n, nil)
		_, in := f.recovery(uid(6), uid(8))
		var kept []origintxn.Equivalent
		in.Retain = func(_ context.Context, e []origintxn.Equivalent) error { kept = e; return nil }
		want, err := RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		first := kept
		sealed := in.Evidence.Equivalents
		journals := in.Evidence.Journals
		without := slices.DeleteFunc(slices.Clone(journals), func(j origintxn.Journal) bool { return j.Node == uid(6) })
		for name, x := range map[string]struct {
			copies   []origintxn.Equivalent
			journals []origintxn.Journal
		}{
			"kept and journal": {first, journals}, "kept alone": {first, without}, "kept twice": {slices.Concat(first, first), without}, "sealed and kept": {slices.Concat(sealed, first), journals},
		} {
			in.Evidence.Equivalents, in.Evidence.Journals = x.copies, x.journals
			sealDisks(&in.Evidence)
			got, err := RecoverTransactions(t.Context(), in)
			if err != nil {
				t.Fatalf("message %d, %s: %v", n, name, err)
			}
			if !reflect.DeepEqual(got.recovered.Transactions(), want.recovered.Transactions()) || !reflect.DeepEqual(got.images, want.images) {
				t.Fatalf("message %d, %s: another history", n, name)
			}
			if name == "kept and journal" && !reflect.DeepEqual(kept, first) {
				t.Fatalf("message %d: the kept copy grew", n)
			}
		}
	}
}

// Question 2: the caller keeps the sealed copy instead of what Retain receives,
// and later loses the disk. Where the journal was ahead of the copy the next
// recovery must refuse, never answer something else.
func TestThirdReviewKeepingTheSealedCopyFailsClosed(t *testing.T) {
	start, end := messages(t)
	seen := map[string]int{}
	for n := start + 1; n <= end; n++ {
		f := crashedTx(t, n, nil)
		next, in := f.recovery(uid(6), uid(8))
		sealed := slices.Clone(in.Evidence.Equivalents)
		if err := f.serve(next, in); err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		f.resumed()
		out := wait(t, f.Execute(f.move()))
		f.down()
		f.log.durable = nil // the disk
		next, in = f.recovery(uid(9), uid(8))
		in.Evidence.Journals = slices.DeleteFunc(in.Evidence.Journals, func(j origintxn.Journal) bool { return j.Node == uid(6) })
		sealDisks(&in.Evidence)
		in.Evidence.Equivalents = append(sealed, in.Evidence.Equivalents[len(in.Evidence.Equivalents)-1])
		err := f.serve(next, in)
		switch {
		case errors.Is(err, fsapi.Stale):
			seen["stale"]++
			continue
		case errors.Is(err, fsapi.Unavailable):
			seen["unavailable"]++
			continue
		case err != nil:
			t.Fatalf("message %d: %v", n, err)
		}
		f.resumed()
		if again := wait(t, f.Execute(f.move())); !reflect.DeepEqual(out, again) {
			t.Errorf("message %d: %+v became %+v", n, out, again)
		}
		seen["same"]++
	}
	t.Logf("%d crash points: %v", end-start, seen)
	if seen["stale"]+seen["unavailable"] == 0 {
		t.Fatal("the journal was never ahead: nothing was tested")
	}
}

// Question 3, the author's limit: an empty copy under the real holder's name.
// This documents its extent: it turns the answered COMMIT into nothing only if
// the journal has no result left; with one result it is refused.
func TestThirdReviewExtentOfAnEmptyCopyUnderTheHoldersName(t *testing.T) {
	f := openTx(t, nil, nil)
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	in.Evidence.Equivalents[0].Frames = nil
	refused, lostCommit := 0, 0
	for lost := 0; ; lost++ {
		short := in
		left := cutJournal(&short, uid(6), lost)
		h, err := RecoverTransactions(t.Context(), short)
		if hasResult(t, short, uid(6)) {
			refused++
			if !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("%d frames lost: %v", lost, err)
			}
		} else if err == nil {
			if x := h.recovered.Transactions(); len(x) == 0 || !x[0].Commit && x[0].Outcome == nil {
				lostCommit++
			}
		}
		if left == 0 {
			t.Logf("%d frames: %d lengths refused, %d lengths lose the COMMIT", lost, refused, lostCommit)
			break
		}
	}
	if refused == 0 || lostCommit == 0 {
		t.Fatalf("refused %d, lost %d: the documented limit has changed", refused, lostCommit)
	}
}

// Question 3: the copy is the real holder's, but was cut on its way, and the
// journal lost the same end. No result shows that hole. This documents that the
// caller has to prove that a copy arrived whole.
func TestThirdReviewExtentOfACopyCutOnItsWay(t *testing.T) {
	f := openTx(t, nil, nil)
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.idle()
	f.down()
	_, in := f.recovery(uid(6), uid(8))
	refused, lostCommit := 0, 0
	for lost := 0; ; lost++ {
		short := in
		left := cutJournal(&short, uid(6), lost)
		cut := in.Evidence.Equivalents[0]
		for _, j := range short.Evidence.Journals {
			if j.Node == uid(6) {
				cut.Frames = slices.DeleteFunc(slices.Clone(cut.Frames), func(a []byte) bool {
					return !slices.ContainsFunc(j.Frames, func(b []byte) bool { return bytes.Equal(a, b) })
				})
			}
		}
		short.Evidence.Equivalents = []origintxn.Equivalent{cut}
		h, err := RecoverTransactions(t.Context(), short)
		if err != nil {
			refused++
		} else if x := h.recovered.Transactions(); len(x) == 0 || !x[0].Commit && x[0].Outcome == nil {
			lostCommit++
		}
		if left == 0 {
			t.Logf("%d frames: %d lengths refused, %d lengths lose the COMMIT", lost, refused, lostCommit)
			break
		}
	}
	if lostCommit == 0 {
		t.Fatal("the documented limit has changed")
	}
}

// Question 3: the launch builds a second memory holder in the middle of the
// exchange, at every message, and that one is sealed. The journal lost any part
// of its end. What it can and cannot hide.
func TestThirdReviewSecondHolderOfOneLaunch(t *testing.T) {
	start, end := messages(t)
	seen := map[string]int{}
	for n := start + 1; n <= end; n += 5 {
		f := openTx(t, nil, nil)
		fired := false
		f.mu.Lock()
		f.at = func(i int) bool {
			if i >= n && !fired { // only the wire calls it, without its lock
				fired = true
				f.mu.Lock()
				defer f.mu.Unlock()
				a := f.lineage[0]
				f.memory = origintxn.NewMemory(origintxn.NewStreams(a.OwnerPartner, f.config.Journals), a)
				order, err := memory.NewOneOrder(a.OwnerPartner, a, f.config.Baseline, nil)
				if err == nil {
					err = f.memory.Share(order, f.config.Baseline)
				}
				if err != nil {
					t.Error(err)
				}
			}
			return false
		}
		f.mu.Unlock()
		first := f.Execute(f.move())
		f.idle()
		told := answered(first)
		f.down()
		_, in := f.recovery(uid(6), uid(8))
		for lost := 0; ; lost++ {
			short := in
			left := cutJournal(&short, uid(6), lost)
			h, err := RecoverTransactions(t.Context(), short)
			switch {
			case err != nil && !errors.Is(err, fsapi.Unavailable) && !errors.Is(err, fsapi.Stale):
				t.Fatalf("message %d: %v", n, err)
			case err != nil:
				seen["refused"]++
			case told == nil || told.State != fsapi.Committed:
				seen["nothing was answered"]++
			default:
				x := h.recovered.Transactions()
				if len(x) == 0 || !x[0].Commit && x[0].Outcome == nil {
					seen["an answered COMMIT is lost"]++
					if hasResult(t, short, uid(6)) {
						t.Errorf("message %d, %d frames lost: lost although a result is left", n, lost)
					}
				} else {
					seen["kept"]++
				}
			}
			if left == 0 {
				break
			}
		}
	}
	t.Log(seen)
}

// Question 4: several requests, among them one that is refused and one that is
// repeated, under a ledger. After each of three restarts, with the last COMMIT
// open at the first, the ledger knows exactly the committed requests, and a
// retired one stays retired.
func TestThirdReviewLedgerOverManyRestarts(t *testing.T) {
	f := openTx(t, func(c *logicalview.Config) { c.Limits.Ledger = 64 }, nil)
	link := func(n int, name string) fsapi.ExecuteRequest {
		return f.request(uint64(n), fsapi.Link, one("d/f"), two(name), txconformance.User, nil)
	}
	answers := []fsapi.TransactionOutcome{wait(t, f.Execute(link(1, "a"))), wait(t, f.Execute(link(2, "a"))), wait(t, f.Execute(link(3, "b")))}
	if answers[0].State != fsapi.Committed || answers[1].State == fsapi.Committed || answers[2].State != fsapi.Committed {
		t.Fatalf("%+v", answers)
	}
	f.CrashAfterDecision()
	wait(t, f.Execute(link(4, "c")))
	for round := range 3 {
		if err := f.Restart(); err != nil {
			t.Fatalf("restart %d: %v", round, err)
		}
		f.resumed()
		if out := wait(t, f.Execute(link(4, "c"))); out.State != fsapi.Committed {
			t.Fatalf("restart %d: the open COMMIT: %+v", round, out)
		}
		if use := f.view.Ledger(); use.IDs != 3 || use.WithoutEffect != 0 {
			t.Fatalf("restart %d: %+v", round, use)
		}
		for i, want := range answers {
			name := []string{"a", "a", "b"}[i]
			if got := wait(t, f.Execute(link(i+1, name))); !reflect.DeepEqual(got, want) {
				t.Fatalf("restart %d, request %d: %+v, was %+v", round, i+1, got, want)
			}
		}
		if f.Err() != nil {
			t.Fatal(f.Err())
		}
	}
	if out := wait(t, f.retire(4, false)); out.RetiredThrough != 4 {
		t.Fatalf("%+v", out)
	}
	if err := f.Restart(); err != nil {
		t.Fatal(err)
	}
	f.resumed()
	before := f.before()
	for n, name := range []string{"n1", "n2", "n3", "n4"} {
		if out := wait(t, f.Execute(link(n+1, name))); out.State != fsapi.RetiredID {
			t.Fatalf("retired request %d with other bytes: %+v", n+1, out)
		}
	}
	if !reflect.DeepEqual(before, f.before()) {
		t.Fatal("a retired request acted")
	}
	if out := wait(t, f.Execute(link(5, "d"))); out.State != fsapi.Committed {
		t.Fatalf("a new request: %+v", out)
	}
}

// Question 5: random renames and links over names, homes, foreign objects and
// replaced targets, also without effect. In each honest publication every
// subset of the operations is offered, filled up with empty operations, with an
// operation of one home under the other's name, and with one twice.
func TestThirdReviewEveryChangedHomeByName(t *testing.T) {
	published, empty, wrong := 0, 0, 0
	kinds := map[string]int{}
	for seed := range uint64(2) { // six seeds, 52 publications, passed once as well
		rng := rand.New(rand.NewPCG(seed, 77))
		f, v := openRealTx(t)
		v.before = func(c logicalview.Check) {
			honest := c.Stage.Operations
			published++
			for _, o := range honest {
				if len(o.Objects)+len(o.Entries) == 0 {
					empty++
				}
			}
			kinds[fmt.Sprintf("kind %d, %d operations", honest[0].Kind, len(honest))]++
			check := func(ops []storage.Operation) error {
				x := c
				x.Stage.Operations = ops
				return v.Verifier.Check(context.Background(), x)
			}
			var pool []storage.Operation
			for _, o := range honest {
				pool = append(pool, storage.CopyOperation(o))
			}
			for _, m := range c.Authority.Volumes {
				at := fsapi.Position{Volume: m.Volume, Generation: m.Generation, Configuration: m.Configuration, Epoch: m.Epoch}
				pool = append(pool, storage.Operation{ID: c.Stage.Claim, Kind: honest[0].Kind, Object: honest[0].Object, Position: at})
				for _, o := range honest {
					if o.Position.Volume != m.Volume {
						moved := storage.CopyOperation(o)
						moved.Position = at
						pool = append(pool, moved)
					}
				}
			}
			same := func(ops []storage.Operation) bool {
				if len(ops) != len(honest) {
					return false
				}
				for _, h := range honest {
					if !slices.ContainsFunc(ops, func(o storage.Operation) bool {
						return o.Position.Volume == h.Position.Volume && len(o.Objects) == len(h.Objects) && len(o.Entries) == len(h.Entries) &&
							(len(h.Objects) == 0 || reflect.DeepEqual(o.Objects, h.Objects)) && (len(h.Entries) == 0 || reflect.DeepEqual(o.Entries, h.Entries))
					}) {
						return false
					}
				}
				return true
			}
			for mask := range 1 << len(pool) {
				var ops []storage.Operation
				for i, o := range pool {
					if mask&(1<<i) != 0 {
						ops = append(ops, o)
					}
				}
				if len(ops) > 3 {
					continue
				}
				if err := check(ops); same(ops) != (err == nil) {
					t.Errorf("seed %d, publication %d, set %b: %v", seed, published, mask, err)
				}
				wrong++
			}
			if err := check(append(slices.Clone(honest), honest[0])); err == nil {
				t.Errorf("seed %d: one home twice", seed)
			}
		}
		for n := range uint64(12) {
			wait(t, f.Execute(f.script(rng, n+1)))
		}
		f.idle()
	}
	t.Logf("%d publications %v, %d operations without effect, %d sets", published, kinds, empty, wrong)
	if published < 10 {
		t.Fatal("too few publications")
	}
}
