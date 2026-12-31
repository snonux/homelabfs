//go:build linux

package daemoncli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Review of 9d5: node A writes checkpoints without a pause, one for each few changes. So each
// step of a return meets a pass at some point of it, and A's floor is as high as it can be. C
// stops at each step of a write, with few or no changes since it came back, and every change
// that a client was told of is there each time.
func TestReviewGoesOnBesideConstantCheckpoints(t *testing.T) {
	for _, slots := range []uint64{1, 5} {
		t.Run(fmt.Sprint("every ", slots), func(t *testing.T) {
			plain := labRetireOptions().checkpoints
			busy := func(o *normalnode.ClientCheckpoints) { plain(o); o.Interval, o.Slots = time.Millisecond, slots }
			x, m, o, c := cutLabFor(t, func(o *serveOptions) { o.checkpoints, o.timeout = busy, defaultServeOptions.timeout }, withLabGoesOn)
			o.checkpoints, o.timeout, x.limit = busy, defaultServeOptions.timeout, 2*time.Minute
			file := x.create(0, "file")
			want := x.turns(file, 0, 12)
			for i := range 18 {
				if n := i % 3; n != 0 {
					want = x.turns(file, i%10, n*3)
				}
				kinds := []uint16{record.NormalFragmentKind, record.NormalChoiceKind, record.NormalResultKind, record.NormalBarrierKind}
				kind, behind := kinds[i%4], i/4%2 == 1
				if i%7 == 6 {
					x.reviewGone()
				} else {
					during := fmt.Sprintf("round %d, during%c ", i%10, 'a'+i) // as long as the others
					c.again(kind, behind)
					x.endAt(c, i%2*2, 7, x.writeArgs(file, during))
					if kind == record.NormalResultKind || kind == record.NormalBarrierKind || kind == record.NormalChoiceKind && behind {
						want = during
					}
				}
				if i%2 == 1 {
					reviewPartial(t, x, i%4*20)
				}
				x.back(m, c.of(o), 8+i)
				x.backServes(i+1, file, want)
				time.Sleep(time.Duration(i%4) * 50 * time.Millisecond)
			}
			t.Logf("%+v", x.checkpoints(0))
		})
	}
}

// reviewPartial is a power cut while C wrote the next frame of its journal: the first n bytes of
// it are there.
func reviewPartial(t *testing.T, x *labMounts, n int) {
	t.Helper()
	last, at := "", uint64(0)
	err := filepath.WalkDir(filepath.Join(x.configs[2].ControlDir, "normal-journal"), func(p string, d fs.DirEntry, err error) error {
		if m, frame := segment.FrameNumber(filepath.Base(p)); err == nil && !d.IsDir() && frame && strings.HasSuffix(p, ".hfsn") && m > at {
			last, at = p, m
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(last)
	if err == nil {
		err = os.WriteFile(filepath.Join(filepath.Dir(last), fmt.Sprintf("s%020d.hfsn", at+1)), raw[:n], 0o600)
	}
	if err == nil {
		err = os.Remove(filepath.Join(x.configs[2].ControlDir, endsFile)) // no clean stop
	}
	if err != nil {
		t.Fatal(err)
	}
}

// Review of 9d5: B is away from before C's first stop on. A has a copy of its stream, so the
// checkpoints and the floor go on, and C comes back twice.
func TestReviewGoesOnReturnsWithoutB(t *testing.T) {
	x, m, o, c := goesOnLab(t)
	file := x.create(0, "file")
	x.turns(file, 0, 40)
	x.await("a checkpoint", func() bool { return x.checkpoints(0).ProvenCut > 0 })
	x.stopOne(1)
	for i := range 2 {
		x.turns(file, 1, 70)
		during := fmt.Sprintf("round %d, during!", i)
		c.again(record.NormalFragmentKind, i == 1)
		x.endAt(c, 0, 7, x.writeArgs(file, during))
		x.back(m, c.of(o), 8+i)
		x.await("C's return", func() bool {
			return x.serves[2].node.Replication().Ready() == nil && strings.Contains(x.logs[2].String(), "lab NFS export ready")
		})
		x.again("A's client", func() bool {
			x.rpc[0].xid += uint32(1000 * (i + 1))
			got, ok := x.tryRead(0, file)
			return ok && x.same(got, "round 1, turn 069")
		})
		x.dial(2)
		x.rpc[2].xid += uint32(1000 * (i + 1))
	}
	x.turns(file, 2, 70)
	x.await("a checkpoint of the last turns", func() bool { return x.checkpoints(0).ProvenCut >= 150 }) // 0 between a checkpoint and its proof
}
