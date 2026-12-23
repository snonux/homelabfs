//go:build linux

package csidriver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// Host is the colocated host's publication API: a *csihostapi.Client, or Hosts if
// the host has several.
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
	// StateDir holds one small file for every view that this driver ever asked
	// a stage for. It must exist on a local filesystem, belong to root, be
	// closed to group and other writers, survive the driver and be no other
	// directory's use, that of nodemount included.
	StateDir string
	// KubeletDir is kubelet's root directory, without a symbolic link in its path.
	// Staging paths must be below its plugins/kubernetes.io/csi and targets have the
	// form pods/<UID>/volumes/kubernetes.io~csi/<name>/mount.
	KubeletDir string
	// GuestFilter reports whether the guest's filter rules that keep pods away
	// from the host-only network are present. There is no default: without them
	// nothing is staged or published.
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
	lookSlow     = time.Second     // a look at another volume's API that takes longer is followed by a pause
	lookPause    = time.Minute     // in which no call waits for another volume's API again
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
	stats map[csirecord.ID]*statfsCall
	// intents are the durable ones.
	intents map[view]intent
	// look has every view that the host may have staged without a mount record
	// here, or beside one. A look that finds no record and no stage takes it out
	// again, unless it is late.
	look map[view]bool
	// late has the authority of a Stage request that got no answer, or that of a
	// host whose record store failed (csihostapi.OutcomeKnown). It can still
	// take effect, however much later, as long as the daemon that it was sent to
	// lives, that is until Status reports another incarnation. Another epoch is
	// not enough: a Stage that has passed the check of its authority goes on, and
	// the host then readopts it.
	late map[view]csirecord.Authority
	// asked has the targets for which a publication was asked and not ended.
	asked map[string]view
	// silent has the APIs whose last look got no answer, and when that was.
	silent map[csirecord.ID]time.Time
	// waited is when a call last lost more than lookSlow to another volume's API.
	waited time.Time
}

// NewNode checks the configuration and reads the intents. It asks and changes
// nothing.
func NewNode(c NodeConfig) (*Node, error) {
	if c.Worker == "" || !c.Boot.Valid() || c.Host == nil || c.Mounts == nil || c.GuestFilter == nil {
		return nil, errors.New("csidriver: worker, boot ID, host, mounts and guest filter check are required")
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if err := c.checkKubeletDir(); err != nil {
		return nil, err
	}
	intents, err := loadIntents(c.StateDir)
	if err != nil {
		return nil, fmt.Errorf("csidriver: state directory: %w", err)
	}
	n := &Node{c: c, statfs: statfs, busy: map[csirecord.ID]bool{}, stats: map[csirecord.ID]*statfsCall{},
		intents: intents, look: map[view]bool{}, late: map[view]csirecord.Authority{}, asked: map[string]view{}, silent: map[csirecord.ID]time.Time{}}
	for v, i := range intents {
		if i.Boot == c.Boot { // the stage of an earlier boot is not ours to end
			n.look[v] = true
			if !i.Answered {
				n.late[v] = i.Authority
			}
		}
	}
	n.warnUnserved()
	return n, nil
}

// warnUnserved names the volumes without an API that are still mounted, or that this
// boot asked for and never mounted: the host may hold a stage and a claim, and their
// calls are refused until the API is back. One that is unmounted is not named: whether
// its stage was ended too, only the host knows.
func (n *Node) warnUnserved() {
	hosts, several := n.c.Host.(*Hosts)
	if !several { // the one API is not named with its volume
		return
	}
	for v := range n.intents {
		if _, err := hosts.of(v.Volume); err == nil {
			continue
		}
		unmounted := slices.ContainsFunc(n.c.Mounts.Records(), func(r nodemount.Record) bool {
			return v.of(r.ID) && r.Phase == nodemount.PhaseUnmounted
		})
		if len(n.staged(v)) != 0 || n.look[v] && !unmounted {
			n.c.Log.Warn("CSI: a volume that may still be staged has no host API, so it cannot be ended: put its entry back and start the driver again", "view", v.handle())
		}
	}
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
	v, err := parseRequest(q.GetVolumeId(), n.c.checkStaging(q.GetStagingTargetPath()), err, checkContext(q.GetVolumeContext()))
	if err != nil {
		return nil, err
	}
	// Every other code would make kubelet forget the device, and with it the
	// NodeUnstageVolume that ends the stage (docs/spec/CSI-driver.md).
	if err := n.stageOnce(ctx, v, q.GetStagingTargetPath(), mode); err != nil {
		return nil, retryIf(n.mayBeStaged(v), err)
	}
	return &csi.NodeStageVolumeResponse{}, nil
}

func (n *Node) stageOnce(ctx context.Context, v view, path string, mode csirecord.Mode) error {
	done, err := n.begin(ctx, v)
	if err != nil {
		return err
	}
	defer done()
	if err := n.filtered(ctx); err != nil {
		return err
	}
	return n.stage(ctx, v, path, mode)
}

// filtered is asked before every new mount. Unpublish and unstage do not ask it:
// they only end what the records name, and that must stay possible.
func (n *Node) filtered(ctx context.Context) error {
	if err := n.c.GuestFilter(ctx); err != nil {
		return fail(codes.FailedPrecondition, "guest-filter-missing", "%v", err)
	}
	return nil
}

// mayBeStaged reports whether the host may hold a stage of v for this node, or
// the guest a mount of it.
func (n *Node) mayBeStaged(v view) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.look[v] || len(n.staged(v)) != 0
}

