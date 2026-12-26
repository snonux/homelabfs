package normalnode

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/allorigin"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/transport"
)

// R20 (task 6z4): 4r3 acceptance in sim through the real node wiring.
//
// Three nodes run the R11 wiring with SessionCarriers (every message an exact
// normal 3.0 envelope checked by the Authorizer on both sides): A's real
// Machine plans on fsservice.LogicalPlanner over its committed logical view,
// A is M for the remote origins, and B and C each run a real origin on their
// own simulated journal disk. B and C are concurrent origins of the same
// volume and the same root directory. Their writes enter through the
// all-origin adapter (allorigin.Adapter.Submit, class 2) and all their reads
// go through the adapter's Dispatch to A's read server under the READY gate.
// Every client call and every read is recorded and checked by the concurrent
// history oracle (sim.CheckConcurrentHistory); each read is a probe whose cut
// is the published cut A's reply named, so a read showing any effect outside
// that published cut (a candidate) fails the oracle.
//
// Delayed owner disk: A's backing store is held under its writer exclusion
// for the whole run and never changes, while committed reads succeed from
// A's RAM view; A's own journal is first blocked, then delayed. Under G-13
// option (a), which the wiring keeps (Replication-protocol.md, "Daemon wiring
// (R11, first slice)"), A syncs each grant before sending it, so a blocked
// A journal holds remote writes: no grant leaves A, no candidate is visible
// and reads keep answering the old cut. Option (b) stays deferred.
//
// G-09 glue as in the carrier tests: the test sends O's REQUEST with its
// planning input; when A's grant reaches O, O's claim bound to the granted
// intent is submitted through O's adapter, and O's own REQUEST for that
// claim is dropped. No application write reaches Dispatch (G-09 refuses it).
func TestR20AcceptanceThroughRealWiring(t *testing.T) {
	for seed := uint64(1); seed <= 6; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { runR20(t, seed) })
	}
}

func runR20(t *testing.T, seed uint64) {
	x := newR20(t, seed)
	x.warmUp()
	x.blockedOwnerDisk()
	x.concurrentConflicts()
	x.check()
}

// r20 is one R20 run: the carrier world, both origins' adapters, A's disk
// gate and backing store, and the external history.
type r20 struct {
	w        *simWorld
	n        *memNet
	gate     *diskGate
	backing  StoreBaseline
	baseline record.Hash
	adapters map[int]*allorigin.Adapter
	reads    map[int]*cutReads
	origins  map[int]*origin.Origin
	root     fsapi.ObjectID
	volume   fsapi.UUID
	objects  map[string]fsapi.ObjectID // name -> object once created

	tick   atomic.Uint64
	mu     sync.Mutex
	trace  sim.ConcurrentTrace
	calls  []r20Call
	probes []r20Probe
}

type r20Call struct {
	op     record.UUID
	node   int
	object fsapi.ObjectID // the reply's object
}

// r20Probe is a recorded read and the cut A's reply named; its oracle cut is
// filled in from A's grants once the run is over.
type r20Probe struct {
	index int
	cut   record.SelectedRef
}

func newR20(t *testing.T, seed uint64) *r20 {
	t.Helper()
	x := &r20{gate: newDiskGate(), adapters: map[int]*allorigin.Adapter{}, reads: map[int]*cutReads{}, origins: map[int]*origin.Origin{}, objects: map[string]fsapi.ObjectID{}}
	x.w, x.n = newCarrierWorldWith(t, seed, true, func(role int, c *RoleConfig) {
		if role == roleA {
			c.Journals = gatedJournals{inner: c.Journals, gate: x.gate}
			x.backing = c.Committed.(StoreBaseline)
		}
	})
	t.Cleanup(x.gate.open) // before the carriers' Close: a blocked worker never holds it
	x.volume = x.w.authority.Volumes[0].Volume
	x.root = fsapi.ObjectID{Home: x.volume, Allocation: sim.UUID(1, "root")}
	x.w.install()
	x.baseline = x.backingHash(true)
	sessions := map[int]fsapi.UUID{roleB: x.n.open(roleA, roleB), roleC: x.n.open(roleA, roleC)}
	for _, i := range []int{roleA, roleB, roleC} {
		x.w.wantReady(i, true)
	}
	x.backing.Exclusive.Lock() // A's backing apply is held for the whole run
	t.Cleanup(x.backing.Exclusive.Unlock)
	for _, i := range []int{roleB, roleC} {
		x.adapt(i, sessions[i])
	}
	x.n.b.submit = func(o int, claim record.Request) error {
		_, err := x.adapters[o].Submit(t.Context(), claim)
		return err
	}
	x.trace = sim.ConcurrentTrace{Version: 1, Seed: seed, Generation: sim.UUID(seed, "trace"), Members: []fsapi.UUID{x.volume}}
	x.trace.Baseline = x.baselineView()
	return x
}

