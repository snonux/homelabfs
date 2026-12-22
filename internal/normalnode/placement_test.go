package normalnode

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/transport"
)

// placementClock is a settable wall and monotonic clock. No test here reads
// real time.
type placementClock struct {
	mu   sync.Mutex
	now  time.Time
	mono time.Duration
}

func (c *placementClock) Now() (time.Time, time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now, c.mono
}

// set moves the clock to sec seconds into one-minute bucket b: forward by
// letting that time pass, back by a step of the wall clock.
func (c *placementClock) set(b uint64, sec int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	to := time.Unix(int64(b)*60+sec, 0)
	if !c.now.IsZero() {
		c.mono += max(0, to.Sub(c.now))
	}
	c.now = to
}

// step steps the wall clock by d; no time passes.
func (c *placementClock) step(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// placementBackend is the wrapped filesystem: it records what it was handed
// and answers Dispatch with err.
type placementBackend struct {
	mu   sync.Mutex
	err  error
	ctxs []context.Context
	reqs []*fsapi.Request
	cmds []fsapi.Command
}

func (b *placementBackend) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ctxs, b.reqs, b.cmds = append(b.ctxs, ctx), append(b.reqs, r), append(b.cmds, c)
	return b.err
}

var (
	placementVolume  = id(13)
	placementVolume2 = id(16)
	placementView    = id(77)
)

// placementAuthority admits nodes 2 (the fixture), 3 (A) and 4 (B) with
// both volumes in closure.
func placementAuthority(closure fsapi.UUID, epoch uint64, a record.Launch, volumes ...fsapi.UUID) record.NormalAuthority {
	ids := []fsapi.UUID{id(2), id(3), id(4)}
	auth := record.NormalAuthority{Cluster: id(1), Registry: id(10), RegistryRevision: 1, RecoveryGeneration: id(11), Closure: closure, ManifestVersion: 1, Admitted: ids,
		Sequencer: a, OwnerPartner: record.Launch{Node: id(4), Incarnation: id(40)}, FenceLineage: []record.Hash{{1}}}
	for _, v := range volumes {
		auth.Volumes = append(auth.Volumes, record.NormalVolume{Volume: v, Generation: id(14), Configuration: id(15), Epoch: epoch, Replicas: ids})
	}
	return auth
}

var placementA = record.Launch{Node: id(3), Incarnation: id(30)}

// placementNode starts a node with the counters on and no authority file.
func placementNode(t *testing.T, credits count.Config) (*Node, *placementClock) {
	t.Helper()
	cfg, _ := setup(t)
	clock := &placementClock{}
	clock.set(100, 0)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: t.TempDir() + "/absent", Placement: &PlacementOptions{Clock: clock.Now, credits: credits}}
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	return n, clock
}

func placementInstall(t *testing.T, n *Node, a record.NormalAuthority) {
	t.Helper()
	if err := n.Replication().Install(a); err != nil {
		t.Fatal(err)
	}
}

// placementReady is a node whose authority was installed and seen exactly at
// the start of bucket 100, so its counters are complete from bucket 100 on.
func placementReady(t *testing.T) (*Node, *placementClock, *placementBackend, fsapi.Filesystem) {
	t.Helper()
	n, clock := placementNode(t, count.Config{})
	placementInstall(t, n, placementAuthority(id(12), 1, placementA, placementVolume, placementVolume2))
	b := &placementBackend{}
	fs := n.PlacementFrontend(placementVolume, placementView, b)
	n.placement.observe()
	return n, clock, b, fs
}

func placementGet(op fsapi.Operation) fsapi.Command {
	return fsapi.Command{Operation: op, Mount: placementVolume, Generation: placementView}
}

func placementDispatch(t *testing.T, fs fsapi.Filesystem, ctx context.Context, c fsapi.Command) {
	t.Helper()
	if err := fs.Dispatch(ctx, fsapi.NewRequest(fsapi.Cred{UID: 1}), c); err != nil {
		t.Fatal(err)
	}
}

