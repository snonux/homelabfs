package fsservice

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/txconformance"
)

// txGate is the closure gate of the snapshot barrier.
type txGate struct{ closed atomic.Bool }

func (g *txGate) Closed() bool { return g.closed.Load() }

func txJournals(a record.NormalAuthority) origintxn.Journals {
	return func(node, volume record.UUID) record.OriginStream {
		return record.OriginStream{Cluster: a.Cluster, Volume: volume, Generation: uid(2), Configuration: uid(3), Epoch: a.Volumes[0].Epoch, Origin: node, Journal: uid(420)}
	}
}

// down stops A and loses everything but the synced journal.
func (h *txHarness) down() {
	h.mu.Lock()
	service := h.TransactionService
	h.at, h.crash, h.holding, h.held, h.queue = func(int) bool { return true }, false, false, nil, nil
	h.mu.Unlock()
	service.Close()
	h.idle()
	h.log.mu.Lock()
	defer h.log.mu.Unlock()
	h.log.volatile, h.log.fail = nil, 0
}

// recovery is what the next authority of node a with partner b starts from.
func (h *txHarness) recovery(a, b fsapi.UUID) (record.NormalAuthority, TransactionRecovery) {
	next := h.lineage[len(h.lineage)-1]
	h.seal(next)
	next.RegistryRevision++
	next.ManifestVersion++
	next.Volumes = slices.Clone(next.Volumes)
	for i := range next.Volumes {
		next.Volumes[i].Epoch++
	}
	h.launches += 2
	next.Sequencer, next.OwnerPartner = record.Launch{Node: a, Incarnation: uid(h.launches)}, record.Launch{Node: b, Incarnation: uid(h.launches + 1)}
	evidence := origintxn.RecoverInput{Predecessors: slices.Clone(h.lineage), Successor: next, Baseline: h.config.Baseline, Equivalents: slices.Clone(h.copies), Gone: slices.Clone(h.gone)}
	h.log.mu.Lock()
	defer h.log.mu.Unlock()
	for _, node := range next.Admitted {
		j := origintxn.Journal{Node: node}
		for _, frame := range h.log.durable {
			if rec, err := record.DecodeNormal(frame); err == nil && rec.Stream.Origin == node {
				j.Frames = append(j.Frames, frame)
			}
		}
		evidence.Journals = append(evidence.Journals, j)
	}
	sealDisks(&evidence)
	return next, TransactionRecovery{Evidence: evidence, Images: h.base.Baseline, MaxBytes: h.base.Limits.MaxSnapshotBytes, WithoutReceipts: h.base.NamelessEnd,
		Retain: func(context.Context, []origintxn.Equivalent) error { return nil }}
}

// sealDisks makes the sealed disks of the nodes whose journals in has, for each authority. A
// test that takes a journal away takes its disk away.
func sealDisks(in *origintxn.RecoverInput) {
	in.Witnesses = nil
	for _, a := range in.Predecessors {
		for _, j := range in.Journals {
			in.Witnesses = append(in.Witnesses, witness(a, j))
		}
	}
}

// witness is the sealed disk of j's node under authority a. It has the node's own journal
// only: A's ledger was in its memory.
func witness(a record.NormalAuthority, j origintxn.Journal) origintxn.Witness {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		panic(err)
	}
	w := origintxn.Witness{Authority: hash, Disk: selection.Disk{Node: j.Node}}
	for _, frame := range j.Frames {
		ref, err := record.NormalReference(frame)
		if err != nil {
			panic(err)
		}
		if ref.Stream.Epoch != a.Volumes[0].Epoch {
			continue
		}
		i := slices.IndexFunc(w.Disk.Ends, func(e selection.End) bool { return e.Stream == ref.Stream })
		if i < 0 {
			i = len(w.Disk.Ends)
			w.Disk.Ends = append(w.Disk.Ends, selection.End{Stream: ref.Stream, First: 1, Frames: map[uint64]record.NormalRef{}})
		}
		w.Disk.Ends[i].Through, w.Disk.Ends[i].Frames[ref.Sequence] = max(w.Disk.Ends[i].Through, ref.Sequence), ref
	}
	return w
}

