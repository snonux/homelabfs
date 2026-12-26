package powercut

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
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
		{"the trace ended before the appends", FlushEvidence{Asked: 200, Synced: 2, Control: 3, SyncedDone: 200, ControlDone: 200, SyncedLate: true}, Inconclusive},
		{"the trace of the control ended before", FlushEvidence{Asked: 200, Synced: 230, Control: 3, SyncedDone: 200, ControlDone: 200, ControlLate: true}, Inconclusive},
	} {
		if v := JudgeFlush(tc.e); v.Verdict != tc.want || len(v.Why) == 0 {
			t.Errorf("%s: %+v, want %s", tc.name, v, tc.want)
		}
	}
}

// TestAZeroExplainsItself: the verdict on no sync at all names what the trace saw.
func TestAZeroExplainsItself(t *testing.T) {
	const trace = "READY\nFD 7\n 1 vcpu 1 CALL  ioctl(0x4,VM_RUN,0x1)\nCOUNT writev 3\nCOUNT ioctl 4500\nCOUNT pwritev 212\nCALLS 4715\n"
	calls, err := CallTable(strings.NewReader(trace))
	if err != nil || !maps.Equal(calls, map[string]int{"ioctl": 4500, "pwritev": 212, "writev": 3}) {
		t.Fatalf("%v, %v", calls, err)
	}
	v := JudgeFlush(FlushEvidence{Asked: 200, SyncedDone: 200, ControlDone: 200, Calls: calls})
	if v.Verdict != Fail || !strings.Contains(strings.Join(v.Why, "\n"), "ioctl 4500, pwritev 212, writev 3") {
		t.Errorf("%+v", v)
	}
}

// TestAppendsEndInTime: a disk too slow for all appends gives a lower number,
// which the judge calls INCONCLUSIVE, and no error. The time is synctest's, in which
// only the pauses count: on a loaded machine the file alone could take all of it.
func TestAppendsEndInTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, err := Appends(filepath.Join(t.TempDir(), "a"), 1000, true, 5*time.Millisecond, time.Second)
		if err != nil || n == 0 || n > 200 {
			t.Errorf("%d, %v", n, err)
		}
	})
	if n, err := Appends(filepath.Join(t.TempDir(), "b"), 3, false, 0, 0); err != nil || n != 3 {
		t.Errorf("without a limit: %d, %v", n, err)
	}
}

// TestReadyVolumesDoNotRunOut: however fast its commands are, a volume that is
// ready does not come near maxOps in the longest wait for the others.
func TestReadyVolumesDoNotRunOut(t *testing.T) {
	times := DefaultTimes()
	for _, took := range []time.Duration{0, 5 * time.Millisecond, 50 * time.Millisecond, time.Second} {
		n := rotateAcks
		for at := time.Duration(0); at < times.Ready+times.Hold; n++ {
			at += took + tick(n, took)
		}
		if n > maxOps*9/10 {
			t.Errorf("commands of %v: %d of %d", took, n, maxOps)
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
