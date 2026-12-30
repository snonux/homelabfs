package cluster

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Only the one launch that StartOrdered recorded is it: no plain launch, no second one, no
// other launch and no changed record.
func TestOnlyOrdered(t *testing.T) {
	launch := func(dir string, start func(context.Context, string, fsapi.UUID, fsapi.UUID) (*Lifetime, error)) Identity {
		t.Helper()
		l, err := start(t.Context(), dir, testID(1), testID(2))
		if err != nil {
			t.Fatal(err)
		}
		id := l.Identity()
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		return id
	}
	plain := newControl(t)
	if id := launch(plain, Start); OnlyOrdered(t.Context(), plain, id) == nil {
		t.Error("a launch without an order")
	}
	dir := newControl(t)
	first := launch(dir, StartOrdered)
	if err := OnlyOrdered(t.Context(), dir, first); err != nil {
		t.Fatal(err)
	}
	other := first
	other.Node = testID(3)
	if OnlyOrdered(t.Context(), dir, other) == nil {
		t.Error("the launch of another node")
	}
	if second := launch(dir, StartOrdered); OnlyOrdered(t.Context(), dir, first) == nil || OnlyOrdered(t.Context(), dir, second) == nil {
		t.Error("two launches")
	}
	dir = newControl(t)
	first = launch(dir, StartOrdered)
	if err := os.WriteFile(filepath.Join(dir, orderDir, orderName(1, first.Incarnation)), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if OnlyOrdered(t.Context(), dir, first) == nil {
		t.Error("a changed record")
	}
}