func placementSummary(t *testing.T, n *Node) ([]byte, count.Summary) {
	t.Helper()
	frame, s, err := n.PlacementSummary(id(60))
	if err != nil {
		t.Fatal(err)
	}
	return frame, s
}

func placementBucket(t *testing.T, s count.Summary, b uint64) count.Bucket {
	t.Helper()
	for _, x := range s.Buckets {
		if x.ID == b {
			return x
		}
	}
	t.Fatalf("bucket %d not in %d..%d", b, s.First, s.Last)
	return count.Bucket{}
}

func volumeRequests(b count.Bucket, v fsapi.UUID) uint32 {
	for _, c := range b.Volumes {
		if c.Volume == v {
			return c.Requests
		}
	}
	return 0
}

// Every original request the filesystem admitted counts once: reads,
// lookups, writes, syncs and locks alike, also one that is still queued or
// will be denied. References and internal work do not.
func TestPlacementCountsEachAdmittedOperationOnce(t *testing.T) {
	counted := map[fsapi.Operation]bool{fsapi.TryLock: true, fsapi.GetLock: true, fsapi.Unlock: true, fsapi.WaitLock: true}
	for op := fsapi.Lookup; op <= fsapi.Sync; op++ {
		counted[op] = true
	}
	for op := fsapi.Operation(0); op <= fsapi.Reap+1; op++ {
		n, clock, b, fs := placementReady(t)
		c := placementGet(op)
		c.DestinationMount = c.Mount
		placementDispatch(t, fs, t.Context(), c)
		clock.set(105, 0)
		_, s := placementSummary(t, n)
		want := uint64(0)
		if counted[op] {
			want = 1
		}
		if s.Requests() != want || s.Continuity != count.Complete || len(b.cmds) != 1 {
			t.Fatalf("operation %d: %d requests, continuity %d, %d dispatched; want %d", op, s.Requests(), s.Continuity, len(b.cmds), want)
		}
		_ = n.Close()
	}
}

// A request the filesystem did not admit, one for another volume and one
// whose binding is not this view's are no demand, and leave the window
// complete.
func TestPlacementIgnoresWhatWasNotAdmitted(t *testing.T) {
	n, clock, b, fs := placementReady(t)
	b.err = fsapi.Unavailable
	if err := fs.Dispatch(t.Context(), fsapi.NewRequest(fsapi.Cred{}), placementGet(fsapi.Read)); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("dispatch error %v", err)
	}
	b.err = nil
	for name, edit := range map[string]func(*fsapi.Command){
		"foreign volume":            func(c *fsapi.Command) { c.Mount = id(99) },
		"other volume of closure":   func(c *fsapi.Command) { c.Mount = placementVolume2 },
		"stale generation":          func(c *fsapi.Command) { c.Generation = id(78) },
		"handle without generation": func(c *fsapi.Command) { c.Generation, c.Handle = fsapi.UUID{}, 1 },
		"cross-mount rename":        func(c *fsapi.Command) { c.Operation, c.DestinationMount = fsapi.RenameOp, placementVolume2 },
		"cross-mount link":          func(c *fsapi.Command) { c.Operation, c.DestinationMount = fsapi.LinkOp, id(99) },
	} {
		c := placementGet(fsapi.Read)
		edit(&c)
		placementDispatch(t, fs, t.Context(), c)
		if got := n.placement.counter.Tracked(); got != 0 {
			t.Fatalf("%s: counted", name)
		}
	}
	c := placementGet(fsapi.Getattr)
	c.Generation = fsapi.UUID{} // allowed without a handle
	placementDispatch(t, fs, t.Context(), c)
	clock.set(105, 0)
	if _, s := placementSummary(t, n); s.Requests() != 1 || s.Continuity != count.Complete {
		t.Fatalf("requests %d continuity %d", s.Requests(), s.Continuity)
	}
}