// adapt builds node i's all-origin adapter on its session with A.
func (x *r20) adapt(i int, session fsapi.UUID) {
	w := x.w
	o, err := w.nodes[i].r.Origin()
	if err != nil {
		w.t.Fatal(err)
	}
	var ids atomic.Uint64
	x.reads[i] = &cutReads{inner: w.nodes[roleA].r.Reads()}
	x.origins[i] = o
	x.adapters[i], err = allorigin.New(allorigin.Config{Enabled: true, Authority: w.authority, Launch: w.nodes[i].launch, Session: session, Volume: x.volume, Generation: w.authority.Volumes[0].Generation, View: w.view,
		Origin: o, Reads: x.reads[i], NewID: func() record.UUID { return sim.UUID(w.seed, fmt.Sprintf("read/%d/%d", i, ids.Add(1))) }})
	if err != nil {
		w.t.Fatal(err)
	}
}

// baselineView is A's committed baseline as fixture input: the empty,
// world-writable root of roleStore.
func (x *r20) baselineView() sim.ConcurrentView {
	return sim.ConcurrentView{Generation: x.trace.Generation, CutKnown: true,
		Names:   []sim.ConcurrentName{{Path: x.path("."), Object: x.root}},
		Objects: []sim.ConcurrentObject{{ID: x.root, Kind: fsapi.Directory, Mode: 0o777, Nlink: 2}}}
}

func (x *r20) path(name string) sim.ConcurrentPath {
	return sim.ConcurrentPath{Volume: x.volume, Name: name}
}

// backingHash hashes A's backing store: through Baseline (which takes the
// writer exclusion) before it is held, by a direct Capture while held.
func (x *r20) backingHash(free bool) record.Hash {
	limits := x.backing.Limits
	var s storage.Snapshot
	var err error
	if free {
		s, limits, err = x.backing.Baseline(x.w.t.Context())
	} else {
		s, err = x.backing.Store.Capture(x.w.t.Context(), x.backing.MaxBytes)
	}
	if err != nil {
		x.w.t.Fatal(err)
	}
	h, err := baselineHash(s, limits)
	if err != nil {
		x.w.t.Fatal(err)
	}
	return h
}

// warmUp publishes C's create of "a". Until then A names no cut and refuses
// every read (sequencer.ErrNoPublishedCut), which the history records as
// unavailable reads.
func (x *r20) warmUp() {
	a := x.create(roleC, "a", "a")
	x.concurrently(map[int][]r20Op{roleC: {a}}, func() {})
	x.wantVisible("a")
	x.objects["a"] = a.object
}

// blockedOwnerDisk: with A's journal blocked, B and C create concurrently.
// A stages the first candidate and blocks in its grant sync (G-13 (a)); no
// grant leaves A, and both origins' reads succeed at the published cut of
// "a" without the candidate. Then A's disk is only delayed and both creates
// publish.
func (x *r20) blockedOwnerDisk() {
	x.gate.block()
	b, c := x.create(roleB, "b", "b"), x.create(roleC, "c", "c")
	x.concurrently(map[int][]r20Op{roleB: {b}, roleC: {c}}, func() {
		x.gate.waitBlocked(x.w.t)
		if n := x.grantsSent(); n != 1 {
			x.w.t.Fatalf("%d grants left A, want only the warm-up's while its journal was blocked", n)
		}
		for _, i := range []int{roleB, roleC} {
			for name, want := range map[string]string{"a": "ok", "b": "not_found", "c": "not_found"} {
				if code, serial := x.lookup(i, name); code != want || serial != 1 {
					x.w.t.Fatalf("read of %q during A's blocked disk: %s at serial %d", name, code, serial)
				}
			}
			x.readdir(i)
		}
		x.gate.delay(time.Duration(x.w.seed%3) * 200 * time.Microsecond)
	})
	for _, name := range []string{"b", "c"} {
		x.wantVisible(name)
	}
	x.objects["b"], x.objects["c"] = b.object, c.object
}

// concurrentConflicts: B and C race an exclusive create of one name, B
// chmods C's file and C truncates B's file, while both origins read.
func (x *r20) concurrentConflicts() {
	ops := map[int][]r20Op{
		roleB: {x.create(roleB, "shared", "shared/b"), x.chmod(roleB, "c", 0o600)},
		roleC: {x.create(roleC, "shared", "shared/c"), x.truncate(roleC, "b", 7)},
	}
	x.concurrently(ops, func() {})
	x.wantVisible("shared")
}

// concurrently sends each origin's operations from its own goroutine while
// both origins read through their adapters and a poller records replies;
// during runs while the requests are in flight.
func (x *r20) concurrently(ops map[int][]r20Op, during func()) {
	stop := make(chan struct{})
	var readers, senders sync.WaitGroup
	for i, list := range ops {
		readers.Add(1)
		go func() { defer readers.Done(); x.readLoop(i, stop) }()
		senders.Add(1)
		go func() {
			defer senders.Done()
			for _, op := range list {
				x.send(op)
			}
		}()
	}
	readers.Add(1)
	go func() { defer readers.Done(); x.pollLoop(stop) }()
	senders.Wait()
	during()
	x.n.settle()
	x.poll()
	close(stop)
	readers.Wait()
	x.wantNoCarrierError()
}