// seal ends B's part in a, whose A is down, and keeps what B retained.
func (h *txHarness) seal(a record.NormalAuthority) {
	if slices.Contains(h.gone, a.Sequencer) {
		return // done before
	}
	h.gone = append(h.gone, a.Sequencer)
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		h.t.Fatal(err)
	}
	frames, err := h.memory.Seal()
	if err != nil {
		h.gone = append(h.gone, a.OwnerPartner)
		return
	}
	h.copies = append(h.copies, origintxn.Equivalent{Authority: hash, Holder: a.OwnerPartner, Missing: a.Sequencer.Node, Frames: frames})
}

// successor builds the view and the config of the next service.
func (h *txHarness) successor(next record.NormalAuthority, history *TransactionHistory) (TransactionConfig, error) {
	view := h.base
	view.Authority, view.Baseline, view.Used = next, history.Images(), history.Used()
	budget, err := admission.New(logicalBudget())
	if err != nil {
		return TransactionConfig{}, err
	}
	view.Budget = budget
	c := h.config
	c.FreshHistory, c.Authority, c.Journals, c.Baseline = false, next, txJournals(next), history.Baseline()
	h.partner = h.alone(&c, history.Generation())
	c.View, err = logicalview.New(context.Background(), view)
	return c, err
}

// reopen restarts the service on node a, with an empty partner b. It does not
// wait for the resumption.
func (h *txHarness) reopen(a, b fsapi.UUID) error {
	h.down()
	next, in := h.recovery(a, b)
	return h.serve(next, in)
}

// serve recovers in and starts the service of next.
func (h *txHarness) serve(next record.NormalAuthority, in TransactionRecovery) error {
	history, err := RecoverTransactions(context.Background(), in)
	if err != nil {
		return err
	}
	return h.start(next, history)
}

// start starts the service of next over history.
func (h *txHarness) start(next record.NormalAuthority, history *TransactionHistory) error {
	c, err := h.successor(next, history)
	if err != nil {
		return err
	}
	service, err := ResumeTransactionService(c, history)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.lineage = append(h.lineage, next)
	h.TransactionService, h.view, h.at = service, c.View, h.next
	h.memory = h.partner
	h.mu.Unlock()
	service.Resume()
	return nil
}

func (f *txFixture) resumed() {
	f.t.Helper()
	select {
	case <-f.Resumed():
	case <-f.t.Context().Done():
		f.t.Fatalf("not resumed: %v", f.Err())
	}
}

// committedDecision reads the journal alone.
func (l *txLog) committedDecision(t testing.TB) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	found, err := origintxn.Survey(l.durable)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range found {
		if e.Chosen[record.TxnDecisionKind] {
			return true
		}
	}
	return false
}

