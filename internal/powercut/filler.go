package powercut

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// A dataset with a quota runs full at the same byte of the same script, every time.
// Filler files beside the journal move that border and give room for more tries. They
// also take most of the quota at once, so that a slow disk needs fewer synced commands.
// Another size alone does not make a write fail inside a frame on ZFS: pad.go does.
const (
	// fillerBytes and the spares leave about 13 MiB of the lab's 96 MiB for the
	// journal at first.
	fillerBytes = 66 << 20
	// Each spare gives room for one more try.
	spares     = 8
	spareBytes = 2<<20 + 5<<10
	placeStep  = 13 << 10
	// recordBytes is the largest record size of the lab's datasets. What is left
	// over goes into a file of its own, which takes only the blocks it needs.
	recordBytes = 128 << 10
	// roomTime is how long a removed spare may take to free its space: ZFS
	// frees it with a later transaction group.
	roomTime = time.Minute
)

// fillerFor is the size of the filler of the k-th volume that has to run full.
func fillerFor(k int) int64 { return fillerBytes + int64(k%5)*placeStep }

// filler is the filler files of one volume, beside its journal.
type filler struct {
	dir  string
	left int
	wait time.Duration
}

// newFiller writes the files of a job. Without a filler there are no spares.
func newFiller(j Job) (*filler, error) {
	f := &filler{dir: j.Dir, wait: roomTime}
	if j.Filler <= 0 {
		return f, nil
	}
	if err := f.write(0, j.Filler); err != nil {
		return f, err
	}
	for ; f.left < spares; f.left++ {
		if err := f.write(f.left+1, spareBytes); err != nil {
			return f, err
		}
	}
	return f, syncDir(f.dir)
}

func (f *filler) paths(k int) (whole, rest string) {
	p := filepath.Join(f.dir, fmt.Sprintf("filler-%d", k))
	return p, p + ".rest"
}

func (f *filler) write(k int, size int64) error {
	whole, rest := f.paths(k)
	return errors.Join(fillFile(whole, size/recordBytes*recordBytes), fillFile(rest, size%recordBytes))
}

// fillFile writes bytes that no file system can compress away.
func fillFile(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	for n := 1; size > 0 && err == nil; n++ {
		b := Frame(3, 0, n, recordBytes)
		_, err = f.Write(b[:min(size, recordBytes)])
		size -= recordBytes
	}
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("filler: %w", err)
	}
	return nil
}

// more removes a spare and waits for its room. False: there is no spare left, or its
// room did not come.
func (f *filler) more() (bool, error) {
	if f.left == 0 {
		return false, nil
	}
	whole, rest := f.paths(f.left)
	f.left--
	if err := errors.Join(os.Remove(whole), os.Remove(rest), syncDir(f.dir)); err != nil {
		return false, err
	}
	for end := time.Now().Add(f.wait); ; time.Sleep(100 * time.Millisecond) {
		var s syscall.Statfs_t
		if err := syscall.Statfs(f.dir, &s); err != nil {
			return false, err
		}
		if int64(s.Bavail)*int64(s.Bsize) >= spareBytes/2 {
			return true, nil
		}
		if time.Now().After(end) {
			return false, nil
		}
	}
}
