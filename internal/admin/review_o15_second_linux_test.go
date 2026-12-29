package admin

import (
	"context"
	"fmt"
	"net"
	"syscall"
	"testing"
	"time"
)

// Second look at o15. Whatever hooks a server has and however a reader spells an operation, no
// frame of theirs writes an audit line or has an effect.
func TestReviewO15NoFrameOfAReaderIsAudited(t *testing.T) {
	needsRoot(t)
	e := &o15Effects{}
	ops := []string{"status", "test-fault", "nonsense", "", OpCSIClaimProvision, OpCSIRefusedEnd, OpReplicaInspect, OpTakeoverPlan, OpBackupRelease, OpRollbackPreview,
		OpSnapshotBarrierRequest, OpSnapshotBarrierStatus, OpSnapshotHoldAck, OpSnapshotBarrierRelease, OpRecoveryEvidence, OpLossPreview, OpLossStatus, OpLossApprove, OpAcceptLoss, OpLossResume,
		lagOperation, readinessOperation, transitionOperation, nfsOperation, metricsOperation, placementOperation}
	for _, hooks := range []string{"none", "snapshot", "release", "loss", "all", "claims"} {
		c := testConfig(t)
		c.Audit = func(_ context.Context, v Event) error { e.add("audit of " + v.Operation); return nil }
		c.EnableTestHooks, c.ToggleFault = true, func(context.Context, string, bool) error { e.add("fault"); return nil }
		all := hooks == "all"
		if all || hooks == "snapshot" {
			c.Snapshot = o15Snapshot{e}
		}
		if all || hooks == "release" {
			c.BackupRelease = &BackupReleaseHook{Policy: entrancePolicy(), Service: o15Releaser{e}}
		}
		if all || hooks == "loss" {
			c.Loss = func(_ context.Context, _ Peer, r LossRequest) (LossReply, error) {
				if LossAudited(r.Operation) {
					e.add("loss " + r.Operation)
				}
				return LossReply{}, nil
			}
		}
		if hooks == "claims" {
			c.ProvisionClaim = func(context.Context) (CSIClaim, error) { e.add("claim"); return CSIClaim{}, nil }
			c.EndRefused = func(context.Context, uint64, bool) error { e.add("end"); return nil }
		}
		_, path, _ := withEntrance(t, c)
		o15As(t, readerUID, entranceGID, func() {
			for _, op := range ops {
				for _, form := range []string{`{"version":1,"operation":%q}`, `{"version":1,"operation":"status","operation":%q}`, `{"version":1,"operation":%q,"operation":"status"}`,
					`{"version":1,"operation":%q,"Operation":"status"}`, `{"version":1,"Operation":"status","operation":%q}`, `{"version":1,"operation":%q,"operation":null}`,
					`{"version":1,"operation":%q,"operation":7}`, `{"version":1,"operation":%q}{}`, `{"version":1,"operation":%q,"fault":"x","enabled":true}`} {
					_, _ = o15Raw(path, fmt.Sprintf(form, op)+"\n")
					if seen := e.take(); len(seen) != 0 {
						t.Errorf("%s: %q as %s: %v", hooks, op, form, seen)
					}
				}
			}
		})
	}
}

// A stranger who takes the smallest receive buffer and never reads does not hold up the accept
// loop, which writes the refusal itself. (FreeBSD 15 lets a peer's buffer block the writer.)
func TestReviewO15TinyBufferDoesNotHoldTheLoop(t *testing.T) {
	needsRoot(t)
	_, path, _ := withEntrance(t, testConfig(t))
	o15As(t, strangerUID, entranceGID, func() {
		d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
			return c.Control(func(fd uintptr) { _ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 1) })
		}}
		for range 4 {
			x, err := d.Dial("unix", path)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = x.Close() }()
		}
		began := time.Now()
		o15As(t, recoveryUID, entranceGID, func() {
			if _, err := CallRecovery(t.Context(), path, 0, []byte(`{"version":1,"operation":"status"}`)); err != nil || time.Since(began) > time.Second {
				t.Errorf("%v after %v", err, time.Since(began))
			}
		})
	})
}
