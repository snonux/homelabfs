package metrics

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
)

func manyOrigins(n int) []record.UUID {
	out := make([]record.UUID, n)
	for i := range out {
		var u record.UUID
		u[0], u[1] = 0x80, byte(i+1)
		out[i] = u
	}
	return out
}

func TestOriginCapFoldsIntoOverflow(t *testing.T) {
	origins := manyOrigins(20)
	var reqs []RequestTotal
	for _, o := range origins {
		reqs = append(reqs, RequestTotal{Origin: o, Kind: KindRead, Total: 1}, RequestTotal{Origin: o, Kind: KindSync, Total: 2})
	}
	in := VolumeInput{Volume: volume, Origins: origins, Placement: &PlacementSource{Requests: reqs}}
	d := &Drops{}
	text := mustExpose(t, in, d, Config{})
	read := series(text, `homelabfs_original_requests_total{kind="read"`)
	if len(read) != 17 {
		t.Fatalf("read series = %d, want 16 origins + _overflow", len(read))
	}
	if got := series(text, `homelabfs_original_requests_total{kind="read",origin="_overflow"`); len(got) != 1 || !strings.HasSuffix(got[0], " 4") {
		t.Fatalf("overflow read = %v, want the sum 4 of the 4 folded origins", got)
	}
	if !strings.Contains(string(text), origins[15].String()) || strings.Contains(string(text), origins[16].String()) {
		t.Fatal("the first 16 origins in registry order keep their label, later ones are folded")
	}
	// 4 folded origins per kind collapse into 1 series: 3 dropped, twice.
	if d.OriginCap != 6 {
		t.Fatalf("origin_cap drops = %d, want 6", d.OriginCap)
	}
	if got := series(text, `homelabfs_metrics_dropped_series_total{reason="origin_cap"`); len(got) != 1 || !strings.HasSuffix(got[0], " 6") {
		t.Fatalf("dropped counter = %v", got)
	}
	mustExpose(t, in, d, Config{})
	if d.OriginCap != 12 {
		t.Fatalf("the counter accumulates across scrapes: %d", d.OriginCap)
	}
}

func TestOriginOutsideRegistryRanksAfter(t *testing.T) {
	in := VolumeInput{Volume: volume, Origins: []record.UUID{nodeB}, Placement: &PlacementSource{
		Requests: []RequestTotal{{Origin: nodeA, Kind: KindRead, Total: 1}, {Origin: nodeB, Kind: KindRead, Total: 1}}}}
	text := mustExpose(t, in, &Drops{}, Config{OriginCap: 1})
	if got := series(text, `homelabfs_original_requests_total{kind="read",origin="_overflow"`); len(got) != 1 {
		t.Fatalf("unregistered origin must rank after S and fold first: %v", got)
	}
	if got := series(text, `homelabfs_original_requests_total{kind="read",origin="`+nodeB.String()+`"`); len(got) != 1 {
		t.Fatalf("registered origin lost: %v", got)
	}
}

func TestSeriesBudgetDropsLastSectionFirst(t *testing.T) {
	in := fullInput()
	full := mustExpose(t, in, &Drops{}, Config{})
	fams, _ := Parse(full)
	total, placement := 0, 0
	for _, f := range fams {
		total += len(f.Samples)
		if catalog[catalogIndex[f.Name]].section == sectionPlacement {
			placement += len(f.Samples)
		}
	}
	d := &Drops{}
	text := mustExpose(t, in, d, Config{SeriesBudget: total - placement})
	if len(series(text, "homelabfs_placement")) != 0 || len(series(text, "homelabfs_original_requests_total")) != 0 {
		t.Fatal("placement families must be dropped first")
	}
	if len(series(text, "homelabfs_journal_dataset_bytes")) == 0 || len(series(text, "homelabfs_readiness")) == 0 {
		t.Fatal("earlier sections must survive")
	}
	if d.SeriesBudget != uint64(placement) {
		t.Fatalf("series_budget drops = %d, want %d", d.SeriesBudget, placement)
	}
	// A tiny budget keeps the never-dropped health families only.
	text = mustExpose(t, in, &Drops{}, Config{SeriesBudget: 1})
	for _, f := range mustParse(t, text) {
		if catalog[catalogIndex[f.Name]].section != sectionHealth {
			t.Errorf("family %s survived a budget of 1", f.Name)
		}
	}
	if len(series(text, "homelabfs_up{")) != 1 {
		t.Fatal("up is never dropped")
	}
}