// retryIf turns a final error into UNAVAILABLE, with its reason, if something may
// be left that kubelet has to end.
func retryIf(left bool, err error) error {
	s := status.Convert(statusOf(err))
	if left && s.Code() != codes.Unavailable && s.Code() != codes.DeadlineExceeded {
		return status.Error(codes.Unavailable, s.Message())
	}
	return s.Err()
}

// stage follows docs/spec/CSI.md "Steps of NodeStageVolume".
func (n *Node) stage(ctx context.Context, v view, path string, mode csirecord.Mode) error {
	st, err := n.readyAs(ctx, v, mode) // step 1
	if err != nil {
		return err
	}
	// Step 2. Only the host's current stage that this node has a live record of
	// is mounted or used. An Unstage was never sent for that one; for any other an
	// earlier request may still be on its way and would end it under the mount.
	cur, known, mounted := n.own(st), false, false
	for _, r := range n.staged(v) {
		if r.Target == path && !r.Retiring && cur != nil && cur.State == csirecord.Staged && cur.Generation == r.ID.Stage {
			known, mounted = true, r.Holds() // a mount that failed left nothing; it is tried again
			continue
		}
		if err := n.umount(ctx, v, r.Target, r.ID); err != nil {
			return err
		}
	}
	if cur != nil && !known {
		if err := n.end(ctx, v); err != nil {
			return err
		}
		// What the host stages from here on is newer than every Unstage sent.
		if st, err = n.readyAs(ctx, v, mode); err != nil {
			return err
		}
	}
	if !mounted {
		if err := n.c.Mounts.Clear(v.Volume.String(), v.Name); err != nil {
			return err
		}
	}
	// Step 3.
	s, err := n.askStage(ctx, csirecord.StageRequest{Volume: v.Volume, View: v.Name, Boot: n.c.Boot, Mode: mode, Authority: st.Authority})
	if err != nil {
		return err
	}
	// Steps 4 and 5.
	_, err = n.c.Mounts.Stage(ctx, nodemount.StageRequest{ID: v.identity(s.Stage, 0), Target: path, Port: s.Export.Port(), ReadOnly: mode.ReadOnly(), FileID: s.RootFileID})
	return err
}

// askStage sends the request after its intent is durable.
func (n *Node) askStage(ctx context.Context, q csirecord.StageRequest) (csihostapi.StageResult, error) {
	v := view{q.Volume, q.View}
	i := intent{Format: intentFormat, Volume: q.Volume, View: q.View, Boot: n.c.Boot, Authority: q.Authority}
	n.mu.Lock()
	known := n.intents[v] == i
	n.mu.Unlock()
	if !known {
		if err := saveIntent(n.c.StateDir, i); err != nil {
			return csihostapi.StageResult{}, fail(codes.Internal, "intent-write", "%v", err)
		}
	}
	n.mu.Lock()
	n.intents[v], n.look[v] = i, true
	_, earlier := n.late[v]
	n.late[v] = q.Authority
	n.mu.Unlock()
	s, err := n.c.Host.Stage(ctx, q)
	if !earlier && csihostapi.OutcomeKnown(err) {
		i.Answered = true                                   // the next Stage finds a difference and writes the note again
		if err := saveIntent(n.c.StateDir, i); err != nil { // the next driver looks longer
			n.c.Log.Warn("CSI: an answered stage could not be noted", "view", v.handle(), "error", err)
		}
		n.mu.Lock()
		n.intents[v] = i
		delete(n.late, v)
		n.mu.Unlock()
	}
	return s, err
}

