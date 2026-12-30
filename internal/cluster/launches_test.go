package cluster

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestLaunchesListsEveryStart(t *testing.T) {
	dir := newControl(t)
	disk, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	if _, err := Launches(t.Context(), disk); err == nil {
		t.Fatal("a directory without a start has none, and that is no answer")
	}
	var want []fsapi.UUID
	for range 3 {
		l, err := Start(t.Context(), dir, testID(1), testID(2))
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, l.Identity().Incarnation)
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Launches(t.Context(), disk)
	if err != nil || len(got) != 3 || slices.ContainsFunc(want, func(w fsapi.UUID) bool { return !slices.Contains(got, w) }) {
		t.Fatalf("%v, want %v: %v", got, want, err)
	}
	if err := os.WriteFile(filepath.Join(dir, incarnationsDir, "note"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Launches(t.Context(), disk); err == nil {
		t.Fatal("a strange name was passed over")
	}
}
