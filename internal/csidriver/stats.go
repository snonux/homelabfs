//go:build linux

package csidriver

import (
	"context"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/metrics"
	"git.buetow.org/homelabfs/internal/nodemount"
)

// statfsCall is the one outstanding statfs of a volume. On a hard mount it can
// block without end, so later calls join it.
type statfsCall struct {
	path  string
	began time.Time
	done  chan struct{}
	out   unix.Statfs_t
	err   error
}

func statfs(path string) (unix.Statfs_t, error) {
	var s unix.Statfs_t
	err := unix.Statfs(path, &s)
	return s, err
}

// NodeGetVolumeStats reports the volume's usage. statfs runs only while the
// host reports ServingReady; otherwise the call fails with the host's reason,
// which NodeGetVolumeHealth reports as well.
func (n *Node) NodeGetVolumeStats(ctx context.Context, q *csi.NodeGetVolumeStatsRequest) (*csi.NodeGetVolumeStatsResponse, error) {
	path := q.GetVolumePath()
	var missing error
	if path == "" {
		missing = fail(codes.InvalidArgument, "volume-path", "missing")
	}
	v, err := parseRequest(q.GetVolumeId(), missing)
	if err != nil {
		return nil, err
	}
	n.lookAgain(ctx, csirecord.ID{})
	if r, ok := n.c.Mounts.Lookup(path); !ok || !v.of(r.ID) || !r.Holds() {
		return nil, fail(codes.NotFound, "not-published", "%s is not at %s", v.handle(), path)
	}
	if _, err := n.ready(ctx, v); err != nil {
		return nil, statusOf(err)
	}
	s, err := n.usage(ctx, v, path)
	if err != nil {
		return nil, err
	}
	if s.Type != unix.NFS_SUPER_MAGIC {
		return nil, fail(codes.FailedPrecondition, "mount-gone", "%s is no NFS mount", path) // K04
	}
	size := uint64(s.Bsize)
	return &csi.NodeGetVolumeStatsResponse{Usage: []*csi.VolumeUsage{
		usage(csi.VolumeUsage_BYTES, size, s.Blocks, s.Bfree, s.Bavail),
		usage(csi.VolumeUsage_INODES, 1, s.Files, s.Ffree, s.Ffree),
	}}, nil
}

func usage(unit csi.VolumeUsage_Unit, size, total, free, available uint64) *csi.VolumeUsage {
	count := func(blocks uint64) int64 {
		if size != 0 && blocks > math.MaxInt64/size {
			return math.MaxInt64
		}
		return int64(blocks * size)
	}
	return &csi.VolumeUsage{Unit: unit, Total: count(total), Used: count(total - min(free, total)), Available: count(available)}
}

// usage runs or joins the volume's one statfs. Another path of the volume waits
// for its turn, because the answer also says what is mounted at the path.
func (n *Node) usage(ctx context.Context, v view, path string) (unix.Statfs_t, error) {
	ctx, cancel := context.WithTimeout(ctx, statPatience)
	defer cancel()
	for {
		n.mu.Lock()
		c := n.stats[v.Volume]
		if c == nil && n.busy[v.Volume] { // it may unmount
			n.mu.Unlock()
			return unix.Statfs_t{}, fail(codes.Aborted, "call-running", "another call works on volume %s", v.Volume)
		}
		if c == nil {
			c = &statfsCall{path: path, began: time.Now(), done: make(chan struct{})}
			n.stats[v.Volume] = c
			go func() {
				c.out, c.err = n.statfs(path)
				n.mu.Lock()
				defer n.mu.Unlock()
				delete(n.stats, v.Volume)
				close(c.done)
			}()
		}
		n.mu.Unlock()
		select {
		case <-ctx.Done():
			return unix.Statfs_t{}, fail(codes.DeadlineExceeded, "statfs-running", "statfs of %s has not returned", c.path)
		case <-c.done:
		}
		if c.path != path {
			continue
		}
		if c.err != nil {
			return c.out, fail(codes.Internal, "statfs", "%s: %v", path, c.err)
		}
		return c.out, nil
	}
}

