package delivery_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

var smallInstances = segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 64}

const intentDir = "reclaim-v3/origin"

// newTrimCluster is newCluster with three-frame origin instances, so the
// origin's stream has sealed instances a trim can release.
func newTrimCluster(t *testing.T) *memCluster {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	s := unitStream(originNode)
	mkdirs(t, disk, segment.OriginDirectory(s))
	mkdirs(t, disk, intentDir)
	o := &originLog{t: t, stream: s, launch: record.Launch{Node: originNode, Incarnation: u(60)}}
	c := &memCluster{t: t, origin: o, disk: disk, replicas: map[record.UUID]*replica{}, sessions: map[record.UUID][]*memPeer{}}
	c.reopenOrigin()
	for _, n := range []record.UUID{r1Node, r2Node} {
		c.replicas[n] = newReplica(t, n)
	}
	return c
}

func (c *memCluster) reopenOrigin() {
	c.t.Helper()
	src, err := segment.OpenRollingOriginSource(context.Background(), c.disk, c.origin.stream, smallInstances)
	if err != nil {
		c.t.Fatal(err)
	}
	c.origin.src = src
}

// leases is a fresh-lease source whose grant releases anything the closure
// checkpoint covers (every floor NONE).
type leases struct {
	n     byte
	held  int
	cover func() uint64
}

type lease struct {
	ls *leases
	g  retention.Grant
}

