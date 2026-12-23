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

// TestInterruptedVolumeInitIsRefused (task j65): initVolume writes
// volume.json last, so a kill before it leaves the private roots and a
// durable VOLUME_INIT without a manifest, and a kill inside its write an
// empty manifest. Every start refuses that directory, a new volume-init
// refuses it too (g65: the refusal is correct, the first one had not
// returned), and nothing in it changes.
func TestInterruptedVolumeInitIsRefused(t *testing.T) {
	for _, manifest := range []string{"missing", "empty"} {
		t.Run(manifest, func(t *testing.T) {
			c, name := fixtureConfig(t)
			var out, logs bytes.Buffer
			initArgs := []string{"volume-init", "--config", name, "--disposable-validation"}
			if err := Run(t.Context(), initArgs, &out, &logs); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(c.VolumeDir, "volume.json")
			err := os.Remove(path)
			if err == nil && manifest == "empty" {
				err = os.WriteFile(path, nil, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			before := treeOf(t, c.VolumeDir)
			if err := Run(t.Context(), initArgs, &out, &logs); !errors.Is(err, fs.ErrExist) || !strings.Contains(err.Error(), "existing resources preserved") {
				t.Fatalf("a new volume-init: %v, want the existing directory refused", err)
			}
			for _, args := range [][]string{
				{"inspect", "--config", name},
				{"mount", "--config", name, "--disposable-validation", "--self-client"},
			} {
				err := Run(t.Context(), args, &out, &logs)
				if err == nil || manifest == "missing" && !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("%s: %v, want the unfinished volume refused", args[0], err)
				}
			}
			if after := treeOf(t, c.VolumeDir); after != before {
				t.Fatalf("the unfinished volume changed:\n%s\nwas\n%s", after, before)
			}
		})
	}
}

// treeOf lists every path under dir with its mode and content.
func treeOf(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		b.WriteString(p + " " + d.Type().String())
		if !d.IsDir() {
			raw, e := os.ReadFile(p)
			if e != nil {
				return e
			}
			b.Write(raw)
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}