// The wrapper hands on the same context, request and command and returns
// the filesystem's own error, with and without an authority.
func TestPlacementFrontendIsTransparent(t *testing.T) {
	n, _ := placementNode(t, count.Config{})
	b := &placementBackend{err: errors.New("exact error")}
	fs := n.PlacementFrontend(placementVolume, placementView, b)
	for i := range 2 {
		r := fsapi.NewRequest(fsapi.Cred{UID: 7})
		c := placementGet(fsapi.Write)
		c.Data = []byte("x")
		ctx := OriginalPlacementRequest(t.Context())
		if err := fs.Dispatch(ctx, r, c); err != b.err {
			t.Fatalf("error %v", err)
		}
		if b.ctxs[i] != ctx || b.reqs[i] != r || !reflect.DeepEqual(b.cmds[i], c) || &b.cmds[i].Data[0] != &c.Data[0] {
			t.Fatal("the request was changed")
		}
		placementInstall(t, n, placementAuthority(id(12), 1, placementA, placementVolume))
	}
}

// Commands an adapter issues for one original request share its identity and
// count once, in the bucket of the first admission, also far later. Two
// original requests with equal commands are two.
func TestPlacementOriginalRequestCountsOnce(t *testing.T) {
	n, clock, _, fs := placementReady(t)
	one := OriginalPlacementRequest(t.Context())
	placementDispatch(t, fs, one, placementGet(fsapi.Open))
	placementDispatch(t, fs, one, placementGet(fsapi.Read))
	placementDispatch(t, fs, OriginalPlacementRequest(t.Context()), placementGet(fsapi.Read))
	placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
	clock.set(101, 0)
	placementDispatch(t, fs, one, placementGet(fsapi.Read)) // a retry in the next bucket
	clock.set(105, 0)
	_, s := placementSummary(t, n)
	if got := placementBucket(t, s, 101).Identities; s.Requests() != 3 || got != 0 || s.Continuity != count.Complete {
		t.Fatalf("requests %d, bucket 101 %d, continuity %d; want 3, 0, complete", s.Requests(), got, s.Continuity)
	}
	clock.set(130, 0) // past the dedup horizon
	placementDispatch(t, fs, one, placementGet(fsapi.Read))
	clock.set(135, 0)
	if _, s := placementSummary(t, n); s.Requests() != 0 || s.Continuity != count.Complete {
		t.Fatalf("a late retry became a new request: %d, continuity %d", s.Requests(), s.Continuity)
	}
}

// An identity counted on one node is never counted on another it is
// forwarded to (host-scoped counting).
func TestPlacementForwardedRequestCountsAtItsFirstHost(t *testing.T) {
	n1, _, _, fs1 := placementReady(t)
	n2, clock, _, fs2 := placementReady(t)
	ctx := OriginalPlacementRequest(t.Context())
	placementDispatch(t, fs1, ctx, placementGet(fsapi.Read))
	placementDispatch(t, fs2, ctx, placementGet(fsapi.Read))
	if a, b := n1.placement.counter.Tracked(), n2.placement.counter.Tracked(); a != 1 || b != 0 {
		t.Fatalf("counted %d and %d", a, b)
	}
	clock.set(105, 0)
	if _, s := placementSummary(t, n2); s.Requests() != 0 || s.Continuity != count.Complete {
		t.Fatalf("the second host: %d requests, continuity %d", s.Requests(), s.Continuity)
	}
}

