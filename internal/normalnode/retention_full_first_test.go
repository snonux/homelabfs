package normalnode

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// firstLimits allow the room of two peers at every number of instances: with
// few, the instances must be larger.
func firstLimits(instances int) segment.OriginLimits {
	l := fullLimits
	l.Instances = instances
	switch instances {
	case 2:
		l.Instance.Segments = 40
	case 3:
		l.Instance.Segments = 24
	}
	return l
}

func (m *fullModel) fill(nodes ...*fullNode) {
	for _, n := range nodes {
		for m.write(n) {
		}
	}
}

// Streams that are full before they hold any checkpoint of each other still
// free each other: the room for the first one is there from the start (review
// round 3, B1).
func TestFullStreamsBeforeFirstCheckpoint(t *testing.T) {
	for _, instances := range []int{2, 3, 5, 8, 16} {
		for filled := 1; filled <= 3; filled++ {
			t.Run(fmt.Sprintf("%d instances, %d full", instances, filled), func(t *testing.T) {
				t.Parallel()
				m := newFullModel(t, firstLimits(instances))
				m.fill(m.nodes[:filled]...)
				m.drain("full before the first round")
			})
		}
		t.Run(fmt.Sprintf("%d instances, cut off", instances), func(t *testing.T) {
			t.Parallel()
			m := newFullModel(t, firstLimits(instances))
			m.cut = [2]*fullNode{m.nodes[0], m.nodes[1]}
			for range 4 {
				m.fill(m.nodes...)
				m.round()
			}
			m.cut = [2]*fullNode{}
			m.drain("cut off from each other since they began")
		})
	}
}

// Limits under which a busy stream could never be trimmed are refused at the
// start; one frame more and it is trimmed on and on (review round 3, N2).
func TestSmallLimitsAreRefusedOrTrimmed(t *testing.T) {
	for _, c := range []struct {
		frames, instances int
		refused           bool
	}{
		{7, 3, true}, {8, 4, true}, {16, 3, true}, {32, 2, true},
		{8, 5, false}, {12, 4, false}, {17, 3, false}, {24, 3, false}, {33, 2, false},
	} {
		t.Run(fmt.Sprintf("%dx%d", c.frames, c.instances), func(t *testing.T) {
			t.Parallel()
			limits := segment.OriginLimits{Instance: segment.Limits{Segments: c.frames, Bytes: 1 << 20}, Instances: c.instances}
			src, err := segment.OpenRollingOriginSource(context.Background(), newDisk(t, id(2)), deliveryStream(id(2)), limits)
			if err != nil {
				t.Fatal(err)
			}
			if err := reserveFor(src, id(2)); (err != nil) != c.refused || err != nil && !errors.Is(err, segment.ErrLimit) {
				t.Fatalf("start: %v", err)
			}
			if c.refused {
				return
			}
			m := newFullModel(t, limits)
			for range 6 {
				m.fill(m.nodes[0])
				m.drain("one busy node")
			}
			if m.nodes[0].trims < 6 {
				t.Fatalf("%d trims", m.nodes[0].trims)
			}
		})
	}
}

// restartsWhileFull restarts two full nodes k times each while the third is
// away, so that nobody can be trimmed, and reports whether all have room again
// some rounds after it came back.
func restartsWhileFull(t *testing.T, instances, k int) (*fullModel, bool) {
	t.Helper()
	m := newFullModel(t, firstLimits(instances))
	m.round()
	m.nodes[2].away = true
	m.fill(m.nodes[:2]...)
	m.round()
	for range k {
		for _, n := range m.nodes[:2] {
			m.restart(n)
		}
		m.round()
	}
	m.nodes[2].away = false
	for range 30 {
		m.round()
	}
	ok := true
	for _, n := range m.nodes {
		ok = m.write(n) && ok
	}
	return m, ok
}

// Full nodes survive a number of restarts without a trim, and the limit is the
// documented one: beyond it Reserve says Spent, and more instances free them.
func TestRestartsOfFullNodes(t *testing.T) {
	for _, k := range []int{0, 4, 12, 24} {
		if m, ok := restartsWhileFull(t, 5, k); !ok {
			t.Fatalf("%d restarts: %+v", k, m.nodes[0].src.Reserve())
		}
	}
	m, ok := restartsWhileFull(t, 5, 32)
	if ok {
		t.Fatal("32 restarts did no harm: the documented limit is wrong")
	}
	for _, n := range m.nodes[:2] {
		if st := n.src.Reserve(); !st.Spent || !st.Full {
			t.Fatalf("node %d does not show it: %+v", n.id[15], st)
		}
	}
	m.limits.Instances += 2
	for _, n := range m.nodes[:2] {
		m.restart(n)
	}
	m.drain("two more instances")
}
