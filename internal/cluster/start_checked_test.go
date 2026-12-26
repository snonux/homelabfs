package cluster

import (
	"errors"
	"os"
	"testing"
)

func TestVersionGateLifetimeCheck(t *testing.T) {
	dir := newControl(t)
	refused := errors.New("inventory refused")
	l, err := StartChecked(t.Context(), dir, testID(1), testID(2), func() error {
		if other, err := Start(t.Context(), dir, testID(1), testID(2)); err == nil {
			_ = other.Close()
			t.Fatal("check was outside the lifetime lock")
		}
		return refused
	})
	if !errors.Is(err, refused) || l != nil {
		t.Fatalf("lifetime %v: %v", l, err)
	}
	if names, err := os.ReadDir(dir); err != nil || len(names) != 1 || names[0].Name() != "node.json" {
		t.Fatalf("check wrote files: %v %v", names, err)
	}
	next, err := Start(t.Context(), dir, testID(1), testID(2))
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}
