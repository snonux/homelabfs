package daemoncli

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// answer runs one of the commands that an operator and the smoke adapter use for daemon m.
func (x *labMounts) answer(m int, command string, into any) error {
	x.t.Helper()
	var out bytes.Buffer
	if err := Run(x.t.Context(), []string{command, "--config", configName(x.configs[m])}, &out, io.Discard); err != nil {
		if out.Len() != 0 {
			x.t.Errorf("%s of daemon %d printed %q beside %v", command, m, out.String(), err)
		}
		return err
	}
	return json.Unmarshal(out.Bytes(), into)
}

// labAnswers is what the three commands say of one node.
type labAnswers struct {
	nfs    admin.NFS
	status admin.Status
	volume volumeIdentity
}

func (x *labMounts) answers(m int) (a labAnswers) {
	x.t.Helper()
	for command, into := range map[string]any{"nfs-status": &a.nfs, "status": &a.status, "inspect": &a.volume} {
		if err := x.answer(m, command, into); err != nil {
			x.t.Fatalf("%s of daemon %d: %v", command, m, err)
		}
	}
	return a
}

func fakeOwnBinary(t *testing.T) string {
	t.Helper()
	was, digest := takeOwnBinary, strings.Repeat("ab", 32)
	takeOwnBinary = func(context.Context) (string, error) { return digest, nil }
	t.Cleanup(func() { takeOwnBinary = was })
	return digest
}

// A and C say of their exports what a client sees and what the smoke adapter asks for; B says
// that it has none. When the run is over nobody serves any more.
func TestLabStatusThreeDaemons(t *testing.T) {
	digest := fakeOwnBinary(t)
	x := startLabMounts(t)
	x.create(2, "file")
	volume := x.auth.Volumes[0]
	for _, m := range []int{0, 2} {
		x.await("the binary", func() bool { return x.answers(m).nfs.BinarySHA256 == digest })
		a, c := x.answers(m), x.configs[m]
		if n := a.nfs; !n.Enabled || !n.Serving || n.DomainClosed || n.Listen != c.AllOriginNFSLabListen || n.Client != c.AllOriginNFSLabClient || n.Epoch != 1 || n.LogicalBytes != 64<<10 || n.Open != 1 || n.Calls == 0 {
			t.Errorf("daemon %d: %+v", m, n)
		}
		st, attr := x.nfs(m, 1, opaque(nil, x.root)) // GETATTR: the file ID follows 52 bytes
		if want := binary.BigEndian.Uint64(attr[52:]); st != 0 || a.nfs.RootFileID != want || want == 0 {
			t.Errorf("daemon %d: root file ID %d, a client sees %d", m, a.nfs.RootFileID, want)
		}
		if a.volume.NodeID != c.NodeID || a.volume.VolumeID != volume.Volume.String() || a.volume.Generation != volume.Generation.String() || a.volume.Profile != labProfile {
			t.Errorf("daemon %d: %+v", m, a.volume)
		}
		if len(a.status.Volumes) != 1 || a.status.NodeID != c.NodeID {
			t.Fatalf("daemon %d: %+v", m, a.status)
		}
		v := a.status.Volumes[0]
		at := v.SourcePosition
		if v.State != "SERVING" || v.WaitReason != "" || at == nil || at.Volume != a.volume.VolumeID || at.Generation != a.volume.Generation || at.Epoch != 1 || (m == 2) != (at.Sequence >= 2) {
			t.Errorf("daemon %d: %+v at %+v", m, v, at)
		}
	}
	var b labAnswers
	if err := x.answer(1, "nfs-status", &b.nfs); err != nil || b.nfs.Enabled || b.nfs.Serving || b.nfs.Epoch != 0 || b.nfs.RootFileID != 0 {
		t.Errorf("B: %+v, %v", b.nfs, err)
	}
	if err := x.answer(1, "status", &b.status); err == nil {
		t.Errorf("B shows a volume: %+v", b.status)
	}
	if err := x.answer(1, "inspect", &b.volume); err != nil || b.volume.NodeID != x.configs[1].NodeID || b.volume.Generation != volume.Generation.String() {
		t.Errorf("B: %+v, %v", b.volume, err)
	}

	r := x.serves[0].node.Replication()
	session, ok := r.SessionWith(x.serves[2].node.Identity().Node)
	if !ok {
		t.Fatal("no session between A and C")
	}
	r.CloseSession(session)
	for _, m := range []int{0, 2} {
		x.await("the end", func() bool { return strings.Contains(x.logs[m].String(), labOver) })
		a := x.answers(m)
		if v := a.status.Volumes[0]; a.nfs.Serving || !a.nfs.Enabled || v.State != "BLOCKED" || v.WaitReason != labWaits[labEnded] {
			t.Errorf("daemon %d after the end: %+v, %+v", m, a.nfs, v)
		}
	}
}

// Before the authority is installed the daemon names no volume, since authority-first takes
// only a node that has none; and inspect says why it cannot name one.
func TestLabStatusBeforeTheAuthority(t *testing.T) {
	x := newLabMounts(t)
	startSolo(t, x.serveCluster, 0, retentionServeOptions, func(*Config) {})
	var a labAnswers
	if err := x.answer(0, "nfs-status", &a.nfs); err != nil || !a.nfs.Enabled || a.nfs.Serving || a.nfs.Epoch != 0 || a.nfs.BinarySHA256 != "" || a.nfs.Listen != x.configs[0].AllOriginNFSLabListen {
		t.Errorf("nfs-status: %+v, %v", a.nfs, err)
	}
	r, err := admin.Call(t.Context(), statusSocket(x.configs[0]), admin.Request{Version: 1, Operation: "status"})
	if err != nil || r.Status == nil || len(r.Status.Volumes) != 0 {
		t.Errorf("status: %+v, %v", r.Status, err)
	}
	if err := x.answer(0, "inspect", &a.volume); err == nil || !strings.Contains(err.Error(), "no authority is installed") {
		t.Errorf("inspect: %+v, %v", a.volume, err)
	}
}

// Without the mount's key nothing of this is there: neither the operation nor a volume.
func TestLabStatusNeedsTheMount(t *testing.T) {
	s := newLabCluster(t)
	startSolo(t, s.serveCluster, 0, retentionServeOptions, func(*Config) {})
	socket := metricsSocket(s.configs[0])
	if r, err := admin.Call(t.Context(), socket, admin.Request{Version: 1, Operation: "nfs"}); err == nil {
		t.Errorf("nfs: %+v", r)
	}
	if err := Run(t.Context(), []string{"nfs-status", "--config", configName(s.configs[0])}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "nfs_listen") {
		t.Errorf("nfs-status: %v", err)
	}
}

// While a daemon stops it has closed its export before its loop ends. status must not say
// anything else of that than nfs-status.
func TestLabStatusOfAClosedExport(t *testing.T) {
	fakeOwnBinary(t)
	x := startLabMounts(t)
	if err := x.serves[2].lab.auth.Revoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	a := x.answers(2)
	if v := a.status.Volumes[0]; a.nfs.Serving || v.State != "BLOCKED" || v.WaitReason != labClosed {
		t.Errorf("%+v, %+v", a.nfs, v)
	}
}