// A request that reaches a second volume of the closure stays one identity
// and charges that volume too; once a summary with its bucket was built the
// late binding makes every later window with that bucket incomplete.
func TestPlacementSecondVolumeAndLateBinding(t *testing.T) {
	n, clock, b, fs := placementReady(t)
	fs2 := n.PlacementFrontend(placementVolume2, placementView, b)
	second := placementGet(fsapi.Read)
	second.Mount = placementVolume2
	early, late := OriginalPlacementRequest(t.Context()), OriginalPlacementRequest(t.Context())
	clock.set(104, 0)
	placementDispatch(t, fs, early, placementGet(fsapi.Read))
	placementDispatch(t, fs2, early, second)
	placementDispatch(t, fs, late, placementGet(fsapi.Read))
	clock.set(105, 0)
	_, s := placementSummary(t, n)
	got := placementBucket(t, s, 104)
	if got.Identities != 2 || volumeRequests(got, placementVolume) != 2 || volumeRequests(got, placementVolume2) != 1 || s.Continuity != count.Complete {
		t.Fatalf("bucket %+v continuity %d", got, s.Continuity)
	}
	placementDispatch(t, fs2, late, second)
	clock.set(106, 0)
	if _, s := placementSummary(t, n); placementBucket(t, s, 104).Flags != count.FlagLateBinding || s.Continuity != count.Incomplete {
		t.Fatalf("late binding: %+v continuity %d", placementBucket(t, s, 104), s.Continuity)
	}
}

// The canonical frame is what A's collector accepts: consecutive summaries
// chain, and A's own is the in-process form.
func TestPlacementSummaryIsAcceptedByTheCollector(t *testing.T) {
	n, clock, _, fs := placementReady(t)
	auth := placementAuthority(id(12), 1, placementA, placementVolume, placementVolume2)
	hash, err := record.NormalAuthorityHash(auth)
	if err != nil {
		t.Fatal(err)
	}
	local := n.Replication().local
	c, err := count.NewCollector(placementA, hash, id(12), []record.UUID{placementVolume, placementVolume2}, []record.Launch{placementA, local})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetHost(local, id(60)); err != nil {
		t.Fatal(err)
	}
	for last := uint64(104); last < 107; last++ {
		clock.set(last, 30)
		placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
		clock.set(last+1, 0)
		frame, _ := placementSummary(t, n)
		wall := record.Time{Seconds: int64(last+1) * 60}
		if err := c.Open(last, wall, 0); err != nil {
			t.Fatal(err)
		}
		if v, err := c.Offer(frame, wall, 0); v != count.Accepted || err != nil {
			t.Fatalf("offer: %v %v", v, err)
		}
		r, err := c.Close(last, count.CollectionDeadline)
		if err != nil {
			t.Fatal(err)
		}
		if r.Causes[local.Node] != 0 || r.Causes[placementA.Node] != count.CauseMissing {
			t.Fatalf("round %d causes %v", last, r.Causes)
		}
		if i := slices.IndexFunc(r.Counts, func(h count.HostCount) bool { return h.Node == local.Node }); r.Counts[i].Requests != last-103 {
			t.Fatalf("round %d counts %+v", last, r.Counts)
		}
	}

	// The same node as A: its summary is in process, bound to its incarnation.
	placementInstall(t, n, placementAuthority(id(12), 2, local, placementVolume, placementVolume2))
	clock.set(108, 0)
	if _, s := placementSummary(t, n); s.Header.Receiver != local || s.Header.Session != local.Incarnation || s.Continuity != count.Complete {
		t.Fatalf("A's own summary: %+v", s.Header)
	}
}

// One summary per window: a repeat would be a duplicate at the collector.
// Without an authority, or after Close, there is none.
func TestPlacementSummaryRefusals(t *testing.T) {
	n, clock := placementNode(t, count.Config{})
	b := &placementBackend{}
	fs := n.PlacementFrontend(placementVolume, placementView, b)
	placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
	if _, _, err := n.PlacementSummary(id(60)); !errors.Is(err, ErrNotReady) || n.placement.counter != nil {
		t.Fatalf("without an authority: %v", err)
	}
	placementInstall(t, n, placementAuthority(id(12), 1, placementA, placementVolume))
	placementSummary(t, n)
	clock.set(100, 59)
	if _, _, err := n.PlacementSummary(id(60)); err == nil {
		t.Fatal("a second summary of the same window")
	}
	clock.set(101, 0)
	placementSummary(t, n)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	clock.set(102, 0)
	if _, _, err := n.PlacementSummary(id(60)); !errors.Is(err, ErrNotReady) {
		t.Fatalf("after close: %v", err)
	}
	placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read)) // still passes through
	if len(b.cmds) != 2 || n.placement.counter != nil {
		t.Fatalf("after close: %d dispatched, counters %v", len(b.cmds), n.placement.counter)
	}
}

