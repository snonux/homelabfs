package cluster

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

func binding(cluster fsapi.UUID) string {
	return `{"format_version":1,"cluster_id":"` + cluster.String() + `","node_id":"` + testID(2).String() + `"}` + "\n"
}

// TestFirstStartCutAnywhere (7d5): wherever the power goes during the first
// start of a node, the next start works and binds the same cluster.
func TestFirstStartCutAnywhere(t *testing.T) {
	ctx := context.Background()
	start := func(c *vfstest.Cut, n byte) error {
		_, err := persistLifetime(ctx, c, testID(1), testID(2), func() (fsapi.UUID, error) { return testID(n), nil })
		return err
	}
	vfstest.Sweep(t, func(_ *testing.T, c *vfstest.Cut) { c.Owner = uint32(os.Geteuid()) },
		func(_ *testing.T, c *vfstest.Cut) error { return start(c, 20) },
		func(t *testing.T, c *vfstest.Cut) {
			f, err := c.Open(ctx, "cluster.json", os.O_RDONLY, 0)
			if err == nil {
				raw := make([]byte, 4096)
				n, _ := f.ReadAt(ctx, raw, 0)
				if string(raw[:n]) != binding(testID(1)) {
					t.Fatalf("the cut shows cluster.json unfinished: %q", raw[:n])
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			if err := start(c, 21); err != nil {
				t.Fatalf("the start after the cut: %v", err)
			}
		})
}

// controlWith is a control directory whose cluster.json holds raw (no file
// for "missing"), of a node that ran before when ran is set.
func controlWith(t *testing.T, raw string, ran bool) string {
	t.Helper()
	dir := newControl(t)
	if ran {
		l, err := Start(context.Background(), dir, testID(1), testID(2))
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(dir, "cluster.json")); err != nil {
			t.Fatal(err)
		}
	}
	if raw != "missing" {
		writeTestFile(t, filepath.Join(dir, "cluster.json"), raw)
	}
	return dir
}

// TestUnfinishedClusterBinding (7d5): an unfinished cluster.json of an older
// version is finished only when no start of this node ever got past it.
func TestUnfinishedClusterBinding(t *testing.T) {
	whole := binding(testID(1))
	for name, raw := range map[string]string{"empty": "", "short": whole[:40], "one byte": "{", "missing": "missing"} {
		t.Run(name+", never ran", func(t *testing.T) {
			dir := controlWith(t, raw, false)
			l, err := Start(context.Background(), dir, testID(1), testID(2))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = l.Close() }()
			if got, err := os.ReadFile(filepath.Join(dir, "cluster.json")); err != nil || string(got) != whole {
				t.Fatalf("cluster.json %q, %v", got, err)
			}
		})
		// The configuration may name another cluster by now: a node that ran must
		// not come back as a member of it.
		for _, cluster := range []fsapi.UUID{testID(1), testID(90)} {
			t.Run(name+", ran before, cluster "+cluster.String(), func(t *testing.T) {
				dir := controlWith(t, raw, true)
				wantRefused(t, dir, cluster, "incarnations", "do not delete")
			})
		}
	}
}

// TestDamagedClusterBindingIsKept (7d5): bytes that the first start of this
// node would not have written are no unfinished file, and other state in the
// control directory can depend on the binding.
func TestDamagedClusterBindingIsKept(t *testing.T) {
	whole := binding(testID(1))
	for name, raw := range map[string]string{
		"beginning for another cluster": binding(testID(90))[:80],
		"zeros at the end":              whole[:40] + strings.Repeat("\x00", len(whole)-40),
		"zeros only":                    strings.Repeat("\x00", len(whole)),
		"not JSON":                      "}",
	} {
		t.Run(name, func(t *testing.T) {
			wantRefused(t, controlWith(t, raw, false), testID(1), "cluster.json")
		})
	}
	for name, raw := range map[string]string{"empty": "", "short": whole[:40]} {
		t.Run(name+", with a journal", func(t *testing.T) {
			dir := controlWith(t, raw, false)
			if err := os.MkdirAll(filepath.Join(dir, "normal-journal", "origin-v3"), 0o700); err != nil {
				t.Fatal(err)
			}
			wantRefused(t, dir, testID(1), "normal-journal")
		})
		t.Run(name+", with an empty journal root", func(t *testing.T) {
			dir := controlWith(t, raw, false)
			// The daemon makes it before it binds the cluster.
			if err := os.Mkdir(filepath.Join(dir, "normal-journal"), 0o700); err != nil {
				t.Fatal(err)
			}
			l, err := Start(context.Background(), dir, testID(1), testID(2))
			if err != nil {
				t.Fatal(err)
			}
			_ = l.Close()
		})
	}
}

// TestUnfinishedNodeIdentityIsNeverReplaced (7d5): node.json is this node's
// identity. No start makes a new one.
func TestUnfinishedNodeIdentityIsNeverReplaced(t *testing.T) {
	for name, raw := range map[string]string{"empty": "", "short": `{"format_version":1,"node`, "missing": ""} {
		t.Run(name, func(t *testing.T) {
			dir := newControl(t)
			path := filepath.Join(dir, "node.json")
			if name == "missing" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			} else {
				writeTestFile(t, path, raw)
			}
			wantRefused(t, dir, testID(1), path)
		})
	}
}

// wantRefused starts the node, wants a refusal which names every word, and
// wants the control directory unchanged.
func wantRefused(t *testing.T, dir string, cluster fsapi.UUID, words ...string) {
	t.Helper()
	before := tree(t, dir)
	l, err := Start(context.Background(), dir, cluster, testID(2))
	if err == nil {
		_ = l.Close()
		t.Fatal("the start was accepted")
	}
	for _, word := range append(words, dir) {
		if !strings.Contains(err.Error(), word) {
			t.Errorf("the refusal does not name %q: %v", word, err)
		}
	}
	if after := tree(t, dir); after != before {
		t.Fatalf("the refused start changed the directory:\n%s\nwas\n%s", after, before)
	}
}

func tree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		b.WriteString(p + "\n")
		if d.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		b.Write(append(raw, '\n'))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestEmptyIncarnationsCountAsUse (7d5): incarnations is made only after
// cluster.json is durable, so even an empty one shows that a start got past it.
func TestEmptyIncarnationsCountAsUse(t *testing.T) {
	for _, raw := range []string{"", "missing"} {
		dir := controlWith(t, raw, false)
		if err := os.Mkdir(filepath.Join(dir, "incarnations"), 0o700); err != nil {
			t.Fatal(err)
		}
		wantRefused(t, dir, testID(1), "incarnations", "do not delete")
	}
}
