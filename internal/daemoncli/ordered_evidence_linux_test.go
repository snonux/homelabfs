//go:build linux

package daemoncli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// C observes the live coordinator both before requesting activation and
// after A's reply. Keep the answer intact but move one private fixture.
type activationEvidenceReader struct {
	*coord.Client
	ready                 func() bool
	report, target, saved string
	moved                 atomic.Bool
}

func (r *activationEvidenceReader) Observe(ctx context.Context, volume record.UUID) (coord.Observation, error) {
	o, err := r.Client.Observe(ctx, volume)
	if err != nil || r.moved.Load() || !r.ready() {
		return o, err
	}
	if _, err := os.Stat(r.report); err != nil {
		return o, nil
	}
	names, err := filepath.Glob(r.target)
	if err != nil || len(names) != 1 {
		return o, fmt.Errorf("activation fixture %v, %v", names, err)
	}
	if err := os.Rename(names[0], r.saved); err != nil {
		return o, err
	}
	r.moved.Store(true)
	return o, nil
}

func TestOrderedActivationEvidence(t *testing.T) {
	for _, after := range []bool{false, true} {
		for _, plan := range []bool{false, true} {
			t.Run(fmt.Sprintf("after=%t/plan=%t", after, plan), func(t *testing.T) {
				checkActivationEvidence(t, after, plan)
			})
		}
	}
}

func checkActivationEvidence(t *testing.T, after, plan bool) {
	t.Helper()
	s, o, a, stream := orderedPublishedOrigin(t)
	auth := s.serves[0].node.Replication().Authorizer()
	old, ok := auth.Expected(stream.Origin)
	if !ok {
		t.Fatal("missing initial pin")
	}
	root := s.configs[2].ControlDir
	path := filepath.Join(root, "normal-journal", segment.OriginDirectory(stream), segment.FrameName(7))
	reader := &activationEvidenceReader{Client: o.activations.(*coord.Client), report: path, target: path, saved: filepath.Join(root, "moved-evidence")}
	reader.ready = func() bool {
		pin, ok := auth.Expected(stream.Origin)
		return ok && (pin != old) == after
	}
	if plan {
		reader.target = filepath.Join(root, "restart-install-plan-v1-*.json")
	}
	o.orderedPublished, o.activations = true, reader
	s.startOne(2, o)
	n := s.serves[2].node
	st, known := n.Readiness().Status(a.Closure)
	if !reader.moved.Load() || !known || st.Phase != recovery.Installing || st.Readiness().ServingReady || n.Replication().Ready() == nil {
		t.Fatalf("C moved=%t status=%+v %s", reader.moved.Load(), st, s.logs[2].String())
	}
	want := old
	if after {
		want.Incarnation = n.Identity().Incarnation
	}
	if pin, ok := auth.Expected(stream.Origin); !ok || pin != want {
		t.Fatalf("A pin %+v, want %+v", pin, want)
	}
	if found, err := filepath.Glob(reader.target); err != nil || len(found) != 0 {
		t.Fatalf("missing evidence replaced %v %v", found, err)
	}
}

// lateRefusal is the coordinator that names another authority from the second look
// after A took the successor on.
type lateRefusal struct {
	*coord.Client
	after func() bool
	looks atomic.Int32
}

func (r *lateRefusal) Observe(ctx context.Context, volume record.UUID) (coord.Observation, error) {
	if r.after() && r.looks.Add(1) > 1 {
		return coord.Observation{}, coord.ErrNotFound
	}
	return r.Client.Observe(ctx, volume)
}

// The plan and the whole prefix are read after A's reply, which can take long. What
// the coordinator says after that decides, not what it said before.
func TestOrderedActivationAsksAgainAfterTheReads(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	auth := s.serves[0].node.Replication().Authorizer()
	old, _ := auth.Expected(stream.Origin)
	reader := &lateRefusal{Client: o.activations.(*coord.Client), after: func() bool {
		pin, ok := auth.Expected(stream.Origin)
		return ok && pin != old
	}}
	o.orderedPublished, o.activations = true, reader
	s.startOne(2, o)
	n := s.serves[2].node
	if st, _ := n.Readiness().Status(a.Closure); st.Readiness().ServingReady || n.Replication().Ready() == nil || reader.looks.Load() < 2 {
		t.Fatalf("status %+v after %d looks: %s", st, reader.looks.Load(), s.logs[2].String())
	}
}
