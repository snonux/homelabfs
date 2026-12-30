package normalnode

// Reports of three nodes that live, over TCP on the loopback, with their catch-up and its copies open (task ad5, T8).

import (
	"context"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// reporterAt is node m of c for an attempt, as Node.reportFor makes it once the node has stopped.
func (c *catchUpWorld) reporterAt(m int, p record.TransitionPromise) *nodeReport {
	c.w.t.Helper()
	svc, self := c.svc[m], c.w.nodes[m].launch
	n := &Node{repl: svc.repl, journal: svc.journals.backend}
	n.catchUp.Store(svc)
	control, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		c.w.t.Fatal(err)
	}
	return &nodeReport{authority: c.w.authority, promise: p, self: self, current: svc.roles.Journal, lifetimes: []record.Launch{self},
		journals: svc.journals, seals: reportSeals{control, p.Transition},
		look: func(ctx context.Context) planDisk { return n.planDisk(ctx, c.w.authority, p.PredecessorAuthority) }, now: time.Now}
}

func TestThreeLivingNodesReportAndKeepEachOther(t *testing.T) {
	c := newCatchUpWorld(t, 63)
	c.openAll()
	for m := range c.w.nodes {
		c.write(m, 3+m)
	}
	c.until("every frame everywhere", func() bool {
		for m := range c.w.nodes {
			for to := range c.w.nodes {
				if m != to && c.through(m, to) < uint64(3+m) {
					return false
				}
			}
		}
		return true
	})
	p := attemptOver(t, c.w.authority)
	var makers [roles]*nodeReport
	var sets [roles]survey.Set
	for m := range c.w.nodes {
		makers[m] = c.reporterAt(m, p)
		out, err := makers[m].seal(t.Context())
		if err != nil {
			t.Fatalf("node %d: %v", m, err)
		}
		if through, ok := out.Set.Through(c.own(m).Stream()); !ok || through < uint64(3+m) || out.Set.Unknown() || out.Set.Records[0].LostRAM {
			t.Fatalf("node %d: up to %d, %+v", m, through, out.Set.Records)
		}
		sets[m] = out.Set
	}
	for m := range makers {
		for k, s := range sets {
			var first []record.NormalRef
			for range 2 {
				got, err := makers[m].forward(t.Context(), s.Frames)
				if err != nil {
					t.Fatalf("node %d, report of %d: %v", m, k, err)
				}
				if first == nil {
					first = got.Refs
				}
				if !slices.Equal(got.Refs, first) {
					t.Fatalf("node %d keeps the report of %d twice", m, k)
				}
				// What the reporter wrote last can be a receiver checkpoint that no copy has yet; its work is everywhere.
				for _, ref := range got.Lacks {
					if ref.Stream != c.own(k).Stream() || ref.Sequence <= uint64(3+k) {
						t.Fatalf("node %d lacks %+v of %d", m, ref, k)
					}
				}
			}
		}
	}
}
