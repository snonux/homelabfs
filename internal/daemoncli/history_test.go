package daemoncli

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/metrics"
)

// historyLifetime opens the volume and admin socket of file and returns the
// volume's row of the admin status and the exposition ("" without the key).
func historyLifetime(t *testing.T, file string) (row admin.VolumeStatus, text string) {
	t.Helper()
	c, err := loadConfig(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	local, err := openLocal(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	a, err := startAdmin(t.Context(), c, local, nil)
	if err != nil {
		t.Fatal(errors.Join(err, local.close()))
	}
	defer func() {
		if err := errors.Join(a.close(), local.close()); err != nil {
			t.Error(err)
		}
	}()
	reply, err := admin.Call(t.Context(), socketPath(c), admin.Request{Version: 1, Operation: "status"})
	if err != nil || reply.Status == nil || len(reply.Status.Volumes) != 1 {
		t.Fatalf("status: %v %+v", err, reply)
	}
	if !c.Metrics {
		return reply.Status.Volumes[0], ""
	}
	raw, err := admin.CallMetrics(t.Context(), socketPath(c))
	if err != nil {
		t.Fatal(err)
	}
	exposition, err := metrics.DecodeAdminReply(raw)
	if err != nil {
		t.Fatal(err)
	}
	return reply.Status.Volumes[0], exposition
}

// Task ec5, default path: without the metrics key the service keeps no
// history report and the status row has the same fields as before.
func TestHistoryAbsentWithoutMetricsKey(t *testing.T) {
	_, file := nfsFixture(t, func(*Config) {})
	row, _ := historyLifetime(t, file)
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	want := []string{"applied_position", "async_position", "backing_slots", "catalog_checks_skipped", "generation", "kept_reservations",
		"normal_publication", "pass_overdue", "profile", "source_position", "state", "sync_position", "volume_id", "wait_reason"}
	got := make([]string, 0, len(fields))
	for name := range fields {
		got = append(got, name)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("status fields %v, want %v", got, want)
	}
}

// With the key the status and the metrics show the same use of every limit,
// and every limit the service names is exposed.
func TestHistoryInStatusAndMetrics(t *testing.T) {
	c, file := nfsFixture(t, func(*Config) {})
	withRawKey(t, file, "metrics", true)
	row, text := historyLifetime(t, file)
	h := row.History
	if h == nil || len(h.Limits) != 5 || h.UnreclaimableOrphans != 0 || h.UnreclaimableOrphanBytes != 0 {
		t.Fatalf("history %+v", h)
	}
	v := `volume="` + c.VolumeID + `"`
	for _, l := range h.Limits {
		if l.Use < 0 || l.GrowthLimit <= 0 || l.GrowthLimit > l.Limit || l.Use >= l.GrowthLimit {
			t.Errorf("a new volume reports %+v", l)
		}
		first := 0
		if l.Name == h.FirstLimit {
			first = 1
		}
		for family, value := range map[string]int64{"use": l.Use, "growth_limit": l.GrowthLimit, "limit": l.Limit, "first_limit": int64(first)} {
			prefix := fmt.Sprintf(`homelabfs_history_%s{limit=%q,%s} `, family, l.Name, v)
			_, rest, found := strings.Cut(text, "\n"+prefix)
			var got float64
			if _, err := fmt.Sscan(rest, &got); !found || err != nil || got != float64(value) {
				t.Errorf("%s%v, want %d", prefix, got, value)
			}
		}
	}
	if !slices.ContainsFunc(h.Limits, func(l admin.HistoryLimit) bool { return l.Name == h.FirstLimit }) {
		t.Errorf("first limit %q is none of the limits", h.FirstLimit)
	}
	wantSample(t, text, `homelabfs_unreclaimable_orphans{`+v+`} 0`)
	wantSample(t, text, `homelabfs_unreclaimable_orphan_bytes{`+v+`} 0`)
}
