//go:build linux

package csicommand

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csidriver"
	"git.buetow.org/homelabfs/internal/csidriver/fakehost"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// logBuffer is a log that a test reads while the service writes it.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// guest is the stand-in for the mount library, which one driver at a time has open.
type guest struct {
	*fakehost.Guest
	open    bool
	observe func(nodemount.Record, nodemount.Wait)
}

func (g *guest) Close() error { g.open = false; return nil }

type nodeRig struct {
	config nodeConfig
	host   *fakehost.Host
	guest  *guest
	filter func(netip.Addr) func(context.Context) error
	every  time.Duration
	ends   time.Time
	log    logBuffer
}

func newNodeRig(t *testing.T) *nodeRig {
	t.Helper()
	state := t.TempDir()
	must(t, os.Chmod(state, 0o700))
	addr := netip.MustParseAddrPort("10.9.0.1:7443")
	r := &nodeRig{guest: &guest{Guest: fakehost.NewGuest()}, filter: guestFilter, every: time.Hour, ends: time.Now().Add(1000 * time.Hour),
		host: fakehost.New(t, fakehost.Claims(t, fakehost.ID(10)), "worker-a", 2, addr.Addr())}
	r.config = nodeConfig{socket: filepath.Join(t.TempDir(), "s"), cluster: parseID(t, cluster), worker: "worker-a", host: addr, state: state, kubelet: t.TempDir()}
	return r
}

func noFilter(netip.Addr) func(context.Context) error {
	return func(context.Context) error { return nil }
}

// start runs the node service until stop is called, and waits until it answers.
func (r *nodeRig) start(t *testing.T) (c csi.NodeClient, stop func() error) {
	t.Helper()
	stop = r.run(t)
	return csi.NewNodeClient(dial(t, r.config.socket)), stop
}

func (r *nodeRig) run(t *testing.T) (stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serveNode(ctx, r.config, nodeParts{host: r.host, boot: fakehost.ID(20), filter: r.filter, every: r.every, ends: map[string]time.Time{"": r.ends},
			open: func(c nodemount.Config) (mounts, error) {
				if r.guest.open || c.Server != r.config.host.Addr() || c.StateDir != filepath.Join(r.config.state, "mounts") || c.Export != (csidriver.Export{Host: r.host}) || c.Observe == nil {
					return nil, errors.New("a wrong configuration of the mount library, or a second driver")
				}
				r.guest.open, r.guest.observe = true, c.Observe
				return r.guest, nil
			}}, slog.New(slog.NewTextHandler(&r.log, nil)))
	}()
	return func() error { cancel(); return <-done }
}

// dial waits for the socket.
func dial(t *testing.T, socket string) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient("unix://"+socket, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDefaultCallOptions(grpc.WaitForReady(true)))
	must(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	info, err := csi.NewIdentityClient(conn).GetPluginInfo(ctx, &csi.GetPluginInfoRequest{})
	if err != nil || info.GetName() != csidriver.DriverName {
		t.Fatal(info, err)
	}
	return conn
}

var writer = &csi.VolumeCapability{AccessMode: &csi.VolumeCapability_AccessMode{Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_MULTI_WRITER},
	AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}}}

func (r *nodeRig) staging() string {
	return filepath.Join(r.config.kubelet, "plugins/kubernetes.io/csi/stage")
}

func (r *nodeRig) stageRequest() *csi.NodeStageVolumeRequest {
	return &csi.NodeStageVolumeRequest{VolumeId: fakehost.ID(10).String() + "/music-writer", StagingTargetPath: r.staging(), VolumeCapability: writer,
		Secrets: map[string]string{"password": "SECRET"}}
}

// Without the check of the guest's filter rules nothing is staged, and nothing is
// asked of the host.
func TestNodeRefusesByDefault(t *testing.T) {
	r := newNodeRig(t)
	node, stop := r.start(t)
	_, err := node.NodeStageVolume(t.Context(), r.stageRequest())
	if status.Code(err) != codes.FailedPrecondition || !strings.HasPrefix(status.Convert(err).Message(), "guest-filter-missing:") {
		t.Fatal(err)
	}
	if calls := r.host.Calls(); len(calls) != 0 || r.guest.Made != 0 {
		t.Fatal(calls, r.guest.Made)
	}
	must(t, stop())
	if log := r.log.String(); !strings.Contains(log, "guest-filter-missing") || strings.Contains(log, "SECRET") {
		t.Fatal(log)
	}
}

