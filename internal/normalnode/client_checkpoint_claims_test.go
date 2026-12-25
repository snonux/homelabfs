package normalnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
)

// Task 9d5, slice 6c4: claims written once. Most retirements here are the tests' own;
// in a world with A's copies (copiesFor) a pass retires by itself (client_retire_test.go).

// claimWorld is a world with a permanent ledger, its producer, which publishes at every
// slot, and A's whole ledger so far.
type claimWorld struct {
	*clientWorld
	disk   *gcDisk
	p      *checkpointer
	ledger []logicalview.Claim
}

func newClaimWorld(t *testing.T, seed uint64, limit int, edit ...func(*RoleConfig)) *claimWorld {
	t.Helper()
	w := &claimWorld{clientWorld: newLedgerWorld(t, seed, limit, edit...), disk: newStoreDisk(t, vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})}
	w.p = w.producerAt(roleA, w.disk, 1)
	t.Cleanup(func() { stopProducer(t, w.p) })
	return w
}

// restart gives A a new producer over the same disk, with another disk if one is given.
func (w *claimWorld) restart() {
	w.t.Helper()
	stopProducer(w.t, w.p)
	w.p = w.producerAt(roleA, w.disk, 1)
}

// more makes n more slots and enters them.
func (w *claimWorld) more(n int) {
	w.t.Helper()
	for range n {
		w.writes([]int{roleB, roleC}[len(w.ledger)%2], fmt.Sprint("slot ", len(w.ledger)+1))
		claims := w.claims()
		w.ledger = append(w.ledger, claims[len(claims)-1])
	}
}

// judge reads the disk as a reader does and wants a whole chain, the newest checkpoint at
// serial with ranges that end at ends. It gives the store back first.
func (w *claimWorld) judge(serial uint64, ends ...uint64) publishedCheckpoint {
	w.t.Helper()
	if err := w.p.closeStore(); err != nil {
		w.t.Fatal(err)
	}
	k := w.newest()
	w.holds(k, w.ledger)
	var got []uint64
	for _, r := range k.whole.Ranges {
		got = append(got, r.Last)
	}
	if k.serial() != serial || !slices.Equal(got, ends) {
		w.t.Fatalf("the checkpoint at %d has ranges to %v, want %d and %v", k.serial(), got, serial, ends)
	}
	return k
}

// newest reads the current checkpoint alone: one before it may be damaged.
func (w *claimWorld) newest() publishedCheckpoint {
	w.t.Helper()
	s, err := closurestore.Open(w.t.Context(), unlocked{w.disk.Simulator}, w.authority.Cluster, w.authority.Closure)
	if err != nil {
		w.t.Fatal(err)
	}
	c, ok, err := s.Current()
	if err != nil || !ok {
		w.t.Fatal(ok, err)
	}
	raw, err := s.Get(w.t.Context(), c.Manifest.Baseline)
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := baseline.Decode(c.Manifest, raw)
	if err != nil {
		w.t.Fatal(err)
	}
	k := publishedCheckpoint{manifest: c.Manifest, state: b.State, files: b.Snapshot}
	if k.whole, k.state.Claims, err = readClaims(w.t.Context(), s, b); err != nil {
		w.t.Fatal(err)
	}
	return k
}

func (w *claimWorld) restore(b baseline.Baseline) (*logicalview.Store, error) {
	return b.Restore(w.t.Context(), logicalview.Config{Authority: w.authority, Baseline: []storage.Snapshot{b.Snapshot}, Budget: viewBudget(w.t), Verifier: allowChecks{},
		Limits: w.nodes[roleA].r.roles.cfg.Limits, NamelessEnd: w.namelessEnds()}, nil)
}

// lose damages or deletes the claim artifact of the current checkpoint that ends at last,
// and returns its name.
func (w *claimWorld) lose(last uint64, gone bool) string {
	w.t.Helper()
	if err := w.p.closeStore(); err != nil {
		w.t.Fatal(err)
	}
	ranges := w.newest().whole.Ranges
	i := slices.IndexFunc(ranges, func(r baseline.Range) bool { return r.Last == last })
	if i < 0 {
		w.t.Fatalf("no artifact ends at %d", last)
	}
	name := ranges[i].Artifact.Name
	if !gone {
		if damage(w.t, w.disk.Simulator, name, nil) != 1 {
			w.t.Fatal("no such file")
		}
		return name
	}
	files := diskFiles(w.t, w.disk)
	maps.DeleteFunc(files, func(file, _ string) bool { return strings.Contains(file, name) })
	w.disk.Simulator = diskWith(w.t, files)
	return name
}

// Each checkpoint writes the new claims alone and names the earlier artifacts, also when
// the view gave their claims up. The manifest names the predecessor as before.
func TestClaimsAreWrittenOnce(t *testing.T) {
	w := newClaimWorld(t, 9300, 256)
	w.more(3)
	w.mustPass(w.p)
	w.retire(1, 2)
	w.more(2)
	w.mustPass(w.p)
	w.judge(5, 3, 5)
	w.retire(3, 5)
	w.more(1)
	w.mustPass(w.p)
	w.provenAt(w.p, w.disk, 6)
	w.judge(6, 3, 5, 6)
	if chain := w.chain(w.disk.Simulator); len(chain) != 3 || chain[1].serial() != 5 || chain[2].serial() != 3 {
		t.Fatalf("%d checkpoints", len(chain))
	}
	w.mustPass(w.p) // nothing new, nothing written
	w.judge(6, 3, 5, 6)
}