// An authority that does not admit this launch gives it no demand.
func TestPlacementNeedsLocalAdmission(t *testing.T) {
	n, _ := placementNode(t, count.Config{})
	a := placementAuthority(id(12), 1, record.Launch{Node: id(2), Incarnation: id(99)}, placementVolume) // an older launch of this node as A
	placementInstall(t, n, a)
	fs := n.PlacementFrontend(placementVolume, placementView, &placementBackend{})
	placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
	if _, _, err := n.PlacementSummary(id(60)); !errors.Is(err, ErrNotReady) || n.placement.counter != nil {
		t.Fatalf("unadmitted launch: %v", err)
	}
}

// Counters live in memory only. A new lifetime, after a stop or a crash,
// starts empty and never reads as low demand: its windows are INCOMPLETE
// until five whole buckets passed since it first saw its authority.
func TestPlacementNewLifetimeIsIncompleteUntilAWholeWindow(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Transport.Network = transport.TCP{} // the fixture's network admits one lifetime only
	clock := &placementClock{}
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: t.TempDir() + "/absent", Placement: &PlacementOptions{Clock: clock.Now}}
	var domains []fsapi.UUID
	for start := uint64(100); start <= 200; start += 100 {
		clock.set(start, 1) // just after the bucket began: that bucket is partial
		n, err := Start(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		placementInstall(t, n, placementAuthority(id(12), 1, placementA, placementVolume))
		fs := n.PlacementFrontend(placementVolume, placementView, &placementBackend{})
		placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
		for b := start + 1; b <= start+6; b++ {
			clock.set(b, 0)
			_, s := placementSummary(t, n)
			want := count.Incomplete
			if b == start+6 {
				want = count.Complete
			}
			if s.Continuity != want {
				t.Fatalf("started %d, window end %d: continuity %d, want %d", start, s.Last, s.Continuity, want)
			}
			if b == start+1 {
				domains = append(domains, s.Domains...)
				if s.Serial != 1 || s.Previous != nil || placementBucket(t, s, start).Flags != count.FlagRestart {
					t.Fatalf("first summary %+v", s)
				}
			}
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if len(domains) != 2 || domains[0] == domains[1] {
		t.Fatalf("frontend domain incarnations %v", domains)
	}
}

// A new authority over the same closure keeps the counters; another member
// set or closure starts new ones, whose windows are incomplete again.
func TestPlacementFollowsTheInstalledAuthority(t *testing.T) {
	n, clock, _, fs := placementReady(t)
	placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
	held := OriginalPlacementRequest(t.Context())
	placementDispatch(t, fs, held, placementGet(fsapi.Read))
	next := placementAuthority(id(12), 2, placementA, placementVolume, placementVolume2)
	placementInstall(t, n, next)
	placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
	clock.set(105, 0)
	hash, _ := record.NormalAuthorityHash(next)
	if _, s := placementSummary(t, n); s.Requests() != 3 || s.Continuity != count.Complete || s.Header.Authority != hash {
		t.Fatalf("same members: %d requests, continuity %d", s.Requests(), s.Continuity)
	}
	for i, a := range []record.NormalAuthority{
		placementAuthority(id(12), 3, placementA, placementVolume),
		placementAuthority(id(17), 4, placementA, placementVolume),
	} {
		at := 110 + uint64(i)*10
		clock.set(at, 1)
		placementSummary(t, n)
		placementInstall(t, n, a)
		if _, s := placementSummary(t, n); s.Last != at-1 || s.Serial != 1 { // the same window, for the new members
			t.Fatalf("change %d: %+v", i, s)
		}
		placementDispatch(t, fs, held, placementGet(fsapi.Read)) // counted before, under the old closure
		placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
		clock.set(at+1, 0)
		if _, s := placementSummary(t, n); s.Continuity != count.Incomplete || s.Header.Closure != a.Closure || s.Requests() != 1 || s.Serial != 2 {
			t.Fatalf("change %d: %+v", i, s)
		}
	}
}

// A failed install leaves no authority: requests pass uncounted, and the
// next authority starts new counters rather than show the gap as no demand.
func TestPlacementGapWithoutAuthorityIsNotLowDemand(t *testing.T) {
	n, clock, _, fs := placementReady(t)
	r := n.Replication()
	r.mu.Lock() // what a failed Install leaves
	r.generation++
	r.authority = nil
	r.mu.Unlock()
	placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read)) // passes, uncounted
	placementInstall(t, n, placementAuthority(id(12), 2, placementA, placementVolume, placementVolume2))
	clock.set(105, 0)
	if _, s := placementSummary(t, n); s.Continuity != count.Incomplete {
		t.Fatalf("the uncounted gap reads as complete: %+v", s)
	}
}

