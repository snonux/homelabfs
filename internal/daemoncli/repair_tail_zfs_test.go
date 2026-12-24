package daemoncli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/keptstore"
)

// TestZFSTornTail is the real test of volume-repair-tail (task 9c5). It runs only
// when HFS_ZFS_TAIL names the directory of an empty dataset:
//
//	zfs create -o quota=48M POOL/tail
//	HFS_ZFS_TAIL=/POOL/tail HFS_ZFS_TAIL_STOP=done ./daemoncli.test -test.run '^TestZFSTornTail$' -test.v
//
// It writes acknowledged files, puts half a frame behind them by hand, sees the
// start refuse, repairs with a dry run and a confirmed one, and prints POWER OFF
// NOW right after "done". After the reboot run it once more on the same directory
// without _STOP: a directory that holds a volume is only started, and must serve
// every file. HFS_ZFS_TAIL_ACKED=N makes it check that number. Without _STOP the
// first run starts the volume itself.
//
// _STOP=evidence stops when the evidence is durable, before the truncate, and
// _STOP=cut after the truncate, before its sync. Then the half frame may be there
// after the reboot. The second run knows that from the file stop-at, and if the
// start refuses it as torn, repairs once more and starts.
//
// HFS_ZFS_TAIL_FULL=1 fills the dataset between the evidence and the cut, so
// that the truncate meets the quota. Then the command has to wait for the room or
// say NOT done. The quota must be at most 200M for that.
//
// HFS_ZFS_TAIL_TRIMMED=1 in the first run makes a volume that keeps its store and has
// trimmed its journal: another process writes the files and is killed. The second
// run sees the pointer to the store by itself, and starts twice from it. All of the
// above can be combined with it.
func TestZFSTornTail(t *testing.T) {
	dir := os.Getenv("HFS_ZFS_TAIL")
	if dir == "" {
		t.Skip("HFS_ZFS_TAIL names no dataset")
	}
	config, ballast := filepath.Join(dir, "config.json"), filepath.Join(dir, "ballast")
	stopFile := filepath.Join(dir, "stop-at")
	if _, err := os.Stat(config); err == nil {
		acked, err := strconv.Atoi(os.Getenv("HFS_ZFS_TAIL_ACKED"))
		if err != nil {
			t.Fatalf("HFS_ZFS_TAIL_ACKED: %v", err)
		}
		stopped, err := os.ReadFile(stopFile)
		if err != nil {
			t.Fatal(err)
		}
		startZFSTail(t, config, ballast, acked, string(stopped))
		return
	}
	stop := os.Getenv("HFS_ZFS_TAIL_STOP")
	if !slices.Contains([]string{"", "evidence", "cut", "done"}, stop) {
		t.Fatalf("HFS_ZFS_TAIL_STOP=%s", stop)
	}
	const files = 40
	c := zfsTailVolume(t, dir, config)
	if err := os.WriteFile(stopFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	appendTo(t, stopFile, []byte(stop)) // synced, and so is its name
	if err := syncDir(dir); err != nil {
		t.Fatal(err)
	}
	maximum := 1 << 20
	if os.Getenv("HFS_ZFS_TAIL_TRIMMED") != "" {
		maximum = trimSegment
		runTailChild(t, tailChild{Config: c, Files: files})
		requireTrimmed(t, c)
	} else {
		writeTailFiles(t, c, files)
	}
	halfFrame(t, c, maximum)
	var torn *segment.TornTail
	if _, err := openTail(t.Context(), c); !errors.As(err, &torn) {
		t.Fatalf("the start over half a frame: %v", err)
	}
	plan, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Log(plan)
	atRepairPoints(t, map[failpoint.Name]func(){
		failpoint.RepairEvidenceSynced: func() {
			if os.Getenv("HFS_ZFS_TAIL_FULL") != "" {
				fillDataset(t, dir, ballast)
			}
			if stop == "evidence" {
				powerOff(stop, files)
			}
		},
		failpoint.RepairTruncated: func() {
			if stop == "cut" {
				powerOff(stop, files)
			}
		},
	})
	began := time.Now()
	done, err := repairTailCLI(t, config, planDigest(t, plan))
	if err == nil && stop == "done" {
		powerOff(stop, files)
	}
	t.Logf("after %v: %s%v", time.Since(began).Round(time.Millisecond), done, err)
	if err != nil && !errors.Is(err, segment.ErrCutNotDurable) {
		t.Fatal(err)
	}
	startZFSTail(t, config, ballast, files, "")
}

// powerOff waits for the power cut. It writes by itself: t.Log shows only at the
// end without -test.v.
func powerOff(stop string, files int) {
	_, _ = fmt.Fprintf(os.Stdout, "POWER OFF NOW (%s); then HFS_ZFS_TAIL_ACKED=%d\n", stop, files)
	time.Sleep(time.Hour)
	panic("the power stayed on")
}

// atRepairPoints runs each function while the repair waits at its point.
func atRepairPoints(t *testing.T, do map[failpoint.Name]func()) {
	t.Helper()
	reg, ctl := failpoint.NewForTesting()
	for name, f := range do {
		a, err := ctl.Enable(name, failpoint.Rule{Action: failpoint.Block, Nth: 1})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			select {
			case <-a.Triggered():
				defer a.Release()
				f()
			case <-t.Context().Done():
			}
		}()
	}
	repairFailpoints = reg
	t.Cleanup(func() { repairFailpoints = nil })
}

