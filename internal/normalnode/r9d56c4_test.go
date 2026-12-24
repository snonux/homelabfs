package normalnode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review's tests of task 9d5, slice 6c4 (REVIEW-9d5-6c.md, "6c4").

// r9d56c4World runs mixed commands, not creations alone, and keeps every claim as the view
// had it when it was new.
type r9d56c4World struct {
	*claimWorld
	rng   *rand.Rand
	files []fsapi.ObjectID
	names []string
}

// command runs one random command. Refused ones are part of it.
func (w *r9d56c4World) command(n int) {
	w.t.Helper()
	node := []int{roleB, roleC}[w.rng.IntN(2)]
	c := fsapi.Command{Parent: w.rootOf(node), Mode: 0o644, Flags: clientFlags}
	switch pick := w.rng.IntN(8); {
	case pick < 3 || len(w.files) == 0: // a name that is no UTF-8
		c.Operation, c.Name = fsapi.Create, fmt.Sprintf("caf\xe9 \xff%d <&>\u2028", n)
	case pick < 6:
		data := make([]byte, 1+w.rng.IntN(3000))
		for i := range data {
			data[i] = byte(w.rng.Uint32())
		}
		c = fsapi.Command{Operation: fsapi.Write, Object: w.files[w.rng.IntN(len(w.files))], Offset: int64(w.rng.IntN(50)), Data: data}
	case pick == 6: // a name that is there
		c.Operation, c.Name = fsapi.Create, w.names[w.rng.IntN(len(w.names))]
	default: // past the volume's room
		c = fsapi.Command{Operation: fsapi.Write, Object: w.files[0], Offset: 1 << 20, Data: []byte("x")}
	}
	result := w.done(node, c)
	if result.Code == fsapi.OK && c.Operation == fsapi.Create {
		w.files, w.names = append(w.files, result.Attr.Object), append(w.names, c.Name)
	}
	for _, claim := range w.claims() {
		if claim.Stage.Slot.Serial == uint64(len(w.ledger))+1 {
			w.ledger = append(w.ledger, claim)
		}
	}
}

// r9d56c4State is a view's state without what a restore changes by design: live claims
// become retired IDs, and marks of the backing are not in a checkpoint (6c5, Z4): a
// restored view must have none, which its caller checks.
func r9d56c4State(t *testing.T, view *logicalview.Store, w *claimWorld) string {
	t.Helper()
	s, err := view.CheckpointState(t.Context(), w.ledger[len(w.ledger)-1].Evidence.Selected)
	if err != nil {
		t.Fatal(err)
	}
	s.Claims = nil
	s.Frontiers.Installed, s.Frontiers.Durable = nil, nil
	for i := range s.Identities {
		if s.Identities[i].State == 2 {
			s.Identities[i].State = 3
		}
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Whatever the history was, with failed passes, power cuts, new producers and retirements,
// a restore from the files gives A's live view: files, ledger, objects and frontiers in one
// comparison of their bytes, and every claim as the view had it. Files that are exchanged,
// repeated or cut off are refused.
func TestR9d56c4RestoreIsTheLiveView(t *testing.T) {
	for seed := range uint64(16) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := &r9d56c4World{claimWorld: newClaimWorld(t, 97000+seed, 256), rng: rand.New(rand.NewPCG(seed, 9764))}
			retired := uint64(0)
			for n := range 34 {
				w.command(n)
				switch w.rng.IntN(6) {
				case 0, 1:
					w.mustPass(w.p)
				case 2:
					at, seen := w.rng.IntN(16), 0
					step := func(string) error {
						if seen++; seen > at {
							return syscall.ENOSPC
						}
						return nil
					}
					w.disk.step.Store(&step)
					_ = w.p.pass(t.Context())
					w.disk.step.Store(nil)
					if w.rng.IntN(2) == 0 {
						w.disk.Crash()
						w.restart()
					}
				case 3:
					if o := w.p.observed(); o.ProvenCut > retired {
						w.retire(retired+1, o.ProvenCut)
						retired = o.ProvenCut
					}
				}
			}
			w.mustPass(w.p)
			if err := w.p.closeStore(); err != nil {
				t.Fatal(err)
			}
			k := w.newest()
			if k.serial() != uint64(len(w.ledger)) {
				t.Fatalf("a checkpoint at %d of %d", k.serial(), len(w.ledger))
			}
			want, _ := json.Marshal(w.ledger)
			if got, _ := json.Marshal(k.state.Claims); !bytes.Equal(got, want) {
				t.Fatal("the claims are not the view's")
			}
			view, err := w.restore(k.whole)
			if err != nil {
				t.Fatal(err)
			}
			if f := view.Frontiers(); f.Installed != nil || f.Durable != nil {
				t.Fatal("the restored view has a backing")
			}
			if r9d56c4State(t, view, w.claimWorld) != r9d56c4State(t, w.closureOfA().view, w.claimWorld) {
				t.Fatal("the restored view is not A's")
			}
			if err := view.Close(); err != nil {
				t.Fatal(err)
			}
			w.exchanged(k.whole)
		})
	}
}