// A store with a version 1 in it goes on: the first checkpoint after it writes that one's
// claims into its first artifact, those that the view retired too.
func TestBaselineChainOfBothVersions(t *testing.T) {
	w := newClaimWorld(t, 9310, 256)
	w.more(3)
	w.withoutKey(func() { w.mustPass(w.p) })
	w.retire(1, 2)
	w.more(1)
	w.mustPass(w.p)
	w.judge(4, 4)
	w.more(2)
	w.mustPass(w.p)
	w.judge(6, 4, 6)
	chain := w.chain(w.disk.Simulator)
	if len(chain) != 3 || !chain[0].whole.Ranged() || !chain[1].whole.Ranged() || chain[2].whole.Ranged() {
		t.Fatalf("%d checkpoints", len(chain))
	}
	for _, k := range chain {
		w.holds(k, w.ledger)
	}
}

// withoutKey runs do as if all_origin_retirement were not set.
func (w *claimWorld) withoutKey(do func()) {
	limits := &w.nodes[roleA].r.roles.cfg.Limits
	defer func(n int) { limits.Ledger = n }(limits.Ledger)
	limits.Ledger = 0
	do()
}

// Without the key nothing is published over version 2, whether its claims can be read or
// not: the refusal names the key, so does the status, and no file changes.
func TestProducerWithoutTheKeyOverV2(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		t.Run(fmt.Sprint("damaged ", damaged), func(t *testing.T) {
			w := newClaimWorld(t, 9320, 256)
			w.more(2)
			w.mustPass(w.p)
			w.more(1)
			if damaged {
				w.lose(2, false)
			}
			w.restart()
			before, a := diskFiles(t, w.disk), w.nodes[roleA].r
			w.withoutKey(func() {
				for range 2 {
					if err := w.p.pass(t.Context()); !errors.Is(err, errRetirementKey) || !strings.Contains(err.Error(), "all_origin_retirement") {
						t.Fatal(err)
					}
				}
				if l := a.adminLedger(); l == nil || l.State != "MISSING(all_origin_retirement)" {
					t.Fatalf("status %+v", l)
				}
			})
			if !maps.Equal(before, diskFiles(t, w.disk)) || w.p.observed().Published != 0 {
				t.Fatal("something was written")
			}
			w.mustPass(w.p)
			if w.withoutKey(func() {
				if l := a.adminLedger(); l != nil {
					t.Fatalf("status %+v", l)
				}
			}); w.newest().serial() != 3 {
				t.Fatal("nothing published with the key")
			}
		})
	}
}

func TestClaimArtifactMissing(t *testing.T)    { claimArtifactLost(t, 9330, true) }
func TestClaimArtifactOtherBytes(t *testing.T) { claimArtifactLost(t, 9340, false) }

// claimArtifactLost loses the artifact of retired claims. No checkpoint is published any
// more, in this lifetime or a later one, the error names the file and the slots, nothing
// is written and nothing counts as proven. Restore refuses too.
func claimArtifactLost(t *testing.T, seed uint64, gone bool) {
	w := newClaimWorld(t, seed, 256)
	w.more(2)
	w.mustPass(w.p)
	w.more(2)
	w.mustPass(w.p)
	w.retire(1, 3)
	whole := w.judge(4, 2, 4).whole
	if view, err := w.restore(whole); err != nil || view.Close() != nil {
		t.Fatal(err)
	}
	name := w.lose(2, gone)
	files := diskFiles(t, w.disk)
	w.more(1)
	for _, again := range []bool{false, true} {
		if again {
			w.restart()
		}
		err := w.p.pass(t.Context())
		if !errors.Is(err, errLedger) || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "slots 1 to 2") {
			t.Fatalf("again %v: %v", again, err)
		}
		if o := w.p.observed(); o.ProvenCut != 0 || o.Proven != (record.Hash{}) || !maps.Equal(files, diskFiles(t, w.disk)) {
			t.Fatalf("again %v: %+v, or something was written", again, o)
		}
	}
	if err := w.p.closeStore(); err != nil {
		t.Fatal(err)
	}
	s, err := closurestore.Open(t.Context(), unlocked{w.disk.Simulator}, w.authority.Cluster, w.authority.Closure)
	if err != nil {
		t.Fatal(err)
	}
	if view, err := w.restore(whole.ClaimsFrom(s.Get)); err == nil || view != nil || !strings.Contains(err.Error(), name) {
		t.Fatalf("restored without it: %v", err)
	}
}

// A checkpoint that was proven and whose artifact goes bad later is not proven any more,
// and that is told once. While the view has the claims the next one is whole.
func TestClaimArtifactDamagedAfterTheProof(t *testing.T) {
	w := newClaimWorld(t, 9350, 256)
	w.more(2)
	w.mustPass(w.p)
	w.more(2)
	w.mustPass(w.p)
	w.provenAt(w.p, w.disk, 4)
	var told reports
	w.p.report = told.add
	w.lose(4, false)
	w.more(1)
	w.mustPass(w.p)
	w.judge(5, 2, 5)
	if all := told.list(); len(all) != 1 || !errors.Is(all[0], errNotProven) || !strings.Contains(all[0].Error(), "slot 4") {
		t.Fatalf("told %v", all)
	}
}

