package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Close releases every role: A's closure (journal fenced, view closed, budget
// returned) and each node's origin (revoked, its own journal fenced). With no
// publication nothing is held, so Close reports no error.
func TestCloseReleasesRoles(t *testing.T) {
	w, b := newRoleWorld(t, 9)
	a, c := w.nodes[roleA].r, w.nodes[roleC].r
	empty := a.roles.cfg.Budget.Usage()
	w.install()
	b.connectAll()
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	bound := c.roles.origin
	if bound == nil || bound.source == nil {
		t.Fatal("C built no origin on its READY session with A")
	}
	for _, r := range []*Replication{a, c} {
		if err := r.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}
	if a.roles.closure != nil || len(a.roles.held) != 0 || !cl.source.fenced.Load() || c.roles.origin != nil || !bound.source.fenced.Load() {
		t.Fatal("Close kept a role or left a journal writable")
	}
	if got := a.roles.cfg.Budget.Usage(); got != empty {
		t.Fatalf("Close kept the view's budget: %+v", got)
	}
	wantFenced(t, cl.source)
	wantFenced(t, bound.source)
	if _, err := bound.origin.Submit(t.Context(), record.Request{}); err == nil {
		t.Fatal("the released origin accepted a submission")
	}
}

// A re-install of the identical authority revokes C's old origin and fences
// its journal: the old origin refuses a fresh submission, its journal refuses
// an append, and A's kept closure is not fenced.
func TestReinstallFencesAndRevokes(t *testing.T) {
	w, b := newRoleWorld(t, 10)
	w.install()
	b.connectAll()
	b.publish("file")
	old := w.nodes[roleC].r.roles.origin
	w.install()
	wantFenced(t, old.source)
	q, _ := b.claim(roleC, "fresh")
	if _, err := old.origin.Submit(t.Context(), q); err == nil {
		t.Fatal("the revoked origin accepted a submission")
	}
	a := w.nodes[roleA].r
	if kept, _ := a.roles.closureFor(a.hash); kept == nil || kept.source.fenced.Load() {
		t.Fatal("the identical authority fenced A's kept closure")
	}
}

// A refuses an origin frame whose reference names another origin's stream
// even when its creator is the sender: both halves of the sender check hold.
// The codec already binds a creator to its stream's origin, so the check is
// driven with the reference directly (defence in depth).
func TestSenderCheckStreamOrigin(t *testing.T) {
	w, b := newRoleWorld(t, 11)
	w.install()
	b.connectAll()
	b.publish("file")
	frame := b.sent[record.NormalFragmentKind]
	ref, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	ref.Stream.Origin = w.nodes[roleB].launch.Node // the creator stays C
	a := w.nodes[roleA].r
	cl, _ := a.roles.closureFor(a.hash)
	if err := cl.data(t.Context(), record.ControlHeader{Sender: w.nodes[roleC].launch}, ref, frame); !errors.Is(err, fsapi.Permission) {
		t.Fatalf("a frame on B's stream accepted from C: %v", err)
	}
}

func wantFenced(t *testing.T, f *fencedSource) {
	t.Helper()
	if _, err := f.Append(t.Context(), []byte("frame")); !errors.Is(err, ErrNotReady) {
		t.Fatalf("a released journal appended: %v", err)
	}
}

// countingLock records how often it was taken and whether it is held.
type countingLock struct{ taken, held int }

func (l *countingLock) Lock()   { l.taken++; l.held++ }
func (l *countingLock) Unlock() { l.held-- }

// StoreBaseline holds the store's writer exclusion across Capture (x25
// review must-do 3), and without one it refuses to capture.
func TestStoreBaselineExclusion(t *testing.T) {
	base := roleConfig(t).Committed.(StoreBaseline)
	lock := &countingLock{}
	base.Exclusive = lock
	if _, _, err := base.Baseline(t.Context()); err != nil || lock.taken != 1 || lock.held != 0 {
		t.Fatalf("capture under the exclusion: taken %d held %d: %v", lock.taken, lock.held, err)
	}
	base.Exclusive = nil
	if _, _, err := base.Baseline(t.Context()); err == nil {
		t.Fatal("captured without the writer exclusion")
	}
}
