package nfsfront

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// TestReusePointerLeftovers (task j65): the states a kill inside
// writeReusePointer (REUSE.tmp create and truncate, write, fsync, rename)
// or before it leaves. The pointer appears only by the rename, so a start
// ignores REUSE.tmp whatever it holds and reuses the named workspace; with
// no pointer yet it rebuilds in a new workspace and keeps the orphan. Every
// acknowledged byte is served, and the next start reuses again.
func TestReusePointerLeftovers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tmp     []byte // REUSE.tmp's content; nil for no file
		pointer bool   // REUSE is there
	}{
		{"tmp empty", []byte{}, true},
		{"tmp short", []byte("0b"), true},
		{"tmp written, first start", []byte("00000000-0000-4000-8000-000000000001\n"), false},
		{"no pointer, first start", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRigReusing(t, nfsbudget.Default())
			acked := exhaustSmallWrites(t, r, 100)
			ws := filepath.Join(r.dir, "workspaces")
			first := reusePointer(t, r.dir)
			r.stop()
			if tc.tmp != nil {
				if err := os.WriteFile(filepath.Join(ws, "REUSE.tmp"), tc.tmp, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.pointer {
				if err := os.Remove(filepath.Join(ws, "REUSE")); err != nil {
					t.Fatal(err)
				}
			}
			r.start()
			if s, got := r.vol.Service.Reuse(), reusePointer(t, r.dir); s.Reused != tc.pointer || (got == first) != tc.pointer {
				t.Fatalf("pointer %v: status %+v, workspace %s -> %s", tc.pointer, s, first, got)
			}
			if _, err := os.Stat(filepath.Join(ws, first, "data", "index.db")); err != nil {
				t.Fatalf("the first workspace is not preserved: %v", err)
			}
			if _, err := os.Stat(filepath.Join(ws, "REUSE.tmp")); !os.IsNotExist(err) {
				t.Fatalf("REUSE.tmp after a start: %v, want it renamed", err)
			}
			c := r.dial()
			checkSmall(t, c, c.mnt("/"), acked)
			r.restart()
			if s := r.vol.Service.Reuse(); !s.Reused {
				t.Fatalf("the start after it did not reuse: %+v", s)
			}
		})
	}
}