// The new range starts after the last checkpoint that can still be read whole (D6), not
// after the predecessor. All that was retired is in it.
func TestClaimRangeAfterTheLastProven(t *testing.T) {
	for _, c := range []struct {
		name    string
		seed    uint64
		proven  int // checkpoints at 3, 5 and so on that stay whole
		damaged int
		ends    []uint64
	}{
		{"one damaged", 9360, 1, 1, []uint64{3, 6}},
		{"two damaged in a row", 9361, 1, 2, []uint64{3, 8}},
		{"none proven", 9362, 0, 1, []uint64{4}},
		{"two of none proven", 9363, 0, 2, []uint64{6}},
	} {
		for _, again := range []bool{false, true} {
			t.Run(fmt.Sprint(c.name, ", new lifetime ", again), func(t *testing.T) {
				w := newClaimWorld(t, c.seed, 256)
				last := uint64(1)
				for n := range c.proven + c.damaged {
					w.more(2 + 1/(n+1))
					last = uint64(len(w.ledger))
					if n < c.proven {
						w.mustPass(w.p)
						w.retire(1, last)
						continue
					}
					w.damageAtPublication("HFSNCLMS")
				}
				if again {
					w.restart()
				}
				w.more(1)
				w.mustPass(w.p)
				w.provenAt(w.p, w.disk, last+1)
				k := w.judge(last+1, c.ends...)
				view, err := w.restore(k.whole)
				if err != nil {
					t.Fatal(err)
				}
				if err := view.Close(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// A damaged manifest does not end the store after a retirement. The lifetime that wrote it
// heals it (6c5c). For another one the checkpoint after it cannot be proven, for want of its
// predecessor (6c0), but its claims are whole, and the one after that builds on them and is
// proven.
func TestClaimsBehindADamagedManifest(t *testing.T) {
	for _, again := range []bool{false, true} {
		w := newClaimWorld(t, 9370, 256)
		w.more(3)
		w.mustPass(w.p)
		w.retire(1, 3)
		w.more(2)
		w.damageAtPublication("HFSN")
		w.more(1)
		before := fmt.Sprintf("/manifest-%x", w.p.observed().Current)
		w.mustPass(w.p)
		w.provenAt(w.p, w.disk, 6)
		if again {
			if damage(t, w.disk.Simulator, before, nil) != 1 {
				t.Fatal("no such file")
			}
			w.restart()
			if err := w.p.pass(t.Context()); !errors.Is(err, errNotProven) || !strings.Contains(err.Error(), "the one before it") {
				t.Fatalf("after the damaged manifest: %v", err)
			}
		}
		w.more(1)
		w.mustPass(w.p)
		w.provenAt(w.p, w.disk, 7)
		w.judge(7, 3, 5, 6, 7) // the claims of the one at 5 are whole too
	}
}

// damageAtPublication publishes a checkpoint of which a new file goes bad before the
// pointer names it: it is current and was never proven. The file is the one that begins
// with magic, or the manifest.
func (w *claimWorld) damageAtPublication(magic string) {
	w.t.Helper()
	before, damaged := diskFiles(w.t, w.disk), 0
	step := func(op string) error {
		if strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT") && damaged == 0 {
			for name, data := range diskFiles(w.t, w.disk) {
				_, old := before[name]
				if of := strings.HasPrefix(data, magic); !old && (of && magic == "HFSNCLMS" || magic != "HFSNCLMS" && strings.Contains(name, "/manifest-")) {
					damaged += damage(w.t, w.disk.Simulator, name, before)
				}
			}
		}
		return nil
	}
	w.disk.step.Store(&step)
	err := w.p.pass(w.t.Context())
	w.disk.step.Store(nil)
	if !errors.Is(err, errNotProven) || damaged != 1 {
		w.t.Fatalf("%d files damaged: %v", damaged, err)
	}
}

// One failed step, or a power cut, at every step of a publication after a retirement.
// CURRENT is always whole, and a later pass publishes everything.
func TestClientCheckpointKilledAtEachWrite(t *testing.T) {
	for _, crash := range []bool{false, true} {
		t.Run(fmt.Sprint("crash ", crash), func(t *testing.T) {
			t.Parallel()
			steps := 0
			for claimsKilledAt(t, steps, crash) {
				steps++
			}
			if steps < 13 { // the claims, the baseline, the manifest and the pointer
				t.Fatalf("only %d steps", steps)
			}
			t.Logf("%d steps", steps)
		})
	}
}

func claimsKilledAt(t *testing.T, k int, crash bool) bool {
	t.Helper()
	w := newClaimWorld(t, 9400+uint64(k), 64)
	w.more(2)
	w.mustPass(w.p)
	w.retire(1, 2)
	w.more(1)
	seen := 0
	step := func(string) error {
		if seen++; seen > k && (crash || seen == k+1) {
			return errInjected
		}
		return nil
	}
	w.disk.step.Store(&step)
	err := w.p.pass(t.Context())
	w.disk.step.Store(nil)
	if seen <= k {
		if err != nil {
			t.Fatal(err)
		}
		return false
	}
	if err != nil && !errors.Is(err, errInjected) {
		t.Fatalf("step %d: %v", k, err)
	}
	if crash {
		w.disk.Crash()
		w.restart()
	}
	found := w.chain(w.disk.Simulator)
	if len(found) == 0 || found[0].serial() < 2 || found[0].serial() > 3 {
		t.Fatalf("step %d: %d checkpoints", k, len(found))
	}
	w.more(1)
	w.mustPass(w.p)
	if err := w.p.closeStore(); err != nil {
		t.Fatal(err)
	}
	after := w.chain(w.disk.Simulator)
	if after[0].serial() != 4 || len(after) != len(found)+1 {
		t.Fatalf("step %d: %d checkpoints, then %d", k, len(found), len(after))
	}
	for _, c := range after {
		w.holds(c, w.ledger)
	}
	return true
}

// longWorld writes n slots, publishes at every 16th and retires what is published, with
// A's copies and releases beside it. seen, if set, gets each checkpoint's slot.
func longWorld(t *testing.T, seed uint64, n int, seen func(w *claimWorld, serial int)) *claimWorld {
	t.Helper()
	w := newClaimWorld(t, seed, 1000)
	stop := copiesFor(w.clientWorld).beside()
	file := w.file(roleC, "file")
	w.ledger = w.claims()
	for serial := 2; serial <= n; serial++ {
		node := []int{roleB, roleC}[serial%2]
		command := fsapi.Command{Operation: fsapi.Write, Object: file, Offset: int64(serial % 7), Data: []byte(fmt.Sprintf("write %04d", serial))}
		if serial%40 == 0 { // few: nothing retires here, so the image keeps every receipt
			command = fsapi.Command{Operation: fsapi.Create, Parent: w.rootOf(node), Name: fmt.Sprint("f", serial%40, "-", serial), Mode: 0o644, Flags: clientFlags}
		}
		if code := w.done(node, command).Code; code != fsapi.OK {
			t.Fatalf("slot %d: %v", serial, code)
		}
		claims := w.claims()
		w.ledger = append(w.ledger, claims[len(claims)-1])
		if serial%16 == 0 || serial == n {
			w.mustPass(w.p)
			w.retire(1, uint64(serial)-1)
			if seen != nil {
				seen(w, serial)
			}
		}
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	return w
}

// A checkpoint writes one artifact with the 16 new claims, at slot 32 as at slot 320.
func TestCheckpointCostStaysFlat(t *testing.T) {
	files, cost := map[string]string{}, map[int]int{}
	w := longWorld(t, 9500, 320, func(w *claimWorld, serial int) {
		now := diskFiles(t, w.disk)
		artifacts, size := 0, 0
		for name, data := range now {
			if _, old := files[name]; !old && strings.HasPrefix(data, "HFSNCLMS") {
				artifacts, size = artifacts+1, size+len(data)
			}
		}
		if cost[serial] = size; artifacts != 1 {
			t.Errorf("slot %d: %d new claim artifacts", serial, artifacts)
		}
		files = now
	})
	t.Logf("bytes of claims written at slot 32: %d, at 320: %d", cost[32], cost[320])
	if cost[320] > cost[32]*5/4 {
		t.Error("the cost of a checkpoint grows")
	}
	start := time.Now()
	w.p.obs.Proven = record.Hash{}
	w.mustPass(w.p)
	t.Logf("reading all of it back, 20 artifacts: %v", time.Since(start).Round(time.Millisecond))
}

// 200 mutations under a view of 64 claims, restored: equal files, ledger and answers.
func TestRestoreMoreClaimsThanTheView(t *testing.T) {
	w := longWorld(t, 9510, 200, nil)
	k := w.newest()
	w.holds(k, w.ledger)
	view, err := w.restore(k.whole)
	if err != nil {
		t.Fatal(err)
	}
	cl := w.closureOfA()
	if live := view.Claims(); len(live) != 0 || view.Ledger() != cl.view.Ledger() {
		t.Fatalf("%d live claims, %+v, A has %+v", len(live), view.Ledger(), cl.view.Ledger())
	}
	for _, claim := range w.ledger {
		if err := view.AskLedger(claim.Stage.Claim); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("slot %d: %v", claim.Stage.Slot.Serial, err)
		}
	}
	at, _ := cl.published.Newest()
	now, err := cl.view.CheckpointState(t.Context(), at)
	if err != nil {
		t.Fatal(err)
	}
	if have := now.Versions[0].Images[0]; !reflect.DeepEqual(have, k.files) {
		t.Fatal("the files are not A's")
	}
	if len(now.Identities) != 200 || !reflect.DeepEqual(now.Used, k.state.Used) || !reflect.DeepEqual(now.Allocations, k.state.Allocations) {
		t.Fatal("the ledger is not A's")
	}
	w.answersAgain(k.whole)
}

// What Restore refuses of version 2, whatever the hashes say.
func TestRestoreV2Refuses(t *testing.T) {
	w := newClaimWorld(t, 9515, 64)
	w.more(4)
	w.mustPass(w.p)
	k, largest := w.newest(), int64(0)
	for _, claim := range w.ledger {
		raw, err := json.Marshal(claim.Stage)
		if err != nil {
			t.Fatal(err)
		}
		largest = max(largest, int64(len(raw)))
	}
	for name, edit := range map[string]func(b *baseline.Baseline, l *logicalview.Limits){
		"nothing wrong": func(*baseline.Baseline, *logicalview.Limits) {},
		"a claim without a proof": func(b *baseline.Baseline, _ *logicalview.Limits) {
			w.forge(b, func(c *logicalview.Claim) { c.Evidence.Proof = nil })
		},
		"claims over the limit":   func(_ *baseline.Baseline, l *logicalview.Limits) { l.MaxClaimBytes = largest - 1 },
		"a ledger over the limit": func(_ *baseline.Baseline, l *logicalview.Limits) { l.Ledger = 4 },
		"an object that is not in the ledger": func(b *baseline.Baseline, _ *logicalview.Limits) {
			b.State.Used, b.State.Allocations = b.State.Used[1:], b.State.Allocations[1:]
		},
		"an unknown allocation": func(b *baseline.Baseline, _ *logicalview.Limits) {
			b.State.Allocations = slices.Clone(b.State.Allocations)
			b.State.Allocations[0].Claim = id(250)
		},
		"an ID missing": func(b *baseline.Baseline, _ *logicalview.Limits) { b.State.Identities = b.State.Identities[1:] },
		"a gap": func(b *baseline.Baseline, _ *logicalview.Limits) {
			b.Ranges = slices.Clone(b.Ranges)
			b.Ranges[0].First = 2
		},
	} {
		b, limits := k.whole, ledgerLimits(64)
		edit(&b, &limits)
		view, err := b.Restore(t.Context(), logicalview.Config{Authority: w.authority, Baseline: []storage.Snapshot{b.Snapshot}, Budget: viewBudget(t), Verifier: allowChecks{}, Limits: limits}, nil)
		if (err == nil) != (name == "nothing wrong") || (view != nil) != (err == nil) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A view takes for a claim that it retired only one of its own authority that is not live.
func TestCheckRetired(t *testing.T) {
	w := newClaimWorld(t, 9516, 64)
	w.more(2)
	w.mustPass(w.p)
	view := w.closureOfA().view
	if err := view.CheckRetired(w.ledger[0]); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("a live claim: %v", err)
	}
	w.retire(1, 1)
	if err := view.CheckRetired(w.ledger[0]); err != nil {
		t.Fatal(err)
	}
	other, evidence := w.ledger[0], *w.ledger[0].Evidence
	other.Stage.Slot.Authority = record.Hash{9}
	raw, err := json.Marshal(other.Stage)
	if err != nil {
		t.Fatal(err)
	}
	other.Digest = sha256.Sum256(raw)
	evidence.Digest, evidence.Selected.Slot, other.Evidence = other.Digest, other.Stage.Slot, &evidence
	if err := other.CheckResolved(); err != nil {
		t.Fatal(err)
	}
	if err := view.CheckRetired(other); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("a claim of another authority: %v", err)
	}
}

// forge gives b an artifact with an edited claim of slot 3, under its right hash.
func (w *claimWorld) forge(b *baseline.Baseline, edit func(*logicalview.Claim)) {
	w.t.Helper()
	claims := slices.Clone(w.ledger)
	evidence := *claims[2].Evidence
	claims[2].Evidence = &evidence
	edit(&claims[2])
	raw, r, err := baseline.EncodeClaims(b.Cluster, b.Closure, claims)
	if err != nil {
		w.t.Fatal(err)
	}
	r.Artifact = closurestore.Reference(raw)
	b.Ranges = []baseline.Range{r}
	*b = b.ClaimsFrom(func(context.Context, record.ArtifactRef) ([]byte, error) { return raw, nil })
}

// answersAgain wants the answers table that is built from b to give the very bytes that
// A's own gives, and none to be built while A's journal lacks an acceptance.
func (w *claimWorld) answersAgain(b baseline.Baseline) {
	w.t.Helper()
	cl, ctx := w.closureOfA(), w.t.Context()
	table, err := restoreAnswers(ctx, b, cl.source.source.(CheckpointSource))
	if err != nil {
		w.t.Fatal(err)
	}
	for serial := uint64(1); serial <= b.Cut.Slot.Serial; serial++ {
		want, got := cl.published.complete(serial), table.complete(serial)
		if want == nil || got == nil {
			w.t.Fatalf("slot %d: complete %v, built again %v", serial, want != nil, got != nil)
		}
		first, err1 := want.acceptance()
		again, err2 := got.acceptance()
		if err1 != nil || err2 != nil || !bytes.Equal(first, again) || !reflect.DeepEqual(want.published(0), got.published(0)) {
			w.t.Fatalf("slot %d: another answer: %v, %v", serial, err1, err2)
		}
	}
	if newest, _ := table.Newest(); newest != b.Cut {
		w.t.Fatal("the newest answer is not the cut's")
	}
	copies, err := w.copies(ctx, w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	if table, err := restoreAnswers(ctx, b, copies[0].Source); !errors.Is(err, errAnswersIncomplete) || table != nil {
		w.t.Fatalf("a table without acceptances: %v", err)
	}
}

// The ledger fills up 1, 15 and 16 slots after a checkpoint (V3). No later slot opens, so
// the last checkpoint must have every ID, whatever p.slots says, and no further one comes.
func TestLastSlotsBeforeTheStop(t *testing.T) {
	for _, rest := range []int{1, 15, 16} {
		t.Run(fmt.Sprint(rest), func(t *testing.T) {
			w := newClaimWorld(t, 9520+uint64(rest), 1+16+rest) // the root is an object too
			w.p.slots = 16
			w.more(16)
			w.mustPass(w.p)
			w.more(rest - 1)
			w.mustPass(w.p)
			if o := w.p.observed(); o.ProvenCut != 16 {
				t.Fatalf("with room in the ledger: %+v", o)
			}
			w.more(1)
			if u := w.use(); u.Percent() != 100 {
				t.Fatalf("%+v", u)
			}
			w.mustPass(w.p)
			k := w.judge(uint64(16+rest), 16, uint64(16+rest))
			if len(k.state.Identities) != 16+rest {
				t.Fatalf("%d IDs", len(k.state.Identities))
			}
			files := diskFiles(t, w.disk)
			w.mustPass(w.p)
			if !maps.Equal(files, diskFiles(t, w.disk)) || w.p.observed().Published != 2 {
				t.Fatal("a checkpoint without a new slot")
			}
		})
	}
	w := newClaimWorld(t, 9540, 1+5) // full before the first one is due
	w.p.slots = 16
	w.more(5)
	w.mustPass(w.p)
	w.judge(5, 5)
}

// newClaims takes a claim from the view or from the base, and none that is in neither, is
// there twice or does not follow.
func TestNewClaimsRefuses(t *testing.T) {
	w := newClaimWorld(t, 9550, 64)
	w.more(3)
	w.mustPass(w.p)
	w.more(3)
	current, _, err := w.p.store.Current()
	if err != nil {
		t.Fatal(err)
	}
	k := w.ledger[5].Evidence.Selected
	stray := *w.ledger[1].Stage.Previous
	for name, edit := range map[string]func([]logicalview.Claim) []logicalview.Claim{
		"whole":               func(l []logicalview.Claim) []logicalview.Claim { return l },
		"retired":             func(l []logicalview.Claim) []logicalview.Claim { return l[3:] },
		"one missing":         func(l []logicalview.Claim) []logicalview.Claim { return slices.Delete(l, 4, 5) },
		"the first missing":   func(l []logicalview.Claim) []logicalview.Claim { return slices.Delete(l, 3, 4) },
		"last missing":        func(l []logicalview.Claim) []logicalview.Claim { return l[:5] },
		"one twice":           func(l []logicalview.Claim) []logicalview.Claim { return append(l, l[4]) },
		"one in doubt":        func(l []logicalview.Claim) []logicalview.Claim { l[4].Evidence = nil; return l },
		"another predecessor": func(l []logicalview.Claim) []logicalview.Claim { l[3].Stage.Previous = &stray; return l },
	} {
		e := &checkpointEvidence{p: w.p, a: w.authority, store: w.p.store, current: &current}
		err := e.newClaims(t.Context(), logicalview.RecoveryState{Claims: edit(slices.Clone(w.ledger))}, k)
		if good := name == "whole" || name == "retired"; good != (err == nil) || err != nil && !errors.Is(err, errLedger) || good && (len(e.fresh) != 3 || len(e.ranges) != 1) {
			t.Errorf("%s: %v", name, err)
		}
	}
	e := &checkpointEvidence{p: w.p, a: w.authority, store: w.p.store, current: &current}
	if err := e.newClaims(t.Context(), logicalview.RecoveryState{Claims: w.ledger[:3]}, current.Manifest.Cut); !errors.Is(err, errLedger) {
		t.Errorf("a checkpoint at the cut of the one before: %v", err)
	}
}

// The pointer moves only if every claim artifact that the baseline names is durable. The
// producer makes or reads each of them in the same pass; here one is named that it did not.
func TestPublishWantsTheClaimArtifacts(t *testing.T) {
	w := newClaimWorld(t, 9555, 64)
	w.more(2)
	a, _, generation, _ := w.p.r.installedAt()
	cl := w.closureOfA()
	e, err := w.p.gather(t.Context(), a, generation)
	if err != nil {
		t.Fatal(err)
	}
	cut, err := w.p.awaitCut(t.Context(), a, cl)
	if err != nil {
		t.Fatal(err)
	}
	_, err = barrier.ClosureCapturer{Publish: e.Publish, View: func(ctx context.Context, _ record.UUID) (view ckpt.View, meta ckpt.Meta, err error) {
		view, meta, err = e.captureBeside(ctx, cut)
		e.ranges = append(e.ranges, baseline.Range{Artifact: closurestore.Reference([]byte("never written"))})
		return view, meta, err
	}}.Capture(t.Context(), a.Closure)
	if _, ok, _ := e.store.Current(); ok || !errors.Is(err, closurestore.ErrRefused) {
		t.Fatalf("published: %v, %v", ok, err)
	}
}

// Without room in the budget a pass fails before it touches the disk, and clients go on.
func TestCheckpointPassIsBudgeted(t *testing.T) {
	w := newClaimWorld(t, 9560, 64)
	w.more(1)
	cl := w.closureOfA()
	before := cl.budget.Usage()
	budget := cl.budget
	cl.budget = viewBudget(t)
	fill, err := (&checkpointer{r: w.p.r, slots: 1}).reservePass(w.authority, cl)
	for err == nil {
		var more func()
		if cl.budget.Usage().Pools[admission.Memory].Bytes == 0 {
			t.Fatal("a pass is not counted")
		}
		if more, err = w.p.reservePass(w.authority, cl); err == nil {
			defer more()
		}
	}
	if err := w.p.pass(t.Context()); !errors.Is(err, fsapi.NoSpace) || len(diskFiles(t, w.disk)) != 0 {
		t.Fatalf("a pass without room: %v", err)
	}
	fill()
	w.mustPass(w.p)
	cl.budget = budget
	w.more(1)
	w.mustPass(w.p)
	if after := cl.budget.Usage(); !reflect.DeepEqual(before, after) {
		t.Fatalf("a pass keeps %+v, before %+v", after, before)
	}
	w.withoutKey(func() {
		cl.budget = nil // not even looked at
		release, err := w.p.reservePass(w.authority, cl)
		if err != nil {
			t.Fatal(err)
		}
		release()
		cl.budget = budget
	})
}

// peak runs do and returns how much the heap grew at most meanwhile.
func peak(do func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(5))
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	runtime.GC()
	runtime.GC()
	before := heap()
	var most atomic.Uint64
	end, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			most.Store(max(most.Load(), heap()))
			select {
			case <-end:
				return
			case <-time.After(200 * time.Microsecond):
			}
		}
	}()
	do()
	close(end)
	<-done
	return most.Load() - min(before, most.Load())
}

// held runs do and returns how much more the heap holds after it than before, garbage
// taken away: for what do keeps. peak counts garbage that no collection has taken yet too,
// which is right for one pass and wrong for a loop that repeats one to add up what it keeps.
func held(do func()) uint64 {
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := heap()
	do()
	after := heap()
	return after - min(before, after)
}

// The memory of a pass with a ledger as full as the daemon's, 32,768 IDs and objects, and
// claims as large as the view takes them, against what the pass reserves.
func TestCheckpointMemory(t *testing.T) {
	if !stoppedGC(t) {
		return
	}
	const full = 32768
	w := newClaimWorld(t, 9570, 256)
	file := w.file(roleC, "file")
	n := 1
	for ; ; n++ {
		if code := w.done([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: file, Data: bytes.Repeat([]byte{byte(n)}, 12<<10)}).Code; code == fsapi.Unavailable {
			break
		} else if code != fsapi.OK {
			t.Fatalf("write %d: %v", n, code)
		}
	}
	a, _, generation, _ := w.p.r.installedAt()
	cl := w.closureOfA()
	e, err := w.p.gather(t.Context(), a, generation)
	if err != nil {
		t.Fatal(err)
	}
	cut, err := w.p.awaitCut(t.Context(), a, cl)
	if err != nil {
		t.Fatal(err)
	}
	fillLedger(&cut.state, full)
	w.nodes[roleA].r.roles.cfg.Limits.Ledger = full
	most := peak(func() {
		_, err = barrier.ClosureCapturer{Publish: e.Publish, View: func(ctx context.Context, _ record.UUID) (ckpt.View, ckpt.Meta, error) {
			return e.captureBeside(ctx, cut)
		}}.Capture(t.Context(), a.Closure)
	})
	if err != nil {
		t.Fatal(err)
	}
	proof := peak(func() { err = w.p.prove(t.Context(), a, e.store) })
	if err != nil {
		t.Fatal(err)
	}
	var claims, base uint64
	for _, data := range diskFiles(t, w.disk) {
		if strings.HasPrefix(data, "HFSNCLMS") {
			claims += uint64(len(data))
		}
	}
	current, _, _ := e.store.Current()
	base = current.Manifest.Baseline.Length
	asJSON, _ := json.Marshal(cut.state.Identities)
	reserved := passBytes(w.p.r.roles.cfg.Limits)
	t.Logf("%d claims of %d bytes, a baseline of %d bytes (the IDs alone as JSON: %d); at most %d bytes to publish, %d to prove, %d are reserved", n, claims, base, len(asJSON), most, proof, reserved)
	if max(most, proof) > reserved {
		t.Fatal("a pass takes more memory than it reserves")
	}
}

// fillLedger enters n IDs and objects in all, in the order of the view.
func fillLedger(s *logicalview.RecoveryState, n int) {
	for i := uint64(0); len(s.Identities) < n; i++ {
		s.Identities = append(s.Identities, logicalview.RecoveryIdentity{ID: farID(i), State: claimRetired})
	}
	home := s.Used[0].Home
	for i := uint64(0); len(s.Used) < n; i++ {
		object := fsapi.ObjectID{Home: home, Allocation: farID(i)}
		s.Used = append(s.Used, object)
		s.Allocations = append(s.Allocations, logicalview.RecoveryAllocation{Object: object, Claim: farID(i)})
	}
}

// farID is above every random one with a probability that is enough for a test.
func farID(n uint64) (u fsapi.UUID) {
	for i := range u {
		u[i] = 0xff
	}
	for i := range 4 {
		u[12+i] = byte(n >> (24 - 8*i))
	}
	return u
}

// Seeds of steps in a random order: slots, passes, retirements of what is proven, damaged
// or lost files of the newest checkpoints, failing disks, power cuts and new producers.
// Whatever is published is whole and has every claim; a pass fails only for a cause that
// the model knows; and it never refuses for good while view and store have the claims.
func TestClaimsModel(t *testing.T) {
	var published, refused, damaged, stopped atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(40) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				m := &claimModel{claimWorld: newClaimWorld(t, 9600+seed, 256), rng: rand.New(rand.NewPCG(seed, 64))}
				for range 40 {
					m.step()
				}
				m.end()
				published.Add(m.published)
				refused.Add(m.refused)
				damaged.Add(m.damaged)
				if m.lost {
					stopped.Add(1)
				}
			})
		}
	})
	t.Logf("%d checkpoints, %d passes refused, %d files damaged, %d stores that end for good", published.Load(), refused.Load(), damaged.Load(), stopped.Load())
	if published.Load() < 120 || refused.Load() < 30 || damaged.Load() < 20 || stopped.Load() == 0 || stopped.Load() > 40 {
		t.Error("the model exercises too little")
	}
}