// A crash at every message, then a restart: the request is whole, its durable
// decision stands, and the same request gets one answer from then on.
func TestTransactionResumesAfterACrashAtEveryMessage(t *testing.T) {
	start, end := messages(t)
	seen := map[fsapi.OutcomeState]int{}
	for n := start + 1; n <= end; n++ {
		f := openTx(t, nil, nil)
		before := f.before()
		f.mu.Lock()
		f.at = func(i int) bool { return i >= n }
		f.mu.Unlock()
		first := f.Execute(f.move())
		for f.moved() < n {
			runtime.Gosched()
		}
		f.down()
		decided := f.log.committedDecision(t)
		told := answered(first)
		if err := f.Restart(); err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		status := wait(t, f.GetStatus(f.identity(1)))
		if decided && status.State != fsapi.Committed || told != nil && told.State == fsapi.Committed && !reflect.DeepEqual(*told, status) {
			t.Fatalf("message %d: decided %v, told %+v, status %+v", n, decided, told, status)
		}
		if status.Claimed { // its bytes are fixed, also after a restart
			other := f.request(1, fsapi.Link, one("d/f"), two("z"), txconformance.User, nil)
			if out := wait(t, f.Execute(other)); out.State != fsapi.Rejected || out.Code != fsapi.IDConflict {
				t.Fatalf("message %d: other bytes: %+v", n, out)
			}
		}
		out := wait(t, f.Execute(f.move()))
		again := wait(t, f.Execute(f.move()))
		if !reflect.DeepEqual(out, again) {
			t.Fatalf("message %d: two answers: %+v, %+v", n, out, again)
		}
		if told != nil && told.State == fsapi.Committed && !reflect.DeepEqual(*told, out) {
			t.Fatalf("message %d: the answer changed: %+v, was %+v", n, out, *told)
		}
		done, shut := f.effect(before)
		if shut || done != (out.State == fsapi.Committed) || decided && !done || f.Err() != nil || f.verifyGraph() != nil {
			t.Fatalf("message %d: decided %v, done %v, shut %v, %+v, %v, %v", n, decided, done, shut, out, f.Err(), f.verifyGraph())
		}
		if out.State == fsapi.Aborted && out.Code != fsapi.AuthorityUnavailable {
			t.Fatalf("message %d: %+v", n, out)
		}
		seen[out.State]++
	}
	if seen[fsapi.Committed] == 0 || seen[fsapi.Aborted] == 0 || len(seen) != 2 {
		t.Fatalf("outcomes %v", seen)
	}
}

// The journal fails at every sync, which closes the service; what it had
// synced before decides. B takes over from A's journal.
func TestTransactionTakeoverAfterEverySyncFailure(t *testing.T) {
	probe := openTx(t, nil, nil)
	first := probe.log.syncs + 1
	if out := wait(t, probe.Execute(probe.move())); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	last := probe.log.syncs
	for n := first; n <= last; n++ {
		f := openTx(t, nil, nil)
		before := f.before()
		f.log.mu.Lock()
		f.log.fail = n
		f.log.mu.Unlock()
		if out := wait(t, f.Execute(f.move())); out.State != fsapi.Indeterminate {
			t.Fatalf("sync %d: %+v", n, out)
		}
		decided := f.log.committedDecision(t)
		if err := f.reopen(uid(8), uid(9)); err != nil {
			t.Fatalf("sync %d: %v", n, err)
		}
		f.resumed()
		out := wait(t, f.Execute(f.move()))
		done, _ := f.effect(before)
		if done != (out.State == fsapi.Committed) || decided && !done || f.Err() != nil {
			t.Fatalf("sync %d: decided %v, done %v, %+v, %v", n, decided, done, out, f.Err())
		}
	}
}

