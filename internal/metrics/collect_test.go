package metrics

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestExpositionGolden(t *testing.T) {
	golden(t, "volume.prom", mustExpose(t, fullInput(), &Drops{}, Config{}))
}

func TestEverySeriesCarriesVolume(t *testing.T) {
	fams, err := Parse(mustExpose(t, fullInput(), &Drops{}, Config{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fams {
		if _, ok := catalogIndex[f.Name]; !ok || catalog[catalogIndex[f.Name]].bridge {
			t.Errorf("family %s is not a daemon catalog family", f.Name)
		}
		for _, s := range f.Samples {
			if v, ok := labelValue(s.Labels, "volume"); !ok || v != volume.String() {
				t.Errorf("%s sample %v lacks volume=%s", f.Name, s.Labels, volume)
			}
			if _, ok := labelValue(s.Labels, "node"); ok {
				t.Errorf("%s: the daemon must never emit node", f.Name)
			}
		}
	}
}

func TestUnknownIsAbsentNotZero(t *testing.T) {
	in := VolumeInput{Volume: volume, Origins: fullInput().Origins, Frontier: fullFrontier()}
	text := mustExpose(t, in, &Drops{}, Config{})
	// installed: one record lacks the cut and the other's is absent -> sB nil,
	// sA known; checkpoint: sB has a foreign authority and is ignored.
	if got := series(text, `homelabfs_frontier_serial{frontier="installed"`); len(got) != 1 || !strings.HasSuffix(got[0], " 40") {
		t.Fatalf("installed serial = %v, want the known record's 40", got)
	}
	in.Frontier.Records[0].Installed = nil
	in.Frontier.Records[0].Checkpoint = cut(30, hashOf(0xb3), launchA)
	text = mustExpose(t, in, &Drops{}, Config{})
	for _, f := range []string{"installed", "checkpoint"} {
		if got := series(text, `homelabfs_frontier_serial{frontier="`+f+`"`); len(got) != 0 {
			t.Errorf("%s serial must be absent, got %v", f, got)
		}
		if got := series(text, `homelabfs_frontier_known{frontier="`+f+`"`); len(got) != 1 || !strings.HasSuffix(got[0], " 0") {
			t.Errorf("%s known = %v, want 0", f, got)
		}
	}
	if got := series(text, `homelabfs_frontier_gap_slots{from="visible",to="installed"`); len(got) != 0 {
		t.Errorf("gap with an unknown end must be absent: %v", got)
	}
	// A missing recovery status, retention source or placement source emits
	// no family at all, never zeros.
	for _, p := range []string{"homelabfs_readiness", "homelabfs_replica_lag", "homelabfs_placement", "homelabfs_retention"} {
		if got := series(text, p); len(got) != 0 {
			t.Errorf("%s emitted without a source: %v", p, got)
		}
	}
}

func TestLagWithUnknownEntryHasNoTotals(t *testing.T) {
	text := mustExpose(t, fullInput(), &Drops{}, Config{})
	c := nodeC.String()
	if got := series(text, `homelabfs_replica_lag_frames{origin="`+nodeB.String()+`",replica="`+c+`"`); len(got) != 0 {
		t.Errorf("frames for a group with an UNKNOWN entry must be absent: %v", got)
	}
	if got := series(text, `homelabfs_replica_lag_streams{origin="`+nodeB.String()+`",replica="`+c+`",state="unknown"`); len(got) != 1 {
		t.Errorf("unknown state count missing: %v", got)
	}
}

func TestReadinessProjection(t *testing.T) {
	cases := []struct {
		st                 recovery.Status
		serving, operator  string
		admin, phase, hold string
	}{
		{recovery.Status{Phase: recovery.Serving}, "1", "0", "SERVING", "SERVING", "running"},
		{recovery.Status{Phase: recovery.Reconciling, Hold: recovery.Waiting, RecoveryReady: true}, "0", "0", "RECOVERING", "RECONCILING", "waiting"},
		{recovery.Status{Phase: recovery.LocalVerify, Hold: recovery.Quarantined, LocalEvidence: true}, "0", "1", "BLOCKED", "LOCAL_VERIFY", "quarantined"},
		{recovery.Status{Phase: recovery.Discovering, Hold: recovery.NeedsOperator}, "0", "1", "BLOCKED", "DISCOVERING", "needs_operator"},
	}
	for _, c := range cases {
		st := c.st
		text := mustExpose(t, VolumeInput{Volume: volume, Recovery: &st}, &Drops{}, Config{})
		check := func(prefix, want string) {
			t.Helper()
			got := series(text, prefix)
			if len(got) != 1 || !strings.HasSuffix(got[0], " "+want) {
				t.Errorf("%+v: %s = %v, want %s", st, prefix, got, want)
			}
		}
		check(`homelabfs_readiness{condition="serving_ready"`, c.serving)
		check(`homelabfs_readiness{condition="alive"`, "1")
		check(`homelabfs_operator_needed{`, c.operator)
		check(`homelabfs_admin_state{admin_state="`+c.admin+`"`, "1")
		check(`homelabfs_restart_phase{phase="`+c.phase+`"`, "1")
		check(`homelabfs_restart_hold{hold="`+c.hold+`"`, "1")
		if n := len(series(text, "homelabfs_restart_phase{")); n != 7 {
			t.Errorf("phase one-hot has %d series, want 7", n)
		}
		if len(series(text, "homelabfs_restart_phase_seconds")) != 0 {
			t.Error("phase age must be absent without an entry time")
		}
	}
}

func TestPlacementWindowOnlyWhenComplete(t *testing.T) {
	text := mustExpose(t, fullInput(), &Drops{}, Config{})
	a, b := nodeA.String(), nodeB.String()
	if got := series(text, `homelabfs_placement_window_requests{origin="`+a+`"`); len(got) != 1 || !strings.HasSuffix(got[0], " 12") {
		t.Errorf("window requests for A = %v, want 12 (this volume only)", got)
	}
	if got := series(text, `homelabfs_placement_window_requests{origin="`+b+`"`); len(got) != 0 {
		t.Errorf("incomplete host must have no window count: %v", got)
	}
	if got := series(text, `homelabfs_placement_window_complete{origin="`+b+`"`); len(got) != 1 || !strings.HasSuffix(got[0], " 0") {
		t.Errorf("window complete for B = %v, want 0", got)
	}
	in := fullInput()
	in.Placement.Window[0].Buckets[1].Flags = 1
	text = mustExpose(t, in, &Drops{}, Config{})
	if got := series(text, `homelabfs_placement_window_requests{origin="`+a+`"`); len(got) != 0 {
		t.Errorf("a flagged bucket makes the window incomplete: %v", got)
	}
}

func TestInvalidInputRejected(t *testing.T) {
	bad := []VolumeInput{
		{},
		{Volume: volume, Placement: &PlacementSource{Requests: []RequestTotal{{Origin: nodeA, Kind: RequestKind(99)}}}},
		{Volume: volume, Build: BuildInfo{Version: "x\xff"}},
		{Volume: volume, Origins: []record.UUID{nodeA, nodeA}},
	}
	for i, in := range bad {
		if _, err := Exposition(in, &Drops{}, Config{}); err == nil {
			t.Errorf("case %d: invalid input accepted", i)
		}
	}
	if _, err := Exposition(VolumeInput{Volume: volume}, nil, Config{}); err == nil {
		t.Error("nil Drops accepted")
	}
}

func TestCollectionIsDeterministic(t *testing.T) {
	in := fullInput()
	first := mustExpose(t, in, &Drops{}, Config{})
	slices.Reverse(in.Retention.Report.Lag)
	slices.Reverse(in.Frontier.Records)
	slices.Reverse(in.Retention.Report.Streams)
	if got := mustExpose(t, in, &Drops{}, Config{}); string(got) != string(first) {
		t.Fatal("input order changed the exposition")
	}
}
