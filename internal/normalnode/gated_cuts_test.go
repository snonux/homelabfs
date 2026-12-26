package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

type inventoryDisk struct {
	segment.Backend
	reads atomic.Int64
	fail  atomic.Bool
}

func (d *inventoryDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if strings.HasSuffix(name, "/CURRENT") {
		d.reads.Add(1)
		if d.fail.Load() {
			return nil, errInjected
		}
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

func TestGatedInventoryReadsCutsOnce(t *testing.T) {
	d := &inventoryDisk{}
	c := newCatchUpWorldWith(t, 9037, CatchUpOptions{Interval: time.Millisecond}, catchUpLimits, func(c *catchUpWorld) {
		j := c.w.nodes[roleA].r.roles.cfg.Journals.(*SharedJournals)
		d.Backend, j.backend = j.backend, d
	})
	c.openAll()
	c.write(roleB, 2)
	c.write(roleC, 3)
	c.until("two copies at A", func() bool { return c.through(roleB, roleA) >= 2 && c.through(roleC, roleA) >= 3 })
	s := c.svc[roleA]
	n := &Node{repl: s.repl}
	n.catchUp.Store(s)
	ctx, release, err := s.repl.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	d.reads.Store(0)
	out, err := n.gatedInventory(ctx, c.w.authority)
	if err != nil || len(out) < 2 || d.reads.Load() != 1 {
		t.Fatalf("%d sources, %d CURRENT opens: %v", len(out), d.reads.Load(), err)
	}
	d.fail.Store(true)
	out, err = n.gatedInventory(ctx, c.w.authority)
	if len(out) != 0 || !errors.Is(err, ErrCopyUnknown) || !errors.Is(err, errInjected) {
		t.Fatalf("unreadable cuts yielded %d entries: %v", len(out), err)
	}
}

func TestGatedCoveredEnds(t *testing.T) {
	w := newCoveredWorld(t, 9038)
	r := w.c.current()
	src, err := r.receiver.Copy(w.covered.Stream)
	if err != nil {
		t.Fatal(err)
	}
	copyC := []CheckpointStream{{Stream: w.covered.Stream, Source: src}}
	end := record.SourceCut{Stream: w.covered.Stream, Anchor: 1, Through: w.covered.Sequence, Last: &w.covered}
	check := func(out []CheckpointStream, cut record.SourceCut) error {
		return w.c.checkCoveredCopies(t.Context(), r, w.authority, out, []record.SourceCut{cut})
	}
	if err := check(copyC, end); err != nil {
		t.Fatal(err)
	}
	if check(nil, end) == nil || check(nil, record.SourceCut{Stream: end.Stream, Anchor: 1}) == nil {
		t.Fatal("omitted a covered stream")
	}
	if check([]CheckpointStream{{Stream: end.Stream, Source: r.own}}, end) == nil {
		t.Fatal("copy changed during survey")
	}
	ahead := w.covered
	ahead.Sequence = r.receiver.Status(end.Stream).Through + 1
	if check(copyC, record.SourceCut{Stream: end.Stream, Anchor: 1, Through: ahead.Sequence, Last: &ahead}) == nil {
		t.Fatal("covered end is beyond the durable copy")
	}
	other := w.covered
	other.SHA256[0] ^= 1
	end.Last = &other
	if check(copyC, end) == nil {
		t.Fatal("another hash at the covered end")
	}
}