// A's disk is lost with A, at every message. B retained every frame A could
// have selected, keeps them durably and takes over from them. A later restart
// finds the kept copy and the same history.
func TestTransactionTakeoverWithoutTheOwnersDisk(t *testing.T) {
	start, end := messages(t)
	seen := map[fsapi.OutcomeState]int{}
	for n := start + 1; n <= end; n++ {
		f := openTx(t, nil, nil)
		before := f.before()
		f.mu.Lock()
		f.at = func(i int) bool { return i >= n }
		f.mu.Unlock()
		first := f.Execute(f.move())
		for f.moved() < n {
			runtime.Gosched()
		}
		f.down()
		told := answered(first)
		f.log.durable = nil // the disk
		var kept []origintxn.Equivalent
		next, in := f.recovery(uid(8), uid(9))
		lost := func(in *TransactionRecovery) {
			in.Evidence.Journals = slices.DeleteFunc(in.Evidence.Journals, func(j origintxn.Journal) bool { return j.Node == uid(6) })
			sealDisks(&in.Evidence)
		}
		lost(&in)
		in.Retain = func(_ context.Context, e []origintxn.Equivalent) error { kept = e; return nil }
		if n == end { // once: A's ledger went with its disk, and the result says so
			if h, err := RecoverTransactions(t.Context(), in); err != nil || !slices.Equal(h.Unledgered(), []record.Hash{f.view.AuthorityHash()}) {
				t.Fatalf("a lost ledger is not reported: %v", err)
			}
		}
		if err := f.serve(next, in); err != nil {
			t.Fatalf("message %d: %v", n, err)
		}
		f.resumed()
		out := wait(t, f.Execute(f.move()))
		if done, _ := f.effect(before); done != (out.State == fsapi.Committed) || f.Err() != nil {
			t.Fatalf("message %d: done %v, %+v, %v", n, done, out, f.Err())
		}
		if told != nil && told.State == fsapi.Committed && !reflect.DeepEqual(*told, out) {
			t.Fatalf("message %d: the answer changed: %+v, was %+v", n, out, *told)
		}
		seen[out.State]++
		f.down()
		kept = append(kept, origintxn.Equivalent{Authority: f.view.AuthorityHash(), Holder: next.Sequencer, Missing: uid(6)}) // excluded all along
		next, in = f.recovery(uid(9), uid(8))
		lost(&in)
		in.Evidence.Equivalents = append(kept, in.Evidence.Equivalents[len(in.Evidence.Equivalents)-1]) // the new B's
		if err := f.serve(next, in); err != nil {
			t.Fatalf("message %d, again: %v", n, err)
		}
		f.resumed()
		if again := wait(t, f.Execute(f.move())); !reflect.DeepEqual(out, again) {
			t.Fatalf("message %d: %+v became %+v", n, out, again)
		}
	}
	if seen[fsapi.Committed] == 0 || seen[fsapi.Aborted] == 0 {
		t.Fatalf("outcomes %v", seen)
	}
}

// A reader before the crash may have seen the effect while the result was not
// protected. The successor's view shows neither state until it has published
// the effect itself.
func TestTransactionSuccessorShutsTheViewUntilTheCommitIsVisible(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	f.mu.Lock()
	f.at = func(int) bool { return f.verifier.count() > 0 }
	f.mu.Unlock()
	f.Execute(f.move())
	for f.verifier.count() == 0 {
		runtime.Gosched()
	}
	if done, _ := f.effect(before); !done {
		t.Fatal("not visible before the crash")
	}
	f.down()
	next, in := f.recovery(uid(6), uid(8))
	history, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.successor(next, history)
	if err != nil {
		t.Fatal(err)
	}
	service, err := ResumeTransactionService(c, history)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if _, err := c.View.Begin(t.Context()); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("the view admits a reader of the old state: %v", err)
	}
	if err := f.Restart(); err != nil {
		t.Fatal(err)
	}
	if done, shut := f.effect(before); !done || shut {
		t.Fatalf("done %v, shut %v", done, shut)
	}
}

// Losing any single message of the resumption stalls it; Resume drives it on.
func TestTransactionResumptionSurvivesTheLossOfEveryMessage(t *testing.T) {
	crashed := func() (*txFixture, txconformance.State) {
		f := openTx(t, nil, nil)
		before := f.before()
		f.CrashAfterDecision()
		wait(t, f.Execute(f.move()))
		return f, before
	}
	probe, _ := crashed()
	base := probe.moved()
	if err := probe.Restart(); err != nil {
		t.Fatal(err)
	}
	probe.idle()
	total := probe.moved() - base
	if total < 60 {
		t.Fatalf("only %d messages", total)
	}
	for n := 1; n <= total; n += 1 + n%2 {
		f, before := crashed()
		var next atomic.Int64 // the wire counts without a lock
		f.reopenWith(uid(6), uid(8), func(int) bool { return next.Add(1) == int64(n) })
		for {
			f.idle()
			if next.Load() >= int64(n) {
				break
			}
			runtime.Gosched()
		}
		f.idle()
		select {
		case <-f.Resumed():
			t.Fatalf("message %d of %d: resumed without it", n, total)
		default:
		}
		f.Resume()
		f.resumed()
		if done, _ := f.effect(before); !done || f.Err() != nil {
			t.Fatalf("message %d: done %v, %v", n, done, f.Err())
		}
	}
}

