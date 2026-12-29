package normalnode

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What a resync on request refuses, and that it is off by default.

func TestARequestThatIsRefusedWritesNothing(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6200)
	a := w.w.authority
	volume, b := a.Volumes[0].Volume, w.w.nodes[roleB].launch.Node
	root := closurestore.Root + "/" + a.Cluster.String() + "/" + a.Closure.String() + "/"
	for _, k := range []struct {
		name            string
		at              int
		volume, replica record.UUID
		before          func()
		want            error
	}{
		{"not A", roleB, volume, b, nil, fsapi.Unavailable},
		{"another volume", roleA, id(9), b, nil, fsapi.NotFound},
		{"A itself", roleA, volume, w.w.nodes[roleA].launch.Node, nil, fsapi.Invalid},
		{"no replica", roleA, volume, id(9), nil, fsapi.NotFound},
		{"the baseline is damaged", roleA, volume, b, func() { damage(t, w.disks[roleA].Simulator, root+"artifact-", nil) }, nil},
		{"CURRENT is damaged", roleA, volume, b, func() { damage(t, w.disks[roleA].Simulator, root+"CURRENT", nil) }, closurestore.ErrCorrupt},
		{"no checkpoint", roleA, volume, b, func() { w.dropStore() }, fsapi.NotFound},
	} {
		if k.before != nil {
			k.before()
		}
		_, err := w.svc[k.at].RequestResync(t.Context(), k.volume, k.replica)
		if err == nil || k.want != nil && !errors.Is(err, k.want) {
			t.Errorf("%s: %v", k.name, err)
		}
	}
	w.publish(0)
	setRoom(w.svc[roleA], &diskRoom{ask: func(context.Context) (vfs.Space, error) { return vfs.Space{}, nil }, slot: 1 << 20})
	if _, err := w.request(); !errors.Is(err, fsapi.NoSpace) {
		t.Errorf("a full disk: %v", err)
	}
	setRoom(w.svc[roleA], nil)
	if n := len(w.chain()); n != 0 {
		t.Fatalf("%d policies", n)
	}
	w.asked() // nothing of that stays
}

// B has every frame that the checkpoint covers, so there is nothing to fetch. A knows that from
// B's checkpoints. Before the first of them it cannot, and takes the request.
func TestAReplicaThatHasAllIsRefused(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6201).opened()
	w.open(roleC, roleB)
	w.write(roleA, 1)
	w.write(roleC, 1)
	a, c := w.own(roleA), w.own(roleC)
	endA, endC := a.Next()-1, c.Next()-1
	w.until("B's checkpoints", func() bool { return w.through(roleA, roleB) >= endA && w.through(roleC, roleB) >= endC })
	if _, err := w.request(); !errors.Is(err, fsapi.Invalid) || !strings.Contains(err.Error(), "needs no resync") {
		t.Fatal(err)
	}
	// It names another frame than A has: no guess about who is right.
	b := w.w.nodes[roleB].launch
	table := w.svc[roleA].transport.table
	table.mu.Lock()
	entry := table.latest[b][c.Stream()]
	r, err := record.DecodeNormal(entry.frame)
	if err != nil {
		t.Fatal(err)
	}
	f := r.Payload.(record.NormalFrontier)
	f.Sources = slices.Clone(f.Sources)
	f.Sources[0].Last.SHA256[0] ^= 1
	r.Payload = f
	if entry.frame, err = record.EncodeNormal(r); err != nil {
		t.Fatal(err)
	}
	table.latest[b][c.Stream()] = entry
	table.mu.Unlock()
	if _, err := w.request(); !errors.Is(err, errOtherHistory) {
		t.Fatal(err)
	}
	if n := len(w.chain()); n != 0 {
		t.Fatalf("%d policies", n)
	}
}

// A policy that nobody of this version wrote: neither B installs, nor does A write behind it.
func TestAPolicyWithAnotherApprovalIsRefused(t *testing.T) {
	t.Parallel()
	for i, k := range []struct {
		name string
		edit func(w *resyncWorld, p *record.ReplicaPolicy)
	}{
		{"approval of another serial", func(w *resyncWorld, p *record.ReplicaPolicy) {
			p.Approval = resyncApproval(operatorApproval, w.w.authority, p.Authority, p.Replica, *p.Checkpoint, 2)
		}},
		{"approval of another checkpoint", func(w *resyncWorld, p *record.ReplicaPolicy) {
			p.Approval = resyncApproval(operatorApproval, w.w.authority, p.Authority, p.Replica, w.d[1], 1)
		}},
		{"approval of a completion", func(w *resyncWorld, p *record.ReplicaPolicy) {
			p.Approval = resyncApproval(completeApproval, w.w.authority, p.Authority, p.Replica, *p.Checkpoint, 1)
		}},
		{"capacity", func(_ *resyncWorld, p *record.ReplicaPolicy) { p.Reason = record.PolicyReasonCapacity }},
		{"another authority", func(_ *resyncWorld, p *record.ReplicaPolicy) { p.Authority[0] ^= 1 }},
	} {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			w := newResyncWorld(t, 6210+uint64(i)).opened()
			p := w.valid(0)
			k.edit(w, &p)
			w.append(p)
			w.svc[roleA].follow.idle.Store(0) // the append went past appendPolicy
			w.until("both reports", func() bool {
				return w.reported(roleA, errResyncPolicy.Error()) && w.reported(roleB, errResyncPolicy.Error())
			})
			if _, err := w.request(); !errors.Is(err, errResyncPolicy) {
				t.Fatal(err)
			}
			if n := len(w.chain()); n != 1 || w.stageOf(0) {
				t.Fatalf("%d policies, stage %v", n, w.stageOf(0))
			}
		})
	}
}

