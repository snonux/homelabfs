package cluster

import (
	"os"
	"path/filepath"
	"testing"
)

func replicaStart(t *testing.T, dir string, boot byte) *Lifetime {
	t.Helper()
	l, err := StartReplicaOnly(t.Context(), dir, testID(1), testID(2), testID(boot))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := l.Close(); err != nil {
			t.Error(err)
		}
	})
	return l
}

func TestReplicaBootAllLaunches(t *testing.T) {
	dir := newControl(t)
	for _, tc := range []struct {
		boot byte
		want bool
	}{{7, false}, {7, false}, {8, true}, {7, false}, {9, true}} {
		l := replicaStart(t, dir, tc.boot)
		b, ok, err := l.ReplicaBoot(t.Context())
		if err != nil || ok != tc.want || ok && b != testID(tc.boot) || !ok && b.Valid() {
			t.Fatalf("boot %d got %v %v %v", tc.boot, b, ok, err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		if b, ok, err := l.ReplicaBoot(t.Context()); err == nil || ok || b.Valid() {
			t.Fatalf("closed lifetime %v %v %v", b, ok, err)
		}
	}
}

func TestReplicaBootMissingEvidence(t *testing.T) {
	dir := newControl(t)
	orderedStart(t, dir, Identity{})
	if err := replicaStart(t, dir, 7).Close(); err != nil {
		t.Fatal(err)
	}
	l := replicaStart(t, dir, 8)
	if b, ok, err := l.ReplicaBoot(t.Context()); err == nil || ok || b.Valid() {
		t.Fatalf("unproven first launch %v %v %v", b, ok, err)
	}
}

func TestReplicaBootRejectsChangedRecord(t *testing.T) {
	dir := newControl(t)
	a := replicaStart(t, dir, 7)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	l := replicaStart(t, dir, 8)
	path := filepath.Join(dir, "replica-only-v1-"+a.Identity().Incarnation.String()+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-7] ^= 1
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if b, ok, err := l.ReplicaBoot(t.Context()); err == nil || ok || b.Valid() {
		t.Fatalf("damaged receipt %v %v %v", b, ok, err)
	}
}