// status asks the host for its report on a view.
func (n *Node) status(ctx context.Context, v view) (csihostapi.StatusResult, error) {
	st, err := n.c.Host.Status(ctx, v.Volume, v.Name)
	n.mu.Lock()
	defer n.mu.Unlock()
	if csihostapi.Answered(err) {
		delete(n.silent, n.api(v.Volume))
	}
	if a, ok := n.late[v]; ok && err == nil && st.Authority.Check() == nil && st.Authority.Incarnation != a.Incarnation {
		delete(n.late, v)
	}
	return st, err
}

// NodeUnstageVolume unmounts the view and then ends its stage at the host.
func (n *Node) NodeUnstageVolume(ctx context.Context, q *csi.NodeUnstageVolumeRequest) (*csi.NodeUnstageVolumeResponse, error) {
	v, err := parseRequest(q.GetVolumeId(), n.c.checkStaging(q.GetStagingTargetPath()))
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
	n.lookLater(v)
	if err := n.end(ctx, v); err != nil {
		return nil, statusOf(err)
	}
	return &csi.NodeUnstageVolumeResponse{}, nil
}

// NodePublishVolume bind-mounts the staged view at a pod's target.
func (n *Node) NodePublishVolume(ctx context.Context, q *csi.NodePublishVolumeRequest) (*csi.NodePublishVolumeResponse, error) {
	mode, err := checkCapability(q.GetVolumeCapability())
	pod := q.GetVolumeContext()[podUIDKey]
	v, err := parseRequest(q.GetVolumeId(), n.c.checkTarget(q.GetTargetPath(), pod), err, checkContext(q.GetVolumeContext()))
	if err != nil {
		return nil, err
	}
	if q.GetStagingTargetPath() == "" {
		return nil, fail(codes.FailedPrecondition, "not-staged", "no staging path")
	}
	if err := n.c.checkStaging(q.GetStagingTargetPath()); err != nil {
		return nil, err
	}
	if pod == "" {
		return nil, fail(codes.InvalidArgument, "pod-info-missing", "the CSIDriver object must set podInfoOnMount")
	}
	p := csirecord.PublishRequest{StageRef: csirecord.StageRef{Volume: v.Volume, View: v.Name, Boot: n.c.Boot}, Pod: pod, Target: q.GetTargetPath(), Mode: mode}
	if err := n.publishOnce(ctx, v, p, q.GetStagingTargetPath(), q.GetReadonly()); err != nil {
		return nil, retryIf(n.mayBePublished(v, p.Target), err)
	}
	return &csi.NodePublishVolumeResponse{}, nil
}

func (n *Node) publishOnce(ctx context.Context, v view, p csirecord.PublishRequest, staging string, readonly bool) error {
	done, err := n.begin(ctx, v)
	if err != nil {
		return err
	}
	defer done()
	if err := n.filtered(ctx); err != nil {
		return err
	}
	return n.publish(ctx, v, p, staging, readonly)
}

// mayBePublished reports whether the host may hold a publication of v at target,
// or the guest a mount.
func (n *Node) mayBePublished(v view, target string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	r, ok := n.c.Mounts.Lookup(target)
	return n.asked[target] == v || ok && v.of(r.ID) && !ended(r)
}

