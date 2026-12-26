package normalnode

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
)

// gcSteps bounds the step number of the every-step tests: a whole trim of the
// fixture, its two passes and the reopen included, has fewer.
const gcSteps = 60

// eachStep runs fn for every step number in parallel, plain and with a crash
// before the final open; the last steps must lie past the end of the trim.
func eachStep(t *testing.T, fn func(t *testing.T, k int64, crash bool) (reached bool)) {
	var reached [2]atomic.Int64
	t.Run("steps", func(t *testing.T) {
		for k := range int64(gcSteps) {
			for i, crash := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d/%v", k, crash), func(t *testing.T) {
					t.Parallel()
					if fn(t, k, crash) {
						reached[i].Add(1)
					}
				})
			}
		}
	})
	for i := range reached {
		if n := reached[i].Load(); !t.Failed() && (n < 30 || n >= gcSteps) {
			t.Fatalf("%d of %d steps reached a trim", n, gcSteps)
		}
	}
}

// trimmed reports the end state of a whole trim.
func (f *gcFixture) trimmed() bool {
	return len(f.src.Anchors()) == 1 && len(f.src.LowerInstances()) == 0 && !f.src.Remnant()
}

// releasedThrough is the last frame below the authoritative anchor, 0 without one.
func (f *gcFixture) releasedThrough() uint64 {
	as := f.src.Anchors()
	if len(as) == 0 {
		return 0
	}
	return as[len(as)-1].First - 1
}

// wantNothingBelowTheAnchor requires of a source that says trimmed that no frame and no
// seal below its anchor is left: a finished trim leaves none, however far it went.
func (f *gcFixture) wantNothingBelowTheAnchor() {
	f.t.Helper()
	as, dir := f.src.Anchors(), segment.OriginDirectory(deliveryStream(id(2)))
	if !f.trimmed() {
		f.t.Fatal("not trimmed")
	}
	a := as[len(as)-1]
	for seq := uint64(1); seq < a.First; seq++ {
		if name := fmt.Sprintf("s%020d.hfsn", seq); exists(f.disk, dir+"/"+name) {
			f.t.Fatalf("trimmed through %d, %s left", a.First-1, name)
		}
	}
	for index := range a.Index {
		if name := fmt.Sprintf("x%020d.seal", index); exists(f.disk, dir+"/"+name) {
			f.t.Fatalf("trimmed through %d, %s left", a.First-1, name)
		}
	}
}

// setOffline cuts the replicas off before a Close: the fake receivers run in
// this process and would be poisoned by the cancellation of a send, which
// never reaches a real peer.
func (f *gcFixture) setOffline(off bool) {
	for _, r := range f.replicas {
		r.offline.Store(off)
	}
}

// wantUsable requires what the review of task 105 (B1) found missing: the
// journal opens again, live or after a crash, and a new lifetime finishes.
func (f *gcFixture) wantUsable(t *testing.T, crash bool) {
	t.Helper()
	if crash {
		f.disk.Crash()
	}
	f.src = openGCSource(t, f.disk)
	n := f.start(t)
	// A trim releases what every replica has by then, so a replica that is slow leaves a
	// whole trim through the first instance only, and the rest follows in a later pass
	// (TestRetentionTrimsInStepsBehindASlowReplica). Whole and through the cover is the end.
	waitGC(t, n, func(o RetentionObservation) bool {
		return o.Err == nil && f.trimmed() && f.releasedThrough() >= 6
	})
	f.wantNothingBelowTheAnchor()
	f.wantReleasedGone(-1)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	openGCSource(t, f.disk)
}

// One failed create, half write, file sync, rename, unlink or directory sync
// at any step of a trim, its reopen included: the loop either goes on and
// finishes, or reports Stopped and does not run again; the journal opens.
func TestRetentionFailedStepNeverBricks(t *testing.T) {
	eachStep(t, func(t *testing.T, k int64, crash bool) bool {
		f := newGCFixture(t, 9, 7) // the open instance is full: the release frame rolls
		var seen atomic.Int64
		step := func(string) error {
			if seen.Add(1) == k+1 {
				return errInjected
			}
			return nil
		}
		f.disk.step.Store(&step)
		n := f.start(t)
		o := waitGC(t, n, func(o RetentionObservation) bool {
			return o.Stopped != nil || o.Err == nil && f.trimmed()
		})
		reached := seen.Load() > k
		if o.Stopped != nil {
			if !errors.Is(o.Stopped, errInjected) {
				t.Fatalf("stopped by %v", o.Stopped)
			}
			waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged || o.Stopped != nil })
			if after, _ := n.RetentionObservation(); after.Passes != o.Passes {
				t.Fatalf("loop runs on after it stopped: %+v", after)
			}
		} else {
			f.write(1)
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		f.disk.step.Store(nil)
		f.wantUsable(t, crash)
		return reached
	})
}