// exchanged tries Restore with the files of b in wrong places.
func (w *r9d56c4World) exchanged(b baseline.Baseline) {
	w.t.Helper()
	if len(b.Ranges) < 2 {
		return
	}
	last := len(b.Ranges) - 1
	for name, edit := range map[string]func(r []baseline.Range) []baseline.Range{
		"exchanged": func(r []baseline.Range) []baseline.Range {
			r[0].Artifact, r[last].Artifact = r[last].Artifact, r[0].Artifact
			return r
		},
		"repeated":     func(r []baseline.Range) []baseline.Range { r[last].Artifact = r[0].Artifact; return r },
		"one too many": func(r []baseline.Range) []baseline.Range { return append(r, r[last]) },
		"one too few":  func(r []baseline.Range) []baseline.Range { return r[:last] },
		"one length":   func(r []baseline.Range) []baseline.Range { r[0].Artifact.Length--; return r },
	} {
		bad := b
		bad.Ranges = edit(slices.Clone(b.Ranges))
		if view, err := w.restore(bad); err == nil || view != nil {
			w.t.Errorf("%s: restored", name)
		}
	}
}

// The largest writes that a client may send, as many as the view takes, beside a full
// ledger: a pass needs less than it reserves, and it reserves without costing a write.
func TestR9d56c4LargestClaims(t *testing.T) {
	const full, half = 32768, 16384 // the world's recovery pool has room for half the daemon's ledger
	count := func(reserved bool) (*claimWorld, int) {
		w := newClaimWorld(t, 97100, half)
		w.nodes[roleA].r.roles.cfg.Limits.Ledger = full
		cl := w.closureOfA()
		rest := uint64(full-half) * (answerBytes + 162) // of the answers and the ledger's arena
		if _, err := cl.budget.Reserve(admission.Request{Peer: w.authority.Sequencer.Node.String(), Volume: w.authority.Volumes[0].Volume.String(), Closure: w.authority.Closure.String(),
			Class: admission.Memory, Cost: admission.Resources{Bytes: rest, OwnerRAM: rest, Operations: 1}}); err != nil {
			t.Fatal(err)
		}
		if reserved {
			release, err := w.p.reservePass(w.authority, w.closureOfA())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}
		file, n := w.file(roleC, "file"), 1
		for ; ; n++ {
			data := bytes.Repeat([]byte{byte(n)}, w.clients[roleC].limit)
			if code := w.done([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: file, Data: data}).Code; code != fsapi.OK {
				t.Logf("reserved %v: %d slots with writes of %d bytes, then %v; memory pool %d bytes", reserved, n, len(data), code, w.closureOfA().budget.Usage().Pools[admission.Memory].Bytes)
				return w, n
			}
		}
	}
	_, free := count(false)
	if _, beside := count(true); beside != free {
		t.Errorf("%d slots beside a pass, %d without", beside, free)
	}
}

