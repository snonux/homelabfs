package normalnode

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The resync that an operator asks for (RoleConfig.Resync), over real sockets.

// From the request to INCREMENTAL, and again for a later checkpoint. C has no session with B, so
// what B has of C is what the checkpoints cover.
func TestAResyncOnRequestAndTheNextOne(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6100)
	w.open(roleA, roleB)
	w.open(roleC, roleA)
	for i := range 2 {
		w.publish(i)
		if st := w.ofC(); st.Through >= w.cut(i).Through {
			t.Fatalf("B is not behind: %+v", st)
		}
		got := w.asked()
		if got.Already || got.Checkpoint != w.d[i] || got.Serial != uint64(2*i+1) || got.Replica != w.w.nodes[roleB].launch.Node || got.Policy.Kind != record.NormalReplicaPolicyKind {
			t.Fatalf("%+v", got)
		}
		if again := w.asked(); !again.Already || again.Policy != got.Policy || again.Serial != got.Serial {
			t.Fatalf("asked twice: %+v", again)
		}
		w.until("the install and the way back", func() bool { return w.installed(i) && len(w.chain()) == 2*i+2 })
		if st := w.ofC(); st.Through != w.cut(i).Through || st.CheckpointThrough != st.Through {
			t.Fatalf("B's copy of C: %+v", st)
		}
		last := w.chain()[2*i+1]
		if last.Policy != record.PolicyIncremental || last.Reason != record.PolicyReasonResyncComplete || *last.Previous != got.Policy {
			t.Fatalf("%+v", last)
		}
	}
	w.open(roleC, roleB)
	w.write(roleC, 1)
	end := w.own(roleC).Next() - 1
	w.until("the tail from C", func() bool { return w.ofC().CheckpointThrough >= end })
	for m := range w.svc {
		if w.reported(m, "resync") {
			t.Fatal(m, w.reports[m])
		}
	}
}

// B's disk ends at each phase of the second of two resyncs, with a power cut. The next lifetime
// goes on from the disk, and nothing of the first stage stays.
func TestAResyncGoesOnBehindARestart(t *testing.T) {
	t.Parallel()
	stage := func(w *resyncWorld, i int) string { return hex.EncodeToString(w.d[i][:]) }
	for i, k := range []struct {
		phase string
		at    func(w *resyncWorld) func(op string) bool
	}{
		{"before INTENT", func(w *resyncWorld) func(string) bool {
			return func(op string) bool { return strings.HasSuffix(op, stage(w, 1)+"/INTENT") }
		}},
		{"staged", func(w *resyncWorld) func(string) bool {
			return func(op string) bool { return strings.Contains(op, "root-"+stage(w, 1)) }
		}},
		{"a copy is changed, no ROOT", func(w *resyncWorld) func(string) bool {
			return func(op string) bool { return strings.HasSuffix(op, "/ROOT") }
		}},
		{"ROOT, not synced", func(*resyncWorld) func(string) bool {
			root := false
			return func(op string) bool {
				defer func() { root = root || strings.HasSuffix(op, "/ROOT") }()
				return root
			}
		}},
		{"before the first stage is retired", func(w *resyncWorld) func(string) bool {
			return func(op string) bool {
				return strings.HasPrefix(op, "unlink") && strings.Contains(op, stage(w, 0))
			}
		}},
		{"while the first stage is retired", func(w *resyncWorld) func(string) bool {
			n := 0
			return func(op string) bool {
				if strings.HasPrefix(op, "unlink") && strings.Contains(op, stage(w, 0)) {
					n++
				}
				return n > 2
			}
		}},
	} {
		t.Run(k.phase, func(t *testing.T) {
			t.Parallel()
			w := newResyncWorld(t, 6110+uint64(i)).opened()
			w.asked()
			w.until("the first one", func() bool { return len(w.chain()) == 2 && !w.stageOf(1) })
			w.publish(1)
			hit := w.stops(roleB, k.at(w))
			w.asked()
			w.untilHit("the power cut", hit)
			w.restart(roleB)
			w.until("the second one", func() bool { return w.installed(1) && len(w.chain()) == 4 && !w.stageOf(0) })
			if st := w.ofC(); st.Through != w.cut(1).Through || st.CheckpointThrough != st.Through {
				t.Fatalf("B's copy of C: %+v", st)
			}
		})
	}
}

// An installed checkpoint does not end with a lifetime: its copies open where it ends, and their
// checkpoints stand. No second look at the stages, no new policy.
func TestARestartBehindAResync(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6120).opened()
	w.asked()
	w.until("the resync", func() bool { return len(w.chain()) == 2 })
	for _, m := range []int{roleB, roleA} {
		w.restart(m)
		w.until("B's copies", func() bool {
			r := w.svc[roleB].current()
			return r != nil && r.resync != nil && r.resync.over() && w.svc[roleB].follow.retired && w.ofC().CheckpointThrough == w.cut(0).Through
		})
	}
	for range 50 {
		w.tick()
	}
	if n := len(w.chain()); n != 2 || !w.installed(0) || w.reported(roleB, "lost frames") {
		t.Fatal(n, w.reports)
	}
	if _, err := w.request(); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("B needs none: %v", err)
	}
}

