package vfstest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

type parentDisk struct {
	Disk
	calls   []string
	failure error
	at      int
}

func (d *parentDisk) SyncDir(ctx context.Context, parent string) error {
	d.calls = append(d.calls, parent)
	if len(d.calls) == d.at {
		return d.failure
	}
	return d.Disk.SyncDir(ctx, parent)
}

// CheckParents checks the sync of each name, including after an earlier
// attempt created the directory but did not make its name durable.
func CheckParents(t *testing.T, dir string, ensure func(Disk) error) {
	t.Helper()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	d := &parentDisk{Disk: sim, failure: errors.New("parent sync failed")}
	want := []string{"."}
	parts := strings.Split(dir, "/")
	for i := 1; i < len(parts); i++ {
		want = append(want, strings.Join(parts[:i], "/"))
	}
	for i := range want {
		d.at = i + 1
		for range 2 {
			d.calls = nil
			if err := ensure(d); !errors.Is(err, d.failure) || !slices.Equal(d.calls, want[:i+1]) {
				t.Fatalf("sync %s: got %v, want %v: %v", want[i], d.calls, want[:i+1], err)
			}
		}
	}
	d.calls, d.at = nil, 0
	if err := ensure(d); err != nil || !slices.Equal(d.calls, want) {
		t.Fatalf("retry: got %v, want %v: %v", d.calls, want, err)
	}
}
