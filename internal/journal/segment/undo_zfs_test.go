package segment

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// TestZFSFull is the real test of the undo on a full dataset. It runs only
// when HFS_ZFS_FULL names the directory of an empty dataset with a small quota
// (48M is enough; at most 200M), of which it fills everything:
//
//	zfs create -o quota=48M POOL/full
//	HFS_ZFS_FULL=/POOL/full ./segment.test -test.run '^TestZFSFull$' -test.v
//
// It fills the journal, lets a frame of 1 MiB fail inside, waits for the undo
// and starts again on the full dataset.
//
// With a power loss: HFS_ZFS_FULL_STOP=failed or =undone stops the first run
// right after the failed append or after the undo, prints POWER OFF NOW with
// the number of acknowledged records, and sleeps. After the reboot run it once
// more on the same directory: a directory that holds a journal is only
// started. HFS_ZFS_FULL_ACKED=N makes it check that number. After "undone" it
// must start; after "failed" half a frame is the known gap (see undo).
func TestZFSFull(t *testing.T) {
	dir := os.Getenv("HFS_ZFS_FULL")
	if dir == "" {
		t.Skip("HFS_ZFS_FULL names no dataset")
	}
	b, err := vfs.NewOS(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	s := testStream(1)
	if _, err = os.Stat(filepath.Join(dir, "segments")); err == nil {
		acked, _ := strconv.Atoi(os.Getenv("HFS_ZFS_FULL_ACKED"))
		startZFSFull(t, b, s, acked)
		return
	}
	requireSmall(t, dir)
	mkdirStream(t, b, s)
	// Freed if the dataset runs full exactly between two frames.
	ballast := filepath.Join(dir, "ballast")
	if err = os.WriteFile(ballast, noise(5*zfsRecord), 0o600); err != nil {
		t.Fatal(err)
	}
	acked, inside := fillZFSFull(t, b, s, 10)
	if !inside {
		t.Log("the dataset was full between two frames; once more with the ballast's room")
		if err = os.Remove(ballast); err != nil {
			t.Fatal(err)
		}
		time.Sleep(undoLimit)
		var more int
		more, inside = fillZFSFull(t, b, s, 100)
		acked += more
	}
	if !inside {
		t.Fatal("INCONCLUSIVE: no write failed inside a frame; use another quota")
	}
	startZFSFull(t, b, s, acked)
}

// requireSmall refuses to fill anything but a small dataset.
func requireSmall(t *testing.T, dir string) {
	t.Helper()
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	if free := uint64(st.Bavail) * uint64(st.Bsize); free > 200<<20 {
		t.Fatalf("%s has %d MiB free; give the dataset a quota of at most 200M", dir, free>>20)
	}
}

// fillZFSFull appends synced records of 1 MiB until one fails, and waits for
// its undo. inside tells whether a part of the failed frame was in the file.
func fillZFSFull(t *testing.T, b *vfs.OS, s Stream, from byte) (acked int, inside bool) {
	t.Helper()
	o := testOptionsFrom(s, from)
	o.MaximumBytes = 256 << 20
	var w *Writer
	var grown int64
	o.Failpoint = func(stage string) error {
		if stage == "before-undo" {
			info, err := b.Stat(context.Background(), w.path)
			if err != nil {
				t.Error(err)
			}
			grown = info.Size - w.state.offset
		}
		return nil
	}
	w = mustWriter(t, b, s, o)
	// Only frames that begin and end on a ZFS record left half a frame on
	// FreeBSD 15.1 (review of gc5 on ZFS): align once, then 1 MiB frames.
	alignZFS(t, w, s)
	acked++
	var err error
	for ; err == nil && acked < 300; acked++ {
		_, err = w.Append(context.Background(), sized(t, w, s, 8*zfsRecord))
	}
	acked-- // the last one failed
	if !errors.Is(err, syscall.EDQUOT) && !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("append: %v, want a full dataset", err)
	}
	failed := time.Now()
	t.Logf("%d records acknowledged; then %v, with %d bytes of the frame in the file; repeated: %v", acked, err, grown, w.redo != nil)
	if strings.Contains(err.Error(), "undo of") {
		t.Error("the undo failed")
	}
	if info, err := b.Stat(context.Background(), w.path); err != nil || info.Size != w.state.offset {
		t.Errorf("%d bytes in the file, want %d (%v)", info.Size, w.state.offset, err)
	}
	if grown > 0 {
		powerOff(t, "failed", acked)
	}
	if w.redo != nil {
		<-w.redo.done
		took := time.Since(failed)
		t.Logf("the undo ended after %v", took.Round(time.Millisecond))
		if took >= undoLimit {
			t.Error("no truncate succeeded within the limit")
		}
	}
	if grown > 0 {
		powerOff(t, "undone", acked)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return acked, grown > 0
}

// powerOff waits for the power loss if the run asks for one here.
func powerOff(t *testing.T, at string, acked int) {
	if os.Getenv("HFS_ZFS_FULL_STOP") == at {
		// Not t.Log: that shows only at the end without -test.v.
		_, _ = os.Stdout.WriteString("POWER OFF NOW (" + at + "); then HFS_ZFS_FULL_ACKED=" + strconv.Itoa(acked) + "\n")
		time.Sleep(time.Hour)
		t.Fatal("the power stayed on")
	}
}

// startZFSFull opens the journal as a start does, J0 first, and counts its
// records.
func startZFSFull(t *testing.T, b *vfs.OS, s Stream, acked int) {
	t.Helper()
	if _, err := SyncAfter(context.Background(), b, s, defaultLimits(Limits{}), 0); err != nil {
		t.Fatal(err)
	}
	w := mustWriter(t, b, s, testOptionsFrom(s, 200))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got := records(readAll(t, b, s))
	t.Logf("the journal opens with %d records", got)
	if got < acked {
		t.Errorf("%d records, want the %d acknowledged ones", got, acked)
	}
}
