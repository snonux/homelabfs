//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Third look of the durability review at the archive's limit (REVIEW-hb5-archive.md): the
// table "What a full disk does" in Configuration.md, on real small disks. They need a tmpfs,
// so root; without that the tests are skipped.

// smallDisk gives daemon m a file system of its own for its journals, of size bytes.
func (s *catchUpCluster) smallDisk(m int, size uint64) string {
	s.t.Helper()
	dir := filepath.Join(s.configs[m].ControlDir, "normal-journal")
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		s.t.Fatal(err)
	}
	if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, fmt.Sprintf("size=%d,mode=0700", size)); err != nil {
		s.t.Skipf("no tmpfs: %v", err)
	}
	s.t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
	return dir
}

func freeOf(t *testing.T, dir string) uint64 {
	t.Helper()
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		t.Fatal(err)
	}
	return st.Bavail * uint64(st.Bsize)
}

// ballast takes all that is free in dir.
func ballast(t *testing.T, dir string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(filepath.Dir(dir), "normal-journal", "ballast"), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for block := make([]byte, 4096); ; {
		if _, err := f.Write(block); errors.Is(err, syscall.ENOSPC) {
			return
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func (s *catchUpCluster) retiring() {
	for m := range s.configs {
		s.configs[m].AllOriginRetirement = true
		writeAllOrigin(s.t, configName(s.configs[m]), s.configs[m])
	}
}

// What gets past the write floor: somebody else fills the disk between the look and the write,
// here by a look that always finds room. A full disk of B or C then stops the writes of every
// node, not only its own, as soon as a write of that node was granted: the slot stays open.
// Neither room nor a stop of that daemon ends it. While that node writes nothing the others go
// on. A full A stops the reads as well.
func TestReviewNoByteLeft(t *testing.T) {
	for full, role := range []string{"A", "B", "C"} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			s := newCheckpointCluster(t)
			dir := s.smallDisk(full, 32<<20)
			opts := everyFourSlots()
			opts.assemble = func(_ Config, _ *vfs.OS, r *normalnode.ReplicationConfig) {
				r.Client.Space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: 1 << 39}, nil }
			}
			s.run(opts)
			one := s.must(1, createCommand(s.root(1), "one")).Attr.Object
			s.must(2, createCommand(s.root(2), "two"))
			ballast(t, dir)
			other := max(1, 3-full)
			if full == 0 {
				other = 1
			}
			write := func(m int, name string) error {
				_, err := s.call(m, clientRoot, createCommand(s.root(m), name))
				return err
			}
			read := func() error {
				_, err := s.call(other, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: s.root(other), Name: "one", Unreferenced: true})
				return err
			}
			if full == 0 {
				if err := write(1, "in flight"); !errors.Is(err, fsapi.IO) {
					t.Errorf("the write that meets it: %v", err)
				}
				_ = write(2, "of C") // it may meet the failure too
				if w, r := write(2, "next"), read(); !errors.Is(w, fsapi.Unavailable) || !errors.Is(r, fsapi.Unavailable) {
					t.Errorf("a write %v, a read %v", w, r)
				}
				return
			}
			for n := range 3 {
				if err := s.answered(other, fsapi.Command{Operation: fsapi.Write, Object: one, Data: []byte{byte(n)}}); err != nil {
					t.Errorf("beside an idle node: %v", err)
				}
			}
			// On a busy machine the session can end for silence before A granted the write. That
			// is IO too, but no slot is open and the others go on; between two sessions it is
			// Unavailable. The next one that is granted leaves its slot open.
			for n, end := 0, time.Now().Add(time.Minute); ; n++ {
				err := write(full, fmt.Sprint("own", n))
				if !errors.Is(err, fsapi.IO) && !errors.Is(err, fsapi.Unavailable) {
					t.Errorf("its own write: %v", err)
				}
				_ = write(other, fmt.Sprint("behind it", n)) // waits for an open slot until A names its holder
				if s.serves[0].node.Replication().SlotWait() != nil || time.Now().After(end) {
					break
				}
				t.Logf("write %d of the full node ended with %v before it had a slot", n, err)
				time.Sleep(5 * time.Millisecond)
			}
			stuck := func(when string) {
				t.Helper()
				w, r := write(other, when), s.answered(other, fsapi.Command{Operation: fsapi.Lookup, Parent: s.root(other), Name: "one", Unreferenced: true})
				if !errors.Is(w, fsapi.Unavailable) || r != nil {
					t.Errorf("%s: a write of the other node %v, a read %v", when, w, r)
				}
				if s.serves[0].node.Replication().SlotWait() == nil {
					t.Errorf("%s: no slot is open", when)
				}
			}
			stuck("after it")
			if err := os.Remove(filepath.Join(dir, "ballast")); err != nil {
				t.Fatal(err)
			}
			stuck("with room")
			s.stopOne(full)
			stuck("without that daemon")
		})
	}
}