// The wall clock stepping back never charges a bucket a summary may already
// have named: the newest bucket takes the request and is flagged CLOCK, and
// no summary is built until the clock has caught up.
func TestPlacementClockSteppingBack(t *testing.T) {
	n, clock, _, fs := placementReady(t)
	clock.set(105, 30)
	placementSummary(t, n) // window ends at 104
	clock.set(103, 0)
	placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
	if _, _, err := n.PlacementSummary(id(60)); err == nil {
		t.Fatal("a summary while the clock is behind")
	}
	clock.set(106, 0)
	_, s := placementSummary(t, n)
	if b := placementBucket(t, s, 105); b.Flags != count.FlagClock || b.Identities != 1 || placementBucket(t, s, 103).Identities != 0 || s.Continuity != count.Incomplete {
		t.Fatalf("buckets %+v", s.Buckets)
	}
	clock.set(107, 30)
	n.placement.observe()
	clock.set(106, 30) // behind, and window 106 has no summary yet
	if _, _, err := n.PlacementSummary(id(60)); err == nil {
		t.Fatal("a summary of a window the clock has not finished")
	}
	for at, want := range map[uint64]uint8{112: count.Incomplete, 113: count.Complete} {
		m, clock, _, _ := placementReady(t)
		clock.set(107, 30)
		m.placement.observe()
		clock.set(106, 30) // bucket 107 lasts longer than a minute, request or not
		m.placement.observe()
		clock.set(at, 0)
		if _, s := placementSummary(t, m); s.Continuity != want {
			t.Fatalf("at %d: continuity %d, want %d", at, s.Continuity, want)
		}
	}
}

