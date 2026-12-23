package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// A real node whose limits have no room for its two peers: is the start
// refused, as the source alone would, and does the state ever end?
func TestR4NodeSmallLimits(t *testing.T) {
	for _, instances := range []int{2, 3, 4, 5, 6} {
		limit := gcLimits
		limit.Instances = instances
		f := newGCFixtureLimits(t, 3, 3, limit)
		cfg, _ := setup(t)
		cfg.Replication = f.config(t)
		cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
		n, err := Start(context.Background(), cfg)
		if err != nil {
			t.Logf("%d instances of 3 frames: start refused: %v", instances, err)
			continue
		}
		o := morePasses(t, n, 5)
		f.append.Lock()
		err = f.appendOne()
		f.append.Unlock()
		t.Logf("%d instances of 3 frames: started, new work refused %v, trims %d, %+v", instances, errors.Is(err, segment.ErrNoRoom), o.Trims, o.Reserve)
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// What a node must write to its own stream before the install of an authority
// that brings it in: the promise of the transition.
func TestR4PromiseBeforeInstall(t *testing.T) {
	src, err := segment.OpenRollingOriginSource(context.Background(), newDisk(t, id(2)), deliveryStream(id(2)), fullLimits)
	if err != nil {
		t.Fatal(err)
	}
	if err := src.ReserveRelease(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	self := record.Launch{Node: id(2), Incarnation: id(99)}
	b, err := record.EncodeNormal(record.NormalRecord{Stream: deliveryStream(id(2)), Sequence: 1, Operation: id(80), Creator: self, Payload: record.OriginOpen{Segment: id(70), MaximumBytes: 1024}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = src.Append(context.Background(), b)
	t.Logf("the first frame of an empty stream, no authority: %v", err)
}