func (h *txHarness) reopenWith(a, b fsapi.UUID, at func(int) bool) {
	h.t.Helper()
	h.next = at
	defer func() { h.next = nil }()
	if err := h.reopen(a, b); err != nil {
		h.t.Fatal(err)
	}
}

// script picks the next rename or link over a few names. Four of five sources
// exist, so that most requests commit and later ones depend on them.
func (f *txFixture) script(rng *rand.Rand, number uint64) fsapi.ExecuteRequest {
	names := []txconformance.VolumePath{one("d/f"), one("d/x"), one("m"), two("t/existing"), two("t/y"), two("z")}
	now := f.before()
	existing := slices.DeleteFunc(slices.Clone(names), func(n txconformance.VolumePath) bool { _, ok := now.Entries[n]; return !ok })
	from := names[rng.IntN(len(names))]
	if len(existing) > 0 && rng.IntN(5) != 0 {
		from = existing[rng.IntN(len(existing))]
	}
	op := fsapi.Rename
	if rng.IntN(3) == 0 {
		op = fsapi.Link
	}
	return f.request(number, op, from, names[rng.IntN(len(names))], txconformance.User, func(s *fsapi.TransactionSpec) {
		if op == fsapi.Rename && rng.IntN(2) == 0 {
			s.Replacement = fsapi.Replace
		}
	})
}

// Random schedules with several faults: requests, crashes at a random message
// of a request or of a resumption, failed syncs, cancels and takeovers. The
// final view equals the one of a service that ran the committed requests only
// and never crashed.
func TestTransactionRandomCrashSchedules(t *testing.T) {
	schedules := 40
	if testing.Short() {
		schedules = 8
	}
	for shard := range 4 {
		t.Run(fmt.Sprint(shard), func(t *testing.T) {
			t.Parallel()
			runs, crashes, committed := 0, 0, 0
			for seed := shard; seed < schedules; seed += 4 {
				c, n := randomCrashes(t, uint64(seed), nil)
				runs, crashes, committed = runs+1, crashes+c, committed+n
			}
			if crashes < 2*runs || committed < runs {
				t.Fatalf("%d crashes, %d commits in %d runs", crashes, committed, runs)
			}
			t.Logf("%d crashes, %d commits in %d runs", crashes, committed, runs)
		})
	}
}

