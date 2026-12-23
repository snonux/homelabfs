package daemoncli

import (
	"context"
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

const (
	nfs3StatusExist = 17
	nfs3StatusROFS  = 30
)

// readOnlyView makes the configuration's one view the read-only one.
func (r *csiRig) readOnlyView(readOnly bool) {
	r.t.Helper()
	r.file.ReadOnly = readOnly
	r.save()
}

// stageRequest is a Stage in mode under the authority of now.
func (r *csiRig) stageRequest(mode csirecord.Mode) csirecord.StageRequest {
	return csirecord.StageRequest{Volume: r.volume, View: r.file.View, Boot: csiTestBoot, Mode: mode, Authority: r.ready().Authority}
}

// stageReader stages the read-only view.
func (r *csiRig) stageReader() (st csihostapi.StageResult) {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		e := r.call(csihostapi.OpStage, r.stageRequest(csirecord.MultiNodeReaderOnly), &st)
		if e == nil {
			return st
		}
		if e.Reason != "busy" && e.Reason != "stale-authority" || time.Now().After(deadline) {
			r.t.Fatal(e)
		}
	}
}

// onRoot sends one call whose first argument is the export's root, as a guest does that
// ignores its mount flags, and returns the NFS status.
func (r *csiRig) onRoot(proc uint32, args []byte) uint32 {
	r.t.Helper()
	c := dialRPC(r.t, r.c.NFSListen)
	defer func() { _ = c.conn.Close() }()
	body, err := c.call(100003, 3, proc, append(opaque(nil, c.mountRoot(r.t)), args...))
	if err != nil || len(body) < 4 {
		r.t.Fatalf("procedure %d: %v %x", proc, err, body)
	}
	return binary.BigEndian.Uint32(body)
}

const (
	procLookup, procMkdir, procRmdir, procReaddir, procCommit3 = 3, 9, 13, 16, 21
)

func dirName(name string) []byte { return opaque(nil, []byte(name)) }

// mkdirArgs are the name and a sattr3 that sets nothing.
func mkdirArgs(name string) []byte { return append(dirName(name), make([]byte, 6*4)...) }

// wantReadOnly: the export reads and refuses to write.
func (r *csiRig) wantReadOnly(what string) {
	r.t.Helper()
	for name, c := range map[string]struct {
		proc uint32
		args []byte
		want uint32
	}{
		"LOOKUP":        {procLookup, dirName("kept"), 0},
		"READDIR":       {procReaddir, append(make([]byte, 16), 0, 0, 16, 0), 0}, // cookie, verifier, count
		"MKDIR":         {procMkdir, mkdirArgs("new"), nfs3StatusROFS},
		"MKDIR of kept": {procMkdir, mkdirArgs("kept"), nfs3StatusROFS},
		"RMDIR":         {procRmdir, dirName("kept"), nfs3StatusROFS},
		"COMMIT":        {procCommit3, make([]byte, 12), nfs3StatusROFS},
	} {
		if got := r.onRoot(c.proc, c.args); got != c.want {
			r.t.Fatalf("%s: %s answers %d, want %d", what, name, got, c.want)
		}
	}
}

// refusesToStart returns why nfs-serve does not start.
func (r *csiRig) refusesToStart() string {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.t.Context(), 20*time.Second)
	defer cancel()
	started := writerFunc(func(p []byte) (int, error) { cancel(); return len(p), nil }) // the ready line
	err := Run(ctx, []string{"nfs-serve", "--config", r.config, "--disposable-validation"}, started, io.Discard)
	if err == nil {
		r.t.Fatal("nfs-serve started")
	}
	return err.Error()
}

// TestCSIReadOnlyView: a volume is filled through the read-write view, then served
// read-only. The export itself refuses every mutation, across a restart too, whatever the
// guest mounted; and the view's kind cannot change under a stage, in either direction.
func TestCSIReadOnlyView(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	_, stop := startNFSServe(t, r.config)
	if st := r.ready(); st.ReadOnly {
		t.Fatalf("read-only without the key: %+v", st)
	}
	if e := r.call(csihostapi.OpStage, r.stageRequest(csirecord.MultiNodeReaderOnly), &csihostapi.StageResult{}); e == nil || e.Code != csihostapi.CodeRefused || e.Reason != string(csihostapi.ReasonEnforcement) {
		t.Fatal("a reader's Stage of the read-write view:", e)
	}
	first := r.stage()
	if got := r.onRoot(procMkdir, mkdirArgs("kept")); got != 0 {
		t.Fatal("MKDIR through the read-write view:", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	r.readOnlyView(true)
	if why := r.refusesToStart(); !strings.Contains(why, "read-only") {
		t.Fatal("read_only set under a writer's stage:", why)
	}
	r.readOnlyView(false)
	_, stop = startNFSServe(t, r.config)
	r.unstage(first.Stage)
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	r.readOnlyView(true)
	_, stop = startNFSServe(t, r.config)
	if e := r.call(csihostapi.OpStage, r.stageRequest(csirecord.SingleNodeWriter), &csihostapi.StageResult{}); e == nil || e.Code != csihostapi.CodeRefused || e.Reason != "access-mode-refused" {
		t.Fatal("a writer's Stage of the read-only view:", e)
	}
	r.wantNFS("no stage", nfs3StatusIO)
	reader := r.stageReader()
	r.wantReadOnly("staged")
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	r.readOnlyView(false)
	if why := r.refusesToStart(); !strings.Contains(why, "read-only") {
		t.Fatal("read_only removed under a reader's stage:", why)
	}
	r.readOnlyView(true)
	_, stop = startNFSServe(t, r.config)
	if st := r.ready(); !st.ReadOnly || st.Stage == nil || !st.Stage.ReadOnly || st.Stage.Generation != reader.Stage {
		t.Fatalf("after a restart %+v", st)
	}
	r.wantReadOnly("after a restart")
	r.unstage(reader.Stage)
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	r.readOnlyView(false)
	_, stop = startNFSServe(t, r.config)
	r.stage()
	if got := r.onRoot(procMkdir, mkdirArgs("kept")); got != nfs3StatusExist {
		t.Fatal("the directory through the read-write view again:", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}
