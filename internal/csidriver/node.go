//go:build linux

package csidriver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// Host is the colocated host's publication API: a *csihostapi.Client.
type Host interface {
	Status(ctx context.Context, volume csirecord.ID, view string) (csihostapi.StatusResult, error)
	Stage(ctx context.Context, r csirecord.StageRequest) (csihostapi.StageResult, error)
	Unstage(ctx context.Context, r csihostapi.UnstageRequest) error
	Publish(ctx context.Context, r csirecord.PublishRequest) (uint64, error)
	Unpublish(ctx context.Context, r csihostapi.UnpublishRequest) error
}

// Mounts is the guest's mount library: a *nodemount.Manager.
type Mounts interface {
	Stage(ctx context.Context, q nodemount.StageRequest) (nodemount.Record, error)
	Publish(ctx context.Context, q nodemount.PublishRequest) (nodemount.Record, error)
	Unmount(ctx context.Context, target string, id nodemount.Identity) (nodemount.Record, error)
	Lookup(target string) (nodemount.Record, bool)
	Records() []nodemount.Record
	Clear(volume, view string) error
}

// NodeConfig configures a Node. Everything but Log is required.
type NodeConfig struct {
	Worker string       // this worker's name, the CSI node ID
	Boot   csirecord.ID // this guest boot, from BootID
	Host   Host
	// Mounts must mount from Host's address only (nodemount.Config.Server) and
	// ask Export{Host} about exports.
	Mounts Mounts
	// GuestFilter reports whether the guest's filter rules that keep pods away
	// from the host-only network are present. There is no default: without them
	// nothing is staged.
	GuestFilter func(context.Context) error
	Log         *slog.Logger // default slog.Default()
}

// BootID reads this guest boot's own ID, the only one the Node may send.
func BootID() (csirecord.ID, error) {
	var id csirecord.ID
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err == nil {
		err = id.UnmarshalText([]byte(strings.TrimSpace(string(raw))))
	}
	return id, err
}

const (
	lookTimeout  = 5 * time.Second // for the later look at views that were unstaged
	lateStages   = 3               // stages of one view that one call ends
	statPatience = 5 * time.Second
)

// Node is the CSI Node service of one worker.
type Node struct {
	csi.UnimplementedNodeServer
	c      NodeConfig
	statfs func(path string) (unix.Statfs_t, error)

	mu    sync.Mutex
	busy  map[csirecord.ID]bool // volumes with a running call
	look  map[view]bool         // views whose Unstage ended; to be looked at again
	stats map[csirecord.ID]*statfsCall
}

