package smokeadapter

import (
	"slices"
	"strings"
	"testing"
)

// The kernel gives the device number of a mount that is gone to the next one, on a guest
// with pods often within seconds. That is no view of the export.
func TestDeviceOfTheGoneMountIsUsedAgain(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	m.just(t, "views-after", `echo "99 22 0:52 / /var/lib/kubelet/pods/b rw - overlay overlay rw" >>"$T/mountinfo"`)
	if r, err := m.step(t, "L10"); err != nil || !r.PreservedFailedData {
		t.Errorf("%q, %v", r.Message, err)
	}
}

// The daemon got its SIGTERM and needs longer than the script waits. It ends, and the volume
// is at rest; a later L10 must be able to look at it.
func TestSlowStopCanBeLookedAt(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	whole := m.program(t)
	// The script's own end in that case, after the signal.
	m.just(t, "stop", `remote=$(printf '%s' "$remote" | sed 's/kill -TERM "$3" || no signal;/kill -TERM "$3"; sleep 1; no end after 15 s;/')`)
	if r, err := m.step(t, "L10"); err != nil || r.PreservedFailedData || !strings.Contains(r.Message, "end after 15 s") || m.exists("serving") {
		t.Fatalf("%q, %v", r.Message, err)
	}
	must(t, writeProgram(m.adapter.ssh, whole))
	if r, err := m.step(t, "L10"); err != nil || !r.PreservedFailedData || m.effects(t, "stop") != 1 {
		t.Errorf("%q, %v", r.Message, err)
	}
}

// A stop that did not run is recorded as done: the daemon serves on and has a client, and
// the receipt must not say that the clients are stopped.
func TestServingDaemonIsNotWithoutClients(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	whole := m.program(t)
	m.just(t, "stop", "exit 255")
	if _, err := m.step(t, "L10"); !isUncertain(err) {
		t.Fatal(err)
	}
	must(t, writeProgram(m.adapter.ssh, whole))
	m.recordEnd(t, "L10-0.stop", itDid)
	m.file(t, "connections", "1")
	if r, err := m.step(t, "L10"); err != nil || r.ClientsStopped || slices.Contains(r.Checks, "clients-stopped") {
		t.Errorf("%q, %q, %v", r.Checks, r.Message, err)
	}
}
