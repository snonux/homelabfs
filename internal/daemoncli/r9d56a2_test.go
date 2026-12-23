package daemoncli

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Review of 9d5 slice 6a, round 2: somebody follows the steps of A's log on a
// volume that does hold data. The tests of a finding only show it.

// Finding R2-1: C holds the only copy of an acknowledged write and refuses. A's
// log lists C as "no session yet" and gives the steps, a replacement included.
// Who follows them gets an empty volume.
func TestR9d56a2StepsReplaceTheRefusingHolder(t *testing.T) {
	s := onlyC(t)
	holder := s.configs[2]
	s.start(retentionServeOptions)
	s.install(0, 1)
	s.refuses(2, "origin-v3")
	s.await("the steps", func() bool {
		err := s.serves[0].node.Replication().FirstWriteWait()
		return err != nil && strings.Contains(err.Error(), holder.NodeID) && !strings.Contains(err.Error(), s.configs[1].NodeID)
	})
	t.Logf("A: %v", s.serves[0].node.Replication().FirstWriteWait())
	t.Logf("C holds %d files", len(s.journalFiles(2)))
	s.stop()
	s.replaceC()
	s.newStart()
	s.await("A to grant", func() bool {
		return s.serves[0].node.Replication().Ready() == nil && s.serves[0].node.Replication().FirstWriteWait() == nil
	})
	s.await("B READY", func() bool { return s.serves[1].node.Replication().Ready() == nil })
	_, err := s.call(1, clientRoot, createCommand(s.root(1), "file"))
	t.Logf("a CREATE of the name that the old volume holds: %v", err)
}

// The same steps without a replacement end in the refusal again.
func TestR9d56a2StepsWithTheHolder(t *testing.T) {
	s := onlyC(t)
	s.start(retentionServeOptions)
	s.install(0, 1)
	s.refuses(2, "origin-v3")
	s.reboot(func(int, string) {})
	s.start(retentionServeOptions)
	s.install(0, 1)
	s.refuses(2, "origin-v3")
	s.await("B READY", func() bool { return s.serves[1].node.Replication().Ready() == nil })
	_, err := s.call(1, clientRoot, createCommand(s.root(1), "over it"))
	refused(t, "a write beside the data", err, fsapi.Unavailable)
}

// C runs without the key; the operator sets it and restarts C, as A's log
// suggests. C's launch is another one now, so A goes on waiting, and names the
// steps.
func TestR9d56a2KeySetLater(t *testing.T) {
	s := newClientCluster(t)
	s.configs[2].AllOriginClientIO = false
	writeAllOrigin(t, configName(s.configs[2]), s.configs[2])
	s.start(retentionServeOptions)
	s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	t.Logf("A: %v", s.serves[0].node.Replication().FirstWriteWait())
	s.stopOne(2)
	s.configs[2].AllOriginClientIO = true
	writeAllOrigin(t, configName(s.configs[2]), s.configs[2])
	s.startOne(2, retentionServeOptions)
	s.await("C's install", func() bool { return s.serves[2].node.Replication().Installed() })
	s.await("the steps", func() bool {
		err := s.serves[0].node.Replication().FirstWriteWait()
		return err == nil || strings.Contains(err.Error(), "no session yet")
	})
	t.Logf("A, after C's restart with the key: %v", s.serves[0].node.Replication().FirstWriteWait())
}
