package fsservice

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

func reviewLaterView(t *testing.T, f *txFixture) []storage.Snapshot {
	t.Helper()
	f.idle()
	cut := f.view.Frontiers().Visible
	if cut == nil {
		return nil
	}
	state, err := f.view.CheckpointState(t.Context(), *cut)
	if err != nil {
		t.Fatal(err)
	}
	return state.Versions[0].Images
}

// reviewLaterWork is request number of a history: names of both volumes, a link that a rename
// then moves, a symlink, and a rename onto an object that is there.
func reviewLaterWork(f *txFixture, number uint64) fsapi.ExecuteRequest {
	u := txconformance.User
	switch number {
	case 1:
		return f.move()
	case 2:
		return f.request(2, fsapi.Rename, one("d/s"), two("sym"), u, nil)
	case 3:
		return f.request(3, fsapi.Link, two("t/existing"), one("again"), u, nil)
	case 4:
		return f.request(4, fsapi.Rename, two("sym"), one("d/s"), u, nil)
	case 5:
		return f.request(5, fsapi.Rename, one("again"), two("z"), u, nil)
	}
	return f.request(number, fsapi.Rename, two("z"), one("again"), u, nil)
}

// A chain of up to five authorities, each cut at some message, also within its own
// resumption and before its first grant. The view of the last one is captured, and must be
// taken by its successor and by one behind a further authority. No view of an earlier
// moment, and none with receipts of a replay where a publication stands, may be.
func TestReviewCapturedLaterOverManyAuthorities(t *testing.T) {
	start, end := messages(t)
	seen := map[[3]int]int{} // how far claim, plan and result are behind the last authority
	three, silent, apart := 0, 0, 0
	for seed := uint64(0); seed < 14; seed++ {
		r := rand.New(rand.NewPCG(seed, 5))
		f := openTx(t, nil, nil)
		number := uint64(1)
		lives := 2 + r.IntN(3)
		for life := range lives {
			if life > 0 {
				f.down()
				from, n := f.moved(), 1+r.IntN(3*(end-start))
				if r.IntN(5) == 0 {
					n = 0
				}
				f.mu.Lock()
				f.next = func(i int) bool { return i > from+n }
				f.mu.Unlock()
				if err := f.reopen(uid(6), uid(8)); err != nil {
					t.Fatalf("seed %d life %d: %v", seed, life, err)
				}
				if n == 0 {
					silent++
				}
				for resumed := false; !resumed && f.moved() <= from+n; { // a request before that is INDETERMINATE
					select {
					case <-f.Resumed():
						resumed = true
					default:
						runtime.Gosched()
					}
				}
			} else {
				from, n := f.moved(), 1+r.IntN(2*(end-start))
				f.mu.Lock()
				f.at = func(i int) bool { return i > from+n }
				f.mu.Unlock()
			}
			for {
				out := f.Execute(reviewLaterWork(f, number))
				f.idle()
				for range 2000 {
					if answered(out) != nil {
						break
					}
					runtime.Gosched()
				}
				got := answered(out)
				if got == nil || got.State != fsapi.Committed && got.State != fsapi.Aborted {
					break
				}
				if number++; number > 5 {
					number = 5
					break
				}
			}
		}
		f.mu.Lock()
		f.next = nil
		f.mu.Unlock()
		if err := f.Restart(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		views := [][]storage.Snapshot{reviewLaterView(t, f)}
		for ; number <= 6; number++ {
			if out := wait(t, f.Execute(reviewLaterWork(f, number))); out.State == fsapi.Committed {
				views = append(views, reviewLaterView(t, f))
			}
		}
		live := views[len(views)-1]
		if live == nil {
			continue
		}
		in := checkpointAtEnd(t, f)
		control, err := RecoverTransactions(t.Context(), in)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		last := len(in.Evidence.Predecessors) - 1
		planned := false
		for _, e := range control.recovered.Effects() {
			at := slices.Index(control.recoveredAuthorities(), e.Transaction.Result.Stream.Epoch)
			from := slices.IndexFunc(in.Evidence.Predecessors, func(a record.NormalAuthority) bool { return a.Sequencer == e.Transaction.Origin })
			seen[[3]int{last - from, last - e.PlannedAt(), last - at}]++
			if from < e.PlannedAt() && e.PlannedAt() < at {
				apart++
			}
			if at-e.PlannedAt() > 1 {
				three++
			}
			planned = planned || e.PlannedAt() == last
		}
		prepared := in.Offered
		in.Offered, in.Captured = nil, live
		got, err := RecoverTransactions(t.Context(), in)
		if err != nil || !reflect.DeepEqual(got.Images(), control.Images()) {
			t.Fatalf("seed %d: the true view is refused or differs: %v", seed, err)
		}
		for i, old := range views[:len(views)-1] {
			if old == nil || reflect.DeepEqual(old, live) {
				continue
			}
			bad := in
			bad.Captured = old
			if _, err := RecoverTransactions(t.Context(), bad); !errors.Is(err, fsapi.Stale) {
				t.Fatalf("seed %d: view %d, older than the checkpoint, is taken: %v", seed, i, err)
			}
		}
		bad := in
		bad.Captured = prepared
		if _, err := RecoverTransactions(t.Context(), bad); planned && !errors.Is(err, fsapi.Stale) {
			t.Fatalf("seed %d: prepared images are taken as captured ones: %v", seed, err)
		}
		f.idle()
		f.down()
		_, later := f.recovery(uid(6), uid(8))
		copy(later.Evidence.Witnesses, in.Evidence.Witnesses)
		want, err := RecoverTransactions(t.Context(), later)
		if err != nil {
			t.Fatal(err)
		}
		later.Evidence.Checkpoint, later.Captured = in.Evidence.Checkpoint, live
		if got, err := RecoverTransactions(t.Context(), later); err != nil || !reflect.DeepEqual(got.Images(), want.Images()) {
			t.Fatalf("seed %d: behind a further authority: %v", seed, err)
		}
	}
	t.Logf("claim, plan and result behind the last authority: %v; plan to result over more than one: %d; all three apart: %d; silent lives %d", seen, three, apart, silent)
	if three == 0 || silent == 0 {
		t.Fatal("the histories do not reach what is asked")
	}
}

func (h *TransactionHistory) recoveredAuthorities() []uint64 {
	var out []uint64
	for _, a := range h.authorities {
		out = append(out, a.Volumes[0].Epoch)
	}
	slices.Sort(out)
	return out
}

// The three parts of one rename under three authorities: claimed under the first, bound and
// decided under the second, finished by the third. The view of the third has what it adopted
// from a replay and its own work from its publications.
// Behind a start no captured view is taken, whatever checkpoint comes with it: not that of
// the start, not one that names its images, and not one without a start.
func TestReviewCapturedLaterBehindAStart(t *testing.T) {
	f := openTx(t, nil, nil)
	if got := wait(t, f.Execute(f.move())); got.State != fsapi.Committed {
		t.Fatal(got)
	}
	proof, start := startAtEnd(t, f)
	if got := wait(t, f.Execute(reviewLaterWork(f, 2))); got.State != fsapi.Committed {
		t.Fatal(got)
	}
	live := reviewLaterView(t, f)
	plain := checkpointAtEnd(t, f)
	in := from(plain, proof, start)
	in.Offered, in.Captured = nil, live
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("a checkpoint without a start, behind one: %v", err)
	}
	in.Evidence.Checkpoint = nil
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("no checkpoint: %v", err)
	}
	if _, err := RecoverTransactions(t.Context(), TransactionRecovery{Evidence: proof.Evidence, Images: proof.Images, Captured: proof.Offered, Limits: proof.Limits, MaxBytes: proof.MaxBytes, Retain: proof.Retain}); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("the checkpoint of the start: %v", err)
	}
	if _, err := RecoverTransactions(t.Context(), from(func() TransactionRecovery { x := plain; x.Evidence.Checkpoint, x.Offered = nil, nil; return x }(), proof, start)); err != nil {
		t.Errorf("the control: %v", err)
	}
}

