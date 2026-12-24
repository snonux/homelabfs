package daemoncli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestUnfinishedInitFilesAreNamed (7d5): a start and a new init that find an
// unfinished node.json or volume.json of an interrupted init name the file and
// what to do, and change nothing.
func TestUnfinishedInitFilesAreNamed(t *testing.T) {
	for _, file := range []string{"node.json", "volume.json"} {
		for _, state := range []string{"empty", "short", "missing"} {
			for _, opened := range []bool{false, true} {
				name := file + " " + state
				if opened {
					name += ", opened before"
				}
				t.Run(name, func(t *testing.T) { checkUnfinishedInit(t, file, state, opened) })
			}
		}
	}
}

func checkUnfinishedInit(t *testing.T, file, state string, opened bool) {
	c, config := fixtureConfig(t)
	var out, logs bytes.Buffer
	initArgs := []string{"volume-init", "--config", config, "--disposable-validation"}
	if err := Run(t.Context(), initArgs, &out, &logs); err != nil {
		t.Fatal(err)
	}
	if opened {
		l, err := openLocal(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.close(); err != nil {
			t.Fatal(err)
		}
	}
	dir := c.VolumeDir
	if file == "node.json" {
		dir = c.ControlDir
	}
	path := filepath.Join(dir, file)
	raw, err := os.ReadFile(path)
	if err == nil {
		err = os.Remove(path)
	}
	if err == nil && state != "missing" {
		size := map[string]int{"empty": 0, "short": len(raw) / 2}[state]
		err = os.WriteFile(path, raw[:size], 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	want := removalAdvice
	if file == "node.json" {
		want = "another identity"
	} else if opened {
		want = "do not remove"
	}
	before := treeOf(t, dir)
	for _, args := range [][]string{{"inspect", "--config", config}, initArgs} {
		err := Run(t.Context(), args, &out, &logs)
		if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s should name %s and say %q: %v", args[0], path, want, err)
		}
	}
	if after := treeOf(t, dir); after != before {
		t.Fatalf("the refusals changed the directory:\n%s\nwas\n%s", after, before)
	}
}

const removalAdvice = "if nothing is to be mounted here and no volume-init runs now, remove the directory"

// TestAdviceForAnEmptyMountPoint (rc5, review 7d5 N6): a volume_dir whose file
// system is not mounted looks like an interrupted volume-init. The advice to
// remove it has to say so, or a new volume is made that a later mount hides.
func TestAdviceForAnEmptyMountPoint(t *testing.T) {
	c, _ := fixtureConfig(t)
	if err := os.Mkdir(c.VolumeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := initVolume(t.Context(), c); err == nil || !strings.Contains(err.Error(), removalAdvice) {
		t.Fatalf("the refusal should say %q: %v", removalAdvice, err)
	}
}

// TestNewJSONKeepsAnExistingFile (7d5): the rename of a publication would replace
// the file, and with it an identity.
func TestNewJSONKeepsAnExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.json")
	if err := writeNewJSON(t.Context(), path, "first"); err != nil {
		t.Fatal(err)
	}
	if err := writeNewJSON(t.Context(), path, "second"); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("the second write: %v", err)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "\"first\"\n" {
		t.Fatalf("the file holds %q, %v", raw, err)
	}
}

func wantNoRemoval(t *testing.T, err error, path string) {
	t.Helper()
	if err == nil {
		t.Fatal("the directory was accepted")
	}
	s := err.Error()
	if !strings.Contains(s, path) || !strings.Contains(s, "data may be there") || !strings.Contains(s, "do not remove or change anything") || strings.Contains(s, "remove the directory") {
		t.Fatalf("the refusal should name %s and advise to change nothing: %v", path, err)
	}
}

// TestNoRemovalOfAForeignVolumeDir (7d5, review B1): volume_dir names a directory
// that is not of HomelabFS.
func TestNoRemovalOfAForeignVolumeDir(t *testing.T) {
	c, _ := fixtureConfig(t)
	if err := os.Mkdir(c.VolumeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.VolumeDir, "thesis.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := initVolume(t.Context(), c)
	wantNoRemoval(t, err, filepath.Join(c.VolumeDir, "volume.json"))
}

// TestNoRemovalOfAVolumeWithData (7d5, review B1): without the contents of
// workspaces the data is still in source.
func TestNoRemovalOfAVolumeWithData(t *testing.T) {
	c, _ := fixtureConfig(t)
	if _, err := initVolume(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	l, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	send(t, l, fsapi.Command{Operation: fsapi.Create, Parent: l.service.FrontendInfo().Root, Name: "kept", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if err := l.close(); err != nil {
		t.Fatal(err)
	}
	ws, path := filepath.Join(c.VolumeDir, "workspaces"), filepath.Join(c.VolumeDir, "volume.json")
	if err := errors.Join(os.RemoveAll(ws), os.Mkdir(ws, 0o700), os.Remove(path)); err != nil {
		t.Fatal(err)
	}
	_, err = inspectVolume(c)
	wantNoRemoval(t, err, path)
	_, err = initVolume(t.Context(), c)
	wantNoRemoval(t, err, path)
}

// TestNoRemovalOfAForeignControlDir (7d5): the same for a control_dir that holds
// more than node-init makes.
func TestNoRemovalOfAForeignControlDir(t *testing.T) {
	c, _ := fixtureConfig(t)
	path := filepath.Join(c.ControlDir, "node.json")
	if err := errors.Join(os.Remove(path), os.WriteFile(filepath.Join(c.ControlDir, "thesis.txt"), []byte("mine"), 0o600)); err != nil {
		t.Fatal(err)
	}
	wantNoRemoval(t, checkNode(c), path)
}