// NewNode checks the configuration. It asks and changes nothing.
func NewNode(c NodeConfig) (*Node, error) {
	if c.Worker == "" || !c.Boot.Valid() || c.Host == nil || c.Mounts == nil || c.GuestFilter == nil {
		return nil, errors.New("csidriver: worker, boot ID, host, mounts and guest filter check are required")
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	return &Node{c: c, statfs: statfs, busy: map[csirecord.ID]bool{}, look: map[view]bool{}, stats: map[csirecord.ID]*statfsCall{}}, nil
}

// NodeGetInfo names the worker. It reports no topology: a volume can be
// published on every worker, through that worker's own host.
func (n *Node) NodeGetInfo(context.Context, *csi.NodeGetInfoRequest) (*csi.NodeGetInfoResponse, error) {
	return &csi.NodeGetInfoResponse{NodeId: n.c.Worker}, nil
}

// NodeGetCapabilities lists what the Node implements.
func (*Node) NodeGetCapabilities(context.Context, *csi.NodeGetCapabilitiesRequest) (*csi.NodeGetCapabilitiesResponse, error) {
	r := &csi.NodeGetCapabilitiesResponse{}
	for _, t := range []csi.NodeServiceCapability_RPC_Type{
		csi.NodeServiceCapability_RPC_STAGE_UNSTAGE_VOLUME, csi.NodeServiceCapability_RPC_GET_VOLUME_STATS,
		csi.NodeServiceCapability_RPC_GET_VOLUME_HEALTH, csi.NodeServiceCapability_RPC_SINGLE_NODE_MULTI_WRITER,
	} {
		r.Capabilities = append(r.Capabilities, &csi.NodeServiceCapability{Type: &csi.NodeServiceCapability_Rpc{Rpc: &csi.NodeServiceCapability_RPC{Type: t}}})
	}
	return r, nil
}

// NodeStageVolume makes the view's one NFS mount of this guest.
func (n *Node) NodeStageVolume(ctx context.Context, q *csi.NodeStageVolumeRequest) (*csi.NodeStageVolumeResponse, error) {
	mode, err := checkCapability(q.GetVolumeCapability())
	v, err := parseRequest(q.GetVolumeId(), checkPath(q.GetStagingTargetPath(), "staging-path"), err, checkContext(q.GetVolumeContext()))
	if err != nil {
		return nil, err
	}
	done, err := n.begin(ctx, v)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := n.c.GuestFilter(ctx); err != nil {
		return nil, fail(codes.FailedPrecondition, "guest-filter-missing", "%v", err)
	}
	if err := n.stage(ctx, v, q.GetStagingTargetPath(), mode); err != nil {
		return nil, statusOf(err)
	}
	return &csi.NodeStageVolumeResponse{}, nil
}

// stage follows docs/spec/CSI.md "Steps of NodeStageVolume".
func (n *Node) stage(ctx context.Context, v view, path string, mode csirecord.Mode) error {
	st, err := n.ready(ctx, v) // step 1
	if err != nil {
		return err
	}
	// Step 2. Only a mount of the host's current stage at this path is reused.
	cur, reuse := n.own(st), false
	for _, r := range n.staged(v) {
		if r.Target == path && !r.Retiring && cur != nil && cur.Generation == r.ID.Stage {
			reuse = r.Holds() // a mount that failed left nothing; it is tried again
			continue
		}
		if _, err := n.c.Mounts.Unmount(ctx, r.Target, r.ID); err != nil {
			return err
		}
	}
	if !reuse {
		if cur != nil && (n.unmounted(v, cur.Generation) || cur.State == csirecord.Closing || cur.State == csirecord.Releasing) {
			// An interrupted NodeUnstageVolume, or the umount above: this stage's
			// mount has ended, and a new mount needs a new stage.
			if err := n.end(ctx, v); err != nil {
				return err
			}
			if st, err = n.ready(ctx, v); err != nil {
				return err
			}
		}
		if err := n.c.Mounts.Clear(v.Volume.String(), v.Name); err != nil {
			return err
		}
	}
	// Step 3.
	s, err := n.c.Host.Stage(ctx, csirecord.StageRequest{Volume: v.Volume, View: v.Name, Boot: n.c.Boot, Mode: mode, Authority: st.Authority})
	if err != nil {
		return err
	}
	// Steps 4 and 5.
	_, err = n.c.Mounts.Stage(ctx, nodemount.StageRequest{ID: v.identity(s.Stage, 0), Target: path, Port: s.Export.Port(), FileID: s.RootFileID})
	return err
}

// NodeUnstageVolume unmounts the view and then ends its stage at the host.
func (n *Node) NodeUnstageVolume(ctx context.Context, q *csi.NodeUnstageVolumeRequest) (*csi.NodeUnstageVolumeResponse, error) {
	v, err := parseRequest(q.GetVolumeId(), checkPath(q.GetStagingTargetPath(), "staging-path"))
	if err != nil {
		return nil, err
	}
	done, err := n.begin(ctx, v)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := n.unmount(ctx, v, q.GetStagingTargetPath(), false); err != nil {
		return nil, statusOf(err)
	}
	if err := n.end(ctx, v); err != nil {
		return nil, statusOf(err)
	}
	return &csi.NodeUnstageVolumeResponse{}, nil
}

// NodePublishVolume bind-mounts the staged view at a pod's target.
func (n *Node) NodePublishVolume(ctx context.Context, q *csi.NodePublishVolumeRequest) (*csi.NodePublishVolumeResponse, error) {
	mode, err := checkCapability(q.GetVolumeCapability())
	v, err := parseRequest(q.GetVolumeId(), checkPath(q.GetTargetPath(), "target-path"), err, checkContext(q.GetVolumeContext()))
	if err != nil {
		return nil, err
	}
	if q.GetStagingTargetPath() == "" {
		return nil, fail(codes.FailedPrecondition, "not-staged", "no staging path")
	}
	pod := q.GetVolumeContext()[podUIDKey]
	if pod == "" {
		return nil, fail(codes.InvalidArgument, "pod-info-missing", "the CSIDriver object must set podInfoOnMount")
	}
	done, err := n.begin(ctx, v)
	if err != nil {
		return nil, err
	}
	defer done()
	p := csirecord.PublishRequest{StageRef: csirecord.StageRef{Volume: v.Volume, View: v.Name, Boot: n.c.Boot}, Pod: pod, Target: q.GetTargetPath(), Mode: mode}
	if err := n.publish(ctx, v, p, q.GetStagingTargetPath(), q.GetReadonly()); err != nil {
		return nil, statusOf(err)
	}
	return &csi.NodePublishVolumeResponse{}, nil
}

func (n *Node) publish(ctx context.Context, v view, p csirecord.PublishRequest, staging string, readonly bool) error {
	st, err := n.ready(ctx, v)
	if err != nil {
		return err
	}
	cur := n.own(st)
	s, ok := n.c.Mounts.Lookup(staging)
	if !ok || !v.of(s.ID) || s.ID.Publication != 0 || s.Phase != nodemount.PhaseMounted || cur == nil || cur.Generation != s.ID.Stage {
		return fail(codes.FailedPrecondition, "not-staged", "%s is not the view's current stage", staging)
	}
	// The identical request only checks the staged mount's identity again.
	if _, err := n.c.Mounts.Stage(ctx, nodemount.StageRequest{ID: s.ID, Target: s.Target, Port: s.Port, ReadOnly: s.ReadOnly, FileID: s.FileID}); err != nil {
		return err
	}
	// An interrupted NodeUnpublishVolume of this target is finished first: its
	// generation cannot be mounted again.
	if old, ok := n.c.Mounts.Lookup(p.Target); ok && (old.Retiring || old.Phase == nodemount.PhaseUnmounted) &&
		(old.Holds() || slices.ContainsFunc(cur.Publications, func(x csirecord.Publication) bool { return x.Generation == old.ID.Publication })) {
		if err := n.unpublish(ctx, v, p.Target); err != nil {
			return err
		}
		if st, err = n.ready(ctx, v); err != nil {
			return err
		}
	}
	p.Stage, p.Authority = s.ID.Stage, st.Authority
	g, err := n.c.Host.Publish(ctx, p)
	if err != nil {
		return err
	}
	_, err = n.c.Mounts.Publish(ctx, nodemount.PublishRequest{ID: v.identity(s.ID.Stage, g), Staged: staging, Target: p.Target, ReadOnly: readonly})
	return err
}

// NodeUnpublishVolume unmounts and removes a pod's target.
func (n *Node) NodeUnpublishVolume(ctx context.Context, q *csi.NodeUnpublishVolumeRequest) (*csi.NodeUnpublishVolumeResponse, error) {
	v, err := parseRequest(q.GetVolumeId(), checkPath(q.GetTargetPath(), "target-path"))
	if err != nil {
		return nil, err
	}
	done, err := n.begin(ctx, v)
	if err != nil {
		return nil, err
	}
	defer done()
	if err := n.unpublish(ctx, v, q.GetTargetPath()); err != nil {
		return nil, statusOf(err)
	}
	return &csi.NodeUnpublishVolumeResponse{}, nil
}

func (n *Node) unpublish(ctx context.Context, v view, target string) error {
	if err := n.unmount(ctx, v, target, true); err != nil {
		return err
	}
	st, err := n.c.Host.Status(ctx, v.Volume, v.Name)
	if err != nil {
		return err
	}
	if cur := n.own(st); cur != nil {
		for _, p := range cur.Publications {
			if p.Target == target {
				if err := n.retire(ctx, st, p); err != nil {
					return err
				}
			}
		}
	}
	// Rmdir removes only an empty directory with nothing mounted on it.
	if err := unix.Rmdir(target); err != nil && !errors.Is(err, unix.ENOENT) {
		return fail(codes.Internal, "target-not-removed", "%s: %v", target, err)
	}
	return nil
}

// unmount ends what this node's records say about path. Without a record it
// succeeds only if nothing is mounted there.
func (n *Node) unmount(ctx context.Context, v view, path string, publication bool) error {
	r, ok := n.c.Mounts.Lookup(path)
	if ok && (!v.of(r.ID) || (r.ID.Publication != 0) != publication) {
		return fail(codes.FailedPrecondition, "path-conflict", "%s belongs to %+v", path, r.ID)
	}
	if !ok {
		_, err := n.c.Mounts.Unmount(ctx, path, v.identity(1, 0))
		var e *nodemount.Error
		if errors.As(err, &e) && e.Reason == "no-record" {
			return nil
		}
		return err
	}
	_, err := n.c.Mounts.Unmount(ctx, path, r.ID)
	return err
}

// end ends every stage of the view that the host holds for this boot, after
// proving that nothing of the view is mounted here. A stage of another boot is
// not this node service's to end. It repeats, because a Stage request that was
// given up can arrive after the first Unstage and take the claim again.
func (n *Node) end(ctx context.Context, v view) (err error) {
	n.remember(v, false)
	defer func() {
		if err != nil {
			n.remember(v, true)
		}
	}()
	for range lateStages {
		st, err := n.c.Host.Status(ctx, v.Volume, v.Name)
		if err != nil {
			return err
		}
		cur := n.own(st)
		if cur == nil || len(n.staged(v)) != 0 { // or it is staged at another path
			return nil
		}
		if !n.unmounted(v, cur.Generation) {
			if err := n.c.Mounts.Clear(v.Volume.String(), v.Name); err != nil {
				return err
			}
		}
		// No mount namespace has the staged mount, so none has a bind of it.
		for _, p := range cur.Publications {
			if err := n.retire(ctx, st, p); err != nil {
				return err
			}
		}
		if err := authorized(st); err != nil {
			return err
		}
		if err := n.c.Host.Unstage(ctx, csihostapi.UnstageRequest{StageRef: n.ref(v, cur), Authority: st.Authority}); err != nil {
			return err
		}
		n.remember(v, true)
	}
	return fail(codes.Unavailable, "late-stage", "the host staged %s again %d times", v.handle(), lateStages)
}

// retire ends a publication whose bind mount is gone.
func (n *Node) retire(ctx context.Context, st csihostapi.StatusResult, p csirecord.Publication) error {
	if err := authorized(st); err != nil {
		return err
	}
	return n.c.Host.Unpublish(ctx, csihostapi.UnpublishRequest{Publication: p.Generation, PublishRequest: csirecord.PublishRequest{
		StageRef: n.ref(view{st.Stage.Volume, st.Stage.View}, st.Stage), Pod: p.Pod, Target: p.Target, Mode: p.Mode, Authority: st.Authority}})
}

func (n *Node) ref(v view, s *csirecord.Stage) csirecord.StageRef {
	return csirecord.StageRef{Volume: v.Volume, View: v.Name, Boot: n.c.Boot, Stage: s.Generation}
}

// authorized refuses a report without an authority: nothing can be asked yet.
func authorized(st csihostapi.StatusResult) error {
	if st.Authority.Check() != nil {
		return notReady(st)
	}
	return nil
}

// ready asks the host for ServingReady.
func (n *Node) ready(ctx context.Context, v view) (csihostapi.StatusResult, error) {
	st, err := n.c.Host.Status(ctx, v.Volume, v.Name)
	if err == nil && !st.Ready {
		err = notReady(st)
	}
	return st, err
}

func notReady(st csihostapi.StatusResult) error {
	code, reason := codes.Unavailable, st.Reason
	switch reason {
	case csihostapi.ReasonEnforcement: // no retry changes it
		code = codes.FailedPrecondition
	case "":
		reason = csihostapi.ReasonNotReady
	}
	return fail(code, string(reason), "the host does not serve the view")
}

// own returns the view's stage at the host if it belongs to this guest boot.
func (n *Node) own(st csihostapi.StatusResult) *csirecord.Stage {
	if st.Stage == nil || st.Stage.Boot != n.c.Boot {
		return nil
	}
	return st.Stage
}

// staged returns the records of v's staged mounts that are not retired: those
// that may still exist, and those that failed and may be tried again.
func (n *Node) staged(v view) []nodemount.Record {
	return slices.DeleteFunc(n.c.Mounts.Records(), func(r nodemount.Record) bool {
		return !v.of(r.ID) || r.ID.Publication != 0 || r.Phase == nodemount.PhaseUnmounted || r.Phase == nodemount.PhaseRebooted
	})
}

// unmounted reports whether this node proved that the mount of a stage is gone.
func (n *Node) unmounted(v view, stage uint64) bool {
	return slices.ContainsFunc(n.c.Mounts.Records(), func(r nodemount.Record) bool {
		return r.ID == v.identity(stage, 0) && r.Phase == nodemount.PhaseUnmounted
	})
}

// begin takes the volume for one call and first looks again at the other views
// that were unstaged before.
func (n *Node) begin(ctx context.Context, v view) (done func(), err error) {
	if !n.take(v.Volume) {
		return nil, fail(codes.Aborted, "call-running", "another call works on volume %s", v.Volume)
	}
	n.lookAgain(ctx)
	return func() { n.give(v.Volume) }, nil
}

func (n *Node) take(volume csirecord.ID) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.busy[volume] {
		return false
	}
	n.busy[volume] = true
	return true
}

