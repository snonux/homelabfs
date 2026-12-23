//go:build linux

package daemoncli

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// adopted waits until the refusing host API has put the stage under its authority.
func (r *csiRig) adopted() csihostapi.StatusResult {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		st := r.status()
		if st.Authority.Check() == nil {
			return st
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("no authority: %+v", st)
		}
	}
}

// again repeats a request that met the backend's own step.
func (r *csiRig) again(o csihostapi.Operation, request, result any) *csihostapi.Error {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if e := r.call(o, request, result); e == nil || e.Reason != "busy" || time.Now().After(deadline) {
			return e
		}
	}
}

func (r *csiRig) apiListens() bool {
	conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.2", itoa(r.file.APIPort)))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// TestSuperviseUnstageWhileRefusing (task 7c5): the daemon is gone, and the node can
// still end its publication and its stage. Nothing serves or stages meanwhile.
func TestSuperviseUnstageWhileRefusing(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	daemon := s.want("serving", "")
	staged := r.stage()
	ref := csirecord.StageRef{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Stage: staged.Stage}
	pod := csirecord.PublishRequest{StageRef: ref, Pod: "7d1c1c1e-0000-4000-8000-000000000001", Target: "/pods/a", Mode: csirecord.SingleNodeWriter, Authority: r.ready().Authority}
	var published csihostapi.PublishResult
	if e := r.again(csihostapi.OpPublish, pod, &published); e != nil {
		t.Fatal(e)
	}
	g := r.guest()
	g.want("staged", 0)
	kill(t, daemon.PID)
	s.want("refusing", "killed")

	st := r.adopted()
	if st.Ready || st.Reason != csihostapi.ReasonNotReady || st.Answer != csihostapi.AnswerRefusing || st.Stop != csihostapi.StopKilled ||
		st.Stage == nil || st.Stage.Generation != staged.Stage || len(st.Stage.Publications) != 1 || st.Authority.Incarnation == pod.Authority.Incarnation {
		t.Fatalf("status %+v", st)
	}
	unstage := csihostapi.UnstageRequest{StageRef: ref, Authority: st.Authority}
	stale := unstage
	stale.Authority = pod.Authority
	wantUnavailable(t, "an Unstage from the daemon's life", r.again(csihostapi.OpUnstage, stale, &csihostapi.Empty{}), "stale-authority")
	pod.Authority = st.Authority
	wantUnavailable(t, "Publish", r.again(csihostapi.OpPublish, pod, &published), "not-ready")
	wantUnavailable(t, "Stage", r.again(csihostapi.OpStage, csirecord.StageRequest{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Mode: csirecord.SingleNodeWriter, Authority: st.Authority}, &staged), "not-ready")
	if e := r.again(csihostapi.OpUnstage, unstage, &csihostapi.Empty{}); e == nil || e.Reason != "live-publications" {
		t.Fatal("Unstage under a pod:", e)
	}
	everyProcIO(t, g.retryingClient, g.root)

	if e := r.again(csihostapi.OpUnpublish, csihostapi.UnpublishRequest{PublishRequest: pod, Publication: published.Publication}, &csihostapi.Empty{}); e != nil {
		t.Fatal(e)
	}
	if e := r.again(csihostapi.OpUnstage, unstage, &csihostapi.Empty{}); e != nil {
		t.Fatal(e)
	}
	if st := r.status(); st.Stage != nil || st.Ready {
		t.Fatalf("after the end: %+v", st)
	}
	g.want("unstaged", nfs3StatusIO)
	r.claimIsFree()
	stopsWithAPI(t, r, s)
}

// TestSuperviseReadOnlyUnstageWhileRefusing: the host API beside refuse-all knows the
// read-only view as one, so its publication and its stage can end there too.
func TestSuperviseReadOnlyUnstageWhileRefusing(t *testing.T) {
	r := etcdRig(t)
	r.readOnlyView(true)
	s := supervise(t, r, "daemon")
	daemon := s.want("serving", "")
	staged := r.stageReader()
	ref := csirecord.StageRef{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Stage: staged.Stage}
	pod := csirecord.PublishRequest{StageRef: ref, Pod: "7d1c1c1e-0000-4000-8000-000000000001", Target: "/pods/a", Mode: csirecord.MultiNodeReaderOnly, Authority: r.ready().Authority}
	var published csihostapi.PublishResult
	if e := r.again(csihostapi.OpPublish, pod, &published); e != nil {
		t.Fatal(e)
	}
	kill(t, daemon.PID)
	s.want("refusing", "killed")
	st := r.adopted()
	if !st.ReadOnly || st.Ready || st.Stage == nil || !st.Stage.ReadOnly {
		t.Fatalf("status %+v", st)
	}
	pod.Authority = st.Authority
	if e := r.again(csihostapi.OpUnpublish, csihostapi.UnpublishRequest{PublishRequest: pod, Publication: published.Publication}, &csihostapi.Empty{}); e != nil {
		t.Fatal(e)
	}
	if e := r.again(csihostapi.OpUnstage, csihostapi.UnstageRequest{StageRef: ref, Authority: st.Authority}, &csihostapi.Empty{}); e != nil {
		t.Fatal(e)
	}
	r.claimIsFree()
	stopsWithAPI(t, r, s)
}

// stopsWithAPI: a stop is accepted, and the host API is gone with the process.
func stopsWithAPI(t *testing.T, r *csiRig, s *supervised) {
	t.Helper()
	s.signal(syscall.SIGTERM)
	if err := s.ends(); err != nil {
		t.Fatal(err)
	}
	if r.apiListens() {
		t.Fatal("the host API still listens")
	}
}

func wantUnavailable(t *testing.T, what string, e *csihostapi.Error, reason string) {
	t.Helper()
	if e == nil || e.Code != csihostapi.CodeUnavailable || e.Reason != reason {
		t.Fatalf("%s: %v, want %s", what, e, reason)
	}
}

func (r *csiRig) claimIsFree() {
	r.t.Helper()
	claims, closeClaims, err := openCSIClaims(r.t.Context(), r.file, csiTestCluster)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = closeClaims() }()
	if c, err := csirecord.ReadClaim(r.t.Context(), claims, r.volume); err != nil || c.Claim.Worker != "" {
		r.t.Fatalf("claim %+v %v", c, err)
	}
}