// Close before any step of a trim: it returns without an error, the shared
// source still takes appends, and the journal opens.
func TestRetentionCloseAtAnyStep(t *testing.T) {
	eachStep(t, func(t *testing.T, k int64, crash bool) bool {
		f := newGCFixture(t, 9, 7)
		var seen atomic.Int64
		var node atomic.Pointer[Node]
		started, closed := make(chan struct{}), make(chan error, 1)
		step := func(string) error {
			if seen.Add(1) == k+1 {
				<-started
				f.setOffline(true)
				go func() { closed <- node.Load().Close() }()
				<-(*f.trimCtx.Load()).Done()
			}
			return nil
		}
		f.disk.step.Store(&step)
		n := f.start(t)
		node.Store(n)
		close(started)
		waitGC(t, n, func(o RetentionObservation) bool {
			return seen.Load() > k || o.Err == nil && f.trimmed()
		})
		reached := seen.Load() > k
		if !reached {
			f.setOffline(true)
			go func() { closed <- n.Close() }()
		}
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		if o, _ := n.RetentionObservation(); o.Stopped != nil {
			t.Fatalf("a clean stop broke the source: %v", o.Stopped)
		}
		f.write(1)
		f.disk.step.Store(nil)
		f.setOffline(false)
		f.wantUsable(t, crash)
		return reached
	})
}

// A pass that would need one anchor more than the opener accepts is refused
// before the release frame, is reported, and leaves a working journal (B2).
func TestRetentionAnchorBound(t *testing.T) {
	limit := gcLimits
	limit.Anchors = 1
	f := newGCFixtureLimits(t, 8, 7, limit)
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	f.write(4)
	f.leases.set(func(l *gcLeases) { l.cover = 12 })
	next := nextSeq(f.src)
	waitGC(t, n, func(o RetentionObservation) bool { return errors.Is(o.Err, retention.ErrAnchors) })
	if o := morePasses(t, n, 3); o.Stopped != nil || o.Trims != 1 || nextSeq(f.src) != next {
		t.Fatalf("%+v, next %d, want %d", o, nextSeq(f.src), next)
	}
	f.write(1)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	openGCSourceLimits(t, f.disk, limit)
}

// Appends after an interrupted trim never push the stream past the opener's
// instance bound: the remnant's seal still counts (B3).
func TestRetentionRemnantCountsAgainstInstanceBound(t *testing.T) {
	limit := gcLimits
	limit.Instances = 10 // frame 13 fits before the held-back room only without the remnant
	f := newGCFixtureLimits(t, 11, 3, limit)
	f.disk.allow.Store(1)
	f.disk.failUnlink.Store(true)
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return errors.Is(o.Err, errInjected) && f.src.Remnant() })
	f.append.Lock()
	err := f.appendOne() // frame 13: the instance 10..12 is full
	f.append.Unlock()
	if !errors.Is(err, segment.ErrLimit) {
		t.Fatalf("append beside a remnant: %v", err)
	}
	if o := morePasses(t, n, 3); o.Stopped != nil {
		t.Fatalf("%+v", o)
	}
	openGCSourceLimits(t, f.disk, limit)
	f.disk.failUnlink.Store(false)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 && !f.src.Remnant() })
	f.write(1)
	f.leases.set(func(l *gcLeases) { l.cover = 6 })
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 2 })
	f.write(1)
}

