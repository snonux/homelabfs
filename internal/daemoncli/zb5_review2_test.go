package daemoncli

import (
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// Round 2 of zb5: the observation must follow the staged listener, including
// the primary while extras exist and the second extra rather than the first.
func TestReview2ObserveFollowsStagedListener(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	first, second := freePort(t), freePort(t)
	reader1 := net.JoinHostPort("127.0.0.2", itoa(first))
	reader2 := net.JoinHostPort("127.0.0.2", itoa(second))
	r.putViews([]map[string]any{
		{"view": "reader", "read_only": true, "port": first},
		{"view": "reader2", "read_only": true, "port": second},
	})
	_, stop := startNFSServe(t, r.config)
	if st := r.readyView("reader"); st.Answer != csihostapi.AnswerRefusing || st.Stage != nil {
		t.Fatalf("idle first extra: %+v", st)
	}
	if got := nfsAt(t, reader1); got != nfs3StatusIO {
		t.Fatalf("idle first extra answered %d", got)
	}
	writer, e := r.stageView(r.file.View, csirecord.SingleNodeWriter)
	if e != nil {
		t.Fatal(e)
	}
	if got := mkdirAt(t, r.c.NFSListen, "primary"); got != 0 {
		t.Fatal("MKDIR through the writer:", got)
	}
	n := readNFS(t, r.c)
	if !n.Serving || n.DomainClosed || n.Listen != r.c.NFSListen || n.Calls == 0 {
		t.Fatalf("writer staged with extras idle: %+v", n)
	}
	r.readyView("reader2")
	if got := nfsAt(t, reader2); got != nfs3StatusIO {
		t.Fatalf("second extra while writer staged answered %d", got)
	}
	r.unstage(writer.Stage)
	r.checkSecondReader(reader2)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func (r *csiRig) checkSecondReader(reader2 string) {
	t := r.t
	t.Helper()
	st, e := r.stageView("reader2", csirecord.MultiNodeReaderOnly)
	if e != nil {
		t.Fatal(e)
	}
	if st.Export.String() != reader2 {
		t.Fatalf("second extra export %s, want %s", st.Export, reader2)
	}
	if got := nfsAt(t, reader2); got != 0 {
		t.Fatalf("FSSTAT through the second extra: %d", got)
	}
	n := readNFS(t, r.c)
	if !n.Serving || n.DomainClosed || n.Listen != reader2 || n.Calls == 0 {
		t.Fatalf("second extra staged: %+v", n)
	}
	if got := mkdirAt(t, reader2, "no"); got != nfs3StatusROFS {
		t.Fatal("MKDIR through the second extra:", got)
	}
	r.unstageView("reader2", st.Stage)
	n = readNFS(t, r.c)
	if n.Serving || n.Listen != r.c.NFSListen {
		t.Fatalf("after extra unstage: %+v", n)
	}
}

func (r *csiRig) unstageView(view string, stage uint64) {
	r.t.Helper()
	st := r.statusOf(view)
	ref := csirecord.StageRef{Volume: r.volume, View: view, Boot: csiTestBoot, Stage: stage}
	if e := r.call(csihostapi.OpUnstage, csihostapi.UnstageRequest{StageRef: ref, Authority: st.Authority}, &csihostapi.Empty{}); e != nil {
		r.t.Fatal(e)
	}
}

// A leftover views key in the CSI file is now unknown. Refuse-all must still
// answer every main-config port without reading that file.
func TestReview2RefuseAllWhenCSIFileHasOldViewsKey(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	r.putViews([]map[string]any{{"view": "reader", "port": port, "read_only": true}})
	raw, err := os.ReadFile(r.c.NFSCSI)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["views"] = []map[string]any{{"view": "reader", "port": port, "read_only": true}}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.c.NFSCSI, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if why := r.refusesToStart(); !strings.Contains(why, "views") {
		t.Fatalf("CSI file views key: %s", why)
	}
	_, stop := startNFSServeArgs(t, r.config, "--refuse-all")
	for _, addr := range []string{r.c.NFSListen, net.JoinHostPort("127.0.0.2", itoa(port))} {
		if got := nfsAt(t, addr); got != nfs3StatusIO {
			t.Fatalf("refusal at %s returned %d", addr, got)
		}
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestReview2RefuseAllWhenCSIFileMissing(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	port := freePort(t)
	r.putViews([]map[string]any{{"view": "reader", "port": port, "read_only": true}})
	hidden := r.c.NFSCSI + ".hidden"
	if err := os.Rename(r.c.NFSCSI, hidden); err != nil {
		t.Fatal(err)
	}
	_, stop := startNFSServeArgs(t, r.config, "--refuse-all")
	for _, addr := range []string{r.c.NFSListen, net.JoinHostPort("127.0.0.2", itoa(port))} {
		if got := nfsAt(t, addr); got != nfs3StatusIO {
			t.Fatalf("refusal at %s returned %d", addr, got)
		}
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestReview2GuestVMRefusedWithNFSViews(t *testing.T) {
	r := newCSIRig(t)
	r.init()
	r.file.GuestVM = "guest"
	r.save()
	r.putViews([]map[string]any{{"view": "reader", "port": freePort(t), "read_only": true}})
	if why := r.refusesToStart(); !strings.Contains(why, "several views") {
		t.Fatalf("guest_vm with nfs_views: %s", why)
	}
}
