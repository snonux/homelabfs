package daemoncli

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
)

// Review of rc5: the runbook on a volume with nfs-serve's limits. The author's
// tests of the page open the volume with serve's (openLocal), whose first limit is
// 4,096 frames; over NFS it is 16,384 operations, and a step there is longer.

// nfsShare divides the history of nfs-serve: the operations, which end first over
// NFS, and with them the frames, the segment and the checkpoint interval. So a fill
// has as many segments and steps as the daemon's own, and these tests divide their
// counts too. HFS_RC5_LONG=1 keeps the daemon's own.
func nfsShare() int {
	if rc5Long() {
		return 1
	}
	return 8
}

// openNFSVolume opens the volume as nfs-serve does, without the listener.
func openNFSVolume(t *testing.T, c Config) *localService {
	t.Helper()
	return openVolumeWith(t, c, func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := nfsServiceConfig(v, nfsbudget.Default())
		fc.Storage.Limits.Operations /= nfsShare()
		fc.Apply.MaxFrames /= nfsShare()
		fc.Segment.MaximumBytes /= uint64(nfsShare())
		fc.Storage.IntervalBytes = storage.DefaultIntervalBytes / int64(nfsShare())
		return fc, err
	})
}

// filledNFSVolume has no room for growing commands: made is the number of files.
func filledNFSVolume(t *testing.T) (c Config, made int) {
	t.Helper()
	c, _ = nfsFixture(t, func(c *Config) { validNFS(c); c.Metrics = true })
	l := openNFSVolume(t, c)
	// Made and removed, so that the limit of objects is never the first one.
	for makeFile(t, l, fmt.Sprint(made)) == fsapi.OK {
		if code := removeFile(t, l, fmt.Sprint(made)); code != fsapi.OK {
			t.Fatalf("remove %d: %v", made, code)
		}
		made++
	}
	closeTrimVolume(t, l)
	t.Logf("%d files filled the history", made)
	return c, made
}

// writtenFull is a volume that one-byte writes to one file filled, the other fill
// that the page names (14,333 writes).
func writtenFull(t *testing.T) Config {
	t.Helper()
	c, _ := nfsFixture(t, func(c *Config) { validNFS(c); c.Metrics = true })
	l := openNFSVolume(t, c)
	h := numbered(t, l, true)
	writes := 0
	for try(t, l, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: l.service.FrontendInfo().Generation, Data: []byte{byte(writes)}}) == fsapi.OK {
		writes++
	}
	closeTrimVolume(t, l)
	t.Logf("%d writes filled the history", writes)
	return c
}

// TestRC5ReviewRunbookCountOverNFS: step 4 says "up to 100 changes", step 5 "try to
// create a file". With a share of the operations it allows the same share of changes.
func TestRC5ReviewRunbookCountOverNFS(t *testing.T) {
	t.Parallel()
	t.Run("creates and removes", func(t *testing.T) { t.Parallel(); c, _ := filledNFSVolume(t); countChanges(t, c) })
	t.Run("one-byte writes", func(t *testing.T) { t.Parallel(); countChanges(t, writtenFull(t)) })
}

func countChanges(t *testing.T, c Config) {
	c.Trim = true
	l := openNFSVolume(t, c)
	changes := 0
	for ; changes < 5000; changes++ {
		if code := makeFile(t, l, fmt.Sprint("probe", changes)); code == fsapi.OK {
			break
		} else if code != fsapi.NoSpace {
			t.Fatal(code)
		}
		if code := chmodRoot(t, l); code != fsapi.OK {
			t.Fatalf("change %d is refused: %v", changes, code)
		}
	}
	t.Logf("a create works after %d changes; trim %+v", changes, l.service.Trim())
	if most := 100 / nfsShare(); changes > most {
		t.Errorf("the runbook says up to 100 changes, here %d; it took %d", most, changes)
	}
}
