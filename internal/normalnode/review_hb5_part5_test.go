package normalnode

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Attacks of the independent review of the resync on request (hb5, part 5).

func (w *resyncWorld) reviewStage(i int) string { return hex.EncodeToString(w.d[i][:]) }

// B never saw the first checkpoint, and is asked to take the second one.
func TestReviewHB5Part5BIsTwoCheckpointsBehind(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6300)
	w.publish(1)
	w.opened()
	w.asked()
	w.until("the second one", func() bool { return w.installed(1) && len(w.chain()) == 2 })
	if st := w.ofC(); st.Through != w.cut(1).Through || st.CheckpointThrough != st.Through {
		t.Fatalf("%+v", st)
	}
}

// One byte of the installed checkpoint goes bad on B's disk after the resync is complete. A
// later checkpoint is what cures that, so a request for it must be able to replace the bad one:
// in the same lifetime, and behind a restart. It was red before the fix.
func TestReviewHB5Part5ADamagedInstalledCheckpointIsReplaced(t *testing.T) {
	t.Parallel()
	for i, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart %v", restart), func(t *testing.T) {
			t.Parallel()
			w := newResyncWorld(t, 6310+uint64(i)).opened()
			w.asked()
			w.until("the first one", func() bool { return len(w.chain()) == 2 && w.svc[roleB].follow.retired })
			<-w.svc[roleB].current().resync.done
			if w.reviewDamage("root-"+w.reviewStage(0)+"/") == 0 {
				t.Fatal("nothing was damaged")
			}
			if restart {
				w.options.storeWait = time.Millisecond // a second in the daemon, four times in each step
				w.restart(roleB)
			}
			w.publish(1)
			w.tick()
			if w.svc[roleB].current() == nil {
				w.mu.Lock()
				defer w.mu.Unlock()
				last := w.reports[roleB]
				t.Fatalf("B has no round, so it takes no frame, no order and sends none of its own: %q", last[len(last)-1])
			}
			if _, err := w.request(); err != nil {
				t.Fatal(err)
			}
			for range 1500 {
				if w.tick(); w.installedQuiet(1) {
					return
				}
			}
			r := w.svc[roleB].current()
			w.mu.Lock()
			defer w.mu.Unlock()
			last := w.reports[roleB]
			t.Fatalf("the later checkpoint is never installed; B has a round: %v; B says %q", r != nil, last[max(0, len(last)-2):])
		})
	}
}

