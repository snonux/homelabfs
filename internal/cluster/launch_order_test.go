package cluster

import (
	"os"
	"path/filepath"
	"testing"
)

func orderedStart(t *testing.T, dir string, previous Identity) Identity {
	t.Helper()
	l, err := StartOrdered(t.Context(), dir, testID(1), testID(2))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	}()
	if id, ok := l.Previous(); id != previous || ok != previous.Incarnation.Valid() {
		t.Fatalf("previous %v, %v, want %v", id, ok, previous)
	}
	assertIncarnation(t, dir, l.Identity())
	return l.Identity()
}

func TestOrderedLifetime(t *testing.T) {
	dir := newControl(t)
	var last Identity
	for range 4 {
		last = orderedStart(t, dir, last)
	}
	plain, err := Start(t.Context(), dir, testID(1), testID(2))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := plain.Previous(); ok {
		t.Fatal("ordinary start supplied predecessor")
	}
	if err := plain.Close(); err != nil {
		t.Fatal(err)
	}
	refuseOrder(t, dir)
}

func refuseOrder(t *testing.T, dir string) {
	t.Helper()
	if l, err := StartOrdered(t.Context(), dir, testID(1), testID(2)); err == nil {
		_ = l.Close()
		t.Fatal("ordered lifetime accepted incomplete history")
	}
}

func TestOrderedLifetimeDamage(t *testing.T) {
	for _, damage := range []string{"missing order", "edited order", "link", "missing launch", "wrong launch", "mode", "unknown entry"} {
		t.Run(damage, func(t *testing.T) {
			dir := newControl(t)
			first := orderedStart(t, dir, Identity{})
			next := orderedStart(t, dir, first)
			d := filepath.Join(dir, orderDir)
			entries, err := os.ReadDir(d)
			if err != nil || len(entries) != 2 {
				t.Fatalf("order %v: %v", entries, err)
			}
			a, b := filepath.Join(d, entries[0].Name()), filepath.Join(d, entries[1].Name())
			old := filepath.Join(dir, incarnationsDir, first.Incarnation.String()+".json")
			switch damage {
			case "missing order":
				err = os.Rename(b, b+".saved")
			case "edited order":
				err = os.WriteFile(b, []byte("{}\n"), 0600)
			case "link":
				err = os.Link(a, filepath.Join(dir, "other"))
			case "missing launch":
				err = os.Rename(old, filepath.Join(dir, "other"))
			case "wrong launch":
				var raw []byte
				raw, err = os.ReadFile(filepath.Join(dir, incarnationsDir, next.Incarnation.String()+".json"))
				if err == nil {
					err = os.WriteFile(old, raw, 0600)
				}
			case "mode":
				err = os.Chmod(d, 0755)
			case "unknown entry":
				err = os.Mkdir(filepath.Join(d, "foreign"), 0700)
			}
			if err != nil {
				t.Fatal(err)
			}
			refuseOrder(t, dir)
		})
	}
}
