package smokeadapter

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/labrunner"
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

// The same for the clean L10, and in every type that a mount in a guest has. Another NFS
// mount with the number goes on being refused.
func TestCleanupPassesAUsedDevice(t *testing.T) {
	t.Parallel()
	m := fakeMachinesWithAgent(t)
	m.mustCreate(t)
	m.just(t, "views-after", `echo "99 22 0:52 / /var/lib/kubelet/pods/b rw - overlay overlay rw" >>"$T/mountinfo"`)
	if r, err := m.step(t, "L10"); err != nil || !r.VolumeDeleted || !r.NoResidue {
		t.Errorf("%q, %v", r.Message, err)
	}
	v := labrunner.SmokeVolume{NFSServer: "172.31.254.1", NFSPort: 32049, GuestMount: "/mnt/x"}
	for kind, count := range map[string]int{"tmpfs": 0, "overlay": 0, "proc": 0, "fuse.nfs": 0, "nfs": 1, "nfs4": 1} {
		s, err := readViews("90 80 0:52 / /elsewhere rw - "+kind+" 192.0.2.7:/ rw,addr=192.0.2.7\n--\n", v, made{Device: "0:52", Source: "172.31.254.1:/"})
		if err != nil || len(s.Mounts) != count || len(s.foreign) != count {
			t.Errorf("%s: %+v, %v", kind, s, err)
		}
	}
}

// A daemon that had its signal and is still there, but gives no answer, is not at rest: the
// look at the volume says so, and nothing is claimed about its clients. Once it has ended, a
// later L10 gets through.
func TestSilentDaemonIsNotAtRest(t *testing.T) {
	t.Parallel()
	m := failedRun(t)
	whole := m.program(t)
	m.just(t, "stop", `remote=$(printf '%s' "$remote" | sed 's/kill -TERM "$3" || no signal;/no end after 15 s;/')`)
	if r, err := m.step(t, "L10"); err != nil || !strings.Contains(r.Message, "end after 15 s") || !m.exists("serving") {
		t.Fatalf("%q, %v", r.Message, err)
	}
	silent := strings.Replace(whole, "\nline=", "\ncase \"$remote\" in *nfs-status*) exit 1;; esac\nline=", 1)
	must(t, writeProgram(m.adapter.ssh, silent))
	n := len(m.sent(t))
	r, err := m.step(t, "L10")
	if err != nil || r.ClientsStopped || r.PreservedFailedData || slices.Contains(r.Checks, "clients-stopped") || !strings.Contains(r.Message, "stopped daemon") || !slices.Equal(m.since(t, n), []string{"views-after", "kept"}) {
		t.Errorf("%q, %q, %v, %q", r.Checks, r.Message, err, m.since(t, n))
	}
	m.end("pid")
	for range 100 { // until daemon(8) has seen it
		if !m.exists("serving") && !m.exists(m.control()+".pid") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	m.withdrawn(t)
}

// Each member that an end lacks is named, and nothing is sent, whichever command it is of.
func TestEndWithoutAMember(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		`{}`:             "does not say sent, exit, busy, at",
		`{"sent": true}`: "does not say exit, busy, at",
		`{"sent": true, "exit": 0, "busy": false}`:                                 "does not say at",
		`{"sent": null, "exit": 0, "busy": false, "at": "2026-12-24T00:00:00Z"}`:   "does not say sent",
		`{"sent": false, "exit": 0, "busy": null, "at": "2026-12-24T00:00:00Z"}`:   "does not say busy",
		`{"sent": true, "exit": "0", "busy": false, "at": "2026-12-24T00:00:00Z"}`: "exit",
		`null`: "does not say sent, exit, busy, at",
	} {
		l := ledger{dir: t.TempDir(), volume: "vol", step: "L10-0"}
		must(t, os.WriteFile(l.dir+"/smoke-sent.vol.L02-0.probe.json", []byte("{}"), 0o600))
		must(t, os.WriteFile(l.dir+"/smoke-ended.vol.L02-0.probe.json", []byte(text), 0o600))
		_, err := l.ended()
		wantUncertain(t, err, want)
		wantUncertain(t, err, "smoke-ended.vol.L02-0.probe.json")
		wantUncertain(t, begin(l, sentRecord{Command: "unmount"}), want)
	}
}
