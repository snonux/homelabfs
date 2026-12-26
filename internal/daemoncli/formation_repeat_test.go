package daemoncli

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Drive the vote steps manually, keeping the real listeners, carrier and
// dial loops. In particular keep C from committing until its first session
// with A has closed, so A's successful send cannot help it any more.
func repeatGroup(t *testing.T) (*serveCluster, *orderedPointer, record.NormalAuthority) {
	t.Helper()
	s := newServeCluster(t)
	opts := defaultServeOptions
	pointer := new(orderedPointer)
	opts.grants, opts.activations = noGrants{}, pointer
	opts.tick, opts.timeout = 20*time.Millisecond, 4*time.Second
	opts.restartPort = freePort(t)
	for opts.restartPort == s.configs[0].AllOriginPort {
		opts.restartPort = freePort(t)
	}
	opts.replicaBoot = func() string { return fmt.Sprintf("%032x", 7) }
	for i, c := range s.configs {
		restartKeys(&c)
		c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
		s.configs[i] = c
		writeAllOrigin(t, configName(c), c)
	}
	s.start(opts)
	a := s.install(0, 1)
	pointer.value.Store(&passPeer{a: a})
	s.await("three installed", func() bool {
		for _, srv := range s.serves {
			if !srv.node.Replication().Installed() {
				return false
			}
		}
		return true
	})
	return s, pointer, a
}

func repeatedDecisions(t *testing.T, s *serveCluster, a record.NormalAuthority) []*firstFormation {
	t.Helper()
	var atts []normalnode.FormationAttestation
	for _, srv := range s.serves {
		att, err := srv.node.FormationAttest(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		atts = append(atts, att)
	}
	m, err := normalnode.NewFormationManifest(uuidN(77), a, atts)
	if err != nil {
		t.Fatal(err)
	}
	c := normalnode.FormationCommit{Manifest: m}
	for _, srv := range s.serves {
		r, err := srv.node.FormationPrepare(t.Context(), m)
		if err != nil {
			t.Fatal(err)
		}
		c.Receipts = append(c.Receipts, r)
	}
	var out []*firstFormation
	for i, srv := range s.serves {
		f := &firstFormation{local: atts[i], commit: c, id: m.Formation}
		out = append(out, f)
		if i != 0 {
			s.await("prepared", func() bool {
				f.step(t.Context(), srv)
				return f.announced != (normalnode.FormationLinks{})
			})
		}
	}
	for i := range 2 {
		s.await("commit before disconnect", func() bool {
			out[i].step(t.Context(), s.serves[i])
			return out[i].committed
		})
	}
	return out
}

func TestOrderedFormationRepeatAfterSuccessfulSend(t *testing.T) {
	s, pointer, a := repeatGroup(t)
	f := repeatedDecisions(t, s, a)
	ctx := t.Context()
	c := s.serves[2].node
	reviewReplaceFirstSession(t, s, f[2].local.Member)
	s.await("new C session", func() bool {
		links, ok := (normalnode.RestartSessions{Node: c}).FormationLinks(f[2].commit.Manifest)
		return ok && links != f[2].announced
	})
	check := func() {
		t.Helper()
		if err := c.FormationCommit(ctx, f[2].commit); !errors.Is(err, normalnode.ErrNotFormable) {
			t.Fatalf("committed on lost or unconfirmed vote: %v", err)
		}
	}
	f[0].step(ctx, s.serves[0]) // no replacement PREPARED yet
	check()
	f[2].step(ctx, s.serves[2])
	before := f[0].sent
	pointer.value.Store(nil)
	f[0].step(ctx, s.serves[0])
	if f[0].sent != before {
		t.Fatal("sent despite coordination loss")
	}
	check()
	pointer.value.Store(&passPeer{a: a})
	s.await("C got another COMMITTED", func() bool {
		f[0].step(ctx, s.serves[0])
		f[2].step(ctx, s.serves[2])
		return f[2].committed && f[0].sent != before && s.allReady()
	})
}