// reviewDamage changes B's files with part in their name, and that outlives a power cut.
func (w *resyncWorld) reviewDamage(part string) int {
	t, disk := w.w.t, w.disks[roleB].Simulator
	t.Helper()
	n := damage(t, disk, part, nil)
	for name := range diskFiles(t, disk) {
		if !strings.Contains(name, part) || strings.HasSuffix(name, "/") {
			continue
		}
		f, err := disk.Open(t.Context(), name, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Sync(t.Context()), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	return n
}

// installedQuiet is installed on a disk whose old root pointer may name damaged files.
func (w *resyncWorld) installedQuiet(i int) bool {
	d, _, ok, err := receiver.InstalledManifest(w.w.t.Context(), w.disks[roleB], w.w.authority)
	return err == nil && ok && d == w.d[i]
}

// B's disk ends at each changing step between the request and the way back, with a power cut. At
// the restart A's newest policy is either the same one or one for a later checkpoint. What B
// claims of C's stream is never more than its disk has, and the resync ends.
func TestReviewHB5Part5APowerCutAtEachStep(t *testing.T) {
	t.Parallel()
	for _, later := range []bool{false, true} {
		steps := reviewSteps(t)
		if steps < 40 {
			t.Fatal("too few steps", steps)
		}
		t.Logf("%d steps, later %v", steps, later)
		for n := 1; n <= steps; n += 7 {
			t.Run(fmt.Sprintf("later %v step %d", later, n), func(t *testing.T) {
				t.Parallel()
				w := newResyncWorld(t, 6320).opened()
				var ops atomic.Int64
				var at atomic.Pointer[string]
				hit := w.stops(roleB, func(op string) bool {
					if !reviewResyncStep(op) {
						return false
					}
					at.CompareAndSwap(nil, &op)
					if ops.Add(1) == int64(n) {
						at.Store(&op)
						return true
					}
					return false
				})
				w.asked()
				for range 4000 {
					w.tick()
					select {
					case <-hit:
					default:
						continue
					}
					break
				}
				want, chain := 0, 2
				if later {
					w.publish(1)
					want = 1
					if got, err := w.request(); err != nil {
						t.Fatal(err)
					} else {
						chain = int(got.Serial) + 1
					}
				}
				w.restart(roleB)
				w.reviewClaims()
				w.until("the end at "+*at.Load(), func() bool {
					w.reviewClaims()
					return w.installed(want) && len(w.chain()) == chain && w.ofC().CheckpointThrough == w.cut(want).Through
				})
				if st := w.ofC(); st.Through != w.cut(want).Through || st.CheckpointThrough != st.Through || st.State != receiver.StateOK {
					t.Fatalf("B's copy of C: %+v", st)
				}
				if w.reported(roleB, "lost frames") {
					t.Fatal(w.reports[roleB])
				}
			})
		}
	}
}

func reviewResyncStep(op string) bool {
	return strings.Contains(op, "replica-gated-v3") || strings.Contains(op, segment.OriginSpool) || strings.Contains(op, "/anchor") || strings.Contains(op, "origin-v3") || strings.Contains(op, "replica-v3")
}

func reviewSteps(t *testing.T) int {
	t.Helper()
	w := newResyncWorld(t, 6320).opened()
	var ops atomic.Int64
	step := func(op string) error {
		if reviewResyncStep(op) {
			ops.Add(1)
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	w.asked()
	w.until("the resync", func() bool { return len(w.chain()) == 2 })
	return int(ops.Load())
}

// reviewClaims fails if B's newest checkpoint of C's stream is above what its copy and the
// installed checkpoint have.
func (w *resyncWorld) reviewClaims() {
	w.w.t.Helper()
	var claim uint64
	w.eachOwn(roleB, func(_ []byte, r record.NormalRecord) {
		if f, err := receiver.ValidateCheckpoint(r); err == nil && f.Stream == w.own(roleC).Stream() {
			claim = max(claim, f.Durable)
		}
	})
	if claim == 0 {
		return
	}
	for i := range w.d {
		if w.installedQuiet(i) && claim <= w.cut(i).Through {
			return
		}
	}
	w.w.t.Fatalf("B confirmed frame %d of C and has no checkpoint that covers it", claim)
}

// Another authority comes when the first copy is already changed, or behind ROOT: the window
// that MayInstall leaves. The install ends, the round ends, and the next one begins cleanly.
func TestReviewHB5Part5AnotherAuthorityBehindTheCheck(t *testing.T) {
	t.Parallel()
	for i, k := range []string{"create origin-spool", "/ROOT", "behind ROOT"} {
		for _, same := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s same %v", k, same), func(t *testing.T) {
				t.Parallel()
				w := newResyncWorld(t, 6330+uint64(i)).opened()
				next := successor(6330, w.w.authority)
				if same {
					next = w.w.authority
				}
				var once sync.Once
				done := make(chan error, 1)
				root := false
				var mu sync.Mutex
				step := func(op string) error {
					mu.Lock()
					take := strings.HasPrefix(op, k) || k == "/ROOT" && strings.HasSuffix(op, k) || k == "behind ROOT" && root
					root = root || strings.HasSuffix(op, "/ROOT")
					mu.Unlock()
					if take {
						once.Do(func() { done <- w.w.nodes[roleB].r.Install(next) })
					}
					return nil
				}
				w.disks[roleB].step.Store(&step)
				w.asked()
				for n := 0; len(done) == 0; n++ {
					if w.tick(); n > 5000 {
						t.Fatal("no such step")
					}
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				old := w.svc[roleB].current()
				for range 30 {
					w.tick()
				}
				now := w.svc[roleB].current()
				if now == nil || now == old && old.generation != w.w.nodes[roleB].r.generation {
					t.Fatal("no round of the next authority")
				}
				if !w.installed(0) {
					t.Error("the install stopped behind its first changed copy")
				}
				if w.reported(roleB, "resync") {
					t.Error(w.reports[roleB])
				}
			})
		}
	}
}

// The append of the order fails in the middle. The first answer says that the outcome is
// unknown and to ask again. Asked again the node must not say that nothing was ordered.
func TestReviewHB5Part5AnUncertainAppendAskedAgain(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6340).opened()
	var armed atomic.Bool
	armed.Store(true)
	dir := segment.OriginDirectory(w.own(roleA).Stream())
	step := func(op string) error {
		if armed.Load() && strings.HasPrefix(op, "syncdir "+dir) {
			return errInjected
		}
		return nil
	}
	w.disks[roleA].step.Store(&step)
	_, err := w.request()
	if !errors.Is(err, errPolicyUnsure) {
		t.Fatal(err)
	}
	armed.Store(false)
	_, err = w.request()
	if err != nil && !errors.Is(err, errPolicyUnsure) {
		t.Fatalf("the caller learns %v, which reads as a refusal", err)
	}
}

// Many operators at once, for both replicas: one order for each.
func TestReviewHB5Part5ManyOperators(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6350)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			node := w.w.nodes[[]int{roleB, roleC}[i%2]].launch.Node
			if _, err := w.svc[roleA].RequestResync(t.Context(), w.w.authority.Volumes[0].Volume, node); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := len(w.chain()); n != 2 {
		t.Fatalf("%d policies", n)
	}
	w.opened()
	w.until("both", func() bool { return len(w.chain()) == 4 })
}

