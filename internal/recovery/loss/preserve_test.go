package loss

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func TestDirPreserverMovesOnceAndVerifies(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "streams", "a")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string]string{"frames": "K1\n", "sub/control": "root"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, before, err := Manifest(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	d := DirPreserver{Root: func(record.Launch) string { return root }, Rel: func(Preserve) string { return "streams/a" }}
	tr := record.UUID{0: 7, 15: 7}
	h, err := d.Preserve(ctx, tr, Preserve{})
	if err != nil || h != before {
		t.Fatalf("manifest changed by the move: %v", err)
	}
	if again, err := d.Preserve(ctx, tr, Preserve{}); err != nil || again != h {
		t.Fatalf("retry after the move: %v", err)
	}
	if err := d.Verify(ctx, tr, Preserve{}, h); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, PreservedDir, tr.String(), "streams/a/frames"), []byte("K9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.Verify(ctx, tr, Preserve{}, h); err == nil {
		t.Fatal("tampered preserved tree verified")
	}
	escape := DirPreserver{Root: d.Root, Rel: func(Preserve) string { return "../outside" }}
	if _, err := escape.Preserve(ctx, tr, Preserve{}); err == nil {
		t.Fatal("path outside the pool accepted")
	}
}
