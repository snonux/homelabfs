//go:build linux

package daemoncli

import (
	"encoding/json"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// putView writes the nfs_csi file with another view, as an operator does who switches a
// volume. The rig still asks for the view that is staged.
func (r *csiRig) putView(change func(*csiFile)) {
	r.t.Helper()
	f := r.file
	change(&f)
	raw, err := json.Marshal(f)
	if err != nil {
		r.t.Fatal(err)
	}
	put(r.t, r.c.NFSCSI, raw)
}

// crashed stages the view and then kills supervisor and daemon, as a crash of the host does.
func (r *csiRig) crashed(readOnly bool) (stage uint64) {
	r.t.Helper()
	r.readOnlyView(readOnly)
	s := supervise(r.t, r, "daemon")
	s.want("serving", "")
	if readOnly {
		stage = r.stageReader().Stage
	} else {
		stage = r.stage().Stage
	}
	kill(r.t, s.cmd.Process.Pid)
	_ = s.ends()
	daemonGone(r.t, r)
	return stage
}

// TestSuperviseWrongViewAtStart (review of zb5, N1): a supervisor that starts with another view than
// the recorded stage's refuses and names the key. The stage keeps its export: once the key
// is restored SIGHUP serves it again, and nobody has to kill the supervisor.
func TestSuperviseWrongViewAtStart(t *testing.T) {
	for what, x := range map[string]struct {
		readOnly bool // the stage's
		reason   string
		change   func(*csiFile)
	}{
		"read_only set under a writer":     {false, "read_only is true", func(f *csiFile) { f.ReadOnly = true }},
		"read_only removed under a reader": {true, "read_only is false", func(f *csiFile) { f.ReadOnly = false }},
		"view and read_only":               {false, `view is "other"`, func(f *csiFile) { f.View, f.ReadOnly = "other", true }},
	} {
		t.Run(what, func(t *testing.T) {
			r := etcdRig(t)
			stage := r.crashed(x.readOnly)
			good := get(t, r.c.NFSCSI)
			r.putView(x.change)
			s := supervise(t, r, "daemon")
			s.want("refusing", x.reason)
			r.wantNFS("the wrong view", nfs3StatusIO)
			s.signal(syscall.SIGHUP)
			s.logged("keeps refusing", 1)
			s.signal(syscall.SIGTERM)
			s.logged("stop refused", 1)

			put(t, r.c.NFSCSI, good)
			s.signal(syscall.SIGHUP)
			s.want("serving", "")
			if st := r.ready(); st.ReadOnly != x.readOnly || st.Stage == nil || st.Stage.Generation != stage {
				t.Fatalf("status %+v, want stage %d", st, stage)
			}
			r.wantNFS("restored", 0)
			s.signal(syscall.SIGHUP) // now it is the supervised view
			s.want("serving", "")
			r.ready()
			r.unstage(stage)
			stopsWithAPI(t, r, s)
		})
	}
}

// TestSuperviseUnstageUnderTheWrongView: the node can end the stage although the key is
// wrong, because the host API beside refuse-all has the recorded view. Then the supervisor
// stops, and a new one serves the other kind.
func TestSuperviseUnstageUnderTheWrongView(t *testing.T) {
	r := etcdRig(t)
	stage := r.crashed(false)
	r.putView(func(f *csiFile) { f.ReadOnly = true })
	s := supervise(t, r, "daemon")
	s.want("refusing", "read_only")
	st := r.adopted()
	if st.ReadOnly || st.Ready || st.Stage == nil || st.Stage.Generation != stage {
		t.Fatalf("status %+v", st)
	}
	ref := csirecord.StageRef{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Stage: stage}
	if e := r.again(csihostapi.OpUnstage, csihostapi.UnstageRequest{StageRef: ref, Authority: st.Authority}, &csihostapi.Empty{}); e != nil {
		t.Fatal(e)
	}
	r.claimIsFree()
	stopsWithAPI(t, r, s)
	s = supervise(t, r, "daemon")
	s.want("serving", "")
	if st := r.ready(); !st.ReadOnly || st.Stage != nil {
		t.Fatalf("status %+v", st)
	}
}

// TestSuperviseRepairedToTheWrongView: the file was unreadable at the start and is then
// repaired with the wrong kind. That is no way into a trap either.
func TestSuperviseRepairedToTheWrongView(t *testing.T) {
	r := etcdRig(t)
	r.crashed(false)
	good := get(t, r.c.NFSCSI)
	put(t, r.c.NFSCSI, []byte("{y"))
	s := supervise(t, r, "daemon")
	s.want("refusing", "nfs_csi")
	r.putView(func(f *csiFile) { f.ReadOnly = true })
	s.signal(syscall.SIGHUP)
	s.logged("read_only is true", 1)
	put(t, r.c.NFSCSI, good)
	s.signal(syscall.SIGHUP)
	s.want("serving", "")
	r.ready()
	r.wantNFS("restored", 0)
}

// TestSuperviseKeyChangedTooEarly: a key that was changed under a stage costs neither the
// daemon that serves nor, once it was killed, the way to end the stage.
func TestSuperviseKeyChangedTooEarly(t *testing.T) {
	r := etcdRig(t)
	s := supervise(t, r, "daemon")
	staged := r.stageUnder(s)
	r.putView(func(f *csiFile) { f.ReadOnly = true })
	s.signal(syscall.SIGHUP)
	s.logged("read_only is true", 1)
	r.wantNFS("refused SIGHUP", 0)
	kill(t, staged.pid)
	s.want("refusing", "killed")
	if st := r.adopted(); st.ReadOnly || st.Stage == nil || st.Stage.Generation != staged.stage {
		t.Fatalf("status %+v", st)
	}
}

// TestSuperviseViewChangesBeforeTheDaemon (N2): the file changes between the supervisor's
// look and the daemon's. The ready line says which kind is served, so the daemon is ended.
func TestSuperviseViewChangesBeforeTheDaemon(t *testing.T) {
	r := etcdRig(t)
	good := get(t, r.c.NFSCSI)
	r.putView(func(f *csiFile) { f.ReadOnly = true })
	put(t, r.c.NFSCSI+".next", get(t, r.c.NFSCSI))
	put(t, r.c.NFSCSI, good)
	s := supervise(t, r, "daemon", fakeEnv+"=elsewhere")
	s.want("refusing", "the daemon serves the view with read_only true")
	stopsWithAPI(t, r, s) // no stage is recorded
}
