package metrics

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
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

// TestPlacementWindowConditions pins each completeness condition alone: the
// base case is complete for A, and each mutation breaks exactly one rule.
func TestPlacementWindowConditions(t *testing.T) {
	a := nodeA.String()
	cases := []struct {
		name   string
		mutate func(*PlacementSource)
		ok     bool
	}{
		{"complete", func(*PlacementSource) {}, true},
		{"round cause", func(p *PlacementSource) { p.Round.Causes[nodeA] = count.CauseClock }, false},
		{"two summaries", func(p *PlacementSource) { p.Window = append(p.Window, summaryFrom(launchA, 1)) }, false},
		{"no summary", func(p *PlacementSource) { p.Window = nil }, false},
		{"incomplete continuity", func(p *PlacementSource) { p.Window[0].Continuity = count.Incomplete }, false},
		{"continued", func(p *PlacementSource) { p.Window[0].Continuity = count.Continued }, true},
		{"flagged bucket", func(p *PlacementSource) { p.Window[0].Buckets[0].Flags = count.FlagSaturated }, false},
	}
	for _, c := range cases {
		in := fullInput()
		c.mutate(in.Placement)
		text := mustExpose(t, in, &Drops{}, Config{})
		reqs := series(text, `homelabfs_placement_window_requests{origin="`+a+`"`)
		comp := series(text, `homelabfs_placement_window_complete{origin="`+a+`"`)
		want := " 0"
		if c.ok {
			want = " 1"
		}
		if len(comp) != 1 || !strings.HasSuffix(comp[0], want) {
			t.Errorf("%s: complete = %v, want%s", c.name, comp, want)
		}
		if c.ok != (len(reqs) == 1) {
			t.Errorf("%s: window requests = %v", c.name, reqs)
		}
	}
}

func TestOpenStreamWithoutRecordIsUnknown(t *testing.T) {
	src := fullFrontier()
	src.Open = append(src.Open, stream(nodeC, 0x74))
	text := mustExpose(t, VolumeInput{Volume: volume, Frontier: src}, &Drops{}, Config{})
	c := nodeC.String()
	for _, f := range []string{"receipt", "durable"} {
		if got := series(text, `homelabfs_frontier_known{frontier="`+f+`",origin="`+c+`"`); len(got) != 1 || !strings.HasSuffix(got[0], " 0") {
			t.Errorf("%s known for an open stream without a record = %v, want 0", f, got)
		}
		if got := series(text, `homelabfs_frontier_sequence{frontier="`+f+`",origin="`+c+`"`); len(got) != 0 {
			t.Errorf("%s sequence must be absent: %v", f, got)
		}
	}
	if got := series(text, `homelabfs_frontier_gap_sequence{origin="`+c+`"`); len(got) != 0 {
		t.Errorf("gap sequence must be absent: %v", got)
	}
}

func TestRetentionUnknownsAreAbsent(t *testing.T) {
	in := VolumeInput{Volume: volume, Retention: fullRetention()}
	in.Retention.Input.Capacity = retention.Capacity{}
	in.Retention.Input.Delivery.Survey = nil
	text := mustExpose(t, in, &Drops{}, Config{})
	if got := series(text, "homelabfs_journal_dataset_bytes"); len(got) != 0 {
		t.Errorf("unknown capacity must be absent, got %v", got)
	}
	if got := series(text, "homelabfs_replica_survey_known{"); len(got) != 1 || !strings.HasSuffix(got[0], " 0") {
		t.Errorf("survey_known without a survey = %v, want 0", got)
	}
}

// TestUnknownLagStaysAbsentAfterFold folds a known and an UNKNOWN origin into
// _overflow: the folded totals must stay absent, not be the known part.
func TestUnknownLagStaysAbsentAfterFold(t *testing.T) {
	src := fullRetention()
	src.Report.Lag = []delivery.Lag{
		{Replica: launchC, Stream: stream(nodeB, 0x72), FramesBehind: 3, State: delivery.StateBehind},
		{Replica: launchC, Stream: stream(nodeC, 0x75), FramesBehind: 9, State: delivery.StateUnknown},
	}
	in := VolumeInput{Volume: volume, Origins: []record.UUID{nodeA, nodeB, nodeC}, Retention: src}
	text := mustExpose(t, in, &Drops{}, Config{OriginCap: 1})
	for _, f := range []string{"homelabfs_replica_lag_frames", "homelabfs_replica_lag_bytes"} {
		if got := series(text, f+`{origin="_overflow"`); len(got) != 0 {
			t.Errorf("%s: folded group with an UNKNOWN entry must be absent: %v", f, got)
		}
	}
	if got := series(text, `homelabfs_replica_lag_streams{origin="_overflow",replica="`+nodeC.String()+`",state="unknown"`); len(got) != 1 {
		t.Errorf("unknown count lost in the fold: %v", got)
	}
}
