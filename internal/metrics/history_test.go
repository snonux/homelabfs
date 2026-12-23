package metrics

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// historyInput is a volume row with every limit of the history: operations
// is the closest to where growing stops, bytes has the largest use.
func historyInput() *admin.HistoryUse {
	return &admin.HistoryUse{FirstLimit: "operations", UnreclaimableOrphans: 2, UnreclaimableOrphanBytes: 8192, Limits: []admin.HistoryLimit{
		{Name: "operations", Use: 850, GrowthLimit: 1000, Limit: 1200},
		{Name: "frames", Use: 800, GrowthLimit: 1000, Limit: 1200},
		{Name: "bytes", Use: 5000, GrowthLimit: 70000, Limit: 80000},
		{Name: "segments", Use: 3, GrowthLimit: 13, Limit: 16},
		{Name: "reservations", Use: 1, GrowthLimit: 64, Limit: 64},
	}}
}

func historyVolume(h *admin.HistoryUse) VolumeInput {
	return VolumeInput{Volume: volume, Admin: &admin.Status{Volumes: []admin.VolumeStatus{
		{VolumeID: otherVol.String(), History: &admin.HistoryUse{FirstLimit: "segments", Limits: []admin.HistoryLimit{{Name: "segments", Use: 99}}}},
		{VolumeID: volume.String(), State: "SERVING", History: h},
	}}}
}

// Task ec5: the exposition repeats the history of the volume's own status
// row, one series per limit, and marks the first limit reached.
func TestHistoryFamilies(t *testing.T) {
	text := mustExpose(t, historyVolume(historyInput()), &Drops{}, Config{})
	v := `volume="` + volume.String() + `"`
	for _, want := range []string{
		`homelabfs_history_use{limit="operations",` + v + `} 850`,
		`homelabfs_history_growth_limit{limit="operations",` + v + `} 1000`,
		`homelabfs_history_limit{limit="operations",` + v + `} 1200`,
		`homelabfs_history_use{limit="segments",` + v + `} 3`,
		`homelabfs_history_first_limit{limit="operations",` + v + `} 1`,
		`homelabfs_history_first_limit{limit="bytes",` + v + `} 0`,
		`homelabfs_unreclaimable_orphans{` + v + `} 2`,
		`homelabfs_unreclaimable_orphan_bytes{` + v + `} 8192`,
	} {
		if len(series(text, want)) != 1 {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	for _, family := range []string{famHistoryUse, famHistoryGrowthLimit, famHistoryLimit, famHistoryFirstLimit} {
		if n := len(series(text, family+"{")); n != 5 {
			t.Errorf("%s has %d series, want 5", family, n)
		}
	}
}

// The limit label takes five values whatever the status row says, and a row
// without a history (the daemon's metrics key off, or no volume worker) is
// absent, not 0.
func TestHistoryLabelsBounded(t *testing.T) {
	h := historyInput()
	h.Limits = append(h.Limits, admin.HistoryLimit{Name: "surprise", Use: 1}, admin.HistoryLimit{Name: "", Use: 1})
	h.FirstLimit = "surprise"
	text := string(mustExpose(t, historyVolume(h), &Drops{}, Config{}))
	if strings.Contains(text, "surprise") || strings.Contains(text, `limit=""`) {
		t.Fatalf("unknown limit exposed:\n%s", text)
	}
	text = string(mustExpose(t, historyVolume(nil), &Drops{}, Config{}))
	if strings.Contains(text, "homelabfs_history") || strings.Contains(text, "homelabfs_unreclaimable") {
		t.Fatalf("history exposed without a source:\n%s", text)
	}
}
