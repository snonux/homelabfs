package promise

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// TestProcessEndThenPowerCut ends the process at every operation of a write,
// lets the next process answer, and only then cuts the power. What the next
// process showed or answered must still be there.
func TestProcessEndThenPowerCut(t *testing.T) {
	ctx := context.Background()
	pred := authority(4, vol1, vol2)
	loss := lossFrame(t, id(0x77), "", pred)
	p := promiseFor(t, pred, 7, 6, 6, 1)
	counter := noGrants()
	counter.set(vol1, id(0x50), 9, 9)
	counter.set(vol2, id(0x51), 9, 9)
	for name, w := range map[string]struct {
		grants *grants
		// write is the call that is cut; its answer is for the message.
		write func(*Store) (string, error)
		floor uint64
		want  error // what Closed(pred) says from the acknowledgement on
	}{
		"promise": {noGrants(), func(s *Store) (string, error) {
			r, err := s.Promise(ctx, pred, p, nil)
			return r.Outcome.String(), err
		}, 6, ErrClosed},
		// openReady writes the counter files.
		"counter floor": {counter, func(*Store) (string, error) { return "", nil }, 9, ErrClosed},
		"retirement":    {noGrants(), func(s *Store) (string, error) { return "", s.Retire(ctx, pred, loss) }, 0, ErrRetired},
	} {
		t.Run(name, func(t *testing.T) {
			for _, mode := range lossModes {
				inDoubt := 0 // runs in which the next process found more than was synced
				for at := 1; ; at++ {
					where := fmt.Sprintf("loss mode %d, end at %d", mode, at)
					disk := &crashFS{Simulator: newSim(t, mode, uint64(at)), endOnly: true, at: at}
					firstProcess(disk, w.grants, w.write)
					ended := disk.fired
					disk.at, disk.fired = 0, false

					s, err := Open(ctx, disk, cfg)
					if err != nil {
						t.Fatalf("%s: %v", where, err)
					}
					shown, retired := map[Lineage]uint64{}, map[Lineage]bool{}
					for _, l := range []Lineage{{cluster1, gen1, vol1}, {cluster1, gen1, vol2}} {
						f, err := s.Floor(l)
						if err != nil {
							t.Fatalf("%s: %v", where, err)
						}
						shown[l], _ = f.Effective()
						_, retired[l] = s.Retired(l)
						if shown[l] != 0 || retired[l] {
							inDoubt++
						}
					}
					disk.Crash() // the second process only looked
					s = openReady(t, disk, noGrants(), vol1, vol2)
					for l := range shown {
						if e, _ := effective(t, s, l.Volume); e < shown[l] {
							t.Fatalf("%s: floor %d was shown, after the power cut it is %d", where, shown[l], e)
						}
						if _, ok := s.Retired(l); retired[l] && !ok {
							t.Fatalf("%s: the retirement that was shown is gone", where)
						}
					}

					// The third process answers, then the power goes.
					s = openReady(t, disk, w.grants, vol1, vol2)
					answer, err := w.write(s)
					if err != nil {
						t.Fatalf("%s: %v", where, err)
					}
					disk.Crash()
					s = openReady(t, disk, noGrants(), vol1, vol2)
					if err := s.Closed(pred); !errors.Is(err, w.want) {
						t.Fatalf("%s: %q was answered, after the power cut the old authority is: %v", where, answer, err)
					}
					if e, _ := effective(t, s, vol1); e != w.floor {
						t.Fatalf("%s: floor %d", where, e)
					}
					if !ended {
						break
					}
				}
				if inDoubt == 0 {
					t.Fatal("no run left an entry in doubt")
				}
			}
		})
	}
}

// TestAnswerThenPowerCut is the shortest case: DUPLICATE is answered for a
// promise whose writer ended between the rename and the directory sync.
func TestAnswerThenPowerCut(t *testing.T) {
	pred := authority(4, vol1)
	p := promiseFor(t, pred, 7, 6, 6, 1)
	disk := &renameEnds{Simulator: newSim(t, vfs.Lose, 1)}
	s := openReady(t, disk, noGrants(), vol1)
	disk.armed = true
	if _, err := s.Promise(context.Background(), pred, p, nil); !errors.Is(err, ErrFailed) {
		t.Fatalf("the writer did not end: %v", err)
	}
	disk.armed = false
	mustPromise(t, openReady(t, disk, noGrants(), vol1), pred, p, nil, Duplicate)
	disk.Crash()
	s = openReady(t, disk, noGrants(), vol1)
	if err := s.Closed(pred); !errors.Is(err, ErrClosed) {
		t.Fatalf("DUPLICATE was answered, after the power cut the old authority is: %v", err)
	}
}

// renameEnds fails every directory sync after the first rename.
type renameEnds struct {
	*vfs.Simulator
	armed, renamed bool
}

func (d *renameEnds) Rename(ctx context.Context, from, to string) error {
	d.renamed = true
	return d.Simulator.Rename(ctx, from, to)
}

func (d *renameEnds) SyncDir(ctx context.Context, name string) error {
	if d.armed && d.renamed {
		return errCrash
	}
	return d.Simulator.SyncDir(ctx, name)
}

func firstProcess(disk *crashFS, g *grants, write func(*Store) (string, error)) {
	ctx := context.Background()
	s, err := Open(ctx, disk, cfg)
	if err != nil {
		return
	}
	for _, v := range [][16]byte{vol1, vol2} {
		if _, err := s.Startup(ctx, Lineage{cluster1, gen1, v}, nil, g); err != nil {
			return
		}
	}
	_, _ = write(s)
}

// syncRefused fails the directory sync of one name.
type syncRefused struct {
	*vfs.Simulator
	dir string
	hit bool
}

func (d *syncRefused) SyncDir(ctx context.Context, name string) error {
	if name == d.dir {
		d.hit = true
		return errCrash
	}
	return d.Simulator.SyncDir(ctx, name)
}

// TestOpenRefusesWithoutSync: a directory that cannot be synced refuses the
// store, whatever level it is on. A tree that does not exist needs no sync.
func TestOpenRefusesWithoutSync(t *testing.T) {
	sim := newSim(t, vfs.Lose, 1)
	pred := authority(4, vol1, vol2)
	mustPromise(t, openReady(t, sim, noGrants(), vol1, vol2), pred, promiseFor(t, pred, 7, 6, 6, 1), nil, Accepted)
	l := Lineage{cluster1, gen1, vol2}
	for _, dir := range []string{storeRoot, storeRoot + "/" + cluster1.String(), storeRoot + "/" + cluster1.String() + "/" + gen1.String(), lineageDir(l)} {
		disk := &syncRefused{Simulator: sim, dir: dir}
		if s, err := Open(context.Background(), disk, cfg); s != nil || !errors.Is(err, errCrash) || !disk.hit {
			t.Errorf("%s: store %v, error %v", dir, s != nil, err)
		}
	}
	if _, err := Open(context.Background(), sim, cfg); err != nil {
		t.Fatalf("the refusal changed something: %v", err)
	}
	empty := newSim(t, vfs.Lose, 1)
	if _, err := Open(context.Background(), empty, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := empty.Stat(context.Background(), storeRoot); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Open made the tree: %v", err)
	}
}
