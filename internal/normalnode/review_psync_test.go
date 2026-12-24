package normalnode

import (
	"os"
	"path/filepath"
	"testing"
)

// Finding 7 of the review of ad5-promise-sync, cb1d14ce (REVIEW-ad5-promise-sync.md). The directory of the authority may be
// passed but not read by the daemon. Before the change such a node started; now it refuses. The document says so; the error should name the cure.
func TestReviewPSyncShowsAnUnreadableDirectoryStopsTheStart(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory; run this as another user")
	}
	dir := filepath.Join(t.TempDir(), "conf")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "authority")
	if err := InstallAuthorityFile(name, testAuthority(t)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, ok, err := LoadAuthorityFile(name)
	if err == nil {
		t.Fatalf("it loads: %v", ok)
	}
	t.Log(err)
}