func randomCrashes(t *testing.T, seed uint64, view func(*logicalview.Config)) (crashes, committed int) {
	rng := rand.New(rand.NewPCG(seed, 51))
	f := openTx(t, view, nil)
	nodes := []fsapi.UUID{uid(6), uid(8), uid(9)}
	answers := map[uint64]fsapi.TransactionOutcome{}
	requests := map[uint64]fsapi.ExecuteRequest{}
	floor := uint64(0)
	learn := func(number uint64, out fsapi.TransactionOutcome) {
		if (out.State == fsapi.RetiredID) != (number <= floor) {
			t.Fatalf("seed %d: floor %d, request %d: %+v", seed, floor, number, out)
		}
		if out.State != fsapi.Committed && out.State != fsapi.Aborted && (out.State != fsapi.Rejected || !out.Claimed) {
			return
		}
		if old, ok := answers[number]; ok && !reflect.DeepEqual(old, out) {
			t.Fatalf("seed %d: the answer of %d changed: %+v, was %+v", seed, number, out, old)
		}
		answers[number] = out
	}
	restart := func() {
		for { // each resumption may crash as well
			crashes++
			rng.Shuffle(3, func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })
			var left atomic.Int64
			left.Store(rng.Int64N(260))
			f.reopenWith(nodes[0], nodes[1], func(int) bool { return left.Add(-1) < 0 })
			for {
				select {
				case <-f.Resumed():
					f.mu.Lock()
					f.at = nil
					f.mu.Unlock()
					f.Resume() // a loss just behind the end
					return
				default:
				}
				f.idle()
				if left.Load() < 0 {
					break
				}
				runtime.Gosched()
			}
		}
	}
	for number := uint64(1); number <= 8; number++ {
		requests[number] = f.script(rng, number)
		switch rng.IntN(3) {
		case 0:
			learn(number, wait(t, f.Execute(requests[number])))
			continue
		case 1:
			f.log.mu.Lock()
			f.log.fail = f.log.syncs + 1 + rng.IntN(24)
			f.log.mu.Unlock()
			c := f.Execute(requests[number])
			if rng.IntN(3) == 0 {
				f.TransactionService.Cancel(f.identity(number))
			}
			learn(number, wait(t, c))
		case 2:
			var left atomic.Int64
			left.Store(rng.Int64N(80))
			f.mu.Lock()
			f.at = func(int) bool { return left.Add(-1) < 0 }
			f.mu.Unlock()
			c := f.Execute(requests[number])
			for {
				f.idle()
				if left.Load() < 0 || answered(c) != nil {
					break
				}
				runtime.Gosched()
			}
			f.down()
			learn(number, wait(t, c))
		}
		restart()
		for n := uint64(1); n <= number; n++ {
			learn(n, wait(t, f.Execute(requests[n])))
		}
		if number > 2 && rng.IntN(3) == 0 { // every request is terminal here
			floor = number - 2
			f.wantSession("retired", wait(t, f.retire(floor, false)), fsapi.SessionReady, floor, 0)
		}
	}
	got, err := f.Snapshot()
	if err != nil || f.Err() != nil || f.verifyGraph() != nil {
		t.Fatalf("seed %d: %v, %v, %v", seed, err, f.Err(), f.verifyGraph())
	}
	reference := openTx(t, view, nil)
	for n := uint64(1); n <= 8; n++ {
		if answers[n].State != fsapi.Committed {
			continue
		}
		committed++
		if out := wait(t, reference.Execute(requests[n])); out.State != fsapi.Committed {
			t.Fatalf("seed %d: request %d: %+v without crashes", seed, n, out)
		}
	}
	want := reference.before()
	if !reflect.DeepEqual(got.Entries, want.Entries) || !reflect.DeepEqual(got.Objects, want.Objects) {
		t.Fatalf("seed %d: after %d crashes\n%+v\nwant\n%+v", seed, crashes, got, want)
	}
	return crashes, committed
}

// answered returns the reply if there is one.
func answered(c *fsapi.Completion[fsapi.TransactionOutcome]) *fsapi.TransactionOutcome {
	select {
	case <-c.Done():
		out, err := c.Wait(context.Background())
		if err != nil {
			return nil
		}
		return &out
	default:
		return nil
	}
}

func TestTransactionResumeRefusesAnUnboundStart(t *testing.T) {
	f := openTx(t, nil, nil)
	if out := wait(t, f.Execute(f.move())); out.State != fsapi.Committed {
		t.Fatalf("%+v", out)
	}
	f.down()
	next, in := f.recovery(uid(6), uid(8))
	history, err := RecoverTransactions(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	good, err := f.successor(next, history)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*TransactionConfig){
		"fresh as well": func(c *TransactionConfig) { c.FreshHistory = true },
		"the view of the first images": func(c *TransactionConfig) {
			view := f.base
			view.Authority, view.Baseline = next, rebased(f.base.Baseline, next)
			if view.Budget, err = admission.New(logicalBudget()); err != nil {
				t.Fatal(err)
			}
			if c.View, err = logicalview.New(t.Context(), view); err != nil {
				t.Fatal(err)
			}
		},
		"another authority": func(c *TransactionConfig) { c.Authority.ManifestVersion++ },
		"no gate":           func(c *TransactionConfig) { c.Gate = nil },
	} {
		c := good
		edit(&c)
		if s, err := ResumeTransactionService(c, history); err == nil || s != nil {
			t.Errorf("%s: built", name)
		}
	}
	if _, err := ResumeTransactionService(good, nil); err == nil {
		t.Error("no history: built")
	}
	for name, images := range map[string][]storage.Snapshot{
		"another epoch": rebased(f.base.Baseline, next), "one image": f.base.Baseline[:1], "one image twice": {f.base.Baseline[0], f.base.Baseline[0]}, "no image": nil,
	} {
		other := in
		other.Images = images
		if _, err := RecoverTransactions(t.Context(), other); err == nil {
			t.Errorf("%s: recovered", name)
		}
	}
	in.Evidence.Equivalents, in.Retain = append(in.Evidence.Equivalents, origintxn.Equivalent{Authority: f.view.AuthorityHash(), Holder: f.base.Authority.Sequencer, Missing: uid(9)}), nil
	if _, err := RecoverTransactions(t.Context(), in); !errors.Is(err, fsapi.Unavailable) {
		t.Errorf("evidence in RAM only, kept by nobody: %v", err)
	}
	kept := 0
	in.Retain = func(_ context.Context, e []origintxn.Equivalent) error { kept = len(e); return nil }
	if _, err := RecoverTransactions(t.Context(), in); err != nil || kept != 2 {
		t.Errorf("kept %d: %v", kept, err)
	}
	in.Retain = func(context.Context, []origintxn.Equivalent) error { return errors.New("disk") }
	if _, err := RecoverTransactions(t.Context(), in); err == nil {
		t.Error("evidence that could not be kept was used")
	}
}

