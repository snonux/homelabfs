package takeover

// What the tests of C3 need that cannot be in this package, as internal/recovery/exclusion imports it.

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Stage is a world whose controllers have the C3 that a test makes for them.
type Stage struct {
	*world
	Authority record.NormalAuthority
}

const (
	AtC4                = atC4
	NodeA, NodeB, NodeC = nodeA, nodeB, nodeC
	LifeA, LifeB, LifeC = lifeA, lifeB, lifeC
)

func IDOf(n byte) record.UUID                { return id(n) }
func LaunchOf(node, life byte) record.Launch { return launch(node, life) }

// NewStage begins with nothing broken but A.
func NewStage(t *testing.T, excludes func(self record.Launch, disk *vfstest.Cut, asks *participant.AskStore) *Exclusion) *Stage {
	t.Helper()
	w := closing(t)
	w.excludes = func(s *seat) *Exclusion { return excludes(s.self, s.disk, s.asks) }
	return &Stage{world: w, Authority: w.authority}
}

// Seat is a controller on the stage.
type Seat struct{ *seat }

func NewStageDisk(t *testing.T, seed uint64) *vfstest.Cut {
	t.Helper()
	return newDisk(t, seed, vfs.Tear, vfs.Random)
}

// Sit starts the daemon launch self at its node.
func (g *Stage) Sit(self record.Launch, disk *vfstest.Cut) Seat {
	g.t.Helper()
	g.nodes[self.Node].facts.By = self
	return Seat{g.sit(self, disk)}
}

// Tells makes a node say that these launches had something under the authority.
func (g *Stage) Tells(node record.UUID, launches ...record.Launch) {
	g.nodes[node].facts.Launches = launches
}

// TellsBehindD1 is Tells once the node is asked to stop, as of a session that began behind the look of D1.
func (g *Stage) TellsBehindD1(node record.UUID, launches ...record.Launch) {
	g.nodes[node].onAsk = func(participant.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.Tells(node, launches...)
	}
}

// Stopped is how many nodes gave an answer to an attempt, and so serve nothing any more.
func (g *Stage) Stopped() (n int) {
	for _, x := range g.nodes {
		if len(x.facts.Answered) > 0 {
			n++
		}
	}
	return n
}

// Begin gives the command, which takes the place of the attempts before.
func (s Seat) Begin(before ...record.UUID) (*Attempt, error) {
	cmd := s.w.command()
	cmd.Supersedes = before
	return s.Start(s.w.t.Context(), cmd)
}

// BeginRecorded is Begin by an operator who knows that the broker recorded the stop of each earlier guest.
func (s Seat) BeginRecorded() (*Attempt, error) {
	cmd := s.w.command()
	cmd.StopsRecorded = true
	return s.Start(s.w.t.Context(), cmd)
}

func (s Seat) Run(a *Attempt) string    { s.w.t.Helper(); return s.run(a) }
func (s Seat) Waits(a *Attempt) string  { s.w.t.Helper(); return s.waits(a) }
func (s Seat) Detail(a *Attempt) string { return a.detail }
func (s Seat) Close()                   { _ = s.asks.Close() }

// Fenced are the launches with a record for each right and view, by whether an attestation closed them.
func (s Seat) Fenced(t *testing.T, a *Attempt) map[record.Launch]bool {
	t.Helper()
	out := map[record.Launch]bool{}
	for k, c := range s.closedBy(t, a) {
		if way, ok := out[k.Launch]; ok && way != (c.Method == fence.Fenced) {
			t.Fatalf("%v is closed in two ways", k.Launch)
		}
		out[k.Launch] = c.Method == fence.Fenced
	}
	return out
}

// Intents are all digests that the INTENTs of C3 at A name, as they are on the disk.
func Intents(ctx context.Context, disk *vfstest.Cut, attempt record.UUID, by record.Launch) (out []record.Hash, err error) {
	store, err := transition.NewStore(disk, id(theCluster))
	if err != nil {
		return nil, err
	}
	log, err := store.Load(ctx, attempt, by)
	if err != nil {
		return nil, err
	}
	for _, r := range log.Records() {
		if r.Step == codeC3 && r.Type == transition.TypeIntent {
			for _, e := range r.Evidence {
				out = append(out, e.Digest)
			}
		}
	}
	return out, nil
}