func (ls *leases) Acquire(context.Context, record.UUID) (retention.Lease, error) {
	ls.n++
	ls.held++
	fl := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range fl {
		fl[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	return &lease{ls: ls, g: retention.Grant{Lease: u(0xA0 + ls.n), Authority: sha256.Sum256([]byte("authority")), Checkpoint: sha256.Sum256([]byte("D")),
		Streams: []retention.StreamGrant{{Stream: unitStream(originNode), Checkpoint: ls.cover(), Floors: fl}}}}, nil
}

func (l *lease) Grant() retention.Grant { return l.g }
func (l *lease) Release() error         { l.ls.held--; return nil }

// trim runs retention.Trim at the origin with discharge read from the
// sender's last lag vector, and records the release frame in the log.
func (c *memCluster) trim(s *delivery.Sender, ls *leases) (retention.TrimResult, error) {
	c.t.Helper()
	res, err := retention.Trim(context.Background(), retention.TrimConfig{
		Self: c.origin.launch, Own: c.origin.src, OwnStream: c.origin.stream, Target: c.origin.src, TargetStream: c.origin.stream,
		Backend: c.disk, Intents: c.disk, IntentDir: intentDir, Spool: intentDir, Leases: ls,
		Discharge: retention.DischargeFunc(func(_ context.Context, rel record.NormalRef) ([]record.Launch, error) {
			return retention.Undischarged(s.Lag(), c.launches(), rel), nil
		}),
	})
	if res.Release.Sequence == uint64(len(c.origin.frames)+1) {
		b, rerr := c.origin.src.Read(context.Background(), res.Release)
		if rerr != nil {
			c.t.Fatal(rerr)
		}
		c.origin.frames = append(c.origin.frames, b)
	}
	return res, err
}

func noConflict(t *testing.T, rep delivery.PassReport) {
	t.Helper()
	for _, l := range rep.Lag {
		if l.State != delivery.StateCurrent && l.State != delivery.StateBehind && l.State != delivery.StateUnknown {
			t.Fatalf("lag after a trim must stay CURRENT or BEHIND: %+v", l)
		}
	}
}

// TestLagAfterTrimNeverConflicts is RC20's Verify item: the offline-replica
// gate, then a real trim; afterwards the reopened sender scans from the
// anchor and every lag entry stays CURRENT or BEHIND, never HOLE or CONFLICT.
func TestLagAfterTrimNeverConflicts(t *testing.T) {
	c := newTrimCluster(t)
	c.origin.append(7) // instances 0:[1-3] 1:[4-6] 2:[7]
	ls := &leases{cover: func() uint64 { return 6 }}
	s := c.sender(catchUpBudget(t), 0)
	c.assertConverged(pass(t, s))

	// The release frame (8) is not yet discharged: nothing is deleted.
	res, err := c.trim(s, ls)
	if !errors.Is(err, retention.ErrNotDischarged) || res.Release.Sequence != 8 || len(res.Undischarged) != 2 || ls.held != 0 {
		t.Fatalf("first trim %+v %v", res, err)
	}
	c.assertConverged(pass(t, s)) // both replicas checkpoint through 8
	res, err = c.trim(s, ls)
	if err != nil || !res.Reused || res.Through != 6 || res.Anchor == nil || res.Anchor.First != 7 {
		t.Fatalf("second trim %+v %v", res, err)
	}

	// A restarted origin sender scans from the anchor.
	c.reopenOrigin()
	s = c.sender(catchUpBudget(t), 0)
	rep := pass(t, s)
	noConflict(t, rep)
	c.assertConverged(rep)
	c.origin.append(4)
	rep = pass(t, s)
	noConflict(t, rep)
	c.assertConverged(rep)

	// A restarted replica re-asserts its copy under a new lifetime.
	c.replicas[r1Node].restart()
	s.SetReplicas(c.launches())
	rep = pass(t, s)
	noConflict(t, rep)
	c.assertConverged(rep)
}

// TestReplicaBehindTheBaseIsReleasedNotSent: an empty new replica lifetime
// needs frames the origin released. The sender reports the obligation as
// Released, sends nothing below the anchor, and the lag is not CONFLICT.
func TestReplicaBehindTheBaseIsReleasedNotSent(t *testing.T) {
	c := newTrimCluster(t)
	c.origin.append(7)
	ls := &leases{cover: func() uint64 { return 6 }}
	s := c.sender(catchUpBudget(t), 0)
	c.assertConverged(pass(t, s))
	if _, err := c.trim(s, ls); !errors.Is(err, retention.ErrNotDischarged) {
		t.Fatal(err)
	}
	c.assertConverged(pass(t, s))
	if _, err := c.trim(s, ls); err != nil {
		t.Fatal(err)
	}
	c.reopenOrigin()
	fresh := newReplica(t, r2Node)
	fresh.restart() // a new lifetime with an empty copy
	c.replicas[r2Node] = fresh
	s = c.sender(catchUpBudget(t), 0)
	rep := pass(t, s)
	noConflict(t, rep)
	if len(rep.Released) == 0 || !slices.ContainsFunc(rep.Released, func(o delivery.Obligation) bool { return o.Replica == fresh.launch && o.From < 7 }) {
		t.Fatalf("obligation below the base not reported released: %+v", rep.Released)
	}
	for _, p := range c.sessions[r2Node] {
		if p.launch == fresh.launch && len(p.delivered) != 0 {
			t.Fatalf("sent %d frames to a replica behind the base", len(p.delivered))
		}
	}
	if l := lagOf(t, rep, r1Node); l.State != delivery.StateCurrent {
		t.Fatalf("r1 must stay CURRENT: %+v", l)
	}
}

// TestOfflineReplicaBlocksTrimWithRealDelivery: r2 cannot be dialed, so it
// never discharges the release frame and no file is deleted.
func TestOfflineReplicaBlocksTrimWithRealDelivery(t *testing.T) {
	c := newTrimCluster(t)
	c.origin.append(7)
	ls := &leases{cover: func() uint64 { return 6 }}
	s := c.sender(catchUpBudget(t), 0)
	c.assertConverged(pass(t, s))
	if _, err := c.trim(s, ls); !errors.Is(err, retention.ErrNotDischarged) {
		t.Fatal(err)
	}
	offline := c.replicas[r2Node]
	offline.launch.Incarnation[2]++ // dials to the old lifetime fail
	pass(t, s)
	offline.launch.Incarnation[2]--
	res, err := c.trim(s, ls)
	if !errors.Is(err, retention.ErrNotDischarged) || !slices.Equal(res.Undischarged, []record.Launch{offline.launch}) || ls.held != 0 {
		t.Fatalf("offline r2 must block: %+v %v", res, err)
	}
	c.reopenOrigin()
	if len(c.origin.src.Anchors()) != 0 || c.origin.src.Instances()[0].First != 1 {
		t.Fatalf("an offline replica's trim deleted frames: %+v", c.origin.src.Instances())
	}
}
