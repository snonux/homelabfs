package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9d5 slice 6a over simulated disks.

// powerCut lets left more changes through and then fails every one.
type powerCut struct {
	segment.Backend
	left int
}

var errPower = errors.New("power cut")

func (p *powerCut) step() error {
	if p.left--; p.left < 0 {
		return errPower
	}
	return nil
}

func (p *powerCut) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag&os.O_CREATE != 0 {
		if err := p.step(); err != nil {
			return nil, err
		}
	}
	f, err := p.Backend.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return cutFile{f, p}, nil
}

func (p *powerCut) SyncDir(ctx context.Context, name string) error {
	if err := p.step(); err != nil {
		return err
	}
	return p.Backend.SyncDir(ctx, name)
}

type cutFile struct {
	vfs.File
	p *powerCut
}

func (f cutFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f cutFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	if err := f.p.step(); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, b, off)
}

func (f cutFile) Sync(ctx context.Context) error {
	if err := f.p.step(); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

// A power cut at each step of the first frame's append, with every kind of loss.
// A new authority is taken only if no file is left. The same authority is
// refused only if a file is left that does not show it: finding M3.
func TestR9d56aPowerCutInTheFirstFrame(t *testing.T) {
	c, ofA, ofC := written(t, 6200)
	next := successor(6200, c.authority)
	grant, grantBytes := frameOn(t, ofA, record.NormalGrantKind)
	fragment, fragmentBytes := frameOn(t, ofC, record.NormalFragmentKind)
	tally := map[string]int{}
	for _, first := range [][2]string{{grant, grantBytes}, {fragment, fragmentBytes}} {
		ref, err := record.NormalReference([]byte(first[1]))
		if err != nil || ref.Sequence != 1 {
			t.Fatal(ref, err)
		}
		for left := range 6 {
			for seed := range uint64(64) {
				disk, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
				if err != nil {
					t.Fatal(err)
				}
				if err := makeOriginDirectory(t.Context(), disk, ref.Stream); err != nil {
					t.Fatal(err)
				}
				cut := &powerCut{Backend: disk, left: 1 << 20}
				src, err := segment.OpenRollingOriginSource(t.Context(), cut, ref.Stream, segment.OriginLimits{})
				if err != nil {
					t.Fatal(err)
				}
				cut.left = left
				_, werr := src.Append(t.Context(), []byte(first[1]))
				disk.Crash()
				state := "no file"
				for name, data := range diskFiles(t, disk) {
					if name[len(name)-1] == '/' {
						continue
					}
					if state = "damaged"; data == first[1] {
						state = "whole"
					}
				}
				same, other := CheckEarlierData(t.Context(), disk, c.authority), CheckEarlierData(t.Context(), disk, next)
				if werr == nil && state != "whole" {
					t.Fatalf("a synced frame is %s", state)
				}
				if errors.Is(other, ErrEarlierData) != (state != "no file") || errors.Is(same, ErrEarlierData) != (state == "damaged") {
					t.Fatalf("step %d, seed %d, %s: same %v; other %v", left, seed, state, same, other)
				}
				if state == "damaged" && tally[state] == 0 {
					t.Logf("the same authority after a power cut: %v", same)
				}
				tally[state]++
			}
		}
	}
	t.Logf("%v", tally)
	if tally["no file"] == 0 || tally["damaged"] == 0 || tally["whole"] == 0 {
		t.Fatal("a case is missing")
	}
}

// onceBad fails the first open of one directory, as a process without free
// descriptors does.
type onceBad struct {
	segment.Backend
	name string
	done bool
}

func (o *onceBad) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if name == o.name && !o.done {
		o.done = true
		return nil, syscall.EMFILE
	}
	return o.Backend.OpenDir(ctx, name)
}

// Finding M4: a passing read error on a volume that was never written is kept as
// the verdict for as long as the process lives. This test only shows it.
func TestR9d56aPassingErrorIsKept(t *testing.T) {
	c, _, ofC := written(t, 6201)
	fragment, _ := frameOn(t, ofC, record.NormalFragmentKind)
	disk := diskWith(t, map[string]string{path.Dir(fragment) + "/": ""})
	// a node always has its Replication; this one has no roles, and so no runs whose install looks itself
	n := &Node{repl: &Replication{}, journal: &onceBad{Backend: disk, name: "origin-v3"}}
	next := successor(6201, c.authority)
	first, second := n.refuseEarlierData(t.Context(), next), n.refuseEarlierData(t.Context(), next)
	t.Logf("first: %v", first)
	t.Logf("second, on a healthy empty disk: %v", second)
	if !errors.Is(first, ErrEarlierData) {
		t.Fatal(first)
	}
	if err := CheckEarlierData(t.Context(), n.journal, next); err != nil {
		t.Fatal(err)
	}
}
