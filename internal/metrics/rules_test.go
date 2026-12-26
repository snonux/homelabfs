package metrics

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	rulesPath     = "../../docs/ops/alerts/homelabfs.rules.yml"
	rulesTestPath = "../../docs/ops/alerts/homelabfs.rules.test.yml"
)

// externalSeries are not the daemon's: the host ZFS exporter series that the pool
// rules consume (Observability.md, "Pool free space and snapshot-held space"), the CSI
// node service's (CSI-driver.md, "Metrics") and the export supervisor's.
var externalSeries = map[string]bool{
	"zfs_pool_size_bytes": true, "zfs_pool_free_bytes": true, "zfs_dataset_used_by_snapshots_bytes": true,
	"homelabfs_csi_credentials_expiry_timestamp_seconds": true,
	famSupervisorState: true, famSupervisorUpdate: true, famSupervisorSpent: true,
}

// requiredAlerts are the rules named by Observability.md "Alert rules".
var requiredAlerts = []string{
	"HomelabFSRetentionOldestAge", "HomelabFSReplicaBacklog", "HomelabFSReplicaLagBadState",
	"HomelabFSReplicaUnavailable", "HomelabFSReplicaLagUnknown", "HomelabFSCheckpointBlocked",
	"HomelabFSReclaimStalled", "HomelabFSRetentionBlocked", "HomelabFSTransferPinStuck",
	"HomelabFSJournalDatasetLow", "HomelabFSPoolLow", "HomelabFSSnapshotHeld",
	"HomelabFSAdmissionPaused", "HomelabFSAdmissionThrottled", "HomelabFSScrapeFailed",
	"HomelabFSOperatorNeeded", "HomelabFSNotServing", "HomelabFSRecoveryNotReady",
	"HomelabFSRamOnlyFrames", "HomelabFSApplyBehind", "HomelabFSFrontierUnknown",
	"HomelabFSPlacementIncomplete", "HomelabFSMetricsDropped", "HomelabFSJournalsLeftLow",
	"HomelabFSSnapshotStale", "HomelabFSVolumeBlocked", "HomelabFSCSICredentialsExpire",
	"HomelabFSCSIGuestRefused", "HomelabFSHistoryFilling", "HomelabFSOrphansUnreclaimable",
	"HomelabFSExportRefused", "HomelabFSExportUnanswered", "HomelabFSExportHung", "HomelabFSExportWaiting", "HomelabFSSupervisorSilent",
	"HomelabFSDaemonKilled",
}

func readRules(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRuleFileShape is the schema check used when promtool is absent: a
// Prometheus 2.x/3.x rule file with one group, every rule an alert with
// expr, severity label and summary annotation, and only known series.
func TestRuleFileShape(t *testing.T) {
	text := readRules(t)
	if !strings.HasPrefix(text, "#") || !strings.Contains(text, "\ngroups:\n") {
		t.Fatal("rule file must start with a comment header and a groups: key")
	}
	if strings.Contains(text, "\t") {
		t.Fatal("YAML must not contain tabs")
	}
	alerts := regexp.MustCompile(`(?m)^      - alert: (\S+)\n(?:        .*\n)*?          severity: (page|warn|info)\n`).FindAllStringSubmatch(text, -1)
	if n := strings.Count(text, "\n      - alert: "); n != len(alerts) {
		t.Fatalf("%d alerts, %d with a page/warn/info severity", n, len(alerts))
	}
	got := map[string]bool{}
	for _, a := range alerts {
		if got[a[1]+"/"+a[2]] {
			t.Errorf("duplicate alert %s at severity %s", a[1], a[2])
		}
		got[a[1]+"/"+a[2]], got[a[1]] = true, true
	}
	for _, name := range requiredAlerts {
		if !got[name] {
			t.Errorf("missing alert %s", name)
		}
	}
	for _, key := range []string{"        expr: ", "          severity: ", "          summary: ", "        for: "} {
		if n := strings.Count(text, "\n"+key); n != len(alerts) {
			t.Errorf("%d alerts but %d %s keys", len(alerts), n, key)
		}
	}
	if strings.Contains(text, "\n      - record:") {
		t.Error("the rule file holds alerts only")
	}
	for _, m := range regexp.MustCompile(`\b(homelabfs_[a-z_]+|zfs_[a-z_]+)\b`).FindAllString(text, -1) {
		if _, ok := catalogIndex[m]; !ok && !externalSeries[m] {
			t.Errorf("rule references unknown series %s", m)
		}
	}
}

// The warnings of a filling volume come before it is full, also without
// promtool: at one small file (6 operations) a second from half full, with the
// daemon's 16384 operations, of which growth may use 7/8, and one minute for
// the bridge, the scrape and the evaluation.
func TestHistoryAlertsFireInTime(t *testing.T) {
	rules := regexp.MustCompile(`- alert: HomelabFSHistoryFilling\n\s+expr: \S+ / \S+ > (0\.\d+)\n\s+for: (\S+)\n`).FindAllStringSubmatch(readRules(t), -1)
	if len(rules) != 2 {
		t.Fatalf("%d HomelabFSHistoryFilling rules, want a warning and a page", len(rules))
	}
	const growth, perSecond = 16384 * 7 / 8, 6
	at := func(share float64) time.Duration {
		return time.Duration((share - 0.5) * growth / perSecond * float64(time.Second))
	}
	for _, r := range rules {
		share, err := strconv.ParseFloat(r[1], 64)
		if err != nil {
			t.Fatal(err)
		}
		wait, err := time.ParseDuration(r[2])
		if err != nil {
			t.Fatal(err)
		}
		if fires := at(share) + wait + time.Minute; fires >= at(1) {
			t.Errorf("the alert above %v fires after %v, the volume is full after %v", share, fires, at(1))
		}
	}
}

// TestRuleFilePromtool runs promtool when it is on PATH (or in
// HOMELABFS_PROMTOOL); CI without promtool relies on TestRuleFileShape.
func TestRuleFilePromtool(t *testing.T) {
	tool := os.Getenv("HOMELABFS_PROMTOOL")
	if tool == "" {
		var err error
		if tool, err = exec.LookPath("promtool"); err != nil {
			t.Skip("promtool not available")
		}
	}
	for _, args := range [][]string{{"check", "rules", rulesPath}, {"test", "rules", rulesTestPath}} {
		if out, err := exec.Command(tool, args...).CombinedOutput(); err != nil {
			t.Fatalf("promtool %v: %v\n%s", args, err, out)
		}
	}
	for _, g := range []string{"volume.prom", "node-merged.prom"} {
		cmd := exec.Command(tool, "check", "metrics")
		f, err := os.Open(filepath.Join("testdata", g))
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stdin = f
		out, err := cmd.CombinedOutput()
		if cerr := f.Close(); cerr != nil {
			t.Error(cerr)
		}
		if err != nil {
			t.Fatalf("promtool check metrics %s: %v\n%s", g, err, out)
		}
	}
}

// TestEveryAlertHasAUnitTest keeps the promtool unit tests complete.
func TestEveryAlertHasAUnitTest(t *testing.T) {
	tests, err := os.ReadFile(rulesTestPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range requiredAlerts {
		if !strings.Contains(string(tests), "alertname: "+name+"\n") {
			t.Errorf("alert %s has no promtool unit test", name)
		}
	}
	for _, sev := range []string{"page", "warn", "info"} {
		if !strings.Contains(string(tests), "{severity: "+sev+", ") {
			t.Errorf("no unit test expects severity %s", sev)
		}
	}
}
