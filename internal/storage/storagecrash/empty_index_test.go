package storagecrash

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task rc5: a start refuses a kept index.db of 0 bytes before bbolt opens it. Before,
// bbolt filled the file, and the start decided over what it had just written.

// startOutcome is what a start decided. Texts that name the volume's directory have
// it replaced, and a reason ends at "open index:": what follows names the fault, and
// an empty file is another one than a file without buckets.
type startOutcome struct {
	Error, Refused   string
	ReuseRefused     bool
	Reused           bool
	Fallbacks        int
	Anchor           uint64
	Workspaces       uint64
	Served, Snapshot string
}

func outcomeOf(t *testing.T, v volume, want map[string][]byte, change func(*node)) (o startOutcome) {
	t.Helper()
	plain := func(s string) string {
		s, _, _ = strings.Cut(strings.ReplaceAll(s, v.Base, "BASE"), "open index:")
		return s
	}
	n, err := startOnWith(t, v, nil, nil, change)
	o.Workspaces = latestWorkspace(v.Base)
	if err != nil {
		o.Error, o.ReuseRefused = plain(err.Error()), errors.Is(err, storage.ErrReuseRefused)
		return o
	}
	defer n.close()
	s := n.service.Reuse()
	o.Refused, o.Reused, o.Fallbacks = plain(s.Refused), s.Reused, s.Fallbacks
	o.Anchor = storage.MarkSequence(n.service.Trim().Anchor)
	got, err := n.snapshot()
	o.Served, o.Snapshot = fmt.Sprintf("%d files, %v", len(got), err), diff(got, want)
	if err = n.stop(); err != nil {
		t.Fatal(err)
	}
	return o
}

// TestEmptyIndexDecidesAsFilled starts two copies of one volume twice each: one with
// an index.db of 0 bytes, one with the file that bbolt makes of it, which is what
// every start decided over before. Each start must end the same way for both, and
// leave the store with the empty file byte for byte as it was.
func TestEmptyIndexDecidesAsFilled(t *testing.T) {
	plainVolume, plainWant := cleanVolume(t, 1)
	floored, flooredWant := trimmedVolume(t, 1, 120)
	off := func(n *node) { n.reuseOff, n.c.Storage.Trim = true, false } // Trim needs Reuse
	for _, c := range []struct {
		name   string
		v      volume
		want   map[string][]byte
		change func(*node)
		serves bool
	}{
		{"no floor", plainVolume, plainWant, func(*node) {}, true},
		{"no floor, no fresh workspace", plainVolume, plainWant, func(n *node) { n.noFresh = true }, false},
		{"no floor, Reuse off", plainVolume, plainWant, off, true},
		{"floor", floored, flooredWant, func(*node) {}, false},
		{"floor, no fresh workspace", floored, flooredWant, func(n *node) { n.noFresh = true }, false},
		{"floor, Reuse off", floored, flooredWant, off, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			empty, filled := copyVolume(t, c.v), copyVolume(t, c.v)
			emptyIndex(t, empty)
			fillAsBolt(t, emptyIndex(t, filled))
			store := workspaceDir(empty.Base, 1)
			before := fileTree(t, store)
			for i := range 2 {
				got, today := outcomeOf(t, empty, c.want, c.change), outcomeOf(t, filled, c.want, c.change)
				t.Logf("start %d: %+v", i+1, got)
				if got != today {
					t.Errorf("start %d decides otherwise:\nempty  %+v\nfilled %+v", i+1, got, today)
				}
				if served := got.Error == "" && got.Snapshot == ""; served != c.serves {
					t.Errorf("start %d: served %v, want %v", i+1, served, c.serves)
				}
				if err := sameTree(before, fileTree(t, store)); err != nil {
					t.Errorf("start %d changed the store: %v", i+1, err)
				}
			}
		})
	}
}

// emptyIndex leaves 0 bytes of the kept index.
func emptyIndex(t *testing.T, v volume) string {
	t.Helper()
	path := filepath.Join(workspaceDir(v.Base, 1), "data", "index.db")
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	return path
}

// fillAsBolt opens the empty file as a start did before, which fills it.
func fillAsBolt(t *testing.T, path string) {
	t.Helper()
	if _, err := index.OpenBolt(path, index.BoltOptions{Layout: index.V2, Existing: true}); !errors.Is(err, index.ErrCorrupt) {
		t.Fatalf("an empty index opened for writing: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		t.Fatalf("bbolt left the file empty: %v", err)
	}
}
