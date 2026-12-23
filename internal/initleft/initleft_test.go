package initleft_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/initleft"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// volume makes a never opened volume whose volume.json is gone, and returns
// it with its only segment.
func volume(t *testing.T) (dir, segment string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "volume")
	if err := nfsdev.Init(t.Context(), dir, 0o755); err != nil {
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(dir, "source", "segments", "*", "*", "*", "*", "owner", "*"))
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
	if err := os.Remove(filepath.Join(dir, "volume.json")); err != nil {
		t.Fatal(err)
	}
	return dir, found[0]
}

func doubt(dir string) string {
	return initleft.VolumeDoubt(dir, "volume.json", filepath.Join(dir, "source"), []string{filepath.Join(dir, "workspaces"), filepath.Join(dir, "reservations")})
}

// TestWhatAnInterruptedInitLeaves: init can stop after each step; all it left
// can go.
func TestWhatAnInterruptedInitLeaves(t *testing.T) {
	dir, segment := volume(t)
	if err := os.WriteFile(filepath.Join(dir, "volume.json.tmp"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := doubt(dir); d != "" {
		t.Fatalf("after the genesis: %s", d)
	}
	if err := os.Remove(filepath.Join(dir, "volume.json.tmp")); err != nil {
		t.Fatal(err)
	}
	for name := segment; name != dir; name = filepath.Dir(name) {
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
		if d := doubt(dir); d != "" {
			t.Fatalf("without %s: %s", name, d)
		}
	}
}

func put(name string) error { return os.WriteFile(name, []byte("mine"), 0o600) }

func resize(name string, by int64) error {
	info, err := os.Stat(name)
	if err != nil {
		return err
	}
	return os.Truncate(name, info.Size()+by)
}

// foreign is one thing each that init does not make.
var foreign = map[string]func(dir, segment string) error{
	"foreign file":             func(dir, _ string) error { return put(filepath.Join(dir, "x")) },
	"foreign directory":        func(dir, _ string) error { return os.Mkdir(filepath.Join(dir, "x"), 0o700) },
	"volume.json is a dir":     func(dir, _ string) error { return os.Mkdir(filepath.Join(dir, "volume.json"), 0o700) },
	"workspace":                func(dir, _ string) error { return put(filepath.Join(dir, "workspaces", "x")) },
	"reservation":              func(dir, _ string) error { return put(filepath.Join(dir, "reservations", "x")) },
	"file in source":           func(dir, _ string) error { return put(filepath.Join(dir, "source", "x")) },
	"second segment":           func(_, segment string) error { return put(filepath.Join(filepath.Dir(segment), "x")) },
	"second volume":            func(dir, _ string) error { return os.Mkdir(filepath.Join(dir, "source", "segments", "x"), 0o700) },
	"torn genesis":             func(_, segment string) error { return resize(segment, -1) },
	"bytes after the genesis":  func(_, segment string) error { return resize(segment, 1) },
	"empty segment":            func(_, segment string) error { return os.Truncate(segment, 0) },
	"large segment":            func(_, segment string) error { return resize(segment, 1<<20) },
	"segment of another name":  func(_, segment string) error { return os.Rename(segment, filepath.Join(filepath.Dir(segment), "x")) },
	"segment of another epoch": func(_, segment string) error { return moveEpoch(segment) },
	"source is a link": func(dir, _ string) error {
		source := filepath.Join(dir, "source")
		return errors.Join(os.Rename(source, dir+".source"), os.Symlink(dir+".source", source))
	},
	"volume.json without a journal": func(dir, _ string) error {
		return errors.Join(put(filepath.Join(dir, "volume.json")), os.RemoveAll(filepath.Join(dir, "source", "segments")))
	},
	"temporary volume.json without a source": func(dir, _ string) error {
		return errors.Join(put(filepath.Join(dir, "volume.json.tmp")), os.RemoveAll(filepath.Join(dir, "source")))
	},
	"other data in source": func(dir, _ string) error {
		source := filepath.Join(dir, "source")
		return errors.Join(os.RemoveAll(source), os.MkdirAll(filepath.Join(source, "photos"), 0o700))
	},
}

// TestEverythingElseIsADoubt: with any of them the directory may hold data.
func TestEverythingElseIsADoubt(t *testing.T) {
	for name, change := range foreign {
		t.Run(name, func(t *testing.T) {
			dir, segment := volume(t)
			if err := change(dir, segment); err != nil {
				t.Fatal(err)
			}
			if doubt(dir) == "" {
				t.Fatal("the directory counts as an interrupted init")
			}
		})
	}
	dir, _ := volume(t)
	if initleft.VolumeDoubt(dir, "volume.json", filepath.Join(t.TempDir(), "source"), nil) == "" {
		t.Fatal("a journal kept elsewhere that is not there counts as an interrupted init")
	}
	if initleft.Doubt(filepath.Join(t.TempDir(), "none"), "node.json") == "" {
		t.Fatal("a directory that cannot be read counts as an interrupted init")
	}
}

func moveEpoch(segment string) error {
	epoch := filepath.Dir(filepath.Dir(segment))
	return os.Rename(epoch, filepath.Join(filepath.Dir(epoch), "e00000000000000000002"))
}