// A second request for a later checkpoint comes while the first one is at a phase. Only the
// later one is installed, unless a copy hangs on the first: then that may end first.
func TestASupersededRequest(t *testing.T) {
	t.Parallel()
	for i, gated := range []bool{false, true} {
		t.Run(fmt.Sprintf("gated %v", gated), func(t *testing.T) {
			t.Parallel()
			w := newResyncWorld(t, 6130+uint64(i)).opened()
			var mu sync.Mutex
			var roots []string
			first, closed := hex.EncodeToString(w.d[0][:]), true
			step := func(op string) error {
				mu.Lock()
				defer mu.Unlock()
				if closed && (gated && strings.HasSuffix(op, "/ROOT") || !gated && strings.Contains(op, "root-"+first)) {
					return errInjected
				}
				if strings.HasPrefix(op, "rename") && strings.HasSuffix(op, "/ROOT") {
					roots = append(roots, op)
				}
				return nil
			}
			w.disks[roleB].step.Store(&step)
			w.asked()
			w.until("the first one fails", func() bool { return w.reported(roleB, "replica resync") })
			w.publish(1)
			if got := w.asked(); got.Already || got.Serial != 2 || got.Checkpoint != w.d[1] {
				t.Fatalf("%+v", got)
			}
			end := w.own(roleA).Next() - 1
			w.until("B's copy of A has the later one", func() bool {
				return w.svc[roleB].current().receiver.Status(w.own(roleA).Stream()).Through >= end
			})
			<-w.svc[roleB].current().resync.done // it may have read the first one still
			mu.Lock()
			closed = false
			mu.Unlock()
			w.until("the later one", func() bool { return w.installed(1) && len(w.chain()) == 3 && !w.stageOf(0) })
			mu.Lock()
			defer mu.Unlock()
			if !gated && len(roots) != 1 {
				t.Fatalf("%d installs", len(roots))
			}
		})
	}
}

// B installs another authority, for which nobody made a promise, while a checkpoint is assembled.
// No step runs in between. No copy is changed and ROOT is not written.
func TestAnotherAuthorityStopsTheInstall(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6140).opened()
	next := successor(6140, w.w.authority)
	done := make(chan error, 1)
	step := func(op string) error {
		if strings.HasPrefix(op, "rename") && strings.Contains(op, "/root-") && len(done) == 0 {
			done <- w.w.nodes[roleB].r.Install(next)
		}
		if strings.HasSuffix(op, "/ROOT") || strings.HasPrefix(op, "create origin-spool-v3") {
			t.Errorf("the install went on: %s", op)
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	w.asked()
	w.until("the other authority", func() bool { return len(done) == 1 })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	done <- nil
	run := w.svc[roleB].current()
	if run != nil && run.resync != nil {
		<-run.resync.done
	}
	if _, ok := installedAtB(w); ok || w.reported(roleB, "replica resync") {
		t.Fatal(ok, w.reports[roleB])
	}
}

// A ends with a request outstanding. What it wrote is in its journal, so it writes the way back
// once B is there, and it knows the request when it is asked again.
func TestARestartOfAWithARequestOutstanding(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6150).opened()
	step := func(op string) error {
		if strings.HasSuffix(op, "/INTENT") {
			return errInjected
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	got := w.asked()
	w.until("the failure at B", func() bool { return w.reported(roleB, "replica resync") })
	w.restart(roleA)
	w.tick()
	if again := w.asked(); !again.Already || again.Policy != got.Policy {
		t.Fatalf("%+v", again)
	}
	w.disks[roleB].step.Store(nil)
	w.until("the way back", func() bool { return w.installed(0) && len(w.chain()) == 2 })
}

// What the rest of the daemon says of a copy that begins at an installed checkpoint: nothing that
// it does not know. The frames below the cut are gone from this disk.
func TestTheDaemonBesideAnInstalledCheckpoint(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6160).opened()
	w.asked()
	w.until("the resync", func() bool { return len(w.chain()) == 2 })
	w.open(roleC, roleB)
	w.write(roleC, 2)
	end := w.own(roleC).Next() - 1
	w.until("frames behind the cut", func() bool { return w.ofC().CheckpointThrough >= end })
	b := w.svc[roleB]
	ctx, a, stream := t.Context(), w.w.authority, w.own(roleC).Stream()
	if _, err := b.InspectReplica(ctx, a.Volumes[0].Volume, 1); err == nil || !strings.Contains(err.Error(), "has a checkpoint") {
		t.Errorf("replica-inspect: %v", err)
	}
	if n, err := b.CopyExtent(ctx, stream); !errors.Is(err, ErrCopyUnknown) {
		t.Errorf("the extent of the copy: %d %v", n, err)
	}
	if _, err := b.CopyExtent(ctx, w.own(roleA).Stream()); err != nil {
		t.Errorf("the extent of A's copy: %v", err)
	}
	streams, err := b.planStreams(ctx, a, closurestore.CheckCurrent)
	if err != nil {
		t.Error(err)
	}
	for _, s := range streams {
		if doubt := s.err != nil; doubt != (s.stream == stream) {
			t.Errorf("takeover-plan on origin %s: %v", s.stream.Origin, s.err)
		}
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&Node{journal: w.disks[roleB]}).planCheckpoint(ctx, a, hash, closurestore.CheckCurrent); err == nil {
		t.Error("takeover-plan judges the checkpoint")
	}
	if p := b.repl.PartnerPin(); p != nil || b.repl.pinFull(stream, nil, 1) {
		t.Errorf("a pin without runs: %+v", p)
	}
	word := func() []byte { return w.svc[roleC].transport.table.checkpoint(w.w.nodes[roleB].launch, stream) }
	w.until("B's word at C, on which its trims rest", func() bool { return word() != nil })
	if raw := word(); raw == nil {
		t.Error("C has no word of B")
	} else if f, err := frontierOf(raw); err != nil || f.Durable < end {
		t.Errorf("C's evidence of B: %+v %v", f, err)
	}
	if err := CheckEarlierData(ctx, w.disks[roleB], a); err != nil {
		t.Errorf("the same authority: %v", err)
	}
	if err := CheckEarlierData(ctx, w.disks[roleB], successor(6160, a)); !errors.Is(err, ErrEarlierData) {
		t.Errorf("the next authority: %v", err)
	}
}