func (n *Node) publish(ctx context.Context, v view, p csirecord.PublishRequest, staging string, readonly bool) error {
	st, err := n.readyAs(ctx, v, p.Mode)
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
	// As for a stage: only a publication that this node has a live record of is
	// bound or used. Any other one at the target is ended first, because an
	// earlier Unpublish of it may still be on its way.
	old, ok := n.c.Mounts.Lookup(p.Target)
	live := ok && !ended(old)
	var listed uint64
	for _, x := range cur.Publications {
		if x.Target == p.Target {
			listed = x.Generation
		}
	}
	switch {
	case live && !old.Retiring && listed != 0 && old.ID == v.identity(s.ID.Stage, listed):
	case live && !old.Retiring && old.Holds() && v.of(old.ID) && old.ID.Stage == s.ID.Stage:
		// A pod may use it: that is for NodeUnpublishVolume to end.
		return fail(codes.Unavailable, "older-mount", "%s is bound under publication %d, which the host does not list", p.Target, old.ID.Publication)
	case live || listed != 0:
		if err := n.unpublish(ctx, v, p.Target); err != nil {
			return err
		}
		if st, err = n.readyAs(ctx, v, p.Mode); err != nil {
			return err
		}
	}
	p.Stage, p.Authority = s.ID.Stage, st.Authority
	n.mu.Lock()
	n.asked[p.Target] = v
	n.mu.Unlock()
	g, err := n.c.Host.Publish(ctx, p)
	if err != nil {
		return err
	}
	// Under a read-only stage, or for a reader's PV, the bind is read-only too, also for a
	// pod that did not ask.
	_, err = n.c.Mounts.Publish(ctx, nodemount.PublishRequest{ID: v.identity(s.ID.Stage, g), Staged: staging, Target: p.Target, ReadOnly: readonly || s.ReadOnly || p.Mode.ReadOnly()})
	return err
}

// NodeUnpublishVolume unmounts a pod's target and removes it if a record knows it.
func (n *Node) NodeUnpublishVolume(ctx context.Context, q *csi.NodeUnpublishVolumeRequest) (*csi.NodeUnpublishVolumeResponse, error) {
	v, err := parseRequest(q.GetVolumeId(), n.c.checkTarget(q.GetTargetPath(), "")) // the call has no pod UID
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
	r, known := n.c.Mounts.Lookup(target)
	if err := n.unmount(ctx, v, target, true); err != nil {
		return err
	}
	st, err := n.status(ctx, v)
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
	n.mu.Lock()
	delete(n.asked, target)
	n.mu.Unlock()
	return n.removeTarget(v, target, r, known)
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
	return n.umount(ctx, v, path, r.ID)
}

// umount waits for a running statfs of the volume first: that would keep the
// mount busy. A new one does not start while the call has the volume.
func (n *Node) umount(ctx context.Context, v view, path string, id nodemount.Identity) error {
	n.mu.Lock()
	c := n.stats[v.Volume]
	n.mu.Unlock()
	if c != nil {
		ctx, cancel := context.WithTimeout(ctx, statPatience)
		defer cancel()
		select {
		case <-c.done:
		case <-ctx.Done():
			return fail(codes.DeadlineExceeded, "statfs-running", "statfs of %s has not returned", c.path)
		}
	}
	_, err := n.c.Mounts.Unmount(ctx, path, id)
	return err
}

// end ends every stage of the view that the host holds for this boot, after
// proving that nothing of the view is mounted here. A stage of another boot is
// not this node service's to end, and one with a live record here is still
// wanted. It repeats, because a Stage request that was given up can arrive after
// the first Unstage and take the claim again.
//
// An Unstage names only a generation without a live record. Such a generation is
// never mounted afterwards, so the request does no harm when it arrives late.
func (n *Node) end(ctx context.Context, v view) error {
	for range lateStages {
		if len(n.staged(v)) != 0 {
			return nil
		}
		st, err := n.status(ctx, v)
		if err != nil {
			return err
		}
		cur := n.own(st)
		if cur == nil {
			return nil
		}
		n.lookLater(v)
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
	st, err := n.status(ctx, v)
	if err == nil && !st.Ready {
		err = notReady(st)
	}
	return st, err
}

// readyAs is ready for a view that mode fits. That is looked at first: a PV that does not
// fit the view stays wrong however long kubelet waits.
func (n *Node) readyAs(ctx context.Context, v view, mode csirecord.Mode) (csihostapi.StatusResult, error) {
	st, err := n.status(ctx, v)
	if err == nil {
		err = checkKind(st.ReadOnly, mode)
	}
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
		return !v.of(r.ID) || r.ID.Publication != 0 || ended(r)
	})
}