// NodeGetVolumeHealth reports what is wrong with a volume on this worker: the
// host's reason for not serving it, a blocked statfs, and unmounts that gave up.
// It touches no mount.
func (n *Node) NodeGetVolumeHealth(ctx context.Context, q *csi.NodeGetVolumeHealthRequest) (*csi.NodeGetVolumeHealthResponse, error) {
	v, err := parseHandle(q.GetVolumeId())
	if err != nil {
		return nil, err
	}
	n.lookAgain(ctx, csirecord.ID{})
	h := &csi.VolumeHealth{VolumeId: q.GetVolumeId()}
	seen := map[string]bool{}
	add := func(kind csi.VolumeHealthErrorType, reason, message string) {
		if !seen[reason] {
			seen[reason] = true
			h.HealthStatuses = append(h.HealthStatuses, &csi.VolumeHealth_VolumeHealthEntry{Status: kind, Reason: camel(reason), Message: message})
		}
	}
	if _, err := n.ready(ctx, v); err != nil {
		s := status.Convert(statusOf(err))
		if s.Code() == codes.NotFound {
			return nil, s.Err()
		}
		reason, _, _ := strings.Cut(s.Message(), ":")
		add(csi.VolumeHealthErrorType_INACCESSIBLE, reason, s.Message())
	}
	n.mu.Lock()
	c := n.stats[v.Volume]
	n.mu.Unlock()
	if c != nil && time.Since(c.began) >= statPatience {
		add(csi.VolumeHealthErrorType_INACCESSIBLE, "statfs-running", "statfs of "+c.path+" has not returned")
	}
	for _, r := range n.c.Mounts.Records() {
		if reason := r.Abnormal(); v.of(r.ID) && reason != "" {
			add(csi.VolumeHealthErrorType_DEGRADED, reason, "the umount of "+r.Target+" gave up; everything is preserved")
		}
	}
	return &csi.NodeGetVolumeHealthResponse{VolumeHealth: h}, nil
}

// camel spells a reason as the CSI health API wants it: "volume-blocked" is
// VolumeBlocked.
func camel(reason string) string {
	var b strings.Builder
	for word := range strings.SplitSeq(reason, "-") {
		if word != "" {
			b.WriteString(strings.ToUpper(word[:1]) + word[1:])
		}
	}
	return b.String()
}

// WaitMetrics counts the mount library's umount waits. Observe is for
// nodemount.Config.Observe. The zero value is ready.
type WaitMetrics struct {
	mu     sync.Mutex
	series map[waitKey]*waitCount
}

type waitKey struct{ volume, view, outcome string }

type waitCount struct{ waits, attempts, seconds, overruns, defects float64 }

// Observe counts one wait. One that gave up and ended later comes twice, with
// two outcomes.
func (m *WaitMetrics) Observe(r nodemount.Record, w nodemount.Wait) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.series == nil {
		m.series = map[waitKey]*waitCount{}
	}
	k := waitKey{r.ID.Volume, r.ID.View, string(w.Outcome)}
	c := m.series[k]
	if c == nil {
		c = &waitCount{}
		m.series[k] = c
	}
	c.waits++
	c.attempts += float64(w.Attempts)
	if w.Done > 0 {
		c.seconds += w.Done.Seconds()
	} else {
		c.seconds += w.GaveUp.Seconds()
	}
	if w.Overrun {
		c.overruns++
	}
	if w.Defect != "" {
		c.defects++
	}
}

// Families returns the counters for metrics.Encode.
func (m *WaitMetrics) Families() []metrics.Family {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []metrics.Family
	for _, f := range []struct {
		name, help string
		value      func(*waitCount) float64
	}{
		{"homelabfs_csi_umount_waits_total", "Unmount efforts that ended or gave up.", func(c *waitCount) float64 { return c.waits }},
		{"homelabfs_csi_umount_attempts_total", "Umount commands of these efforts.", func(c *waitCount) float64 { return c.attempts }},
		{"homelabfs_csi_umount_wait_seconds_total", "Seconds from the first attempt to the end of the umount or to giving up.", func(c *waitCount) float64 { return c.seconds }},
		{"homelabfs_csi_umount_overruns_total", "Efforts that outlasted the retry window (gate G8).", func(c *waitCount) float64 { return c.overruns }},
		{"homelabfs_csi_umount_defects_total", "Retries that were needed after a clean server stop (gate G8).", func(c *waitCount) float64 { return c.defects }},
	} {
		fam := metrics.Family{Name: f.name, Help: f.help, Type: metrics.Counter}
		for k, c := range m.series {
			fam.Samples = append(fam.Samples, metrics.Sample{Value: f.value(c), Labels: []metrics.Label{
				{Name: "volume", Value: k.volume}, {Name: "view", Value: k.view}, {Name: "outcome", Value: k.outcome}}})
		}
		out = append(out, fam)
	}
	return out
}