// The chain is checked too: a good policy behind a bad one, or one that leaves a serial out.
func TestABrokenChainIsRefused(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6220).opened()
	first := w.valid(0)
	ref := w.append(first)
	third := w.valid(0)
	third.Serial, third.Previous = 3, &ref
	third.Approval = resyncApproval(operatorApproval, w.w.authority, third.Authority, third.Replica, *third.Checkpoint, 3)
	w.append(third)
	if _, err := w.request(); !errors.Is(err, errResyncPolicy) || !strings.Contains(err.Error(), "chain") {
		t.Fatal(err)
	}
}

// An INCREMENTAL that nobody may have written yet ends no install: the copy that is changed
// needs its ROOT.
func TestAGatedCopyIsFinishedUnderIncremental(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6221).opened()
	var mu sync.Mutex
	closed := true
	step := func(op string) error {
		mu.Lock()
		defer mu.Unlock()
		if closed && strings.HasSuffix(op, "/ROOT") {
			return errInjected
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	got := w.asked()
	w.until("the changed copy", func() bool { return w.reported(roleB, "replica resync") })
	p := w.valid(0)
	p.Serial, p.Previous, p.Policy, p.Reason, p.Checkpoint, p.Suffix = 2, &got.Policy, record.PolicyIncremental, record.PolicyReasonResyncComplete, nil, nil
	p.Approval = resyncApproval(completeApproval, w.w.authority, p.Authority, p.Replica, got.Policy.SHA256, 2)
	end := w.append(p).Sequence
	w.until("the policy at B", func() bool {
		return w.svc[roleB].current().receiver.Status(w.own(roleA).Stream()).Through >= end
	})
	mu.Lock()
	closed = false
	mu.Unlock()
	w.until("the end of the install", func() bool { return w.installed(0) && w.ofC().CheckpointThrough == w.cut(0).Through })
}

// Without RoleConfig.Resync A takes no request, serves no part and B follows no policy.
func TestAResyncIsOffByDefault(t *testing.T) {
	t.Parallel()
	w := newResyncWorldWith(t, 6230, func(_ int, rc *RoleConfig) { rc.Resync = false }).opened()
	if _, err := w.request(); !errors.Is(err, fsapi.Unsupported) {
		t.Fatal(err)
	}
	end := w.append(w.valid(0)).Sequence
	w.until("the policy at B", func() bool {
		return w.svc[roleB].current().receiver.Status(w.own(roleA).Stream()).Through >= end
	})
	for range 30 {
		w.tick()
	}
	for _, svc := range w.svc {
		if svc.current().resync != nil {
			t.Error("a run")
		}
	}
	if len(w.chain()) != 1 || w.stageOf(0) {
		t.Error("a stage, or a policy")
	}
	h := &bulkHolder{c: w.svc[roleB], peer: w.w.nodes[roleA].launch}
	if _, err := h.Fetch(t.Context(), manifestRequest()); err != nil {
		t.Fatal(err)
	}
	if raw, err := fetchPart(t.Context(), h, w.d[0]); err == nil {
		t.Fatalf("A served %d bytes", len(raw))
	}
}

func TestResyncAndRunsExcludeEachOther(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6231)
	cfg := w.w.nodes[roleB].r.roles.cfg
	if err := cfg.check(); err != nil {
		t.Fatal(err)
	}
	cfg.runs = &runsConfig{}
	if err := cfg.check(); !errors.Is(err, fsapi.Invalid) {
		t.Fatal(err)
	}
}

// A run that fails is not repeated in each step.
func TestAFailedRunPauses(t *testing.T) {
	t.Parallel()
	var f resyncFollow
	if f.wait(false) != policyRecheck || f.wait(true) != awayRecheck {
		t.Fatal(f.wait(false), f.wait(true))
	}
	w := newResyncWorld(t, 6232).opened()
	svc := w.svc[roleB]
	svc.follow.pause = time.Hour
	step := func(op string) error {
		if strings.HasSuffix(op, "/INTENT") {
			return errInjected
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	w.asked()
	w.until("the failure", func() bool { return w.reported(roleB, "replica resync") })
	w.disks[roleB].step.Store(nil)
	run := svc.current().resync
	for range 30 {
		w.tick()
	}
	if svc.current().resync != run {
		t.Fatal("another run at once")
	}
	w.w.install() // a new round tries at once
	w.open(roleA, roleB)
	w.until("the next round's run", func() bool { return w.installed(0) })
}
