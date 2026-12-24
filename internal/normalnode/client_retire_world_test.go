package normalnode

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Task 9d5, slice 6c5d: what the tests of the retirement stand on.

// pastClaims has the claims that A's view was seen with, by slot. A judge must not take them
// from the checkpoint that it judges.
type pastClaims struct {
	mu     sync.Mutex
	bySlot map[uint64]logicalview.Claim
}

func (c *clientWorld) notes() {
	r := c.nodes[roleA].r
	cl, err := r.roles.closureFor(r.hash)
	if err != nil {
		return
	}
	claims := cl.view.Claims()
	c.past.mu.Lock()
	defer c.past.mu.Unlock()
	if c.past.bySlot == nil {
		c.past.bySlot = map[uint64]logicalview.Claim{}
	}
	for _, claim := range claims {
		if had := c.past.bySlot[claim.Stage.Slot.Serial]; had.Evidence == nil {
			c.past.bySlot[claim.Stage.Slot.Serial] = claim
		}
	}
}

// everyClaim is A's whole ledger in the order of its slots, with what the view retired.
func (c *clientWorld) everyClaim() []logicalview.Claim {
	c.notes()
	c.past.mu.Lock()
	defer c.past.mu.Unlock()
	return bySlot(slices.Collect(maps.Values(c.past.bySlot)))
}

type copyLister func(context.Context, record.NormalAuthority) ([]CheckpointStream, error)

// watched notes the view's claims whenever a producer reads one of these streams. Every pass
// reads them after its cut is taken and before the view retires anything.
func (c *clientWorld) watched(streams copyLister) copyLister {
	return func(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
		out, err := streams(ctx, a)
		for i := range out {
			out[i].Source = watchedSource{out[i].Source, c.notes}
		}
		return out, err
	}
}

type watchedSource struct {
	CheckpointSource
	notes func()
}

func (s watchedSource) Cursor(ctx context.Context, after *record.NormalRef) (*segment.OriginCursor, error) {
	s.notes()
	return s.CheckpointSource.Cursor(ctx, after)
}

// roomyBudget has room for a view with larger files than those of simLimits.
func roomyBudget(t *testing.T) *admission.Budget {
	t.Helper()
	config := admission.DefaultConfig()
	for _, class := range []admission.Class{admission.Memory, admission.Recovery} {
		pool := &config.Pools[class]
		for _, r := range []*admission.Resources{&pool.Global, &pool.PerPeer, &pool.PerVolume} {
			r.Bytes, r.OwnerRAM = 256<<20, 256<<20
		}
	}
	budget, err := admission.New(config)
	if err != nil {
		t.Fatal(err)
	}
	return budget
}

// asInventory lets the producers of this world read the copies of A's receiver, as the
// daemon does (CatchUp.inventory).
func (w *releaseWorld) asInventory() {
	w.lister = func(context.Context, record.NormalAuthority) (out []CheckpointStream, err error) {
		for _, s := range w.rcv.Copies() {
			src, err := w.rcv.Copy(s)
			if err != nil {
				return nil, fmt.Errorf("copy of origin %s: %w", s.Origin, err)
			}
			out = append(out, CheckpointStream{Stream: s, Source: src})
		}
		return out, nil
	}
}

// retireWorld is A as the daemon builds it with the key: its producer reads the copies of
// its own receiver, on a disk that a test feeds, damages and crashes.
type retireWorld struct {
	*claimWorld
	copies *releaseWorld
	every  uint64 // slots until a checkpoint is due
}

func newRetireWorld(t *testing.T, seed, every uint64, edit ...func(*RoleConfig)) *retireWorld {
	t.Helper()
	w := &retireWorld{claimWorld: newClaimWorld(t, seed, 1000, edit...), every: every}
	w.copies = copiesFor(w.clientWorld)
	w.copies.asInventory()
	w.again()
	return w
}

// again gives A a new producer over the same store.
func (w *retireWorld) again() {
	w.t.Helper()
	stopProducer(w.t, w.p)
	w.p = w.producerAt(roleA, w.disk, w.every)
}

// without runs do while A has no catch-up, so that the memory role releases nothing.
func (w *retireWorld) without(do func()) {
	host := w.hosts[roleA]
	had := host.catchUp.Swap(nil)
	do()
	host.catchUp.Store(had)
}

// fed makes n more slots and gives A's receiver all frames.
func (w *retireWorld) fed(n int) {
	w.t.Helper()
	w.more(n)
	w.net.settle()
	w.copies.feedAll()
}

// live are the slots whose claims the view has.
func (w *retireWorld) live() (serials []uint64) {
	for _, c := range w.claims() {
		serials = append(serials, c.Stage.Slot.Serial)
	}
	return serials
}

// keeps wants the view to have exactly these claims.
func (w *retireWorld) keeps(what string, serials ...uint64) {
	w.t.Helper()
	if got := w.live(); !slices.Equal(got, serials) {
		w.t.Fatalf("%s: the view has the claims of %v, want %v; the last turn: %v", what, got, serials, w.p.observed().Kept)
	}
}

// unmarked wants the view to have no mark of a backed cut: a turn that took nothing leaves
// none.
func (w *retireWorld) unmarked(what string) {
	w.t.Helper()
	newest, _ := w.closureOfA().published.Newest()
	state, err := w.closureOfA().view.CheckpointState(w.t.Context(), newest)
	if err != nil {
		w.t.Fatal(err)
	}
	if f := state.Frontiers; f.Installed != nil || f.Durable != nil {
		w.t.Fatalf("%s: marks %+v", what, f)
	}
}

func (w *retireWorld) status() (state string, through uint64, refused []string) {
	w.t.Helper()
	s := w.nodes[roleA].r.adminRetirement(w.nodes[roleA].r.retired.refusedCopies(w.copies.rcv, w.nodes[roleA].launch.Node))
	if s == nil {
		w.t.Fatal("no status")
	}
	return s.State, s.Through, s.Refused
}

// prepared runs a pass up to the retirement, which finish does: between them a test changes
// what the last step must look at.
func (w *retireWorld) prepared() *retirement {
	w.t.Helper()
	p, ctx := w.p, w.t.Context()
	a, _, generation, _ := p.r.installedAt()
	cl := w.closureOfA()
	p.decoded.Pass()
	due, left, err := p.due(ctx, a, generation, cl)
	if err != nil || !due && !left {
		w.t.Fatal(due, left, err)
	}
	e, err := p.gather(ctx, a, generation)
	if err == nil && due {
		err = p.publishBeside(ctx, a, cl, e)
	} else if err == nil {
		err = e.readAgain(ctx, cl)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	if e.leave == nil {
		w.t.Fatal("nothing to retire")
	}
	return e.leave
}

// finish is the end of a pass that prepared began.
func (w *retireWorld) finish(r *retirement) error {
	_, _, generation, _ := w.p.r.installedAt()
	return w.p.retire(w.t.Context(), generation, r)
}

// crashed cuts the power of A's journal of copies and of its store, and of the origins'
// disks, and wants every slot up to last on two of them and in the checkpoint.
func (w *retireWorld) crashed(last uint64) {
	w.t.Helper()
	w.p.cancel()
	_ = w.p.closeStore()
	w.disk.step.Store(nil)
	w.disk.Crash()
	if last > 0 {
		k := w.newest()
		if w.holds(k, w.everyClaim()); k.serial() < last {
			w.t.Fatalf("slot %d is retired, and the checkpoint ends at %d", last, k.serial())
		}
	}
	var serials []uint64
	for s := uint64(1); s <= last; s++ {
		serials = append(serials, s)
	}
	w.copies.onTwoDisks(serials...)
}
