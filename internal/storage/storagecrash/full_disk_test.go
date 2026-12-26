package storagecrash

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What a test says if its temp folder is full.

// probeBytes is what a temp folder must still take to count as not full.
const probeBytes = 1 << 20

// roomIn writes and syncs a small file in dir and removes it. The sync counts: a quota may
// be looked at only then.
func roomIn(dir string) (err error) {
	f, err := os.CreateTemp(dir, "room-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close(), os.Remove(f.Name())) }()
	if _, err = f.Write(bytes.Repeat([]byte{1}, probeBytes)); err != nil {
		return err
	}
	return f.Sync()
}

func outOfRoom(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// blame adds to a failure that the temp folder is full, if it is: the service makes a plain IO
// of it, which reads like a fault of the storage. It looks only after a failure, so room that
// came back meanwhile hides it. A test that fills a disk on purpose puts something in front
// of the real one, and its errors stay as they are.
func (n *node) blame(err error) error {
	if err == nil {
		return nil
	}
	for _, f := range []any{n.c.Source, n.c.Reservations} {
		if _, real := f.(*vfs.OS); !real {
			return err
		}
	}
	full := err
	if !outOfRoom(err) {
		look := roomIn
		if n.room != nil {
			look = n.room
		}
		if full = look(filepath.Dir(n.v.Base)); !outOfRoom(full) {
			return err
		}
	}
	return fmt.Errorf("THE TEMP FOLDER OF THIS TEST IS FULL (%v), so this need not be a fault of the storage: %w", full, err)
}

// TestFullTempFolderIsNamed: a command and a start that fail say that the disk is full, if
// it is, and keep their error; a disk that a test fills itself is never named.
func TestFullTempFolderIsNamed(t *testing.T) {
	v := format(t, t.TempDir())
	reg, ctl := failpoint.NewForTesting()
	n := attach(t, v, reg)
	defer n.close()
	quota := fmt.Errorf("write room: %w", syscall.EDQUOT)
	answer := quota
	n.room = func(string) error { return answer }
	if _, err := ctl.Enable(failpoint.ApplyBeforeApply, failpoint.Rule{Action: failpoint.ReturnError, Err: fsapi.IO, Nth: 2}); err != nil {
		t.Fatal(err)
	}
	if err := n.start(1); err != nil {
		t.Fatal(err)
	}
	err := n.run(op{Kind: "create", Name: "f"}, func(string) {}, func() {})
	if err == nil || !strings.Contains(err.Error(), "TEMP FOLDER OF THIS TEST IS FULL (write room: disk quota exceeded)") {
		t.Errorf("a command on a full disk: %v", err)
	}
	fault := fmt.Errorf("start: %w", fsapi.IO)
	if err := n.blame(fault); err == fault || !errors.Is(err, fsapi.IO) {
		t.Errorf("%v", err)
	}
	answer = nil
	if err := n.blame(fault); err != fault {
		t.Errorf("with room: %v", err)
	}
	answer = quota
	real := n.c.Source
	n.c.Source = fullOnPurpose{real.(*vfs.OS)}
	if err := n.blame(fault); err != fault {
		t.Errorf("a disk that the test fills itself: %v", err)
	}
	n.c.Source = real
	if err := roomIn(t.TempDir()); err != nil {
		t.Error(err)
	}
}

type fullOnPurpose struct{ *vfs.OS }