type claimModel struct {
	*claimWorld
	rng                         *rand.Rand
	retired                     uint64
	lost                        bool // a claim that the view gave up is on no disk
	published, refused, damaged int64
}

func (m *claimModel) step() {
	m.t.Helper()
	switch m.rng.IntN(10) {
	case 0, 1, 2:
		if len(m.ledger) < 38 { // nothing releases A's memory role here
			m.more(1 + m.rng.IntN(3))
		}
	case 3, 4, 5:
		m.passes(false)
	case 6:
		if o := m.p.observed(); o.ProvenCut > m.retired {
			m.retire(m.retired+1, o.ProvenCut)
			m.retired = o.ProvenCut
		}
	case 7:
		m.passes(true)
	case 8:
		m.restart()
	case 9:
		if m.rng.IntN(3) == 0 {
			m.spoil()
		}
	}
}

// passes runs a pass, on a failing disk if faulty, perhaps with a power cut after it.
func (m *claimModel) passes(faulty bool) {
	m.t.Helper()
	if at, seen := m.rng.IntN(20), 0; faulty {
		cut := m.rng.IntN(2) == 0
		step := func(string) error {
			if seen++; seen > at && (cut || seen == at+1) {
				return errInjected
			}
			return nil
		}
		m.disk.step.Store(&step)
		defer func() {
			if cut {
				m.disk.Crash()
				m.restart()
			}
		}()
	}
	before := m.p.observed().Published
	err := m.p.pass(m.t.Context())
	m.disk.step.Store(nil)
	made := int64(m.p.observed().Published - before)
	m.published += made
	if errors.Is(err, errKept) && m.p.keptPasses >= keptLimit {
		err = nil // no copies here, so the memory role holds all: the pass did everything else
	}
	if err != nil {
		m.refused++
		if !faulty && m.damaged == 0 {
			m.t.Fatalf("a pass without a cause failed: %v", err)
		}
		return
	}
	if o := m.p.observed(); made > 0 { // proven just now: a reader must find all of it
		if err := m.p.closeStore(); err != nil {
			m.t.Fatal(err)
		}
		if k := m.newest(); k.serial() != o.ProvenCut {
			m.t.Fatalf("proven at %d, a reader finds %d", o.ProvenCut, k.serial())
		} else {
			m.holds(k, m.ledger)
		}
	}
}