func TestNodeService(t *testing.T) {
	r := newNodeRig(t)
	r.filter = noFilter
	node, stop := r.start(t)
	if st, err := os.Lstat(r.config.socket); err != nil || st.Mode() != os.ModeSocket|0o600 {
		t.Fatal(st, err)
	}
	info, err := node.NodeGetInfo(t.Context(), &csi.NodeGetInfoRequest{})
	if err != nil || info.GetNodeId() != "worker-a" {
		t.Fatal(info, err)
	}
	_, err = node.NodeStageVolume(t.Context(), r.stageRequest())
	must(t, err)
	handle, target := r.stageRequest().GetVolumeId(), filepath.Join(r.config.kubelet, "pods/pod-1/volumes/kubernetes.io~csi/pv/mount")
	_, err = node.NodePublishVolume(t.Context(), &csi.NodePublishVolumeRequest{VolumeId: handle, StagingTargetPath: r.staging(), TargetPath: target,
		VolumeCapability: writer, VolumeContext: map[string]string{"csi.storage.k8s.io/pod.uid": "pod-1"}})
	must(t, err)

	// A second driver finds the mount library's lock and leaves the socket alone.
	err = serveNode(t.Context(), r.config, nodeParts{host: r.host, boot: fakehost.ID(20), filter: r.filter,
		open: func(nodemount.Config) (mounts, error) { return nil, errors.New("locked") }}, quiet)
	wantError(t, err, "locked")

	// The driver restarts: the mounts and the intents are still there. A killed one
	// leaves its socket.
	must(t, stop())
	if r.guest.open || len(r.guest.Mounted) != 2 {
		t.Fatal(r.guest.open, r.guest.Mounted)
	}
	stale(t, r.config.socket)
	node, stop = r.start(t)
	_, err = node.NodeUnpublishVolume(t.Context(), &csi.NodeUnpublishVolumeRequest{VolumeId: handle, TargetPath: target})
	must(t, err)
	_, err = node.NodeUnstageVolume(t.Context(), &csi.NodeUnstageVolumeRequest{VolumeId: handle, StagingTargetPath: r.staging()})
	must(t, err)
	if r.host.Current(fakehost.ID(10)) != nil || len(r.guest.Mounted) != 0 {
		t.Fatal("something is left")
	}
	must(t, stop())
	if strings.Contains(r.log.String(), "SECRET") {
		t.Fatal("a secret in the log")
	}
}

// stale leaves a socket that nobody listens on.
func stale(t *testing.T, path string) {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path})
	must(t, err)
	l.SetUnlinkOnClose(false)
	must(t, l.Close())
}

func TestControllerService(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "s")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	var log logBuffer
	go func() {
		done <- Run(ctx, []string{"controller", "--endpoint=unix://" + socket, "--views=" + file(t, goodViews)}, &log)
	}()
	c := csi.NewControllerClient(dial(t, socket))
	for view, ok := range map[string]bool{"music-writer": true, "music-reader": false} {
		a, err := c.ValidateVolumeCapabilities(t.Context(), &csi.ValidateVolumeCapabilitiesRequest{VolumeId: volume + "/" + view, VolumeCapabilities: []*csi.VolumeCapability{writer}})
		if err != nil || (a.GetConfirmed() != nil) != ok {
			t.Errorf("%s: %v %v", view, a, err)
		}
	}
	cancel()
	must(t, <-done)
}

func TestListenRefuses(t *testing.T) {
	name := filepath.Join(t.TempDir(), "s")
	must(t, os.WriteFile(name, nil, 0o600))
	_, err := listen(name)
	wantError(t, err, "not a socket")
	if _, err := os.Stat(name); err != nil {
		t.Fatal("somebody's file was removed")
	}
}

// A call that goes on when the service has to stop is waited for, but not for ever.
func TestServeStops(t *testing.T) {
	old := [2]time.Duration{stopGrace, stopAbort}
	defer func() { stopGrace, stopAbort = old[0], old[1] }()
	stopGrace, stopAbort = 2*time.Second, 2*time.Second // time enough for the two calls that end
	release := make(chan struct{})
	defer close(release)
	for name, x := range map[string]struct {
		hold func(ctx context.Context)
		want string
	}{
		"short":     {func(context.Context) { time.Sleep(50 * time.Millisecond) }, ""},
		"cancelled": {func(ctx context.Context) { <-ctx.Done() }, ""},
		"stuck":     {func(context.Context) { <-release }, "still runs"},
	} {
		t.Run(name, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "s")
			l, err := listen(socket)
			must(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			began := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- serve(ctx, l, quiet, func(s *grpc.Server) { csi.RegisterControllerServer(s, held{began: began, hold: x.hold}) })
			}()
			conn := dial(t, socket)
			go func() {
				_, _ = csi.NewControllerClient(conn).ControllerGetCapabilities(context.WithoutCancel(ctx), &csi.ControllerGetCapabilitiesRequest{})
			}()
			<-began
			cancel()
			if err := <-done; x.want == "" {
				must(t, err)
			} else {
				wantError(t, err, x.want)
			}
		})
	}
}

type held struct {
	csi.UnimplementedControllerServer
	began chan struct{}
	hold  func(context.Context)
}

func (h held) ControllerGetCapabilities(ctx context.Context, _ *csi.ControllerGetCapabilitiesRequest) (*csi.ControllerGetCapabilitiesResponse, error) {
	close(h.began)
	h.hold(ctx)
	return &csi.ControllerGetCapabilitiesResponse{}, nil
}
