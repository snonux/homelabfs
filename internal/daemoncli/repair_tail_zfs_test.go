package daemoncli

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/journal/segment"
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
// HFS_ZFS_TAIL_FULL=1 fills the dataset between the evidence and the cut, so
// that the truncate meets the quota. Then the command has to wait for the room or
// say NOT done. The quota must be at most 200M for that.
func TestZFSTornTail(t *testing.T) {
	dir := os.Getenv("HFS_ZFS_TAIL")
	if dir == "" {
		t.Skip("HFS_ZFS_TAIL names no dataset")
	}
	config, ballast := filepath.Join(dir, "config.json"), filepath.Join(dir, "ballast")
	if _, err := os.Stat(config); err == nil {
		acked, _ := strconv.Atoi(os.Getenv("HFS_ZFS_TAIL_ACKED"))
		startZFSTail(t, config, ballast, acked)
		return
	}
	const files = 40
	c := zfsTailVolume(t, dir, config)
	writeTailFiles(t, c, files)
	halfFrame(t, c)
	var torn *segment.TornTail
	if _, err := openLocal(t.Context(), c); !errors.As(err, &torn) {
		t.Fatalf("the start over half a frame: %v", err)
	}
	plan, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Log(plan)
	if os.Getenv("HFS_ZFS_TAIL_FULL") != "" {
		fillAtCut(t, dir, ballast)
		defer func() { repairFailpoints = nil }()
	}
	began := time.Now()
	done, err := repairTailCLI(t, config, planDigest(t, plan))
	if err == nil && os.Getenv("HFS_ZFS_TAIL_STOP") == "done" {
		// Not t.Log: that shows only at the end without -test.v.
		_, _ = os.Stdout.WriteString("POWER OFF NOW (done); then HFS_ZFS_TAIL_ACKED=" + strconv.Itoa(files) + "\n")
		time.Sleep(time.Hour)
		t.Fatal("the power stayed on")
	}
	t.Logf("after %v: %s%v", time.Since(began).Round(time.Millisecond), done, err)
	if err != nil && !errors.Is(err, segment.ErrCutNotDurable) {
		t.Fatal(err)
	}
	startZFSTail(t, config, ballast, files)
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
func startZFSTail(t *testing.T, config, ballast string, acked int) {
	t.Helper()
	if err := os.Remove(ballast); err == nil {
		time.Sleep(15 * time.Second) // the room counts after a transaction group or two
	}
	c, err := loadConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	requireTailFiles(t, c, acked)
	t.Logf("the volume starts and serves all %d acknowledged files", acked)
}

// fillAtCut fills the dataset when the evidence is durable, before the truncate.
func fillAtCut(t *testing.T, dir, ballast string) {
	t.Helper()
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	if free := uint64(st.Bavail) * uint64(st.Bsize); free > 200<<20 {
		t.Fatalf("%s has %d MiB free; give the dataset a quota of at most 200M", dir, free>>20)
	}
	reg, ctl := failpoint.NewForTesting()
	a, err := ctl.Enable(failpoint.RepairEvidenceSynced, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	repairFailpoints = reg
	go func() {
		<-a.Triggered()
		defer a.Release()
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
	}()
}