// Only the current origin journal's stream is trimmed (B4).
func TestRetentionRefusesEarlierJournal(t *testing.T) {
	f := newGCFixture(t, 1, 1)
	earlier := deliveryStream(id(2))
	earlier.Journal = id(51)
	mkOriginDir(t, f.disk, earlier)
	src, err := segment.OpenRollingOriginSource(context.Background(), f.disk, earlier, gcLimits)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	cfg.Replication.Retention.Stream = earlier
	cfg.Replication.Delivery.Held = append(cfg.Replication.Delivery.Held, delivery.Held{Stream: earlier, Source: src})
	n, err := Start(context.Background(), cfg)
	if err == nil {
		_ = n.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "current origin journal") {
		t.Fatalf("earlier journal: %v", err)
	}

	cfg, _ = setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	cfg.Replication.Retention = nil
	if n, err = Start(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	c := f.config(t)
	c.Roles = &RoleConfig{Journal: id(51)}
	if err := n.startRetention(c); err == nil || !strings.Contains(err.Error(), "current origin journal") {
		t.Fatalf("journal other than the role state's: %v", err)
	}
}

// The trim and its reopen run only inside Exclusive (N1).
func TestRetentionTrimsOnlyUnderExclusive(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	refused := errors.New("no exclusion")
	cfg.Replication.Retention.Exclusive = func(context.Context, func() error) error { return refused }
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	waitGC(t, n, func(o RetentionObservation) bool { return errors.Is(o.Err, refused) })
	if o := morePasses(t, n, 3); !errors.Is(o.Err, refused) || nextSeq(f.src) != 9 {
		t.Fatalf("%+v, next %d", o, nextSeq(f.src))
	}
	f.wantIntact("no exclusion")
}

// An open transaction or an unresolved grant in the checkpoint lets nothing
// go, however much is archived (N1).
func TestRetentionOpenTransactionBlocks(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	pass := func(m record.ClosureCheckpoint) *gcTrim {
		return &gcTrim{g: &retentionGC{o: RetentionOptions{Stream: deliveryStream(id(2))}}, m: m}
	}
	m := f.leases.manifest()
	if got := pass(m).archived(1, 7); got != 7 {
		t.Fatalf("archived %d, want 7", got)
	}
	ref := *m.Sources[0].Last
	for name, edit := range map[string]func(*record.ClosureCheckpoint){
		"open transaction": func(m *record.ClosureCheckpoint) { m.Decisions = []record.NormalRef{ref} },
		"unresolved grant": func(m *record.ClosureCheckpoint) { m.Unresolved = []record.NormalRef{ref} },
	} {
		m := f.leases.manifest()
		edit(&m)
		if got := pass(m).archived(1, 7); got != 0 {
			t.Fatalf("%s: archived %d, want 0", name, got)
		}
	}
}

// The stream must be of the volume history the authority installed, field by
// field, and every other replica of it known (N1).
func TestRetentionChecksVolumeHistory(t *testing.T) {
	known := []record.Launch{{Node: id(3), Incarnation: id(30)}, {Node: id(4), Incarnation: id(40)}}
	check := func(edit func(*record.OriginStream)) error {
		s := deliveryStream(id(2))
		edit(&s)
		g := &retentionGC{o: RetentionOptions{Stream: s}, self: record.Launch{Node: id(2), Incarnation: id(99)}}
		return (&gcTrim{g: g, authority: testAuthorityValue()}).checkReplicas(known)
	}
	if err := check(func(*record.OriginStream) {}); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*record.OriginStream){
		"cluster":       func(s *record.OriginStream) { s.Cluster = id(77) },
		"volume":        func(s *record.OriginStream) { s.Volume = id(77) },
		"generation":    func(s *record.OriginStream) { s.Generation = id(77) },
		"configuration": func(s *record.OriginStream) { s.Configuration = id(77) },
		"epoch":         func(s *record.OriginStream) { s.Epoch++ },
	} {
		if check(edit) == nil {
			t.Errorf("another %s accepted", name)
		}
	}
	known = slices.Delete(known, 0, 1)
	if check(func(*record.OriginStream) {}) == nil {
		t.Error("unknown replica accepted")
	}
}