// spoil damages one random file of the store other than the pointer and the manifests. A
// claim that the view gave up may then be nowhere.
func (m *claimModel) spoil() {
	m.t.Helper()
	files := diskFiles(m.t, m.disk)
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(files)), func(n string) bool { return !strings.Contains(n, "/artifact-") || strings.HasSuffix(n, "/") })
	if len(names) == 0 {
		return
	}
	name := names[m.rng.IntN(len(names))]
	m.damaged += int64(damage(m.t, m.disk.Simulator, name, nil))
}

// end wants a last whole checkpoint of everything, or a refusal that is right: then a slot
// that the view gave up is in no artifact that can be read.
func (m *claimModel) end() {
	m.t.Helper()
	m.more(1)
	err := m.p.pass(m.t.Context())
	if err == nil {
		m.passes(false)
		if o := m.p.observed(); o.ProvenCut != uint64(len(m.ledger)) {
			m.t.Fatalf("proven at %d of %d", o.ProvenCut, len(m.ledger))
		}
		return
	}
	if !errors.Is(err, errLedger) || m.damaged == 0 || m.retired == 0 {
		m.t.Fatalf("%d damaged, %d retired: %v", m.damaged, m.retired, err)
	}
	m.lost = true
	if err := m.p.closeStore(); err != nil {
		m.t.Fatal(err)
	}
	if whole := m.wholeCheckpoints(); len(whole) > 0 && whole[0] >= m.retired {
		m.t.Fatalf("refused, although the checkpoint at %d is whole and only %d are retired: %v", whole[0], m.retired, err)
	}
}

// wholeCheckpoints are the slots of the checkpoints in the chain that can be read whole,
// the newest first.
func (m *claimModel) wholeCheckpoints() (serials []uint64) {
	m.t.Helper()
	ctx := m.t.Context()
	s, err := closurestore.Open(ctx, unlocked{m.disk.Simulator}, m.authority.Cluster, m.authority.Closure)
	if err != nil {
		m.t.Fatal(err)
	}
	for c, ok, err := s.Current(); ok; {
		if err != nil {
			m.t.Fatal(err)
		}
		if raw, err := s.Get(ctx, c.Manifest.Baseline); err == nil {
			if b, err := baseline.Decode(c.Manifest, raw); err == nil {
				if _, _, err := readClaims(ctx, s, b); err == nil {
					serials = append(serials, c.Manifest.Cut.Slot.Serial)
				}
			}
		}
		if ok = c.Manifest.Predecessor != nil; ok {
			c, err = s.Checkpoint(ctx, *c.Manifest.Predecessor)
		}
	}
	return serials
}
