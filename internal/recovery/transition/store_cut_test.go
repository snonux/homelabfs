package transition

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// cutDisk loses its power before the n-th operation that changes it.
type cutDisk struct {
	*vfs.Simulator
	n, at int
}

func (d *cutDisk) step() error {
	if d.n++; d.at == 0 || d.n < d.at {
		return nil
	}
	if d.n == d.at {
		d.Crash()
	}
	return errCrash
}

func (d *cutDisk) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.Mkdir(ctx, name, mode)
}

func (d *cutDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

func (d *cutDisk) Rename(ctx context.Context, from, to string) error {
	if err := d.step(); err != nil {
		return err
	}
	return d.Simulator.Rename(ctx, from, to)
}

func (d *cutDisk) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag != 0 {
		if err := d.step(); err != nil {
			return nil, err
		}
	}
	f, err := d.Simulator.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return cutFile{f, d}, nil
}

type cutFile struct {
	vfs.File
	d *cutDisk
}

func (f cutFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f cutFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.d.step(); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f cutFile) Sync(ctx context.Context) error {
	if err := f.d.step(); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}

// A power cut at any operation of an attempt's records leaves logs that can be read, so the next
// attempt over the volume can take its place. The disk may keep a new name and lose its bytes.
func TestPowerCutLeavesTheVolumeToTheNextAttempt(t *testing.T) {
	next := fill[record.UUID](0x21)
	for _, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random} {
		for at := 1; ; at++ {
			name := fmt.Sprintf("data %d, operation %d", loss, at)
			sim, err := vfs.NewSimulator(vfs.Config{Seed: uint64(at), DataLoss: loss, NamespaceLoss: vfs.Keep})
			if err != nil {
				t.Fatal(err)
			}
			disk := &cutDisk{Simulator: sim, at: at}
			s, err := NewStore(disk, testCluster)
			if err != nil {
				t.Fatal(err)
			}
			log, err := s.Create(t.Context(), testAttempt, launch1, testHeader(TriggerSequencer))
			if err == nil {
				err = log.commit(t.Context(), Record{Type: TypeIntent, Step: 17})
			}
			if cut := disk.n >= at; cut != errors.Is(err, errCrash) {
				t.Fatalf("%s: %v", name, err)
			}
			done := err == nil
			disk.at = 0
			if s, err = NewStore(disk, testCluster); err != nil {
				t.Fatal(err)
			}
			h := testHeader(TriggerSequencer)
			h.Supersedes = []record.UUID{testAttempt}
			if _, err := s.Create(t.Context(), next, launch2, h); err != nil {
				t.Fatalf("%s: the next attempt: %v", name, err)
			}
			if done {
				break
			}
		}
	}
}