// A wall clock that steps forward leaves minutes nobody lived through. They,
// the minute the step left and the one it landed in are flagged CLOCK, so no
// window with one of them reads as low demand; the first window after them is
// complete again. A step is seen at the next request or summary, also when it
// stays inside one minute. Time that really passed without a request is no
// demand and stays complete.
func TestPlacementClockSteppingForward(t *testing.T) {
	for name, c := range map[string]struct {
		at         int64 // seconds into bucket 105 when the clock steps
		step       time.Duration
		seen       bool // observed right after the step, not only at the summary
		first, end uint64
	}{
		"over three minutes":      {30, 3 * time.Minute, true, 105, 108},
		"seen only later":         {30, 3 * time.Minute, false, 105, 109},
		"inside a minute":         {10, 20 * time.Second, true, 105, 105},
		"just over the tolerance": {30, 5*time.Second + time.Nanosecond, true, 105, 105},
		"further than any bucket": {30, 24 * time.Hour, true, 105 + 1440 - 6, 105 + 1440},
	} {
		n, clock, _, fs := placementReady(t)
		clock.set(105, c.at)
		placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
		clock.step(c.step)
		if c.seen {
			placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
		}
		landed := 105 + uint64((time.Duration(c.at)*time.Second+c.step)/time.Minute)
		for b := landed + 1; b <= landed+6; b++ {
			clock.set(b, 0)
			_, s := placementSummary(t, n)
			clean := s.First >= n.placement.counter.Started()
			for _, x := range s.Buckets {
				bad := x.ID >= c.first && x.ID <= c.end
				clean = clean && !bad
				if bad != (x.Flags&count.FlagClock != 0) {
					t.Fatalf("%s: window %d, bucket %d flags %d", name, s.Last, x.ID, x.Flags)
				}
			}
			if clean != (s.Continuity == count.Complete) {
				t.Fatalf("%s: window %d continuity %d, clean %v", name, s.Last, s.Continuity, clean)
			}
		}
		if clean := landed+6 >= c.end+6; clean {
			clock.set(landed+7, 0)
			if _, s := placementSummary(t, n); s.Continuity != count.Complete {
				t.Fatalf("%s: not complete again: %+v", name, s)
			}
		}
	}
	n, clock, _, _ := placementReady(t)
	clock.set(140, 0) // forty quiet minutes, really passed and not observed
	if _, s := placementSummary(t, n); s.Continuity != count.Complete || s.Requests() != 0 {
		t.Fatalf("quiet minutes: %+v", s)
	}
}

// Drift below the tolerance never flags, however long it goes on: a minute
// that lasted 58 seconds is no empty minute. Small steps that add up within
// one minute are a step.
func TestPlacementClockDrift(t *testing.T) {
	n, clock, _, _ := placementReady(t)
	for b := uint64(101); b <= 110; b++ {
		clock.set(b, -2)
		n.placement.observe()
		clock.step(2 * time.Second)
		n.placement.observe()
	}
	if _, s := placementSummary(t, n); s.Continuity != count.Complete {
		t.Fatalf("drift: %+v", s)
	}
	clock.set(110, 10)
	for range 3 {
		clock.step(2 * time.Second)
		n.placement.observe()
	}
	clock.set(111, 0)
	if _, s := placementSummary(t, n); placementBucket(t, s, 110).Flags != count.FlagClock || s.Continuity != count.Incomplete {
		t.Fatalf("steps that add up: %+v", s)
	}
}

// The default clock's two readings are of one instant and move together.
func TestPlacementDefaultClock(t *testing.T) {
	n, _ := placementNode(t, count.Config{})
	n.placement = nil
	if err := n.startPlacement(&PlacementOptions{}); err != nil {
		t.Fatal(err)
	}
	w1, m1 := n.placement.clock()
	time.Sleep(time.Millisecond)
	w2, m2 := n.placement.clock()
	if m1 < 0 || m2 <= m1 || w1.IsZero() || w2.Sub(w1) != m2-m1 { // Sub uses the monotonic readings
		t.Fatalf("%v %v, %v %v", w1, m1, w2, m2)
	}
}

// Counters rebuilt while the clock is behind do not claim the buckets it
// will pass a second time.
func TestPlacementRebuildWhileTheClockIsBehind(t *testing.T) {
	n, clock, _, _ := placementReady(t)
	clock.set(110, 0)
	n.placement.observe()
	clock.set(107, 0)
	placementInstall(t, n, placementAuthority(id(12), 2, placementA, placementVolume))
	n.placement.observe()
	if got := n.placement.counter.Started(); got != 111 {
		t.Fatalf("started %d, want 111", got)
	}
}