// TestSuperviseAPIHandover: the records pass from the refusing host API to the daemon
// that SIGHUP starts, with the stage as it was.
func TestSuperviseAPIHandover(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	staged := r.stageUnder(s)
	for range 3 {
		if err := syscall.Kill(staged.pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		s.want("refusing", "killed")
		refusing := r.adopted()
		s.signal(syscall.SIGHUP)
		staged.pid = s.want("serving", "").PID
		if st := r.ready(); st.Authority.Incarnation == refusing.Authority.Incarnation || st.Stage == nil || st.Stage.Generation != staged.stage {
			t.Fatalf("status %+v", st)
		}
		r.wantNFS("handed over", 0)
	}
}

type stagedUnder struct {
	pid   int
	stage uint64
}

func (r *csiRig) stageUnder(s *supervised) stagedUnder {
	r.t.Helper()
	pid := s.want("serving", "").PID
	return stagedUnder{pid, r.stage().Stage}
}

// TestSuperviseNoAPIWithoutRecords: a host API that does not know every stage would
// tell the node that there is none. So there is none while the records cannot be used
// or a daemon had others, and it comes once an operator has repaired them.
func TestSuperviseNoAPIWithoutRecords(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	r.stageUnder(s)
	kill(t, s.cmd.Process.Pid)
	_ = s.ends()
	daemonGone(t, r)
	good := get(t, r.c.NFSCSI)
	put(t, r.c.NFSCSI, []byte("{y"))
	s = supervise(t, r, "daemon")
	s.want("refusing", "nfs_csi")
	s.logged("the export is still not served", 3)
	if r.apiListens() {
		t.Fatal("a host API without the records")
	}
	put(t, r.c.NFSCSI, good)
	manifest := filepath.Join(r.c.VolumeDir, "volume.json") // the daemon still cannot start
	if err := os.Rename(manifest, manifest+".away"); err != nil {
		t.Fatal(err)
	}
	s.signal(syscall.SIGHUP)
	s.logged("keeps refusing", 1)
	if st := r.adopted(); st.Stage == nil || st.Answer != csihostapi.AnswerRefusing {
		t.Fatalf("status %+v", st)
	}

	other := etcdRig(t)
	other.file.Dir += "-other"
	other.save()
	other.init()
	put(t, other.c.NFSCSI+".next", get(t, other.c.NFSCSI))
	other.file.Dir = strings.TrimSuffix(other.file.Dir, "-other")
	other.save()
	s = supervise(t, other, "daemon", fakeEnv+"=elsewhere")
	s.want("refusing", "another records directory")
	s.logged("the export is still not served", 3)
	if other.apiListens() {
		t.Fatal("a host API although a stage may be in the other directory")
	}
}

// TestSuperviseBadAPIKeepsRefusing: a host API that cannot start does not take the
// answers away, and is tried again.
func TestSuperviseBadAPIKeepsRefusing(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	pid := r.stageUnder(s).pid
	cert := get(t, r.file.APICert)
	put(t, r.file.APICert, []byte("no certificate"))
	kill(t, pid)
	s.want("refusing", "killed")
	s.logged("host API does not run", 2)
	r.wantNFS("no host API", nfs3StatusIO)
	put(t, r.file.APICert, cert)
	if st := r.adopted(); st.Stage == nil {
		t.Fatalf("status %+v", st)
	}
	r.wantNFS("host API", nfs3StatusIO)
}

// TestRefusingAPIEnd: an API with a step that hangs is not handed over.
func TestRefusingAPIEnd(t *testing.T) {
	old := superviseCheck
	superviseCheck = 50 * time.Millisecond
	t.Cleanup(func() { superviseCheck = old })
	canceled := make(chan struct{})
	a := &refusingAPI{cancel: func() { close(canceled) }, ended: make(chan struct{})}
	r := &refusal{api: a}
	if err := r.endAPI(); err == nil || r.api != a {
		t.Fatal("handed over under a running step:", err)
	}
	<-canceled
	a.cancel = func() {}
	close(a.ended)
	if err := r.endAPI(); err != nil || r.api != nil {
		t.Fatal(err)
	}
	if err := r.endAPI(); err != nil {
		t.Fatal("no API:", err)
	}
}
