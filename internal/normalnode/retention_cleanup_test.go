package normalnode

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

func (f *gcFixture) list(dir string) (names []string) {
	f.t.Helper()
	d, err := f.disk.OpenDir(context.Background(), dir)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	for {
		es, err := d.ReadDir(context.Background(), 64)
		for _, e := range es {
			names = append(names, e.Name)
		}
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			f.t.Fatal(err)
		}
	}
}

// putSpooled leaves a spool file as a crashed publication does.
func (f *gcFixture) putSpooled(name string) {
	f.t.Helper()
	ctx := context.Background()
	stop := errors.New("stop")
	err := segment.PublishOriginFile(ctx, f.disk, deliveryStream(id(2)), segment.OriginAnchorName(99), []byte("x"), name,
		func(string) error { return stop })
	if !errors.Is(err, segment.ErrNotPublished) {
		f.t.Fatal(err)
	}
}

// Finished trims do not pile up intents, and the spool files of an earlier
// lifetime's crashed trims go, but not those of a resync install (task ib5).
func TestRetentionRetiresOldIntentsAndSpoolFiles(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	lease, install := "tmp-"+id(123).String()+"-anchor", "tmp-"+id(124).String()
	f.putSpooled(lease)
	f.putSpooled(install)
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 && o.Cleanup.Spooled == 1 })
	for i := 2; i <= 4; i++ {
		f.write(3)
		f.leases.set(func(l *gcLeases) { l.cover = nextSeq(f.src) - 2 })
		waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == i && o.Cleanup.Intents == i-1 })
	}
	if o := morePasses(t, n, 2); o.Err != nil || o.Cleanup.Err != nil {
		t.Fatalf("%+v", o)
	}
	if got := f.list(gcIntents); len(got) != 1 {
		t.Fatalf("intents %v", got)
	}
	if got := f.list(segment.OriginSpool); len(got) != 1 || got[0] != install {
		t.Fatalf("spool %v", got)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	openGCSource(t, f.disk)
}

// A failed cleanup is reported, holds up no trim and is retried.
func TestRetentionCleanupFailureHoldsNothingUp(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	f.putSpooled("tmp-" + id(123).String() + "-release")
	f.disk.failSpoolUnlink.Store(true)
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 && errors.Is(o.Cleanup.Err, errInjected) })
	if o := morePasses(t, n, 2); o.Err != nil || !errors.Is(o.Cleanup.Err, errInjected) {
		t.Fatalf("%+v", o)
	}
	f.disk.failSpoolUnlink.Store(false)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Cleanup.Err == nil && o.Cleanup.Spooled == 1 })
}

// intentsOnly is an intent file system that cannot list a directory.
type intentsOnly struct{ vfs.FS }

// An intent directory that cannot be listed keeps every intent, says so and
// does not stop trimming.
func TestRetentionCleanupWithoutListing(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.Retention.Intents = intentsOnly{f.disk}
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	if o := morePasses(t, n, 2); o.Err != nil || o.Cleanup.Err == nil || !strings.Contains(o.Cleanup.Err.Error(), "list") {
		t.Fatalf("%+v", o)
	}
}

// fillUp appends as the creator until the source refuses.
func (f *gcFixture) fillUp() {
	f.t.Helper()
	f.append.Lock()
	defer f.append.Unlock()
	for {
		if err := f.appendOne(); errors.Is(err, segment.ErrLimit) {
			return
		} else if err != nil {
			f.t.Fatal(err)
		}
	}
}

// With retention on, a creator that fills its stream leaves room for the
// release frame: the stream is trimmed and takes appends again. A lifetime
// without retention keeps no reserve (task ib5).
func TestRetentionTrimsFullStream(t *testing.T) {
	limit := gcLimits
	limit.Instances = 10 // 30 frames: 16 for checkpoints of two peers, 3 for releases
	f := newGCFixtureLimits(t, 8, 7, limit)
	f.setOffline(true) // no trim before the stream is full
	n := f.start(t)
	f.fillUp()
	if next := nextSeq(f.src); next != 12 {
		t.Fatalf("creator stopped at %d, want 12", next)
	}
	f.setOffline(false)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
	f.write(2)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	openGCSourceLimits(t, f.disk, limit)

	f = newGCFixtureLimits(t, 8, 7, limit)
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.Retention = nil
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	f.fillUp()
	if next := nextSeq(f.src); next != 31 {
		t.Fatalf("without retention the creator stopped at %d, want 31", next)
	}
}

// A source of a single instance never seals, so retention refuses to start.
func TestRetentionRefusesSingleInstance(t *testing.T) {
	limit := gcLimits
	limit.Instances = 1
	f := newGCFixtureLimits(t, 1, 1, limit)
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	if n, err := Start(context.Background(), cfg); !errors.Is(err, segment.ErrLimit) {
		if err == nil {
			_ = n.Close()
		}
		t.Fatalf("start: %v", err)
	}
}

// A stream that waits for discharge keeps one release frame, however often
// the checkpoint changes meanwhile (task ib5).
func TestRetentionOneUndischargedRelease(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	var passes byte
	f.leases.onVerify = func() { f.replicas[id(4)].offline.Store(true) }
	f.leases.edit = func(m *record.ClosureCheckpoint, _ *RetentionEvidence) {
		passes++
		m.Checkpoint = id(200 + passes%50)
	}
	n := f.start(t)
	waitGC(t, n, func(o RetentionObservation) bool { return len(o.Undischarged) > 0 })
	morePasses(t, n, 5)
	f.wantIntact("undischarged release")
	if next := nextSeq(f.src); next != 10 {
		t.Fatalf("%d release frames", next-9)
	}
	f.leases.set(func(l *gcLeases) { l.onVerify, l.edit = nil, nil })
	f.replicas[id(4)].offline.Store(false)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
}

// The loop goes on past the anchor bound, and a failed compaction is reported,
// holds up no other trim and is retried (task ib5).
func TestRetentionCompactsAnchors(t *testing.T) {
	limit := gcLimits
	limit.Anchors = 2
	f := newGCFixtureLimits(t, 8, 7, limit)
	f.disk.failAnchorUnlink.Store(true)
	n := f.start(t)
	next := func(trims int) {
		t.Helper()
		waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == trims })
		f.write(3)
		f.leases.set(func(l *gcLeases) { l.cover = nextSeq(f.src) - 2 })
	}
	next(1)
	next(2)
	waitGC(t, n, func(o RetentionObservation) bool {
		return o.Trims == 2 && errors.Is(o.Err, retention.ErrAnchors) && errors.Is(o.Cleanup.Err, errInjected)
	})
	f.disk.failAnchorUnlink.Store(false)
	for i := 3; i <= 5; i++ {
		next(i)
	}
	waitGC(t, n, func(o RetentionObservation) bool {
		return o.Trims == 6 && o.Cleanup.Anchors == 5 && o.Cleanup.Err == nil
	})
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if s := openGCSourceLimits(t, f.disk, limit); len(s.Anchors()) != 1 {
		t.Fatalf("%d anchors", len(s.Anchors()))
	}
}