// ended reports whether a record's generation is retired: it is never mounted
// again.
func ended(r nodemount.Record) bool {
	return r.Phase == nodemount.PhaseUnmounted || r.Phase == nodemount.PhaseRebooted
}

// unmounted reports whether this node proved that the mount of a stage is gone.
func (n *Node) unmounted(v view, stage uint64) bool {
	return slices.ContainsFunc(n.c.Mounts.Records(), func(r nodemount.Record) bool {
		return r.ID == v.identity(stage, 0) && r.Phase == nodemount.PhaseUnmounted
	})
}

// begin takes the volume for one call and first looks for stages that nobody
// here knows of.
func (n *Node) begin(ctx context.Context, v view) (done func(), err error) {
	if !n.take(v.Volume) {
		return nil, fail(codes.Aborted, "call-running", "another call works on volume %s", v.Volume)
	}
	n.lookAgain(ctx, v.Volume)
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

func (n *Node) lookLater(v view) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.look[v] = true
}

// api names the host API that serves a volume: with several, each serves one.
func (n *Node) api(volume csirecord.ID) csirecord.ID {
	if _, several := n.c.Host.(*Hosts); several {
		return volume
	}
	return csirecord.ID{}
}

// isSilent reports whether an API is not looked at now. The caller holds n.mu. One of
// several is looked at again after lookPause, because perhaps no call will ever ask
// it again: its volume can be unstaged. A single one is asked by every call.
func (n *Node) isSilent(api csirecord.ID) bool {
	since, silent := n.silent[api]
	return silent && (api == csirecord.ID{} || time.Since(since) < lookPause)
}

// lookAgain is the look at every contact: it ends the stages that the host holds
// for this boot and no record here explains. It never fails the call that it
// runs in: what it could not do stays for the next one. held is the volume that
// the call has, if any. After a look without an answer there is none at that API
// until it has answered something, so an outage costs one call the time. Several
// APIs are looked at side by side, so that none waits for another. If one that is not
// held's was slow or silent, calls look at none but their own for lookPause: one
// pause for all, or each API that is slow would cost its own time.
func (n *Node) lookAgain(ctx context.Context, held csirecord.ID) {
	views := map[csirecord.ID][]view{} // by API
	foreign := func(api csirecord.ID) bool { return api != csirecord.ID{} && api != held }
	n.mu.Lock()
	pause := time.Since(n.waited) < lookPause
	for v := range n.look {
		api := n.api(v.Volume)
		if n.isSilent(api) || pause && foreign(api) {
			continue
		}
		views[api] = append(views[api], v)
	}
	n.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, lookTimeout)
	defer cancel()
	var looks sync.WaitGroup
	for api, list := range views {
		looks.Go(func() {
			start := time.Now()
			n.lookAt(ctx, api, list, held)
			if foreign(api) && time.Since(start) > lookSlow {
				n.mu.Lock()
				n.waited = time.Now()
				n.mu.Unlock()
			}
		})
	}
	looks.Wait()
}

// lookAt looks at the views of one API until that gives no answer.
func (n *Node) lookAt(ctx context.Context, api csirecord.ID, views []view, held csirecord.ID) {
	for _, v := range views {
		if v.Volume != held && !n.take(v.Volume) {
			continue // the call that has the volume looks itself
		}
		err := n.end(ctx, v)
		n.mu.Lock()
		_, late := n.late[v]
		var e *csihostapi.Error
		host := errors.As(err, &e) // otherwise the guest refused
		// A view that the host refuses and that this boot never asked for needs no look.
		foreign := host && e.Reason == csihostapi.ReasonViewNotAllowed && n.intents[v].Boot != n.c.Boot
		if (err == nil || foreign) && !late && len(n.staged(v)) == 0 {
			delete(n.look, v)
		}
		if host && !csihostapi.Answered(err) {
			n.silent[api] = time.Now()
		}
		silent := n.isSilent(api)
		n.mu.Unlock()
		if v.Volume != held { // only now: another call can mark the view again
			n.give(v.Volume)
		}
		if err != nil {
			n.c.Log.Warn("CSI: a view could not be looked at again", "view", v.handle(), "error", err)
		}
		if silent {
			return
		}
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
