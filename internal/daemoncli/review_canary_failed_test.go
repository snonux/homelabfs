package daemoncli

import (
	"encoding/binary"
	"encoding/json"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
)

// TestReviewCanaryFailedVolumeServes is finding V2 of the review of 3m5 and yk5,
// seen on a real FreeBSD: after SIGUSR1 every volume call answers NFS3ERR_IO, and
// nfs-status still says "serving":true, "domain_closed":false with no other word.
// The canary's `watch`, `look` and watcher ask nothing else: PASS, GOOD, and a
// heartbeat every 10 s for a volume that is dead for good. An expected failure:
// skipped while the finding is open, and a plain pass once the status tells it.
func TestReviewCanaryFailedVolumeServes(t *testing.T) {
	withTestLoopback(t)
	sigs := withNFSSignals(t)
	c, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	_, _ = startNFSServe(t, file)
	client := dialRPC(t, c.NFSListen)
	root := client.mountRoot(t)
	sigs <- syscall.SIGUSR1
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
		body, err := client.call(100003, 3, 1, opaque(nil, root)) // GETATTR
		if err == nil && len(body) >= 4 && binary.BigEndian.Uint32(body) == nfs3StatusIO {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the volume did not fail: %v %x", err, body)
		}
	}
	reply, err := admin.Call(t.Context(), socketPath(c), admin.Request{Version: 1, Operation: "nfs"})
	if err != nil || reply.NFS == nil {
		t.Fatalf("nfs-status: %v %+v", err, reply)
	}
	if reply.NFS.Serving && !reply.NFS.DomainClosed {
		text, _ := json.Marshal(reply.NFS)
		t.Skipf("expected failure, V2 is open: the volume has failed for good, and nfs-status says %s", text)
	}
}
