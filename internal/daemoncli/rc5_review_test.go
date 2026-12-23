package daemoncli

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"golang.org/x/sys/unix"
)

// Review of rc5: the runbook on a volume with nfs-serve's limits. The author's
// tests of the page open the volume with serve's (openLocal), whose first limit is
// 4,096 frames; over NFS it is 16,384 operations, and a step there is longer.

// openNFSVolume opens the volume as nfs-serve does, without the listener.
func openNFSVolume(t *testing.T, c Config) *localService {
	t.Helper()
	open := func() (*localService, error) {
		return openLocalWith(t.Context(), c, func(v volumeIdentity) (fsservice.Config, error) { return nfsServiceConfig(v, nfsbudget.Default()) })
	}
	l, err := open()
	for end := time.Now().Add(5 * time.Second); errors.Is(err, unix.EWOULDBLOCK) && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond)
		l, err = open()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.close() })
	return l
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
// create a file".
func TestRC5ReviewRunbookCountOverNFS(t *testing.T) {
	t.Run("creates and removes", func(t *testing.T) { c, _ := filledNFSVolume(t); countChanges(t, c) })
	t.Run("one-byte writes", func(t *testing.T) { countChanges(t, writtenFull(t)) })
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
	if changes > 100 {
		t.Errorf("the runbook says up to 100 changes; it took %d", changes)
	}
}
