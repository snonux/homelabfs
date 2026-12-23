package powercut

import (
	"strings"
	"testing"
)

// TestJudgeFlush: only a count that follows the guest's requests, next to a
// control that made none, says that the guest's flushes reach the host file.
func TestJudgeFlush(t *testing.T) {
	for _, tc := range []struct {
		name string
		e    FlushEvidence
		want string
	}{
		{"every request arrives", FlushEvidence{Asked: 200, Synced: 230, Control: 3, SyncedDone: 200, ControlDone: 200}, Pass},
		{"none arrives", FlushEvidence{Asked: 200, Synced: 2, Control: 3, SyncedDone: 200, ControlDone: 200}, Fail},
		{"some arrive", FlushEvidence{Asked: 200, Synced: 120, Control: 3, SyncedDone: 200, ControlDone: 200}, Inconclusive},
		{"the host syncs anyway", FlushEvidence{Asked: 200, Synced: 230, Control: 90, SyncedDone: 200, ControlDone: 200}, Inconclusive},
		{"the guest did not write it all", FlushEvidence{Asked: 200, Synced: 230, Control: 3, SyncedDone: 120, ControlDone: 200}, Inconclusive},
		{"the control did not write", FlushEvidence{Asked: 200, Synced: 230, Control: 3, SyncedDone: 200}, Inconclusive},
		{"nothing", FlushEvidence{}, Inconclusive},
	} {
		if v := JudgeFlush(tc.e); v.Verdict != tc.want || len(v.Why) == 0 {
			t.Errorf("%s: %+v, want %s", tc.name, v, tc.want)
		}
	}
}

// TestCountSyncs reads kdump's lines: only calls that sync the one file count.
func TestCountSyncs(t *testing.T) {
	const dump = `  4711 blk-4:0-0 CALL  fsync(0x11)
  4711 blk-4:0-0 RET   fsync 0
  4711 blk-4:0-1 CALL  pwritev(0x11,0x1,0x1,0)
  4711 blk-3:0-1 CALL  fsync(0x10)
  4711 blk-4:0-1 CALL  fdatasync(0x11)
  4711 vcpu 0    CALL  ioctl(0x3,0xc0,0x11)
`
	n, err := CountSyncs(strings.NewReader(dump), 17)
	if err != nil || n != 2 {
		t.Errorf("%d, %v", n, err)
	}
	if _, err := CountSyncs(strings.NewReader("no trace at all\n"), 17); err == nil {
		t.Error("a dump without one system call is no evidence of zero syncs")
	}
}
