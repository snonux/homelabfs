package simtest

import (
	"context"
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the last review of the resync on request (hb5, part 5): what the fixes of the second
// one brought.

// watchDisk tells see each change of a directory before it is done. An error of see is its answer.
type watchDisk struct {
	*vfs.Simulator
	see func(op, name string) error
}

func (d *watchDisk) Rename(ctx context.Context, from, to string) error {
	if err := d.see("rename", from); err != nil {
		return err
	}
	return d.Simulator.Rename(ctx, from, to)
}

func (d *watchDisk) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if err := d.see("mkdir", name); err != nil {
		return err
	}
	return d.Simulator.Mkdir(ctx, name, mode)
}

func (d *watchDisk) SyncDir(ctx context.Context, name string) error {
	if err := d.see("syncdir", name); err != nil {
		return err
	}
	return d.Simulator.SyncDir(ctx, name)
}

// The damaged copy is durable at its new place before the empty one takes its name. The directory
// that got it is synced for that. The simulator does not show it: there the new directory depends
// on the whole rename. RED on purpose: only the root of the evidence is synced.
func TestReviewHB5Part5cTheNewPlaceIsSyncedBeforeTheOldNameIsTaken(t *testing.T) {
	t.Parallel()
	f, p, s, _ := badCopy(t, 7920)
	from, to := copyDir(s, false), path.Dir(copyDir(s, true))
	moved, synced, checked := false, false, false
	d := &watchDisk{Simulator: f.disk, see: func(op, name string) error {
		switch {
		case op == "rename" && name == from:
			moved = true
		case moved && op == "syncdir" && name == to:
			synced = true
		case moved && !checked && op == "mkdir" && name == from:
			if checked = true; !synced {
				t.Errorf("the old name is taken, and %s was not synced", to)
			}
		}
		return nil
	}}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	_, good := f.holders(p, -1)
	if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil || !checked {
		t.Fatal(err, checked)
	}
	if !synced {
		t.Error("it was never synced")
	}
}

// Each directory change behind the move fails once in turn. The next try in the same lifetime ends
// the install, and the damaged copy is kept, also over a power cut between both. RED on purpose: a
// failure in mkdirAll of load stops it until a restart.
func TestReviewHB5Part5cEachChangeBehindTheMoveFailsOnce(t *testing.T) {
	t.Parallel()
	for cut, step := range map[bool]int{false: 3, true: 5} {
		for n := 0; n < 40; n += step {
			f, p, s, bad := badCopy(t, 7921)
			moved, lost, left, hit := false, false, n, ""
			d := &watchDisk{Simulator: f.disk, see: func(op, name string) error {
				if op == "rename" && name == copyDir(s, false) {
					moved = true
					return nil
				}
				if !moved || hit != "" || name == receiver.LostRoot || lost {
					lost = lost || moved && name == receiver.LostRoot // a loss that is not noted stops the copy: that is older
					return nil
				}
				if left--; left < 0 {
					hit = op + " " + name
					return &fs.PathError{Op: op, Path: name, Err: syscall.EIO}
				}
				return nil
			}}
			if err := f.tryOpen(d, nil); err != nil {
				t.Fatal(err)
			}
			_, good := f.holders(p, -1)
			if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err == nil {
				if hit != "" {
					continue // a failure that is not the install's
				}
				break
			}
			if cut {
				f.disk.Crash()
				f.mustOpen()
			}
			if _, err := f.r.AdvanceResync(f.ctx, f.resync(p, good)); err != nil {
				t.Errorf("cut %v, change %d, %.20s: no install: %.20s, %v", cut, n, hit, err, errors.Is(err, fs.ErrNotExist))
				continue
			}
			f.disk.Crash()
			f.mustOpen()
			f.copyAside(s, bad)
			f.replay(p)
		}
	}
}

// The root pointer reads or not, at random, while frames come, an install of a later checkpoint
// waits, and the power goes. A checkpoint of the waiting copy never claims more than the older
// installed one covers, while the pointer names that.
func TestReviewHB5Part5cAPointerThatFlips(t *testing.T) {
	t.Parallel()
	ended, stuck := 0, 0
	for seed := range uint64(6) {
		rng := rand.New(rand.NewPCG(seed, 5))
		f, p, next, s := halfInstalled(t, 7930+seed)
		if seed%2 == 0 {
			f.flip(f.stageDir(next) + "/baseline/00000000000000000001.chunk")
		}
		if seed%3 == 0 {
			f.flip(f.rootDir(p) + "/baseline")
		}
		var older, cut uint64
		for _, sc := range p.m.Sources {
			if sc.Stream == s {
				older = sc.Through
			}
		}
		for _, sc := range next.m.Sources {
			if sc.Stream == s {
				cut = sc.Through
			}
		}
		first := f.readFile(f.gated() + "/ROOT")
		odds := 2
		d := &sickDisk{Simulator: f.disk, sick: func(op, name string) bool {
			return op == "read" && strings.HasSuffix(name, "/ROOT") && rng.IntN(4) < odds
		}}
		open := func() {
			for range 50 {
				if f.tryOpen(d, nil) == nil {
					return
				}
			}
			t.Fatal("no open", seed)
		}
		open()
		log := []string{}
		for range 40 {
			switch step := rng.IntN(7); step {
			case 0, 1:
				if fr := f.frames[s]; cut < uint64(len(fr)) {
					_, err := f.r.Ingest(f.ctx, s.Origin, fr[cut+rng.Uint64N(uint64(len(fr))-cut)])
					log = append(log, "ingest "+errText(err))
				}
			case 2:
				_, err := f.r.FinishResync(f.ctx, nil)
				log = append(log, "finish "+errText(err))
			case 3:
				_, err := f.r.MendInstalled(f.ctx, nil)
				log = append(log, "mend "+errText(err))
			case 4:
				odds = rng.IntN(5)
			case 5:
				f.disk.Crash()
				open()
				log = append(log, "crash")
			}
			raw, there := "", true
			if _, err := f.disk.Stat(f.ctx, f.gated()+"/ROOT"); errors.Is(err, fs.ErrNotExist) {
				there = false
			} else {
				raw = string(f.readFile(f.gated() + "/ROOT"))
			}
			n := f.claimed(s)
			if there && raw != string(first) {
				ended++
				break // next is installed
			}
			if n > older {
				t.Fatalf("seed %d: frame %d is claimed, the installed checkpoint ends at %d:\n%s", seed, n, older, strings.Join(log, "\n"))
			}
			if !there {
				stuck++
			}
		}
		// It heals once all reads work, if the later stage is whole.
		if odds = 0; seed%2 == 1 {
			for range 3 {
				_, _ = f.r.FinishResync(f.ctx, nil)
			}
			if at, ok, err := f.r.InstalledCheckpoint(f.ctx); err != nil || !ok || at != next.d {
				t.Errorf("seed %d: %x %v %v\n%s", seed, at, ok, err, strings.Join(log, "\n"))
			}
		}
	}
	t.Log("installs that ended:", ended, "steps without a pointer:", stuck)
}