func (x *r20) wantNoCarrierError() {
	for i, c := range x.n.carriers {
		if err := c.LastError(); err != nil {
			x.w.t.Fatalf("carrier %d refused: %v", i, err)
		}
	}
}

// grantsSent counts the grant frames A sent so far.
func (x *r20) grantsSent() int {
	x.n.mu.Lock()
	defer x.n.mu.Unlock()
	n := 0
	for _, s := range x.n.wires {
		if ref, err := record.NormalReference(s.frame.Body); s.frame.Kind == transport.Data && err == nil && ref.Kind == record.NormalGrantKind {
			n++
		}
	}
	return n
}

// wantVisible: name is in A's committed view, read through both adapters.
func (x *r20) wantVisible(name string) {
	for _, i := range []int{roleB, roleC} {
		if code, _ := x.lookup(i, name); code != "ok" {
			x.w.t.Fatalf("%q not visible to node %d after settling: %s", name, i, code)
		}
	}
}

// check: no operation is left without a reply, A's backing store never
// changed, every carried envelope is well formed and the oracle accepts the
// history with every read's cut filled in from A's grants.
func (x *r20) check() {
	for _, c := range x.trace.Calls {
		if c.Reply == nil {
			x.w.t.Fatalf("call %s has no reply", c.Attempt)
		}
	}
	if x.backingHash(false) != x.baseline {
		x.w.t.Fatal("A's backing store changed: committed results were applied to it")
	}
	x.n.wantEnvelopes()
	x.fillCuts()
	x.oracle()
	x.wantCandidateCaught()
}

// wantCandidateCaught is the negative check: one recorded read that saw "b"
// is rewritten to name the cut before "b" was published, as a read answered
// from the staged candidate would; the oracle must refuse that history.
func (x *r20) wantCandidateCaught() {
	for k, r := range x.trace.Reads {
		p := r.Probe
		if p == nil || p.Kind != "lookup" || p.Code != "ok" || p.Path.Name != "b" {
			continue
		}
		window := x.trace.Clone()
		window.Reads = window.Reads[k : k+1]
		window.Reads[0].Probe.Cut = window.Reads[0].Probe.Cut[:1] // only the warm-up's "a"
		if report := sim.CheckConcurrentHistory(x.w.t.Context(), window, sim.ConcurrentLimits{States: 500000}); report.Verdict != sim.ConcurrentFail {
			x.w.t.Fatalf("a read of the candidate passed the oracle: %s %s", report.Verdict, report.Reason)
		}
		return
	}
	x.w.t.Fatal("no read saw \"b\"")
}

// oracleReads is the oracle's bound on reads per trace.
const oracleReads = 16

// oracle checks the history in windows: every window holds all calls and
// at most oracleReads consecutive reads. Each read names its exact cut, which
// fixes its place in the linearization, so windows lose little strength.
func (x *r20) oracle() {
	states, windows := uint64(0), 0
	for first := 0; first < len(x.trace.Reads); first += oracleReads {
		window := x.trace.Clone()
		window.Reads = window.Reads[first:min(first+oracleReads, len(window.Reads))]
		report := sim.CheckConcurrentHistory(x.w.t.Context(), window, sim.ConcurrentLimits{States: 500000})
		if report.Verdict != sim.ConcurrentPass {
			x.w.t.Fatalf("oracle window %d: %s: %s", windows, report.Verdict, report.Reason)
		}
		states, windows = states+report.States, windows+1
	}
	x.w.t.Logf("R20 seed %d: oracle PASS in %d windows (%d states), %d calls, %d reads", x.w.seed, windows, states, len(x.trace.Calls), len(x.trace.Reads))
}

// fillCuts checks that each read's cut is exactly the visible cut A
// published at its serial (a candidate never has one) and maps it to the
// ordered identities of the operations A granted at serials 1..serial.
func (x *r20) fillCuts() {
	a := x.w.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		x.w.t.Fatal(err)
	}
	bySerial := map[uint64]record.UUID{}
	x.n.mu.Lock()
	for _, s := range x.n.wires {
		if ref, err := record.NormalReference(s.frame.Body); s.frame.Kind == transport.Data && err == nil && ref.Kind == record.NormalGrantKind {
			r, err := record.DecodeNormal(s.frame.Body)
			if err != nil {
				x.n.mu.Unlock()
				x.w.t.Fatal(err)
			}
			g := r.Payload.(record.NormalGrant)
			bySerial[g.Slot.Serial] = g.Operation
		}
	}
	x.n.mu.Unlock()
	for _, p := range x.probes {
		if published, ok := cl.published.PublishedAt(p.cut.Slot.Serial); !ok || published != p.cut {
			x.w.t.Fatalf("a read named cut %+v, which A never published", p.cut.Slot)
		}
		cut := []sim.ConcurrentIdentity{}
		for s := uint64(1); s <= p.cut.Slot.Serial; s++ {
			op, ok := bySerial[s]
			if !ok {
				x.w.t.Fatalf("a read named serial %d, which A never granted", s)
			}
			cut = append(cut, sim.ConcurrentIdentity{Principal: "u", Operation: op})
		}
		x.trace.Reads[p.index].Probe.Cut = cut
	}
}
