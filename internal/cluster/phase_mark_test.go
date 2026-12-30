package cluster

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// markedBinding is, byte for byte, what every build before the mark has to refuse.
func markedBinding(cluster fsapi.UUID) string {
	return strings.Replace(binding(cluster), `"format_version":1`, `"format_version":2`, 1)
}

func readBinding(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, bindingName))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The mark (Transactions part 6, item 8, D1) stays over every kind of start, nothing else
// in the binding changes, and no start makes it by itself.
func TestTheMarkForPhaseSlotsStays(t *testing.T) {
	dir := newControl(t)
	ordered := func(ctx context.Context, dir string, c, n fsapi.UUID) (*Lifetime, error) {
		return StartOrdered(ctx, dir, c, n)
	}
	replica := func(ctx context.Context, dir string, c, n fsapi.UUID) (*Lifetime, error) {
		return StartReplicaOnly(ctx, dir, c, n, testID(70))
	}
	for i, start := range []func(context.Context, string, fsapi.UUID, fsapi.UUID) (*Lifetime, error){ordered, replica, ordered, Start} {
		l, err := start(t.Context(), dir, testID(1), testID(2))
		if err != nil {
			t.Fatal(i, err)
		}
		want := binding(testID(1))
		if i >= 2 {
			want = markedBinding(testID(1))
		}
		if got := readBinding(t, dir); got != want || l.PhaseSlots() != (i >= 2) {
			t.Fatalf("start %d: %s, PhaseSlots %v", i, got, l.PhaseSlots())
		}
		if i >= 1 {
			for range 2 {
				if err := l.MarkPhaseSlots(t.Context()); err != nil || !l.PhaseSlots() || readBinding(t, dir) != markedBinding(testID(1)) {
					t.Fatal(i, err, l.PhaseSlots(), readBinding(t, dir))
				}
			}
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	wantRefused(t, dir, testID(90), "another cluster/node")
}

// A closed lifetime has no lock any more, so it changes nothing.
func TestAClosedLifetimeMarksNothing(t *testing.T) {
	dir := newControl(t)
	l, err := Start(t.Context(), dir, testID(1), testID(2))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.MarkPhaseSlots(t.Context()); err == nil || l.PhaseSlots() || readBinding(t, dir) != binding(testID(1)) {
		t.Fatal(err, l.PhaseSlots(), readBinding(t, dir))
	}
}

// A mark that could not be written is no mark, and the caller hears it.
func TestAMarkThatFailsIsNone(t *testing.T) {
	dir := newControl(t)
	l, err := Start(t.Context(), dir, testID(1), testID(2))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	if err := os.MkdirAll(filepath.Join(dir, bindingName+".tmp", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := l.MarkPhaseSlots(t.Context()); err == nil || l.PhaseSlots() || readBinding(t, dir) != binding(testID(1)) {
		t.Fatal(err, l.PhaseSlots(), readBinding(t, dir))
	}
}

// A version after this one is refused by its number, and nothing is changed.
func TestALaterBindingIsRefusedByItsVersion(t *testing.T) {
	for _, version := range []string{"0", "3", "17"} {
		dir := newControl(t)
		raw := strings.Replace(binding(testID(1)), `"format_version":1`, `"format_version":`+version, 1)
		writeTestFile(t, filepath.Join(dir, bindingName), raw)
		wantRefused(t, dir, testID(1), "version "+version, "does not know")
	}
}

// Wherever the power goes while the mark is written, the node starts again, with the
// binding of before or the marked one.
func TestTheMarkCutAnywhere(t *testing.T) {
	ctx := context.Background()
	start := func(c *vfstest.Cut, n byte) error {
		_, err := persistLifetime(ctx, c, testID(1), testID(2), func() (fsapi.UUID, error) { return testID(n), nil })
		return err
	}
	seen := map[uint64]int{}
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		c.Owner = uint32(os.Geteuid())
		if err := start(c, 20); err != nil {
			t.Fatal(err)
		}
	},
		func(_ *testing.T, c *vfstest.Cut) error { return markBinding(ctx, c, testID(1), testID(2)) },
		func(t *testing.T, c *vfstest.Cut) {
			raw, err := readManifest(ctx, c, bindingName)
			var m clusterManifest
			if err != nil || json.Unmarshal(raw, &m) != nil || string(raw) != binding(testID(1)) && string(raw) != markedBinding(testID(1)) {
				t.Fatalf("after the cut: %q %v", raw, err)
			}
			seen[m.FormatVersion]++
			if err := start(c, 21); err != nil {
				t.Fatalf("the start after the cut: %v", err)
			}
			if v, err := boundVersion(ctx, c); err != nil || v != m.FormatVersion {
				t.Fatal(v, err)
			}
		})
	if seen[1] == 0 || seen[2] == 0 {
		t.Fatalf("the cuts show only %v", seen)
	}
}