// Below the limit A's disk loses at most one full view more, and nothing by refused writes or
// by reads.
func TestReviewRoomOfAFullView(t *testing.T) {
	s := newCheckpointCluster(t)
	s.retiring()
	dir := s.smallDisk(0, 256<<20)
	opts := everyFourSlots()
	limits := opts.checkpoints
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) {
		limits(o)
		o.Space = func(context.Context) (vfs.Space, error) { return vfs.Space{Total: 1 << 40, Free: 1}, nil }
	}
	s.run(opts)
	file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
	before := freeOf(t, dir)
	slots := s.writeUntilFull(file)
	took := before - freeOf(t, dir)
	t.Logf("%d writes take %d bytes", slots, took)
	if slots > 64 || took > daemonLimit/4 {
		t.Errorf("%d writes take %d bytes, more than a checkpoint's share of the limit", slots, took)
	}
	at := freeOf(t, dir)
	for n := range 300 {
		if err := s.answered(1+n%2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: make([]byte, 16<<10)}); !errors.Is(err, fsapi.NoSpace) {
			t.Fatal(err)
		}
		if err := s.answered(1, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 4096}); err != nil {
			t.Fatal(err)
		}
	}
	if less := int64(at) - int64(freeOf(t, dir)); less > 256<<10 {
		t.Errorf("refused writes and reads took %d bytes", less)
	}
}

// On a real small disk, with the daemon's own question, writing ends with more than half the
// limit free, which is what is meant for the write floor.
func TestReviewSmallDiskKeepsTheFloor(t *testing.T) {
	s := newCheckpointCluster(t)
	s.retiring()
	dir := s.smallDisk(0, 96<<20)
	opts := retentionServeOptions
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) { o.Interval = 20 * time.Millisecond }
	s.run(opts)
	file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
	slots, free := s.writeUntilFull(file), freeOf(t, dir)
	t.Logf("%d writes, then %d bytes are free", slots, free)
	if slots < 100 || free >= daemonLimit || free < daemonLimit/2 {
		t.Errorf("%d writes, %d bytes free of a limit of %d", slots, free, daemonLimit)
	}
}

// daemonLimit is the smallest limit with all_origin_retirement.
const daemonLimit = 4 * 14_876_672

// answered asks until the session of daemon m with A lasts for a call, for a minute.
func (s *catchUpCluster) answered(m int, c fsapi.Command) (err error) {
	for end := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
		var again bool
		if again, err = s.once(m, c); !again || time.Now().After(end) {
			return err
		}
	}
}

// once makes one call, and reports whether it only failed for want of a session with A. On a busy
// machine one can end for silence. Then calls are Unavailable, and a write that was under way is in
// doubt, which is IO. An IO while the session lasts is a fault.
func (s *catchUpCluster) once(m int, c fsapi.Command) (again bool, err error) {
	r := s.serves[m].node.Replication()
	session, _ := r.SessionWith(s.serves[0].node.Identity().Node)
	_, err = s.call(m, clientRoot, c)
	return errors.Is(err, fsapi.Unavailable) || c.Operation == fsapi.Write && errors.Is(err, fsapi.IO) && !r.SessionReady(session), err
}

// writeUntilFull writes the largest pieces until A has no room, and says how many. It ends
// at a full disk; the ten minutes are for a hang only. With -race on 4 busy CPUs filling
// took more than three minutes, and a limit of 60 s stopped it halfway.
func (s *catchUpCluster) writeUntilFull(file fsapi.ObjectID) (n int) {
	s.t.Helper()
	for end := time.Now().Add(10 * time.Minute); time.Now().Before(end); {
		again, err := s.once(1+n%2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: make([]byte, 16<<10)})
		switch {
		case err == nil:
			n++
		case errors.Is(err, fsapi.NoSpace):
			return n
		case again:
			time.Sleep(5 * time.Millisecond)
		default:
			s.t.Fatal(err)
		}
	}
	s.t.Fatalf("not full after %d writes", n)
	return n
}