// Exhausted credits and an unusable clock never refuse a request; they only
// make the window incomplete or leave no summary at all.
func TestPlacementBudgetNeverRefusesARequest(t *testing.T) {
	n, clock := placementNode(t, count.Config{IdentityCredit: 2})
	placementInstall(t, n, placementAuthority(id(12), 1, placementA, placementVolume))
	b := &placementBackend{}
	fs := n.PlacementFrontend(placementVolume, placementView, b)
	for range 5 {
		placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
	}
	clock.set(105, 0)
	_, s := placementSummary(t, n)
	if got := placementBucket(t, s, 100); len(b.cmds) != 5 || got.Identities != 2 || got.Flags != count.FlagDedupBudget || s.Continuity != count.Incomplete {
		t.Fatalf("%d dispatched, bucket %+v", len(b.cmds), got)
	}

	n, clock = placementNode(t, count.Config{})
	clock.mu.Lock()
	clock.now = time.Unix(-5, 0)
	clock.mu.Unlock()
	placementInstall(t, n, placementAuthority(id(12), 1, placementA, placementVolume))
	placementDispatch(t, n.PlacementFrontend(placementVolume, placementView, b), t.Context(), placementGet(fsapi.Read))
	if _, _, err := n.PlacementSummary(id(60)); err == nil || len(b.cmds) != 6 {
		t.Fatalf("clock before 1970: %v, %d dispatched", err, len(b.cmds))
	}
}

// Concurrent requests, installs and summaries lose and repeat nothing.
func TestPlacementConcurrentRequests(t *testing.T) {
	n, clock, _, fs := placementReady(t)
	const workers, each = 8, 100
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range each {
				ctx := OriginalPlacementRequest(context.Background())
				for range 2 {
					if err := fs.Dispatch(ctx, fsapi.NewRequest(fsapi.Cred{}), placementGet(fsapi.Read)); err != nil {
						t.Error(err)
					}
				}
			}
		})
	}
	wg.Go(func() {
		for range 20 {
			if err := n.Replication().Install(placementAuthority(id(12), 1, placementA, placementVolume, placementVolume2)); err != nil {
				t.Error(err)
			}
			_, _, _ = n.PlacementSummary(id(60))
		}
	})
	wg.Wait()
	clock.set(105, 0)
	if _, s := placementSummary(t, n); s.Requests() != workers*each || s.Continuity != count.Complete {
		t.Fatalf("requests %d continuity %d", s.Requests(), s.Continuity)
	}
}

// Off is off: with Placement nil PlacementFrontend is the filesystem itself,
// nothing is built and there is no summary; with it set a start still opens
// no file and starts no goroutine. The wiring is required.
func TestPlacementOffByDefault(t *testing.T) {
	for _, on := range []bool{false, true} {
		cfg, _ := setup(t)
		cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600)}
		if on {
			cfg.Replication.Placement = &PlacementOptions{}
		}
		before := settledGoroutines()
		n, err := Start(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		b := &placementBackend{}
		fs := n.PlacementFrontend(placementVolume, placementView, b)
		placementDispatch(t, fs, t.Context(), placementGet(fsapi.Read))
		_, _, err = n.PlacementSummary(id(60))
		if same := fs == fsapi.Filesystem(b); same == on || (n.placement != nil) != on || (err == nil) != on || len(b.cmds) != 1 {
			t.Fatalf("on %v: same filesystem %v, state %v, summary error %v", on, same, n.placement, err)
		}
		during := settledGoroutines()
		files := controlListing(t, cfg.ControlDir, n.lifetime.Identity().Incarnation.String())
		if len(n.services) != 1 {
			t.Fatalf("on %v: %d services", on, len(n.services))
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		if after := settledGoroutines(); during != before+1 || after != before || !slices.Equal(files, listing) {
			t.Fatalf("on %v: goroutines %d -> %d -> %d, files %q", on, before, during, after, files)
		}
	}
	cfg, _ := setup(t)
	cfg.Replication.Placement = &PlacementOptions{}
	if n, err := Start(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "placement") {
		if n != nil {
			_ = n.Close()
		}
		t.Fatalf("placement without the wiring: %v", err)
	}
}
