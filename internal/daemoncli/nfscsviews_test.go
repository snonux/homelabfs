package daemoncli

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// putViews writes extra whole-volume views into the daemon config. The primary
// view stays view and read_only on nfs_listen.
func (r *csiRig) putViews(views []map[string]any) {
	r.t.Helper()
	raw, err := os.ReadFile(r.config)
	if err != nil {
		r.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		r.t.Fatal(err)
	}
	m["nfs_views"] = views
	out, err := json.Marshal(m)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(r.config, out, 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *csiRig) statusOf(view string) (st csihostapi.StatusResult) {
	r.t.Helper()
	if e := r.call(csihostapi.OpStatus, csihostapi.ViewRequest{Volume: r.volume, View: view}, &st); e != nil {
		r.t.Fatal(e)
	}
	return st
}

// The ready line announces bound listeners. Each view starts in JUKEBOX
// until its own backend has settled, even if another view is ready.
func (r *csiRig) readyView(view string) csihostapi.StatusResult {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		st := r.statusOf(view)
		if st.Ready {
			return st
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("view %s never ready: %+v", view, st)
		}
	}
}

func (r *csiRig) stageView(view string, mode csirecord.Mode) (st csihostapi.StageResult, e *csihostapi.Error) {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		stt := r.statusOf(view)
		if !stt.Ready && time.Now().Before(deadline) {
			continue
		}
		req := csirecord.StageRequest{Volume: r.volume, View: view, Boot: csiTestBoot, Mode: mode, Authority: stt.Authority}
		e = r.call(csihostapi.OpStage, req, &st)
		if e == nil || e.Reason != "busy" && e.Reason != "stage-unverified" && e.Reason != "recovering" || time.Now().After(deadline) {
			return st, e
		}
	}
}

func nfsAt(t *testing.T, addr string) uint32 {
	t.Helper()
	c := dialRPC(t, addr)
	defer func() { _ = c.conn.Close() }()
	body, err := c.call(100003, 3, 18, opaque(nil, c.mountRoot(t)))
	if err != nil || len(body) < 4 {
		t.Fatal("FSSTAT:", err)
	}
	return binary.BigEndian.Uint32(body)
}

func mkdirAt(t *testing.T, addr, name string) uint32 {
	t.Helper()
	c := dialRPC(t, addr)
	defer func() { _ = c.conn.Close() }()
	body, err := c.call(100003, 3, procMkdir, append(opaque(nil, c.mountRoot(t)), mkdirArgs(name)...))
	if err != nil || len(body) < 4 {
		t.Fatal("MKDIR:", err)
	}
	return binary.BigEndian.Uint32(body)
}

// TestCSISeveralViews: two configured whole-volume views, off unless nfs_views is set.
// Each has its own listener and enforcement. Only one stage of the volume exists.
// A restart serves the recorded view on its own port.
func TestCSISeveralViews(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	reader := net.JoinHostPort("127.0.0.2", itoa(port))
	r.putViews([]map[string]any{{"view": "reader", "read_only": true, "port": port}})
	_, stop := startNFSServe(t, r.config)
	if st := r.readyView("reader"); !st.ReadOnly || st.Stage != nil || st.Answer != csihostapi.AnswerRefusing {
		t.Fatalf("reader status %+v", st)
	}
	if got := nfsAt(t, reader); got != nfs3StatusIO {
		t.Fatalf("reader without a stage answers %d", got)
	}
	writer, e := r.stageView(r.file.View, csirecord.SingleNodeWriter)
	if e != nil {
		t.Fatal(e)
	}
	if writer.Export.String() != r.c.NFSListen {
		t.Fatalf("writer export %s", writer.Export)
	}
	if got := mkdirAt(t, r.c.NFSListen, "kept"); got != 0 {
		t.Fatal("MKDIR through the writer:", got)
	}
	if _, e := r.stageView("reader", csirecord.MultiNodeReaderOnly); e == nil || e.Reason != "other-stage" {
		t.Fatal("reader Stage beside the writer:", e)
	}
	if got := nfsAt(t, reader); got != nfs3StatusIO {
		t.Fatalf("reader while the writer is staged answers %d", got)
	}
	r.unstage(writer.Stage)
	r.checkReaderTransition(reader, stop)
}

func (r *csiRig) checkReaderTransition(reader string, stop func() error) {
	t := r.t
	t.Helper()
	readerStage, e := r.stageView("reader", csirecord.MultiNodeReaderOnly)
	if e != nil {
		t.Fatal(e)
	}
	if readerStage.Export.String() != reader {
		t.Fatalf("reader export %s, want %s", readerStage.Export, reader)
	}
	if n := readNFS(t, r.c); !n.Serving || n.DomainClosed || n.Epoch == 0 || n.Listen != reader {
		t.Fatalf("wrong observation for staged reader: %+v", n)
	}
	if got := mkdirAt(t, reader, "no"); got != nfs3StatusROFS {
		t.Fatal("MKDIR through the reader:", got)
	}
	if got := nfsAt(t, r.c.NFSListen); got != nfs3StatusIO {
		t.Fatalf("writer while the reader is staged answers %d", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	_, stop = startNFSServe(t, r.config)
	if st := r.readyView("reader"); st.Stage == nil || st.Stage.Generation != readerStage.Stage || !st.ReadOnly || st.Answer != csihostapi.AnswerServing {
		t.Fatalf("reader after restart %+v", st)
	}
	if got := mkdirAt(t, reader, "again"); got != nfs3StatusROFS {
		t.Fatal("MKDIR after restart:", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// TestCSISeveralViewsRefused: a views list that cannot be served refuses the start.
func TestCSISeveralViewsRefused(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	listenPort := 0
	if _, p, err := net.SplitHostPort(r.c.NFSListen); err == nil {
		listenPort, _ = strconv.Atoi(p)
	}
	for _, tc := range []struct {
		name  string
		views []map[string]any
		want  string
	}{
		{"same name", []map[string]any{{"view": r.file.View, "read_only": true, "port": port}}, "view"},
		{"listen port", []map[string]any{{"view": "reader", "read_only": true, "port": listenPort}}, "port"},
		{"api port", []map[string]any{{"view": "reader", "read_only": true, "port": r.file.APIPort}}, "port"},
		{"bad name", []map[string]any{{"view": "Reader", "port": port}}, "view"},
		{"no port", []map[string]any{{"view": "reader"}}, "port"},
		{"cased key", []map[string]any{{"View": "reader", "port": port}}, "View"},
	} {
		r.putViews(tc.views)
		if why := r.refusesToStart(); !strings.Contains(why, tc.want) {
			t.Fatalf("%s: %s", tc.name, why)
		}
	}
}

// TestCSISeveralViewsOff: without nfs_views the second name is not a view of this daemon.
func TestCSISeveralViewsOff(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	if e := r.call(csihostapi.OpStatus, csihostapi.ViewRequest{Volume: r.volume, View: "reader"}, &csihostapi.StatusResult{}); e == nil || e.Reason != "view-not-allowed" {
		t.Fatal("reader without nfs_views:", e)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
