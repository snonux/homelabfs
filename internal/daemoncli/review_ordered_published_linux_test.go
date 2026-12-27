//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestReviewOrderedPublishedScope(t *testing.T) {
	c := newServeCluster(t).configs[0]
	reviewFirstConfig(&c)
	o := reviewFirstOptions(t)
	for o.restartPort == c.AllOriginPort {
		o.restartPort = freePort(t)
	}
	if o.orderedPublished {
		t.Fatal("enabled by default")
	}
	o.restart, o.orderedPublished, o.formationDir = true, true, ""
	if err := o.checkStart(c); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*Config, *serveOptions){
		"first start":     func(_ *Config, o *serveOptions) { o.restart = false },
		"no endpoint":     func(_ *Config, o *serveOptions) { o.restartPort = 0 },
		"no floor":        func(c *Config, _ *serveOptions) { c.AllOriginPromises = false },
		"no grant":        func(_ *Config, o *serveOptions) { o.grants = nil },
		"no activation":   func(_ *Config, o *serveOptions) { o.activations = nil },
		"request planner": func(_ *Config, o *serveOptions) { o.orderedRequests = true },
		"client":          func(c *Config, _ *serveOptions) { c.AllOriginClientIO = true },
		"retention":       func(c *Config, _ *serveOptions) { c.AllOriginRetention = true },
	} {
		cfg, opts := c, o
		edit(&cfg, &opts)
		if opts.checkStart(cfg) == nil {
			t.Error(name)
		}
	}
}

// Keep the activation and grant revisions consistent but move both
// past the local promise floor once C can see its own seventh frame.
type reviewPublishedRevision struct {
	*coord.Client
	report string
	moved  atomic.Bool
}

func (r *reviewPublishedRevision) Observe(ctx context.Context, volume record.UUID) (coord.Observation, error) {
	o, err := r.Client.Observe(ctx, volume)
	if err == nil && o.Activation != nil && o.Grant != nil {
		if _, stat := os.Stat(r.report); stat == nil {
			a, g := *o.Activation, *o.Grant
			a.Revision++
			g.Revision++
			o.Activation, o.Grant = &a, &g
			r.moved.Store(true)
		}
	}
	return o, err
}

func TestReviewOrderedPublishedFloorAfterReadback(t *testing.T) {
	s, o, a, stream := orderedPublishedOrigin(t)
	r := s.serves[0].node.Replication()
	old, ok := r.Authorizer().Expected(stream.Origin)
	if !ok {
		t.Fatal("no prior launch")
	}
	path := filepath.Join(s.configs[2].ControlDir, "normal-journal", segment.OriginDirectory(stream), segment.FrameName(7))
	reader := &reviewPublishedRevision{Client: o.activations.(*coord.Client), report: path}
	o.orderedPublished, o.activations = true, reader
	s.startOne(2, o)
	srv := s.serves[2]
	st, ok := srv.node.Readiness().Status(a.Closure)
	if !reader.moved.Load() || !ok || st.Phase != recovery.Installing || st.Readiness().ServingReady ||
		srv.node.Client() != nil || srv.node.Replication().Ready() == nil {
		t.Fatalf("wanted held C after report, got %+v: %s", st, s.logs[2].String())
	}
	scan, err := recovery.ScanStream(t.Context(), srv.journal, stream, o.journals)
	if err != nil || len(scan.Frames) != 7 {
		t.Fatalf("C frames %d: %v", len(scan.Frames), err)
	}
	next := srv.node.Identity()
	p, ok := scan.Frames[6].Record.Payload.(record.LifetimeReport)
	if !ok || p.Old != old || p.Successor.Incarnation != next.Incarnation || p.Last == nil || *p.Last != scan.Frames[5].Ref {
		t.Fatal("wrong predecessor or successor in C's report")
	}
	if got, known := r.Authorizer().Expected(stream.Origin); !known || got != old {
		t.Fatalf("A changed its pin despite missing acknowledgement: %+v", got)
	}
	desc, err := r.Authorizer().Advertise()
	if err != nil {
		t.Fatal(err)
	}
	previous := next
	previous.Incarnation = old.Incarnation
	if !errors.Is(r.Open(previous, uuidN(186), desc), normalnode.ErrNotReady) ||
		!errors.Is(r.Open(next, uuidN(187), desc), normalnode.ErrNotReady) {
		t.Fatal("A failed to keep both launches excluded")
	}
}