func mkOriginDir(t *testing.T, disk segment.Backend, s record.OriginStream) {
	t.Helper()
	dir := segment.OriginDirectory(s)
	if err := disk.Mkdir(context.Background(), dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := disk.SyncDir(context.Background(), path.Dir(dir)); err != nil {
		t.Fatal(err)
	}
}

// A pass that finished an interrupted trim reports the trim, not the reasons
// that keep the rest (N9).
func TestRetentionRecordsFinishedTrim(t *testing.T) {
	g := &retentionGC{}
	why := []retention.Reason{{Category: retention.CategoryBackup}}
	g.record(gcPass{blocked: why, trim: retention.TrimResult{Through: 6, Reclaimed: []uint64{1}}})
	if g.obs.Blocked != nil || g.obs.Trims != 1 || g.obs.Through != 6 {
		t.Fatalf("%+v", g.obs)
	}
	g.record(gcPass{blocked: why})
	if len(g.obs.Blocked) != 1 || g.obs.Trims != 1 {
		t.Fatalf("%+v", g.obs)
	}
}

// A process that ends between the release frame's rename and its last
// barrier, and a restart without a machine crash: replicas get the frame, so
// a later crash must not take it from its creator, which would write another
// frame at the same sequence (review 105 round 2, B5). The new lifetime has
// no retention GC.
func TestRetentionDeliveredReleaseSurvivesCrash(t *testing.T) {
	for _, failed := range []int{1, 2} { // the stream's sync, the spool's sync
		f := newGCFixture(t, 8, 7)
		syncs := -1
		step := func(op string) error {
			switch {
			case strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, ".hfsn"):
				syncs = 0
			case strings.HasPrefix(op, "syncdir ") && syncs >= 0:
				if syncs++; syncs == failed {
					return errInjected
				}
			}
			return nil
		}
		f.disk.step.Store(&step)
		n := f.start(t)
		waitGC(t, n, func(o RetentionObservation) bool { return errors.Is(o.Stopped, errInjected) })
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		f.disk.step.Store(nil)

		start := func() *Node {
			cfg, _ := setup(t)
			cfg.Replication = f.config(t)
			cfg.Replication.Retention = nil
			cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
			n, err := Start(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = n.Close() })
			return n
		}
		delivered := func(o DeliveryObservation) bool {
			for _, l := range o.Lag {
				if l.State == delivery.StateConflict {
					t.Fatalf("sync %d: replicas hold another frame: %+v", failed, l)
				}
			}
			return o.Converged && len(o.Lag) == 2 && o.Lag[0].Through == nextSeq(f.src)-1
		}
		f.src = openGCSource(t, f.disk)
		if nextSeq(f.src) != 10 {
			t.Fatalf("release frame not exposed: next %d", nextSeq(f.src))
		}
		n = start()
		waitObservation(t, n, delivered)
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		f.disk.Crash()
		f.src = openGCSource(t, f.disk)
		if nextSeq(f.src) != 10 {
			t.Errorf("sync %d: the creator lost the delivered release frame: next %d", failed, nextSeq(f.src))
		}
		f.write(1)
		waitObservation(t, start(), delivered)
	}
}

// A send that is already inside a replica when the origin is closed. setOffline stops only
// the sends that begin after it, so the Close that follows cancels this one in the middle.
//
// The replica must take frames and confirm them afterwards all the same, and the next lifetime
// of the origin must finish its trim: the cancellation of a sender ends at the wire, a real
// receiver works under the context of its own service (catchUpTransport.read).
func TestRetentionCloseCutsASendInsideAReplica(t *testing.T) {
	for _, crash := range []bool{false, true} {
		f := newGCFixture(t, 9, 7)
		r := f.replicas[id(4)]
		entered, once := make(chan struct{}), sync.Once{}
		hold := func(ctx context.Context) {
			first := false
			once.Do(func() { first = true })
			if first {
				close(entered)
				<-ctx.Done() // the Close below
			}
		}
		r.inside.Store(&hold)
		n := f.start(t)
		<-entered
		f.setOffline(true)
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		r.inside.Store(nil)
		if st := r.rcv.Status(deliveryStream(id(2))); st.State > receiver.StateHole {
			t.Fatalf("crash %v: the replica's copy after a send that was cut: %+v", crash, st)
		}
		f.write(1)
		f.setOffline(false)
		f.wantUsable(t, crash)
	}
}

// A replica that has three frames when the first pass decides: the trim releases the first
// instance only and is whole, with nothing left below its anchor and without an error,
// while the frames of the second instance are still there. The rest goes in a later pass.
// So a whole trim does not say how far it went (wantUsable read it that way: one red in
// 600 under load, "s00000000000000000006.hfsn left").
func TestRetentionTrimsInStepsBehindASlowReplica(t *testing.T) {
	f := newGCFixture(t, 9, 7)
	var sends atomic.Int64
	r := f.replicas[id(4)]
	away := func(context.Context) {
		if sends.Add(1) == 3 {
			r.offline.Store(true) // this frame is still taken
		}
	}
	r.inside.Store(&away)
	n := f.start(t)
	// The release frame is appended while the replica is at 3; it must get it to discharge it.
	waitGC(t, n, func(RetentionObservation) bool { return nextSeq(f.src) > 10 })
	r.inside.Store(nil)
	r.offline.Store(false)
	first := waitGC(t, n, func(o RetentionObservation) bool { return o.Trims >= 1 && o.Err == nil && f.trimmed() })
	if got := f.releasedThrough(); first.Trims == 1 && got != 3 {
		t.Fatalf("the first trim went through %d, the replica had 3: %+v", got, first)
	}
	f.wantNothingBelowTheAnchor()
	waitGC(t, n, func(o RetentionObservation) bool { return o.Err == nil && f.trimmed() && f.releasedThrough() >= 6 })
	f.wantNothingBelowTheAnchor()
	f.wantReleasedGone(-1)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	openGCSource(t, f.disk)
}