func zfsTailVolume(t *testing.T, dir, config string) Config {
	t.Helper()
	n, err := initNode(t.Context(), filepath.Join(dir, "control"))
	if err != nil {
		t.Fatal(err)
	}
	volume, err := freshID()
	if err != nil {
		t.Fatal(err)
	}
	c := Config{FormatVersion: 1, NodeID: n.NodeID, VolumeID: volume.String(), ControlDir: filepath.Join(dir, "control"), VolumeDir: filepath.Join(dir, "volume"), Mountpoint: filepath.Join(dir, "mount")}
	if err = os.Mkdir(c.Mountpoint, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err = initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if err = writeNewJSON(t.Context(), config, c); err != nil {
		t.Fatal(err)
	}
	return c
}

// startZFSTail makes room if the dataset was filled, starts and reads the files.
// Only a power cut before "done" may have left the half frame; then it repairs.
func startZFSTail(t *testing.T, config, ballast string, acked int, stopped string) {
	t.Helper()
	if err := os.Remove(ballast); err == nil {
		time.Sleep(15 * time.Second) // the room counts after a transaction group or two
	}
	c, err := loadConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	if stopped == "evidence" || stopped == "cut" {
		repairAfterPowerCut(t, c, config, stopped)
	}
	if keepsStore(c) {
		requireTrimmedServes(t, c, acked)
		t.Log("the volume is trimmed, and both starts reused its kept store")
	} else {
		requireTailFiles(t, c, acked)
	}
	t.Logf("the volume starts and serves all %d acknowledged files", acked)
}

// keepsStore: anything but a missing pointer counts, so that no start replaces it.
func keepsStore(c Config) bool {
	_, err := os.Lstat(filepath.Join(c.VolumeDir, "workspaces", keptstore.Pointer))
	return !errors.Is(err, os.ErrNotExist)
}

// openTail starts the volume as it was run: from the kept store if it has one.
func openTail(ctx context.Context, c Config) (*localService, error) {
	if keepsStore(c) {
		return openTrimmed(ctx, c)
	}
	return openLocal(ctx, c)
}

func repairAfterPowerCut(t *testing.T, c Config, config, stopped string) {
	t.Helper()
	l, err := openTail(t.Context(), c)
	if err == nil {
		if stopped == "evidence" {
			t.Fatal("nothing had cut the half frame, and the volume starts")
		}
		t.Logf("power off at %q: the cut was kept", stopped)
		if err = l.close(); err != nil {
			t.Fatal(err)
		}
		return
	}
	var torn *segment.TornTail
	if !errors.As(err, &torn) {
		t.Fatalf("the start is refused, and not for half a frame: %v", err)
	}
	t.Logf("power off at %q: the half frame is there; repairing again", stopped)
	plan, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	done, err := repairTailCLI(t, config, planDigest(t, plan))
	if err != nil {
		t.Fatal(err)
	}
	t.Log(done)
}

// fillDataset leaves no room. It runs while the repair stands between the evidence
// and the truncate.
func fillDataset(t *testing.T, dir, ballast string) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Error(err)
		return
	}
	if free := uint64(st.Bavail) * uint64(st.Bsize); free > 200<<20 {
		t.Errorf("%s has %d MiB free; give the dataset a quota of at most 200M", dir, free>>20)
		return
	}
	f, err := os.OpenFile(ballast, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Error(err)
		return
	}
	for size := 1 << 20; size >= 4<<10; { // ever smaller, to leave no room
		noise := make([]byte, size)
		_, _ = rand.Read(noise)
		if _, err = f.Write(noise); err != nil {
			size /= 2
		}
	}
	t.Logf("the dataset is full: %v, %v", err, errors.Join(f.Sync(), f.Close()))
}
