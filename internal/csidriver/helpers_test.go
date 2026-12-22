//go:build linux

package csidriver

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

var (
	volA, volB   = fakehost.ID(10), fakehost.ID(11)
	boot1, boot2 = fakehost.ID(20), fakehost.ID(21)
	hostAddr     = netip.MustParseAddr("10.9.0.1")
	viewA        = view{volA, "music-writer"}
	viewB        = view{volB, "sync-data"}
	errMount     = &nodemount.Error{Code: nodemount.CodeInternal, Reason: "mount-failed"}
)

// guest stands for the mount library: its records and the guest's mounts, with
// the library's refusals but without children, clocks or a kernel. The library
// itself runs under the node service in internal/nodemount/csidriver_test.go.
type guest struct {
	mu      sync.Mutex
	records map[string]nodemount.Record
	mounted map[string]bool
	leaked  bool  // a mount of the host that no record explains
	mount   error // the next mount fails with it
	umount  error // the next unmount fails with it, after Retiring is recorded
	fail    error // the next unmount took effect; the caller sees an error
	mounts  int
}

func newGuest() *guest {
	return &guest{records: map[string]nodemount.Record{}, mounted: map[string]bool{}}
}

func refuse(code nodemount.Code, reason string) error {
	return &nodemount.Error{Code: code, Reason: reason}
}

func take(err *error) error { e := *err; *err = nil; return e }

func (g *guest) attach(want nodemount.Record) (nodemount.Record, error) {
	r, known := g.records[want.Target]
	retired := r.Phase == nodemount.PhaseUnmounted || r.Phase == nodemount.PhaseRebooted
	older := func(a, b nodemount.Identity) bool {
		return a.Stage < b.Stage || a.Stage == b.Stage && a.Publication < b.Publication
	}
	switch {
	case !known || retired && older(r.ID, want.ID):
	case retired || older(want.ID, r.ID):
		return r, refuse(nodemount.CodeRefused, "stale-generation")
	case r.ID != want.ID:
		return r, refuse(nodemount.CodeUnavailable, "older-mount")
	case r.Phase == nodemount.PhaseUnmounting:
		return r, refuse(nodemount.CodeUnavailable, "unmounting")
	case r.Phase == nodemount.PhaseMounted && r.ReadOnly != want.ReadOnly:
		return r, refuse(nodemount.CodeRefused, "target-conflict")
	case r.Phase == nodemount.PhaseMounted && !g.mounted[want.Target]:
		return r, refuse(nodemount.CodeRefused, "mount-gone")
	case r.Phase == nodemount.PhaseMounted:
		return r, nil
	}
	if g.mounted[want.Target] {
		return r, refuse(nodemount.CodeRefused, "unknown-mount")
	}
	want.Phase = nodemount.PhaseFailed
	g.records[want.Target] = want
	if err := take(&g.mount); err != nil {
		return want, err
	}
	if err := os.MkdirAll(want.Target, 0o755); err != nil {
		return want, err
	}
	want.Phase = nodemount.PhaseMounted
	g.records[want.Target], g.mounted[want.Target] = want, true
	g.mounts++
	return want, nil
}

func (g *guest) Stage(_ context.Context, q nodemount.StageRequest) (nodemount.Record, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.attach(nodemount.Record{ID: q.ID, Target: q.Target, Port: q.Port, ReadOnly: q.ReadOnly, FileID: q.FileID})
}

func (g *guest) Publish(_ context.Context, q nodemount.PublishRequest) (nodemount.Record, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.attach(nodemount.Record{ID: q.ID, Target: q.Target, Staged: q.Staged, ReadOnly: q.ReadOnly})
}

func (g *guest) Unmount(_ context.Context, target string, id nodemount.Identity) (nodemount.Record, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, known := g.records[target]
	switch {
	case !known && g.mounted[target]:
		return r, refuse(nodemount.CodeRefused, "unknown-mount")
	case !known:
		return r, refuse(nodemount.CodeRefused, "no-record")
	case r.ID != id:
		return r, refuse(nodemount.CodeRefused, "test: another generation")
	case r.Phase == nodemount.PhaseUnmounted || r.Phase == nodemount.PhaseRebooted:
		return r, nil
	}
	for _, o := range g.records {
		if o.Staged == target && o.Holds() {
			return r, refuse(nodemount.CodeRefused, "live-publications")
		}
	}
	r.Phase, r.Retiring = nodemount.PhaseUnmounting, true
	g.records[target] = r
	if err := take(&g.umount); err != nil {
		return r, err
	}
	r.Phase = nodemount.PhaseUnmounted
	g.records[target] = r
	delete(g.mounted, target)
	return r, take(&g.fail)
}

func (g *guest) Lookup(target string) (nodemount.Record, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r, ok := g.records[target]
	return r, ok
}

func (g *guest) Records() []nodemount.Record {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []nodemount.Record
	for _, r := range g.records {
		out = append(out, r)
	}
	return out
}

