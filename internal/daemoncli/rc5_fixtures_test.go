package daemoncli

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
)

// The tests of rc5 fill volumes, and each write waits for the disk. What follows
// makes a fill once, and small where the size is not what a test is about.

// rc5Long runs the tests that have a smaller sample at their full size
// (docs/Test-automation.md, "Long tests of the trim key").
func rc5Long() bool { return os.Getenv("HFS_RC5_LONG") == "1" }

// smallHistory is a quarter of serve's history, in frames and in segments, so a
// volume fills up and trims after a quarter of the writes.
func smallHistory(v volumeIdentity) (fsservice.Config, error) {
	fc, err := serviceConfig(v)
	fc.Apply.MaxFrames = 1024
	fc.Segment.MaximumBytes = 256 << 10
	return fc, err
}

// savedVolume is a stopped volume that several tests start from. Each gets a copy
// of its own.
type savedVolume struct {
	once  sync.Once
	c     Config
	last  uint64
	files []savedFile
}

type savedFile struct {
	name string
	mode fs.FileMode
	data []byte
}

// copy returns a new copy. The first call makes the volume with fill, which also
// says what the last write was.
func (s *savedVolume) copy(t *testing.T, fill func() (Config, uint64)) (Config, uint64) {
	t.Helper()
	s.once.Do(func() {
		c, last := fill()
		files := savedTree(t, filepath.Dir(c.VolumeDir))
		s.c, s.last, s.files = c, last, files
	})
	if s.files == nil {
		t.Fatal("the shared volume could not be made: see the test that tried")
	}
	base, c := filepath.Join(shortBase(t), "v"), s.c
	for _, f := range s.files {
		name := filepath.Join(base, f.name)
		err := error(nil)
		if f.mode.IsDir() {
			err = os.Mkdir(name, f.mode.Perm())
		} else {
			err = os.WriteFile(name, f.data, f.mode.Perm())
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	c.ControlDir, c.VolumeDir, c.Mountpoint = filepath.Join(base, "control"), filepath.Join(base, "volume"), filepath.Join(base, "mount")
	config := filepath.Join(base, "config.json")
	if err := os.Remove(config); err != nil { // it names the first volume's directories
		t.Fatal(err)
	}
	writeAllOrigin(t, config, c)
	return c, s.last
}

func savedTree(t *testing.T, base string) (files []savedFile) {
	t.Helper()
	err := filepath.WalkDir(base, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		f := savedFile{}
		if f.name, err = filepath.Rel(base, name); err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if f.mode = info.Mode(); f.mode.IsRegular() {
			f.data, err = os.ReadFile(name)
		}
		files = append(files, f)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
