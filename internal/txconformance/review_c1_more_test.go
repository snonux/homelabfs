//go:build unix

package txconformance_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/txconformance"
)

// A mount that shows an older list of the folder, back at the place before, while the file goes on. No transaction did that.
func TestReviewC1WatchSeesAnOlderList(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "w")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, txconformance.MovedName(0)), 0o700))
	save := func(n int) {
		must(os.WriteFile(filepath.Join(root, "new"), txconformance.SavedText(n), 0o600))
		must(os.Rename(filepath.Join(root, "new"), filepath.Join(dir, txconformance.SavedName)))
	}
	save(0)
	f := &txconformance.Folders{Roots: [2]string{root, root}}
	done := make(chan error, 1)
	go func() {
		a, err := f.Do(txconformance.FileOp{Do: txconformance.OpWatch, Path: "w", Target: "w/stop"})
		t.Logf("%s", a.Data)
		done <- err
	}()
	at := func(n int) string { return filepath.Join(dir, txconformance.MovedName(n)) }
	for n := 1; n <= 8; n++ {
		save(n)
		must(os.Rename(at(n-1), at(n)))
		time.Sleep(5 * time.Millisecond)
		// the older list for a while
		must(os.Rename(at(n), at(n-1)))
		time.Sleep(5 * time.Millisecond)
		must(os.Rename(at(n-1), at(n)))
		time.Sleep(5 * time.Millisecond)
	}
	must(os.Mkdir(filepath.Join(dir, "stop"), 0o700))
	if err := <-done; err == nil {
		t.Error("the look has seen nothing wrong")
	} else {
		t.Log(err)
	}
}
