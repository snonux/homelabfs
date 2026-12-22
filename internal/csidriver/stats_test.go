//go:build linux

package csidriver

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/metrics"
	"git.buetow.org/homelabfs/internal/nodemount"
)

func (r *rig) stats(v view, path string) (*csi.NodeGetVolumeStatsResponse, error) {
	return r.node.NodeGetVolumeStats(r.t.Context(), &csi.NodeGetVolumeStatsRequest{VolumeId: v.handle(), VolumePath: path})
}

// health returns the reasons, each with its status.
func (r *rig) health(v view) string {
	r.t.Helper()
	h, err := r.node.NodeGetVolumeHealth(r.t.Context(), &csi.NodeGetVolumeHealthRequest{VolumeId: v.handle()})
	r.ok(err)
	var out []string
	for _, s := range h.GetVolumeHealth().GetHealthStatuses() {
		out = append(out, s.Status.String()+" "+s.Reason)
	}
	return strings.Join(out, ", ")
}

func TestNodeStats(t *testing.T) {
	r := newRig(t)
	_, err := r.stats(viewA, r.staging(viewA))
	r.want(err, codes.NotFound, "not-published")
	r.ok(r.stage(viewA), r.publish(viewA, "pod-1"))
	for _, path := range []string{r.staging(viewA), r.target("pod-1")} {
		s, err := r.stats(viewA, path)
		r.ok(err)
		b, i := s.Usage[0], s.Usage[1]
		if b.Total != 409600 || b.Used != 60*4096 || b.Available != 30*4096 || i.Total != 10 || i.Used != 6 || i.Available != 4 {
			t.Fatalf("usage %v", s)
		}
	}
	_, err = r.stats(viewB, r.target("pod-1"))
	r.want(err, codes.NotFound, "not-published")
	if h := r.health(viewA); h != "" {
		t.Fatalf("health %s", h)
	}
	// Not ready: the reason, and no statfs.
	good := r.node.statfs
	r.node.statfs = func(string) (unix.Statfs_t, error) { t.Error("statfs while not ready"); return unix.Statfs_t{}, nil }
	r.host.SetReady(csihostapi.ReasonBlocked)
	_, err = r.stats(viewA, r.target("pod-1"))
	r.want(err, codes.Unavailable, "volume-blocked")
	if h := r.health(viewA); h != "INACCESSIBLE VolumeBlocked" {
		t.Fatalf("health %s", h)
	}
	r.host.SetReady("")
	// The directory below a mount that is gone is not the volume (K04).
	r.node.statfs = func(string) (unix.Statfs_t, error) { return unix.Statfs_t{Type: unix.XFS_SUPER_MAGIC}, nil }
	_, err = r.stats(viewA, r.target("pod-1"))
	r.want(err, codes.FailedPrecondition, "mount-gone")
	r.node.statfs = good
	// An unmount that gave up.
	rec := r.guest.records[r.target("pod-1")]
	rec.Phase, rec.Waits = nodemount.PhaseUnmounting, []nodemount.Wait{{GaveUp: time.Second, Outcome: nodemount.OutcomeBusy}}
	r.guest.records[r.target("pod-1")] = rec
	if h := r.health(viewA); h != "DEGRADED UmountBusy" {
		t.Fatalf("health %s", h)
	}
}

// A blocked statfs is never doubled, and later calls join it.
func TestNodeStatfsBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t)
		r.ok(r.stage(viewA), r.publish(viewA, "pod-1"))
		good, gate, running, peak := r.node.statfs, make(chan struct{}), 0, 0
		r.node.statfs = func(p string) (unix.Statfs_t, error) {
			running++
			peak = max(peak, running)
			<-gate
			running--
			return good(p)
		}
		for _, path := range []string{r.staging(viewA), r.staging(viewA), r.target("pod-1")} {
			_, err := r.stats(viewA, path)
			r.want(err, codes.DeadlineExceeded, "statfs-running")
		}
		if h := r.health(viewA); h != "INACCESSIBLE StatfsRunning" {
			t.Fatalf("health %s", h)
		}
		result := make(chan error)
		go func() { _, err := r.stats(viewA, r.target("pod-1")); result <- err }()
		time.Sleep(time.Second)
		close(gate)
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		if h := r.health(viewA); h != "" || peak != 1 {
			t.Fatalf("health %s, %d at once", h, peak)
		}
	})
}

func TestWaitMetrics(t *testing.T) {
	var m WaitMetrics
	r := nodemount.Record{ID: viewA.identity(1, 0)}
	m.Observe(r, nodemount.Wait{Outcome: nodemount.OutcomeUnmounted, Attempts: 3, Done: 2 * time.Second, Defect: nodemount.DefectRetryAfterCleanStop})
	m.Observe(r, nodemount.Wait{Outcome: nodemount.OutcomeUnmounted})
	m.Observe(r, nodemount.Wait{Outcome: nodemount.OutcomeBusy, Attempts: 15, GaveUp: 15 * time.Second, Overrun: true})
	raw, err := metrics.Encode(m.Families())
	if err != nil {
		t.Fatal(err)
	}
	labels := func(outcome string) string {
		return `{outcome="` + outcome + `",view="music-writer",volume="` + volA.String() + `"} `
	}
	for _, line := range []string{
		"homelabfs_csi_umount_waits_total" + labels("unmounted") + "2\n",
		"homelabfs_csi_umount_attempts_total" + labels("unmounted") + "3\n",
		"homelabfs_csi_umount_wait_seconds_total" + labels("unmounted") + "2\n",
		"homelabfs_csi_umount_defects_total" + labels("unmounted") + "1\n",
		"homelabfs_csi_umount_overruns_total" + labels("busy") + "1\n",
		"homelabfs_csi_umount_wait_seconds_total" + labels("busy") + "15\n",
	} {
		if !strings.Contains(string(raw), line) {
			t.Errorf("no %q in\n%s", line, raw)
		}
	}
}
