package daemoncli

import (
	"context"
	"fmt"
	"git.buetow.org/homelabfs/internal/coord"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

type orderedPointer struct{ value atomic.Pointer[passPeer] }

func (p *orderedPointer) GetActivation(ctx context.Context, v record.UUID) (coord.ActivationRecord, error) {
	if peer := p.value.Load(); peer != nil {
		return peer.GetActivation(ctx, v)
	}
	return coord.ActivationRecord{}, coord.ErrUnavailable
}

func orderedThree(t *testing.T, promises bool) (*serveCluster, serveOptions, record.NormalAuthority) {
	t.Helper()
	s := newServeCluster(t)
	for i, c := range s.configs {
		restartKeys(&c)
		if promises {
			c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
		}
		s.configs[i] = c
		writeAllOrigin(t, configName(c), c)
	}
	opts := defaultServeOptions
	pointer := new(orderedPointer)
	if promises {
		opts.grants = noGrants{}
		opts.activations = pointer
	}
	opts.tick, opts.timeout = 20*time.Millisecond, 3*time.Second
	opts.restartPort = freePort(t)
	for opts.restartPort == s.configs[0].AllOriginPort {
		opts.restartPort = freePort(t)
	}
	opts.replicaBoot = func() string { return fmt.Sprintf("%032x", 7) }
	s.start(opts)
	a := s.install(0, 1)
	pointer.value.Store(&passPeer{a: a})
	s.await("authority on all three", func() bool {
		for _, serve := range s.serves {
			if !serve.node.Replication().Installed() {
				return false
			}
		}
		return true
	})
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	// Model initial formation only. Never inject readiness for the restart.
	for _, serve := range s.serves {
		if err := serve.node.Replication().ReportReadiness(h, recovery.Status{Closure: a.Closure, Phase: recovery.Serving}); err != nil {
			t.Fatal(err)
		}
	}
	s.await("three daemons ready", s.allReady)
	// With readiness gating A can serve remote origins while B is down.
	// Its own origin is built only when A also sees the A-B session READY.
	s.await("owner origin ready", func() bool { return s.serves[0].node.Replication().OwnerOriginReady() == nil })
	for _, serve := range s.serves {
		if _, err := serve.node.Replication().Origin(); err != nil {
			t.Fatal(err)
		}
	}
	return s, opts, a
}

func TestOrderedSessionThreeDaemons(t *testing.T) {
	s, opts, a := orderedThree(t, false)
	old := s.serves[2].node.Identity()
	s.stopOne(2)
	r := s.serves[0].node.Replication()
	s.await("old session drained", func() bool { _, ok := r.SessionWith(old.Node); return !ok })
	opts.restart = true
	opts.activations = &passPeer{a: a} // coordination only
	opts.replicaBoot = func() string { return fmt.Sprintf("%032x", 8) }
	s.startOne(2, opts)
	next := s.serves[2].node
	st, known := next.Readiness().Status(a.Closure)
	if !known || st.Phase != recovery.Reconciling || !st.RecoveryReady || st.Readiness().ServingReady {
		t.Fatalf("successor status %+v: %s", st, s.logs[2].String())
	}
	descriptor, err := r.Authorizer().Advertise()
	if err != nil {
		t.Fatal(err)
	}
	if r.Open(old, uuidN(101), descriptor) == nil || r.Open(next.Identity(), uuidN(102), descriptor) == nil {
		t.Fatal("ordinary session opened during exclusion")
	}
}

func TestOrderedSessionOptionScope(t *testing.T) {
	s := newServeCluster(t)
	c := s.configs[0]
	for _, port := range []int{-1, 65536, c.AllOriginPort, 1} {
		if checkRestartPort(c, serveOptions{restartPort: port}) == nil {
			t.Fatalf("accepted %d without readiness", port)
		}
	}
	restartKeys(&c)
	c.AllOriginClientIO = true
	if checkRestartPort(c, serveOptions{restartPort: 1}) == nil {
		t.Fatal("client path")
	}
}
