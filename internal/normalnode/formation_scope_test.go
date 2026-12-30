package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// lookedContext does what at the n-th look of a step at its context.
type lookedContext struct {
	context.Context
	n    int
	what func()
}

func (c *lookedContext) Err() error {
	if c.n--; c.n == 0 {
		c.what()
	}
	return c.Context.Err()
}

// orderedGroup is three nodes with promises, prepared, and with the votes of B and C at A.
func orderedGroup(t *testing.T) (*formationGroup, FormationCommit) {
	t.Helper()
	g := newFormationGroup(t, true)
	for _, n := range g.nodes {
		root, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := n.startPromises(t.Context(), "", id(1), &PromiseOptions{Generation: id(11), Grants: &noGrant{}, root: root}); err != nil {
			t.Fatal(err)
		}
		if err := n.promiseStartup(t.Context(), g.authority); err != nil {
			t.Fatal(err)
		}
	}
	c := g.prepared(92)
	g.announce(c.Manifest, fB, fC)
	return g, c
}

// A promises the end of the authority at any point of its commit that looks at the context, before and behind the record: it
// does not tell that it serves. Only a promise that comes when it has told so finds it told, and then its right is gone.
func TestAPromiseWithinTheOrderedCommit(t *testing.T) {
	for at := 1; ; at++ {
		g, c := orderedGroup(t)
		a, promised := g.nodes[fA], false
		ctx := &lookedContext{Context: t.Context(), n: at}
		ctx.what = func() {
			promised = true
			if r, err := a.Promises().Promise(t.Context(), g.authority, ptPromise(id(90), g.authority, 2), nil); err != nil || r.Outcome != promise.Accepted {
				t.Fatal(r, err)
			}
		}
		err := (RestartSessions{Node: a}).CommitFormation(ctx, c, reviewVoteLinks(t, g, fA, c.Manifest))
		_, recorded := os.Stat(filepath.Join(a.formation.dir, committedName))
		t.Logf("at %d: promised %v, record %v: %v", at, promised, recorded == nil, err)
		if errors.Is(err, ErrCommittedNotSent) { // it had told that it serves, and promised while it sent its votes
			if at < 3 || recorded != nil || a.Replication().Ready() == nil {
				t.Fatalf("at %d: %v, %v", at, err, recorded)
			}
			return
		}
		if s, known := a.readiness.Status(g.authority.Closure); !promised || err == nil || known {
			t.Fatalf("at %d: %+v, %v", at, s, err)
		}
	}
}

// attemptsReader also tells of reservations, as a coord.Client does.
type attemptsReader struct {
	*reviewOrderedReader
	attempt record.UUID // reserved, if any
	fails   error
}

func (r attemptsReader) GetReservation(context.Context, record.UUID) (coord.ReservationRecord, error) {
	if r.fails != nil {
		return coord.ReservationRecord{}, r.fails
	}
	if !r.attempt.Valid() {
		return coord.ReservationRecord{}, coord.ErrNotFound
	}
	return coord.ReservationRecord{Reservation: coord.Reservation{Attempt: r.attempt}}, nil
}

// The formation counts its own sessions, so the mesh is no hindrance; the return of C stays closed to it. A node that can be
// taken over takes no reader that cannot tell of the grant or of an attempt.
func TestTheScopeOfAFormation(t *testing.T) {
	w := reviewOrderedWorld(t, true)
	w.reader.record.Activation.Attempt = id(51)
	form := func(r ActivationReader) error { return w.CheckFormation(t.Context(), r, w.hash, w.origin) }
	if err := form(w.reader); err != nil {
		t.Fatal(err)
	}
	w.Node.repl.mesh = true
	if err := form(w.reader); err != nil {
		t.Fatalf("with a mesh: %v", err)
	}
	if _, _, ok := w.Candidate(); ok || w.CheckActivation(t.Context(), w.reader, w.hash, w.origin) == nil {
		t.Fatal("the restart of C takes a mesh")
	}
	w.Node.takeover = &takeoverStart{}
	for name, x := range map[string]struct {
		reader ActivationReader
		why    string
	}{
		"activation only":  {w.reader.restartActivations, "neither the grant nor the floor"},
		"no attempts":      {w.reader, "does not tell of attempts"},
		"another attempt":  {attemptsReader{w.reader, id(90), nil}, "has reserved the volume"},
		"etcd fails":       {attemptsReader{w.reader, record.UUID{}, coord.ErrUnavailable}, "read the reservation"},
		"its own attempt":  {attemptsReader{w.reader, id(51), nil}, ""},
		"never an attempt": {attemptsReader{w.reader, record.UUID{}, nil}, ""},
	} {
		if err := form(x.reader); (err == nil) != (x.why == "") || err != nil && !strings.Contains(err.Error(), x.why) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.Node.repl.mesh = false
	if err := w.CheckActivation(t.Context(), w.reader.restartActivations, w.hash, w.origin); err == nil || !strings.Contains(err.Error(), "neither the grant") {
		t.Errorf("the restart check with a reader for simulations: %v", err)
	}
}