func (g *guest) Clear(volume, name string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range g.records {
		if r.ID.Volume == volume && r.ID.View == name && r.Holds() {
			return refuse(nodemount.CodeUnavailable, "older-mount")
		}
	}
	if g.leaked {
		return refuse(nodemount.CodeUnavailable, "older-mount")
	}
	return nil
}

// reboot ends every mount, as the library records it for the next boot.
func (g *guest) reboot() {
	g.mounted = map[string]bool{}
	for t, r := range g.records {
		if r.Phase != nodemount.PhaseUnmounted {
			r.Phase = nodemount.PhaseRebooted
			g.records[t] = r
		}
	}
}

type rig struct {
	t      *testing.T
	host   *fakehost.Host
	guest  *guest
	node   *Node
	boot   csirecord.ID
	filter error
	dir    string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, guest: newGuest(), boot: boot1, dir: t.TempDir()}
	r.host = fakehost.New(t, fakehost.Claims(t, volA, volB), "r0", 2, hostAddr)
	r.restart()
	return r
}

// restart is a restart of the driver: only the host and the library remember.
func (r *rig) restart() {
	r.t.Helper()
	n, err := NewNode(NodeConfig{Worker: "r0", Boot: r.boot, Host: r.host, Mounts: r.guest, GuestFilter: func(context.Context) error { return r.filter }})
	if err != nil {
		r.t.Fatal(err)
	}
	n.statfs = func(string) (unix.Statfs_t, error) {
		return unix.Statfs_t{Type: unix.NFS_SUPER_MAGIC, Bsize: 4096, Blocks: 100, Bfree: 40, Bavail: 30, Files: 10, Ffree: 4}, nil
	}
	r.node = n
}

func (r *rig) staging(v view) string  { return filepath.Join(r.dir, "stage-"+v.Name) }
func (r *rig) target(p string) string { return filepath.Join(r.dir, p) }

func capability(mode csi.VolumeCapability_AccessMode_Mode) *csi.VolumeCapability {
	return &csi.VolumeCapability{AccessMode: &csi.VolumeCapability_AccessMode{Mode: mode},
		AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}}}
}

func rwo() *csi.VolumeCapability {
	return capability(csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER)
}

func (r *rig) stageRequest(v view) *csi.NodeStageVolumeRequest {
	return &csi.NodeStageVolumeRequest{VolumeId: v.handle(), StagingTargetPath: r.staging(v), VolumeCapability: rwo()}
}

func (r *rig) publishRequest(v view, pod string) *csi.NodePublishVolumeRequest {
	return &csi.NodePublishVolumeRequest{VolumeId: v.handle(), StagingTargetPath: r.staging(v), TargetPath: r.target(pod), VolumeCapability: rwo(),
		VolumeContext: map[string]string{podUIDKey: pod, kubernetesPrefix + "pod.name": "x", ephemeralKey: "false"}}
}

func (r *rig) stage(v view) error {
	_, err := r.node.NodeStageVolume(r.t.Context(), r.stageRequest(v))
	return err
}

func (r *rig) unstage(v view) error {
	_, err := r.node.NodeUnstageVolume(r.t.Context(), &csi.NodeUnstageVolumeRequest{VolumeId: v.handle(), StagingTargetPath: r.staging(v)})
	return err
}

func (r *rig) publish(v view, pod string) error {
	_, err := r.node.NodePublishVolume(r.t.Context(), r.publishRequest(v, pod))
	return err
}

func (r *rig) unpublish(v view, pod string) error {
	_, err := r.node.NodeUnpublishVolume(r.t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: v.handle(), TargetPath: r.target(pod)})
	return err
}

func (r *rig) ok(errs ...error) {
	r.t.Helper()
	if err := errors.Join(errs...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) want(err error, code codes.Code, reason string) {
	r.t.Helper()
	wantStatus(r.t, err, code, reason)
}

func wantStatus(t *testing.T, err error, code codes.Code, reason string) {
	t.Helper()
	got, _, _ := strings.Cut(status.Convert(err).Message(), ":")
	if status.Code(err) != code || got != reason {
		t.Fatalf("got %v, want %s %s", err, code, reason)
	}
}

// clean requires that the view has left nothing: no mount, no stage, a free claim.
func (r *rig) clean(v view) {
	r.t.Helper()
	if s, c := r.host.Current(v.Volume), r.host.Claim(v.Volume); s != nil || c.Worker != "" || len(r.guest.mounted) != 0 {
		r.t.Fatalf("left: stage %+v, claim %+v, mounts %v", s, c, r.guest.mounted)
	}
}

func (r *rig) checkBoots(want ...csirecord.ID) {
	r.t.Helper()
	got := r.host.Boots()
	if len(got) != len(want) {
		r.t.Fatalf("boot IDs %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			r.t.Fatalf("boot IDs %v, want %v", got, want)
		}
	}
}

var (
	_ Host   = (*csihostapi.Client)(nil)
	_ Host   = (*fakehost.Host)(nil)
	_ Mounts = (*nodemount.Manager)(nil)
)

func wantCode(t *testing.T, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Fatalf("got %v, want %s", err, code)
	}
}