func errText(err error) string {
	if err == nil {
		return "ok"
	}
	return err.Error()
}

// syncDisk fails the sync of files while bad is set.
type syncDisk struct {
	*sickDisk
	bad bool
}

type syncFile struct {
	vfs.File
	d *syncDisk
}

func (d *syncDisk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := d.sickDisk.Open(ctx, name, flag, mode)
	if err != nil || !d.bad || flag == os.O_RDONLY {
		return f, err // a file that is read keeps its metadata
	}
	return syncFile{f, d}, nil
}

func (f syncFile) Sync(ctx context.Context) error {
	if f.d.bad {
		return syscall.EIO
	}
	return f.File.Sync(ctx)
}

// A frame of a copy whose sync failed. The pointer reads again, so the copy is opened again. What
// is claimed then is there behind a power cut.
func TestReviewHB5Part5cAReopenedCopyClaimsOnlyWhatIsDurable(t *testing.T) {
	t.Parallel()
	f, p := installedBehind(t, 7950)
	sick := &sickDisk{Simulator: f.disk, sick: func(op, name string) bool { return op == "read" && strings.HasSuffix(name, "/ROOT") }}
	d := &syncDisk{sickDisk: sick}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	var s record.OriginStream
	var at uint64
	for _, sc := range p.m.Sources {
		if len(f.anchors(sc.Stream)) > 0 && sc.Through < uint64(len(f.frames[sc.Stream])) {
			s, at = sc.Stream, sc.Through
		}
	}
	if at == 0 {
		f.write(NodeC, "more")
		f.write(NodeD, "more too")
		f.write(NodeE, "more yet")
		f.refresh()
		for _, sc := range p.m.Sources {
			if len(f.anchors(sc.Stream)) > 0 && sc.Through < uint64(len(f.frames[sc.Stream])) {
				s, at = sc.Stream, sc.Through
			}
		}
	}
	if at == 0 {
		t.Fatal("no frame to send")
	}
	d.bad = true
	if _, err := f.r.Ingest(f.ctx, s.Origin, f.frames[s][at]); err == nil {
		t.Fatal("no failure")
	}
	d.bad, sick.sick = false, nil
	if _, err := f.r.MendInstalled(f.ctx, nil); err != nil {
		t.Fatal(err)
	}
	n := f.claimed(s)
	t.Log("cut", at, "claimed", n, f.r.Status(s).State)
	f.disk.Crash()
	f.mustOpen()
	if st := f.r.Status(s); st.State != receiver.StateOK || st.Through < n {
		t.Fatalf("claimed %d: %+v", n, st)
	}
}

// Readers, frames, checkpoints and the look at the pointer at once. For the race detector.
func TestReviewHB5Part5cALateNameAmongReaders(t *testing.T) {
	t.Parallel()
	f, _, next, s := halfInstalled(t, 7960)
	f.flip(f.stageDir(next) + "/baseline/00000000000000000001.chunk")
	var mu sync.Mutex
	calls := 0
	d := &sickDisk{Simulator: f.disk, sick: func(op, name string) bool {
		if op != "read" || !strings.HasSuffix(name, "/ROOT") {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		calls++
		return calls < 12
	}}
	if err := f.tryOpen(d, nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, do := range []func(){
		func() { _, _ = f.r.FinishResync(f.ctx, nil) },
		func() { _, _ = f.r.MendInstalled(f.ctx, nil) },
		func() { _, _ = f.r.Copy(s) },
		func() { f.r.Status(s) },
		func() { _, _ = f.r.InstalledBroken() },
		func() { _ = f.r.Flush(f.ctx) },
		func() { _, _ = f.r.Ingest(f.ctx, s.Origin, f.frames[s][len(f.frames[s])-1]) },
	} {
		wg.Go(func() {
			for range 15 {
				do()
			}
		})
	}
	wg.Wait()
}
