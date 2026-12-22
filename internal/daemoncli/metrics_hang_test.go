package daemoncli

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/metrics"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/recovery"
)

// p15 review 1, B1: a worker that really hangs, at the journal's fsync,
// leaves the admin state SERVING and the snapshot fresh. The volume is still
// not ready once its operation is older than the limit, the exposition shows
// that age, and the daemon stays live. An idle worker, before and after, is
// ready. The sleep is a lower bound of the hang, so a slow machine only
// makes the operation older.
func TestMetricsHungWorker(t *testing.T) {
	fastSampler(t)
	c, file := nfsFixture(t, func(*Config) {})
	withRawKey(t, file, "metrics", true)
	c.Metrics = true
	var hang atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	local, err := openLocalWith(t.Context(), c, func(v volumeIdentity) (fsservice.Config, error) {
		fc, err := serviceConfig(v)
		fc.Segment.Failpoint = func(point string) error {
			if point == "before-sync" && hang.CompareAndSwap(true, false) {
				close(entered)
				<-release
			}
			return nil
		}
		return fc, err
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := startAdmin(t.Context(), c, local, nil)
	if err != nil {
		t.Fatal(errors.Join(err, local.close()))
	}
	unhang := sync.OnceFunc(func() { close(release) })
	defer func() {
		unhang()
		if err := errors.Join(a.close(), local.close()); err != nil {
			t.Error(err)
		}
	}()
	ready := func() (string, error) { return runCLI(t, "health", "--config", file, "--probe", "ready") }
	if out, err := ready(); err != nil {
		t.Fatalf("idle worker: %v %s", err, out)
	}

	hang.Store(true)
	info := local.service.FrontendInfo()
	r := fsapi.NewRequest(fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())})
	if err := local.service.Dispatch(t.Context(), r, fsapi.Command{Operation: fsapi.Mkdir, Mount: info.Volume, Parent: info.Root, Name: "hung", Mode: 0o700}); err != nil {
		t.Fatal(err)
	}
	<-entered
	time.Sleep(metrics.SnapshotMaxAge + 2*time.Second)
	if out, err := ready(); err == nil || !strings.Contains(out, `"live":true,"ready":false,"reason":"worker in one operation for`) {
		t.Errorf("hung worker: health --probe ready: %v %s (service %+v)", err, out, local.service.Status().State)
	}
	if out, err := runCLI(t, "health", "--config", file); err != nil {
		t.Errorf("a hung worker must stay live: %v %s", err, out)
	}
	dir := textfileDir(t)
	if out, err := runCLI(t, "metrics", "--config", file, "--textfile", dir); err != nil {
		t.Fatal(err, out)
	}
	text := readTextfile(t, dir, c)
	labels := `{node="` + c.NodeID + `",volume="` + c.VolumeID + `"} `
	wantSample(t, text, `homelabfs_admin_state{admin_state="SERVING",node="`+c.NodeID+`",volume="`+c.VolumeID+`"} 1`)
	_, after, _ := strings.Cut(text, "\nhomelabfs_operation_age_seconds"+labels)
	value, _, _ := strings.Cut(after, "\n")
	if age, err := strconv.ParseFloat(value, 64); err != nil || age <= metrics.SnapshotMaxAge.Seconds() {
		t.Errorf("operation age %q in\n%s", value, text)
	}

	unhang()
	if result, err := r.Completion().Wait(t.Context()); err != nil || result.Code != fsapi.OK {
		t.Fatal(result.Code, err)
	}
	awaitCLI(t, "ready again once the operation ended", func() bool { _, err := ready(); return err == nil })
}

// p15 review 1, N1: while the front end is held every volume call answers
// JUKEBOX, so the volume is not ready although its state stays SERVING.
func TestMetricsHeldFrontEnd(t *testing.T) {
	withTestLoopback(t)
	fastSampler(t)
	sigs := withNFSSignals(t)
	_, file := nfsFixture(t, loopbackNFS(t, "127.0.0.1"))
	withRawKey(t, file, "metrics", true)
	_, stop := startNFSServe(t, file)
	ready := func() (string, error) { return runCLI(t, "health", "--config", file, "--probe", "ready") }
	awaitCLI(t, "ready while serving", func() bool { _, err := ready(); return err == nil })
	sigs <- syscall.SIGUSR2
	awaitCLI(t, "the drill hold", func() bool {
		out, err := runCLI(t, "nfs-status", "--config", file)
		return err == nil && strings.Contains(out, `"serving":false,"domain_closed":true`)
	})
	awaitCLI(t, "a held front end is live and not ready", func() bool {
		out, err := ready()
		return err != nil && strings.Contains(out, `"live":true,"ready":false,"reason":"NFS front end not serving"`)
	})
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// The front end serves only with an open listener and a serving authority:
// not before the listener opens, not once it ended, not while held and not
// while the lifetime closes.
func TestNFSLifetimeServing(t *testing.T) {
	l := &nfsLifetime{local: &localService{}, auth: nfsfront.NewAuthority()}
	want := func(when string, serving bool) {
		t.Helper()
		if l.serving() != serving {
			t.Fatalf("%s: serving %v", when, !serving)
		}
	}
	l.listening.Store(true)
	want("authority never granted", false)
	if err := l.auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	want("listening and granted", true)
	l.listening.Store(false)
	want("no listener", false)
	l.listening.Store(true)
	if err := l.auth.Revoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	want("held, domain closed", false)
	if err := l.auth.Grant(2); err != nil {
		t.Fatal(err)
	}
	want("granted again", true)
	if err := l.close(); err != nil {
		t.Fatal(err)
	}
	if l.listening.Load() {
		t.Fatal("a closed lifetime still listens")
	}
}

// p15 review 1, N2: a node other than A whose closure is SERVING but that
// has no session to A admits nothing, so it is not ready.
func TestMetricsNotAdmitted(t *testing.T) {
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, func(c *Config) { c.AllOriginAdmin, c.AllOriginReadiness, c.Metrics = true, true, true })
	soloAuthorityUnder(t, s, 0, 1)
	if installed, err := serve.node.InstallAuthority(); !installed || err != nil {
		t.Fatal(installed, err)
	}
	r := serve.node.Replication()
	closure, hash, _ := r.InstalledAuthority()
	if err := r.ReportReadiness(hash, recovery.Status{Closure: closure, Phase: recovery.Serving}); err != nil {
		t.Fatal(err)
	}
	if err := r.Ready(); err == nil {
		t.Fatal("fixture: serving admitted without a session to A")
	}
	serve.admin.metrics.sample(t.Context())
	if out, err := runCLI(t, "health", "--config", configName(s.configs[0]), "--probe", "ready"); err == nil || !strings.Contains(out, `"live":true,"ready":false,"reason":"serving not admitted"`) {
		t.Fatalf("SERVING but not admitted: health --probe ready: %v %s", err, out)
	}
}