// The memory of a pass against what it reserves, as the history grows and the claims go:
// writes of the largest size, everything proven retired after each pass. The ledger is
// nearly empty, so its share of 16.8 MB is free for the rest. At fc93d4be a pass took 21.6,
// 32.7, 43.0 and 60.6 MB of the 25.4 (finding Y1). The simulated disk is in these numbers.
func TestR9d56c4MemoryOverTheHistory(t *testing.T) {
	if !stoppedGC(t) {
		return
	}
	w := newClaimWorld(t, 97110, 1000)
	stop := copiesFor(w.clientWorld).beside()
	file := w.file(roleC, "file")
	reserved := ledgerLimits(32768)
	for serial := 2; serial <= 321; serial++ {
		data := bytes.Repeat([]byte{byte(serial)}, w.clients[roleC].limit)
		if code := w.done([]int{roleB, roleC}[serial%2], fsapi.Command{Operation: fsapi.Write, Object: file, Data: data}).Code; code != fsapi.OK {
			t.Fatalf("slot %d: %v", serial, code)
		}
		if serial%16 != 0 {
			continue
		}
		if serial%80 == 0 {
			most := peak(func() { w.mustPass(w.p) })
			t.Logf("slot %d: a pass takes %.1f MB of %.1f", serial, float64(most)/1e6, float64(passBytes(reserved))/1e6)
			if most > passBytes(reserved) {
				t.Errorf("slot %d: a pass takes more than it reserves", serial)
			}
		} else {
			w.mustPass(w.p)
		}
		w.retire(1, uint64(serial)-1)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// The author's measurement (TestCheckpointMemory) with the largest writes instead of 12 KiB.
// It only logs: 20.5 and 28.5 MB of 25.4 at fc93d4be (finding Y1), with the files of the
// simulated disk, which are memory too. TestPassMemory measures without them.
func TestR9d56c4MemoryOfTheLargest(t *testing.T) {
	const full = 32768
	for _, size := range []int{12 << 10, 16 << 10} {
		w := newClaimWorld(t, 97120, 256)
		file := w.file(roleC, "file")
		for n := 1; ; n++ {
			if code := w.done([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: file, Data: bytes.Repeat([]byte{byte(n)}, size)}).Code; code == fsapi.Unavailable {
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
		t.Logf("writes of %d bytes, a full ledger: %.1f MB of %.1f", size, float64(most)/1e6, float64(passBytes(w.p.r.roles.cfg.Limits))/1e6)
	}
}

// r9d56c4Disk stops or fails the reads of artifacts.
type r9d56c4Disk struct {
	*gcDisk
	read atomic.Pointer[func(name string) error]
}

func (d *r9d56c4Disk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if f := d.read.Load(); f != nil && flag == os.O_RDONLY {
		if err := (*f)(name); err != nil {
			return nil, err
		}
	}
	return d.gcDisk.Open(ctx, name, flag, mode)
}

func (w *claimWorld) r9d56c4Reads() *r9d56c4Disk {
	stopProducer(w.t, w.p)
	d := &r9d56c4Disk{gcDisk: w.disk}
	w.p = w.producerAt(roleA, d, 1)
	return d
}

// A disk that stops while the claims are read holds up no write.
func TestR9d56c4WritesBesideAHangingRead(t *testing.T) {
	w := newClaimWorld(t, 97200, 256)
	w.more(3)
	d := w.r9d56c4Reads()
	w.mustPass(w.p)
	w.more(1)
	entered, open := make(chan struct{}, 64), make(chan struct{})
	hang := func(name string) error {
		if strings.Contains(name, "/artifact-") {
			entered <- struct{}{}
			<-open
		}
		return nil
	}
	d.read.Store(&hang)
	ended := make(chan error, 1)
	go func() { ended <- w.p.pass(t.Context()) }()
	<-entered
	start := time.Now()
	w.more(8)
	t.Logf("8 writes beside it: %v", time.Since(start))
	select {
	case err := <-ended:
		t.Fatalf("the pass did not hang: %v", err)
	default:
	}
	d.read.Store(nil)
	close(open)
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
	w.mustPass(w.p)
	w.judge(12, 3, 4, 12)
}

// One read that fails once, at each read of a pass over retired claims: nothing wrong is
// published, and the store goes on.
func TestR9d56c4OneReadFails(t *testing.T) {
	for at, more := 0, true; more; at++ {
		w := newClaimWorld(t, 97300+uint64(at), 256)
		w.more(2)
		d := w.r9d56c4Reads()
		w.mustPass(w.p)
		w.more(2)
		w.mustPass(w.p)
		w.retire(1, 4)
		w.more(1)
		seen := 0
		fail := func(string) error {
			if seen++; seen == at+1 {
				return syscall.EIO
			}
			return nil
		}
		d.read.Store(&fail)
		err := w.p.pass(t.Context())
		d.read.Store(nil)
		if more = seen > at; !more && err != nil {
			t.Fatal(err)
		}
		w.more(1)
		w.mustPass(w.p)
		if o := w.p.observed(); o.ProvenCut != 6 {
			t.Fatalf("read %d: %+v", at, o)
		}
		if err := w.p.closeStore(); err != nil {
			t.Fatal(err)
		}
		k := w.newest()
		w.holds(k, w.ledger)
		if !more {
			t.Logf("%d reads", at)
		}
	}
}

// The first checkpoint of version 2 over one of version 1 whose claims the view gave up,
// and one that must go back behind a damaged one: a full disk or a power cut at every step.
func TestR9d56c4KilledAtEachStep(t *testing.T) {
	for _, kind := range []string{"over version 1", "behind a damaged one"} {
		for _, crash := range []bool{false, true} {
			t.Run(fmt.Sprint(kind, ", crash ", crash), func(t *testing.T) {
				t.Parallel()
				for at, more := 0, true; more; at++ {
					more = r9d56c4Killed(t, kind == "over version 1", crash, at)
				}
			})
		}
	}
}

func r9d56c4Killed(t *testing.T, first, crash bool, at int) bool {
	w := newClaimWorld(t, 97400+uint64(at), 64)
	w.more(3)
	if first {
		w.withoutKey(func() { w.mustPass(w.p) })
		w.retire(1, 3)
	} else {
		w.mustPass(w.p)
		w.retire(1, 3)
		w.more(2)
		w.damageAtPublication("HFSNCLMS")
	}
	w.more(1)
	seen := 0
	step := func(string) error {
		if seen++; seen > at {
			return syscall.ENOSPC
		}
		return nil
	}
	w.disk.step.Store(&step)
	err := w.p.pass(t.Context())
	w.disk.step.Store(nil)
	if seen > at && err != nil && !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("step %d: %v", at, err)
	}
	if crash {
		w.disk.Crash()
		w.restart()
	}
	w.more(1)
	w.mustPass(w.p)
	if o := w.p.observed(); o.ProvenCut != uint64(len(w.ledger)) {
		t.Fatalf("step %d: %+v", at, o)
	}
	if err := w.p.closeStore(); err != nil {
		t.Fatal(err)
	}
	k := w.newest()
	w.holds(k, w.ledger)
	view, err := w.restore(k.whole)
	if err != nil {
		t.Fatalf("step %d: %v", at, err)
	}
	if err := view.Close(); err != nil {
		t.Fatal(err)
	}
	return seen > at
}

// What reading claims back costs, for the estimate of a pass near a full ledger.
func TestR9d56c4ReadingRate(t *testing.T) {
	w := newClaimWorld(t, 97500, 256)
	file := w.file(roleC, "file")
	w.ledger = w.claims()
	for n := range 32 {
		if code := w.done([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: file, Data: bytes.Repeat([]byte{byte(n)}, 4<<10)}).Code; code != fsapi.OK {
			t.Fatal(code)
		}
	}
	w.mustPass(w.p)
	if err := w.p.closeStore(); err != nil {
		t.Fatal(err)
	}
	s, err := closurestore.Open(t.Context(), unlocked{w.disk.Simulator}, w.authority.Cluster, w.authority.Closure)
	if err != nil {
		t.Fatal(err)
	}
	b := w.newest().whole
	size := b.Ranges[0].Artifact.Length
	start := time.Now()
	const rounds = 50
	for range rounds {
		if err := b.ClaimsFrom(s.Get).EachClaim(t.Context(), func(logicalview.Claim) error { return nil }); err != nil {
			t.Fatal(err)
		}
	}
	whole := time.Since(start)
	start = time.Now()
	for range rounds {
		if _, err := s.Get(t.Context(), b.Ranges[0].Artifact); err != nil {
			t.Fatal(err)
		}
	}
	bytesOnly := time.Since(start)
	rate := func(d time.Duration) float64 { return float64(size*rounds) / d.Seconds() / 1e6 }
	t.Logf("%d bytes for 33 claims; read and decoded %.0f MB/s, read and hashed %.0f MB/s", size, rate(whole), rate(bytesOnly))
}