func TestReviewCapturedLaterClaimBindAndFinishApart(t *testing.T) {
	start, end := messages(t)
	apart := 0
	for n := start + 3; n <= start+6; n++ { // behind the claim, before the bind
		for m := (end - start) * 2 / 3; m <= end-start+20 && apart < 2; m += 4 {
			f := openTx(t, nil, nil)
			f.mu.Lock()
			f.at = func(i int) bool { return i >= n }
			f.mu.Unlock()
			f.Execute(f.move())
			for f.moved() < n {
				runtime.Gosched()
			}
			f.down()
			from := f.moved()
			f.mu.Lock()
			f.next = func(i int) bool { return i > from+m }
			f.mu.Unlock()
			if err := f.reopen(uid(6), uid(8)); err != nil {
				t.Fatal(err)
			}
			for resumed := false; !resumed && f.moved() <= from+m; {
				select {
				case <-f.Resumed():
					resumed = true
				default:
					runtime.Gosched()
				}
			}
			out := f.Execute(f.move())
			for f.moved() <= from+m && answered(out) == nil {
				runtime.Gosched()
			}
			f.down()
			f.mu.Lock()
			f.next = nil
			f.mu.Unlock()
			if err := f.Restart(); err != nil {
				t.Fatalf("cuts %d, %d: %v", n, m, err)
			}
			wait(t, f.Execute(f.move()))
			if got := wait(t, f.Execute(reviewLaterWork(f, 2))); got.State != fsapi.Committed {
				t.Fatalf("cuts %d, %d: %+v", n, m, got)
			}
			live := reviewLaterView(t, f)
			in := checkpointAtEnd(t, f)
			control, err := RecoverTransactions(t.Context(), in)
			if err != nil {
				t.Fatal(err)
			}
			in.Offered, in.Captured = nil, live
			if got, err := RecoverTransactions(t.Context(), in); err != nil || !reflect.DeepEqual(got.Images(), control.Images()) {
				t.Fatalf("cuts %d, %d: the true view is refused or differs: %v", n, m, err)
			}
			e := control.recovered.Effects()[0]
			at := slices.Index(control.recoveredAuthorities(), e.Transaction.Result.Stream.Epoch)
			if e.Transaction.Origin != in.Evidence.Predecessors[0].Sequencer || e.PlannedAt() != 1 || at != 2 {
				continue
			}
			apart++
		}
	}
	if t.Logf("%d histories with all three apart", apart); apart == 0 {
		t.Fatal("no history has claim, bind and finish under three authorities")
	}
}