func rebased(images []storage.Snapshot, a record.NormalAuthority) []storage.Snapshot {
	out := slices.Clone(images)
	for i := range out {
		out[i].Image.Position.Epoch = a.Volumes[0].Epoch
	}
	return out
}

// The snapshot barrier closes the gate, then drains: nothing new is claimed,
// what was accepted finishes, and an idle service stays idle.
func TestTransactionGateRefusesOnlyNewWork(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	f.HoldApply()
	open := f.Execute(f.move())
	f.idle()
	f.gate.closed.Store(true)
	if f.Quiescent() {
		t.Fatal("quiescent with an open transaction")
	}
	other := f.request(2, fsapi.Link, one("d/f"), two("z"), txconformance.User, nil)
	if out := wait(t, f.Execute(other)); out.State != fsapi.Rejected || out.Code != fsapi.AuthorityUnavailable || out.Claimed {
		t.Fatalf("a new request: %+v", out)
	}
	session := f.session.Session()
	session.Nonce = uid(777)
	r, err := fsapi.NewSessionRequest(session, txconformance.User)
	if err != nil {
		t.Fatal(err)
	}
	if out := wait(t, f.RegisterSession(r)); out.State != fsapi.SessionRejected || out.Code != fsapi.AuthorityUnavailable {
		t.Fatalf("a new session: %+v", out)
	}
	retry := f.Execute(f.move())
	f.release()
	if a, b := wait(t, open), wait(t, retry); a.State != fsapi.Committed || !reflect.DeepEqual(a, b) {
		t.Fatalf("the accepted request: %+v, %+v", a, b)
	}
	if done, _ := f.effect(before); !done || !f.Quiescent() {
		t.Fatal("not drained")
	}
	frames := len(f.log.durable)
	wait(t, f.Execute(f.move()))
	wait(t, f.Execute(other))
	if !f.Quiescent() || len(f.log.durable) != frames {
		t.Fatal("the cut moved behind a closed gate")
	}
	f.gate.closed.Store(false)
	if out := wait(t, f.Execute(other)); out.State != fsapi.Rejected || !out.Claimed || out.Code != fsapi.MissingObject {
		t.Fatalf("after opening: %+v", out)
	}
	f.Close()
	if f.Quiescent() {
		t.Fatal("a stopped service claims to be drained")
	}
}

// A resumption is accepted work: it finishes behind a closed gate.
func TestTransactionResumesBehindAClosedGate(t *testing.T) {
	f := openTx(t, nil, nil)
	before := f.before()
	f.CrashAfterDecision()
	wait(t, f.Execute(f.move()))
	f.gate.closed.Store(true)
	if err := f.Restart(); err != nil {
		t.Fatal(err)
	}
	if done, _ := f.effect(before); !done || !f.Quiescent() {
		t.Fatal("not resumed and drained")
	}
}