func (n *Node) give(volume csirecord.ID) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.busy, volume)
}

func (n *Node) remember(v view, look bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if look {
		n.look[v] = true
	} else {
		delete(n.look, v)
	}
}

// lookAgain is the look at the next contact after an Unstage. It never fails
// the call that it runs in: what it could not do stays for the next one.
func (n *Node) lookAgain(ctx context.Context) {
	n.mu.Lock()
	views := slices.Collect(maps.Keys(n.look))
	n.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	for _, v := range views {
		if ctx.Err() != nil || !n.take(v.Volume) {
			continue // the call that has the volume asks the host itself
		}
		if err := n.end(ctx, v); err != nil {
			n.c.Log.Warn("CSI: a view that was unstaged could not be looked at again", "view", v.handle(), "error", err)
		}
		n.give(v.Volume)
	}
}

// Export answers the mount library's questions about a view's export.
type Export struct{ Host Host }

// ExportState asks the host for the view's Status.
func (e Export) ExportState(ctx context.Context, id nodemount.Identity) (nodemount.ExportState, error) {
	v, err := parseHandle(id.Volume + "/" + id.View)
	if err != nil {
		return nodemount.ExportState{}, err
	}
	st, err := e.Host.Status(ctx, v.Volume, v.Name)
	if err != nil {
		return nodemount.ExportState{}, err
	}
	s := nodemount.ExportState{Answer: nodemount.Answer(st.Answer), Stop: nodemount.StopKind(st.Stop)}
	if a := st.Authority; a.Check() == nil { // without one the library changes nothing
		s.Authority = fmt.Sprintf("%s/%d/%s", a.Incarnation, a.Epoch, a.Closure)
	}
	return s, nil
}
