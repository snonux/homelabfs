//go:build linux

package daemoncli

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// TestSuperviseSeveralViewsUnstageUnderWrongKind: with nfs_views set, a recorded extra
// view whose read_only changed still lets the node unstage, as the single view does.
func TestSuperviseSeveralViewsUnstageUnderWrongKind(t *testing.T) {
	r := etcdRig(t)
	port := freePort(t)
	r.putViews([]map[string]any{{"view": "reader", "read_only": true, "port": port}})
	s := supervise(t, r, "daemon")
	s.want("serving", "")
	st, e := r.stageView("reader", csirecord.MultiNodeReaderOnly)
	if e != nil {
		t.Fatal(e)
	}
	kill(t, s.cmd.Process.Pid)
	_ = s.ends()
	daemonGone(t, r)

	r.putViews([]map[string]any{{"view": "reader", "read_only": false, "port": port}})
	s = supervise(t, r, "daemon")
	s.want("refusing", "read_only")
	var got csihostapi.StatusResult
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		got = r.statusOf("reader")
		if got.Authority.Check() == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no authority: %+v", got)
		}
	}
	if !got.ReadOnly || got.Stage == nil || got.Stage.Generation != st.Stage {
		t.Fatalf("status %+v", got)
	}
	ref := csirecord.StageRef{Volume: r.volume, View: "reader", Boot: csiTestBoot, Stage: st.Stage}
	if e := r.again(csihostapi.OpUnstage, csihostapi.UnstageRequest{StageRef: ref, Authority: got.Authority}, &csihostapi.Empty{}); e != nil {
		t.Fatal(e)
	}
	r.claimIsFree()
	stopsWithAPI(t, r, s)
}
