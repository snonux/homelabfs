package daemoncli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	want := "remove the directory"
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
