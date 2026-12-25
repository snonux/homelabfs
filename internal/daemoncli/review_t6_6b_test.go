package daemoncli

// Independent review of T6 slices 6a (after its block) and 6b. See REVIEW-ad5-t6-2.md.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// Real daemons in the forms of the lab: retention and the admin socket, mixed keys, a formation
// while they run, and a restart of all of them. The control directories have everything that must
// hold nobody: a pipe, links, the socket of a killed program, half an answer. Nobody is held.
func TestReviewT66bDaemonsBesideJunk(t *testing.T) {
	for name, with := range map[string][]int{"all": {0, 1, 2}, "A": {0}, "B and C": {1, 2}} {
		t.Run(name, func(t *testing.T) {
			s := newCatchUpCluster(t)
			for m, c := range s.configs {
				s.setKeys(m, func(c *Config) { c.AllOriginRetention = slices.Contains(with, m) })
				dir := filepath.Join(c.ControlDir, participant.Directory, uuidN(1).String(), uuidN(90).String())
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				for _, err := range []error{
					os.WriteFile(filepath.Join(dir, "s00019.hfsntpa.tmp"), []byte("half"), 0o600),
					syscall.Mkfifo(filepath.Join(c.ControlDir, "pipe"), 0o600),
					os.Symlink("nowhere", filepath.Join(c.ControlDir, "participant-v1.old")),
					syscall.Mknod(filepath.Join(c.ControlDir, "old.sock"), syscall.S_IFSOCK|0o600, 0),
				} {
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			clean := func(when string) {
				t.Helper()
				for m, l := range s.logs {
					if strings.Contains(l.String(), "after an answer to a takeover") {
						t.Fatalf("daemon %d, %s, was held:\n%s", m, when, l.String())
					}
				}
			}
			s.run(retentionServeOptions)
			clean("formed")
			s.restart(retentionServeOptions)
			clean("restarted")
		})
	}
}
