//go:build linux

package daemoncli

import (
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// The daemon with a real etcd: away, then there but refusing the daemon's certificate, then
// with a certificate that it takes. Each has its name in the status, the wait has one
// beginning, and no restart is needed for any of it.
func TestHeldDaemonFindsEtcdAgain(t *testing.T) {
	etcd := startEtcdMembers(t, 1)
	etcd.stop(0)
	s := newServeCluster(t)
	opts := takeoverOptions()
	opts.grants = nil
	// Of a CA that etcd does not know. The daemon trusts etcd's.
	stranger := newEtcdPKI(t)
	_, cert, key := stranger.client(t)
	set := takeoverKeys(t, etcd.pki, etcd.endpoints...)
	serve, stop := runSolo(t, s, 0, opts, func(c *Config) { set(c); c.AllOriginEtcdCert, c.AllOriginEtcdKey = cert, key })
	c := s.configs[0]
	awaitHeld(t, c, "no authority file", func(h *admin.NotInstalled) bool {
		return h != nil && h.Reason == normalnode.HeldNoAuthority && h.Floor == normalnode.FloorUnknown
	})
	s.serves[0] = serve
	soloAuthority(t, s, 0)
	var since string
	awaitHeld(t, c, "etcd away", func(h *admin.NotInstalled) bool {
		since = h.WaitingSince
		return h.Reason == normalnode.HeldStartupFloor && h.Floor == normalnode.FloorWaiting && since != "" && h.LastError != ""
	})
	etcd.start(0)
	awaitHeld(t, c, "refused", func(h *admin.NotInstalled) bool {
		return h.Floor == normalnode.FloorDenied && strings.Contains(h.LastError, "etcd refuses this node's certificate") && h.WaitingSince == since
	})
	etcd.stop(0)
	awaitHeld(t, c, "away again", func(h *admin.NotInstalled) bool {
		return h.Floor == normalnode.FloorDenied && !strings.Contains(h.LastError, "certificate") && h.WaitingSince == since
	})
	_, good, goodKey := etcd.pki.client(t)
	for from, to := range map[string]string{good: cert, goodKey: key} {
		raw, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	etcd.start(0)
	awaitHeld(t, c, "a good certificate", func(h *admin.NotInstalled) bool { return h == nil })
	if !serve.node.Replication().Installed() {
		t.Fatal("not held and not installed")
	}
	_ = stop()
}
