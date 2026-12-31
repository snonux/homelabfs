package daemoncli

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// A starts again and finds nobody. The command that was done before is run again, as the help says, and must not hear that nothing was done.
func TestReview9iTheCommandAgainAtAnAThatStartsAlone(t *testing.T) {
	s := newTxnCluster(t)
	s.run(txnServeOptions())
	s.file(1, "a", "of B")
	log := filepath.Join(s.configs[0].ControlDir, serveAdminAudit)
	size := func() int64 {
		st, err := os.Stat(log)
		if err != nil {
			t.Fatal(err)
		}
		return st.Size()
	}
	before := size()
	s.did(0, admin.TransactionCommitted, "", 1, "rename", "/a", "/b")
	t.Logf("one command takes %d bytes of the audit log's %d", size()-before, 4<<20)
	s.reboot(func(int, string) {}) // all three end, and a new lifetime of A gets their disks
	s.startOne(0, txnServeOptions())
	defer s.stopOne(0)
	s.await("the socket", func() bool {
		_, err := os.Stat(filepath.Join(s.configs[0].ControlDir, serveAdminSocket))
		return err == nil
	})
	got, err := s.commands(0, 1, "rename", "/a", "/b")
	t.Logf("%+v, %v", got, err)
	if got.State == admin.TransactionRefused {
		t.Errorf("it was done before the start, and the command says %q", err)
	}
}