// TestDefaultSeriesBudgetHolds builds a near worst-case volume: 16 origins,
// every request kind, and lag entries in every state and cause for two
// replicas of every origin. It must fit the default budget without drops.
func TestDefaultSeriesBudgetHolds(t *testing.T) {
	origins := append([]record.UUID{nodeA, nodeB, nodeC}, manyOrigins(13)...)
	in := fullInput()
	in.Origins = origins
	in.Placement.Requests, in.Placement.Round = nil, &count.Round{}
	for i, o := range origins {
		for k := KindRead; k <= KindSync; k++ {
			in.Placement.Requests = append(in.Placement.Requests, RequestTotal{Origin: o, Kind: k, Total: 1})
		}
		in.Placement.Round.Counts = append(in.Placement.Round.Counts, count.HostCount{Node: o})
		for st := delivery.StateUnknown; st <= delivery.StateUnavailable; st++ {
			for _, r := range []record.Launch{launchB, launchC} {
				s := stream(o, byte(i))
				s.Epoch = uint64(st)
				in.Retention.Report.Lag = append(in.Retention.Report.Lag, delivery.Lag{Replica: r, Stream: s, State: st,
					Causes: []delivery.Cause{delivery.CauseCheckpointBlocked, delivery.CauseOffline, delivery.CauseReleased}})
			}
		}
		in.Retention.Report.Streams = append(in.Retention.Report.Streams, retention.StreamReport{Stream: stream(o, byte(i)), Oldest: 1})
	}
	d := &Drops{}
	text := mustExpose(t, in, d, Config{})
	n := 0
	for _, f := range mustParse(t, text) {
		n += len(f.Samples)
	}
	if n > DefaultSeriesBudget || d.SeriesBudget != 0 || d.OriginCap != 0 {
		t.Fatalf("a full 16-origin reply (%d series) must fit the default budget without drops: %+v", n, *d)
	}
	t.Logf("near worst-case reply: %d series, %d bytes", n, len(text))
}

// TestReplyBoundDropsFamilies bounds the JSON reply envelope, whose quotes
// are escaped, not the bare text: an envelope exactly at the bound is kept,
// one byte less drops the last family.
func TestReplyBoundDropsFamilies(t *testing.T) {
	in := fullInput()
	full := mustExpose(t, in, &Drops{}, Config{})
	env, err := EncodeAdminReply(full)
	if err != nil {
		t.Fatal(err)
	}
	if len(env) <= len(full) {
		t.Fatalf("envelope %d bytes is not larger than the text %d", len(env), len(full))
	}
	d := &Drops{}
	if got := mustExpose(t, in, d, Config{ReplyBytes: len(env)}); string(got) != string(full) || d.ReplyBound != 0 {
		t.Fatalf("an envelope exactly at the bound must be kept whole (drops %+v)", *d)
	}
	text := mustExpose(t, in, d, Config{ReplyBytes: len(full)})
	if e, _ := EncodeAdminReply(text); len(e) > len(full) {
		t.Fatalf("envelope %d bytes exceeds bound %d", len(e), len(full))
	}
	last := catalog[catalogIndex[famPreferred]]
	if len(series(text, last.name)) != 0 || d.ReplyBound == 0 {
		t.Fatalf("the last family must go first and be counted (drops %+v)", *d)
	}
	if len(series(text, famReadiness)) == 0 {
		t.Fatal("earlier families must remain")
	}
	if _, err := Exposition(in, &Drops{}, Config{ReplyBytes: 10}); err == nil || !strings.Contains(err.Error(), "health families alone exceed") {
		t.Fatalf("a bound the health families cannot meet must fail the scrape: %v", err)
	}
	if _, err := EncodeAdminReply(make([]byte, MaxReplyBytes)); err == nil {
		t.Fatal("EncodeAdminReply accepted an oversized envelope")
	}
}

func mustParse(t *testing.T, text []byte) []Family {
	t.Helper()
	f, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return f
}
