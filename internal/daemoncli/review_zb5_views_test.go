package daemoncli

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Independent review of zb5 several whole-volume views in the daemon: extra
// listeners, exclusive stage, refuse-all ports, observation, and bad files.

func reviewPutViews(t *testing.T, r *csiRig, views []csiView) {
	t.Helper()
	reviewWriteConfig(t, r, func(m map[string]any) {
		if views == nil {
			delete(m, "nfs_views")
		} else {
			m["nfs_views"] = views
		}
	})
}

func reviewWriteConfig(t *testing.T, r *csiRig, mutate func(map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile(r.config)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	mutate(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.config, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

func reviewStatus(t *testing.T, r *csiRig, view string) csihostapi.StatusResult {
	t.Helper()
	var st csihostapi.StatusResult
	if e := r.call(csihostapi.OpStatus, csihostapi.ViewRequest{Volume: r.volume, View: view}, &st); e != nil {
		t.Fatal(e)
	}
	return st
}

func reviewReady(t *testing.T, r *csiRig, view string) csihostapi.StatusResult {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		st := reviewStatus(t, r, view)
		if st.Ready {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never ready: %+v", view, st)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func reviewStage(t *testing.T, r *csiRig, view string, mode csirecord.Mode) (csihostapi.StageResult, *csihostapi.Error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var st csihostapi.StageResult
	for {
		ready := reviewReady(t, r, view)
		e := r.call(csihostapi.OpStage, csirecord.StageRequest{Volume: r.volume, View: view, Boot: csiTestBoot, Mode: mode, Authority: ready.Authority}, &st)
		if e == nil || e.Reason != "busy" && e.Reason != "stage-unverified" && e.Reason != "recovering" && e.Reason != "stale-authority" {
			return st, e
		}
		if time.Now().After(deadline) {
			return st, e
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func reviewUnstage(t *testing.T, r *csiRig, view string, stage uint64) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		ready := reviewReady(t, r, view)
		e := r.call(csihostapi.OpUnstage, csihostapi.UnstageRequest{StageRef: csirecord.StageRef{Volume: r.volume, View: view, Boot: csiTestBoot, Stage: stage}, Authority: ready.Authority}, &csihostapi.Empty{})
		if e == nil {
			return
		}
		if e.Reason != "busy" || time.Now().After(deadline) {
			t.Fatal(e)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func reviewFSSTAT(t *testing.T, addr string) uint32 {
	t.Helper()
	c := dialRPC(t, addr)
	defer func() { _ = c.conn.Close() }()
	body, err := c.call(100003, 3, 18, opaque(nil, c.mountRoot(t)))
	if err != nil || len(body) < 4 {
		t.Fatal("FSSTAT:", err)
	}
	return binary.BigEndian.Uint32(body)
}

func reviewMKDIR(t *testing.T, addr, name string) uint32 {
	t.Helper()
	c := dialRPC(t, addr)
	defer func() { _ = c.conn.Close() }()
	body, err := c.call(100003, 3, procMkdir, append(opaque(nil, c.mountRoot(t)), mkdirArgs(name)...))
	if err != nil || len(body) < 4 {
		t.Fatal("MKDIR:", err)
	}
	return binary.BigEndian.Uint32(body)
}

func reviewPortAddr(r *csiRig, port int) string {
	host, _, _ := net.SplitHostPort(r.c.NFSListen)
	return net.JoinHostPort(host, itoa(port))
}

func TestReviewCSIViewsBadFilesRefuseStart(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port, port2 := freePort(t), freePort(t)
	cases := []struct {
		name string
		set  func()
		want string
	}{
		{"duplicate extra names", func() {
			reviewPutViews(t, r, []csiView{{View: "reader", Port: port}, {View: "reader", ReadOnly: true, Port: port2}})
		}, "twice"},
		{"duplicate extra ports", func() {
			reviewPutViews(t, r, []csiView{{View: "reader", Port: port}, {View: "alias", Port: port}})
		}, "port"},
		{"reserved port", func() {
			reviewPutViews(t, r, []csiView{{View: "reader", Port: 2049}})
		}, "port"},
		{"subtree key", func() {
			reviewWriteConfig(t, r, func(m map[string]any) {
				m["nfs_views"] = []map[string]any{{"view": "reader", "port": port, "subtree": "music"}}
			})
		}, "subtree"},
		{"nine views", func() {
			var views []csiView
			for i := 0; i < 8; i++ {
				views = append(views, csiView{View: "v" + itoa(i), Port: freePort(t)})
			}
			reviewPutViews(t, r, views)
		}, "at most"},
		{"views object", func() {
			reviewWriteConfig(t, r, func(m map[string]any) { m["nfs_views"] = map[string]any{"view": "reader", "port": port} })
		}, "list"},
	}
	for _, tc := range cases {
		tc.set()
		if why := r.refusesToStart(); !strings.Contains(why, tc.want) {
			t.Fatalf("%s: %s", tc.name, why)
		}
	}
}

func TestReviewCSIViewsExtraWriterExclusiveAndRestart(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	alias := reviewPortAddr(r, port)
	reviewPutViews(t, r, []csiView{{View: "alias", Port: port}})
	_, stop := startNFSServe(t, r.config)
	// Listeners exist before each backend settles. Check the idle view's
	// status first, then require IO on the first FSSTAT after readiness.
	if st := reviewReady(t, r, "alias"); st.Stage != nil || st.Answer != csihostapi.AnswerRefusing {
		t.Fatalf("idle alias: %+v", st)
	}
	if got := reviewFSSTAT(t, alias); got != nfs3StatusIO {
		t.Fatalf("alias without a stage answers %d", got)
	}
	staged, e := reviewStage(t, r, "alias", csirecord.SingleNodeWriter)
	if e != nil {
		t.Fatal(e)
	}
	if staged.Export.String() != alias {
		t.Fatalf("alias export %s, want %s", staged.Export, alias)
	}
	if got := reviewMKDIR(t, alias, "kept"); got != 0 {
		t.Fatal("MKDIR through the alias:", got)
	}
	if got := reviewFSSTAT(t, r.c.NFSListen); got != nfs3StatusIO {
		t.Fatalf("primary while alias is staged answers %d", got)
	}
	if _, e := reviewStage(t, r, r.file.View, csirecord.SingleNodeWriter); e == nil || e.Reason != "other-stage" {
		t.Fatal("primary Stage beside the alias:", e)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	_, stop = startNFSServe(t, r.config)
	if st := reviewReady(t, r, "alias"); st.Stage == nil || st.Stage.Generation != staged.Stage {
		t.Fatalf("alias after restart %+v", st)
	}
	if got := reviewMKDIR(t, alias, "again"); got != 0 {
		t.Fatal("MKDIR after restart:", got)
	}
	if got := reviewFSSTAT(t, r.c.NFSListen); got != nfs3StatusIO {
		t.Fatalf("primary after restart answers %d", got)
	}
	reviewUnstage(t, r, "alias", staged.Stage)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCSIViewsObservationWhenExtraServes(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	alias := reviewPortAddr(r, port)
	reviewPutViews(t, r, []csiView{{View: "alias", Port: port}})
	_, stop := startNFSServe(t, r.config)
	if _, e := reviewStage(t, r, "alias", csirecord.SingleNodeWriter); e != nil {
		t.Fatal(e)
	}
	if got := reviewFSSTAT(t, alias); got != 0 {
		t.Fatalf("alias FSSTAT %d", got)
	}
	if n := readNFS(t, r.c); !n.Serving {
		t.Fatalf("nfs observation while the alias serves: %+v", n)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCSIViewsRefuseAllAnswersEveryPort(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	alias := reviewPortAddr(r, port)
	reviewPutViews(t, r, []csiView{{View: "reader", ReadOnly: true, Port: port}})
	_, stop := startNFSServeArgs(t, r.config, "--refuse-all")
	if got := reviewFSSTAT(t, r.c.NFSListen); got != nfs3StatusIO {
		t.Fatalf("primary refuse-all answers %d", got)
	}
	if got := reviewFSSTAT(t, alias); got != nfs3StatusIO {
		t.Fatalf("extra refuse-all answers %d", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCSIViewsRefuseAllBrokenFileKeepsExtraPort(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	alias := reviewPortAddr(r, port)
	reviewPutViews(t, r, []csiView{{View: "reader", ReadOnly: true, Port: port}})
	_, stop := startNFSServeArgs(t, r.config, "--refuse-all")
	if got := reviewFSSTAT(t, alias); got != nfs3StatusIO {
		t.Fatalf("extra refuse-all with a good file answers %d", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.c.NFSCSI, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stop = startNFSServeArgs(t, r.config, "--refuse-all")
	if got := reviewFSSTAT(t, r.c.NFSListen); got != nfs3StatusIO {
		t.Fatalf("primary refuse-all with a broken nfs_csi answers %d", got)
	}
	conn, err := net.DialTimeout("tcp", alias, 2*time.Second)
	if err != nil {
		t.Fatalf("extra view port is silent when nfs_csi is broken: %v", err)
	}
	_ = conn.Close()
	if got := reviewFSSTAT(t, alias); got != nfs3StatusIO {
		t.Fatalf("extra port with a broken nfs_csi answers %d, want IO", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewCSIViewsRemovedRecordedViewRefusesStart(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	reviewPutViews(t, r, []csiView{{View: "alias", Port: port}})
	_, stop := startNFSServe(t, r.config)
	if _, e := reviewStage(t, r, "alias", csirecord.SingleNodeWriter); e != nil {
		t.Fatal(e)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	reviewPutViews(t, r, nil)
	if why := r.refusesToStart(); !strings.Contains(why, "alias") && !strings.Contains(why, "does not serve") && !strings.Contains(why, "view") {
		t.Fatal("removed recorded view:", why)
	}
}