// B's copy of C has a frame that went bad, and is closed since the restart: the replica that
// needs a resync most. It was red before the fix: one closed copy stopped the install.
func TestReviewHB5Part5ADamagedCopyIsReplaced(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6360).opened()
	w.asked()
	w.until("the first one", func() bool { return len(w.chain()) == 2 })
	w.open(roleC, roleB)
	w.write(roleC, 1)
	end := w.own(roleC).Next() - 1
	w.until("C's tail at B", func() bool { return w.ofC().CheckpointThrough >= end })
	<-w.svc[roleB].current().resync.done
	stream := segment.OriginDirectory(w.own(roleC).Stream())
	if w.reviewDamage("replica-v3"+strings.TrimPrefix(stream, "origin-v3")+"/") == 0 {
		t.Fatal("no file")
	}
	w.restart(roleB)
	w.publish(1)
	w.tick()
	if st := w.ofC(); st.State != receiver.StateFailed {
		t.Fatalf("the copy is not closed: %+v", st)
	}
	// A real restart has a new launch, of which A knows nothing yet.
	w.svc[roleA].transport.table.keep(func(l record.Launch) bool { return l != w.w.nodes[roleB].launch })
	if _, err := w.request(); err != nil {
		t.Fatal(err)
	}
	for range 1000 {
		if w.tick(); w.installed(1) {
			return
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	last := w.reports[roleB]
	t.Fatalf("not installed; B's copy %+v; B says %q", w.ofC(), last[max(0, len(last)-2):])
}

// The order and its end are frames of A's stream that no code but tests wrote before. A's
// producer goes on over them, and the next checkpoint covers them.
func TestReviewHB5Part5TheProducerGoesOnBehindAnOrder(t *testing.T) {
	t.Parallel()
	w := newCoveredWorld(t, 6370)
	w.again()
	cl := w.closureOfA()
	a, b := w.authority, w.nodes[roleB].launch.Node
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	at, ok, err := closurestore.ReadCurrentManifest(t.Context(), w.disk, a.Cluster, a.Closure)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	p := record.ReplicaPolicy{Authority: hash, Volume: a.Volumes[0].Volume, Replica: b, Serial: 1, Policy: record.PolicyBaselineRequired, Reason: record.PolicyReasonOperator,
		Checkpoint: &at.Digest, Suffix: policySuffix(at.Manifest, b), Approval: resyncApproval(operatorApproval, a, hash, b, at.Digest, 1)}
	place := func(p record.ReplicaPolicy) record.NormalRef {
		t.Helper()
		ref, err := cl.serial.Place(t.Context(), func(position uint64) ([]byte, error) {
			return record.EncodeNormal(record.NormalRecord{Stream: cl.serial.Stream(), Sequence: position, Operation: id(77 + byte(p.Serial)), Creator: w.nodes[roleA].launch,
				Observed: record.Time{Seconds: 1}, Payload: p})
		})
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	ref := place(p)
	p.Serial, p.Previous, p.Policy, p.Reason, p.Checkpoint, p.Suffix = 2, &ref, record.PolicyIncremental, record.PolicyReasonResyncComplete, nil, nil
	p.Approval = resyncApproval(completeApproval, a, hash, b, ref.SHA256, 2)
	end := place(p)
	w.fed(3)
	w.mustPass(w.p)
	next, ok, err := closurestore.ReadCurrentManifest(t.Context(), w.disk, a.Cluster, a.Closure)
	if err != nil || !ok || next.Digest == at.Digest {
		t.Fatal("no later checkpoint", ok, err)
	}
	for _, sc := range next.Manifest.Sources {
		if sc.Stream == end.Stream {
			if sc.Through < end.Sequence {
				t.Fatalf("it covers A's stream to %d, and the end of the order is %d", sc.Through, end.Sequence)
			}
			return
		}
	}
	t.Fatal("A's stream is not covered")
}
