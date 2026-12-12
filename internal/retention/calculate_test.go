package retention

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

func streamFor(t *testing.T, r Report, s record.OriginStream) StreamReport {
	t.Helper()
	for _, sr := range r.Streams {
		if sr.Stream == s {
			return sr
		}
	}
	t.Fatalf("no stream report for %v in %+v", s.Origin, r.Streams)
	return StreamReport{}
}

// hasReason reports whether r carries a reason of category c with the given
// Unknown flag.
func hasReason(r Report, c Category, unknown bool) bool {
	return slices.ContainsFunc(r.Reasons, func(x Reason) bool { return x.Category == c && x.Unknown == unknown })
}

func wantReclaim(t *testing.T, r Report, keep, through uint64, blocked bool) {
	t.Helper()
	sr := streamFor(t, r, sO)
	if sr.Keep != keep || sr.ReclaimThrough != through || sr.Blocked != blocked {
		t.Fatalf("Keep/ReclaimThrough/Blocked = %d/%d/%v, want %d/%d/%v; reasons %+v",
			sr.Keep, sr.ReclaimThrough, sr.Blocked, keep, through, blocked, r.Reasons)
	}
	if want := int64(through) * frameBytes; sr.ReclaimableBytes != want || r.ReclaimableBytes != want {
		t.Fatalf("reclaimable bytes %d (total %d), want %d", sr.ReclaimableBytes, r.ReclaimableBytes, want)
	}
	if want := 12*frameBytes - int64(through)*frameBytes; sr.RetainedBytes != want {
		t.Fatalf("retained bytes %d, want %d", sr.RetainedBytes, want)
	}
}

func TestCurrentReplicasAndReleaseReclaimClosedPrefix(t *testing.T) {
	r := Calculate(baseInput())
	wantReclaim(t, r, 13, 8, false) // the open segment 9-12 is never reclaimed
	if got := streamFor(t, r, sO).Reclaimable; len(got) != 2 || got[0].First != 1 || got[1].Last != 8 {
		t.Fatalf("reclaimable segments %+v", got)
	}
	if r.Backpressure.Level != LevelAdmit {
		t.Fatalf("backpressure %v %v", r.Backpressure.Level, r.Backpressure.Reasons)
	}
}

// Replica progress cannot release an outside origin (union, not minimum).
func TestUnreleasedOriginKeepsStreamDespiteCurrentReplicas(t *testing.T) {
	in := baseInput()
	in.Releases = nil
	r := Calculate(in)
	wantReclaim(t, r, 1, 0, false)
	if !hasReason(r, CategoryOrigin, false) {
		t.Fatalf("no origin reason: %+v", r.Reasons)
	}
	in.Releases = []Release{{Stream: sO, Through: 6}}
	wantReclaim(t, Calculate(in), 7, 4, false)
}

func TestReleaseBeyondInventoryBlocks(t *testing.T) {
	in := baseInput()
	in.Releases = []Release{{Stream: sO, Through: 13}}
	r := Calculate(in)
	wantReclaim(t, r, 1, 0, true)
	if !hasReason(r, CategoryOrigin, true) {
		t.Fatalf("no unknown origin reason: %+v", r.Reasons)
	}
}

func TestLaggingReplicaKeepsFromItsThrough(t *testing.T) {
	in := baseInput()
	setThrough(&in, lifeR2, 3)
	wantReclaim(t, Calculate(in), 4, 0, false)
	setThrough(&in, lifeR2, 4)
	r := Calculate(in)
	wantReclaim(t, r, 5, 4, false)
	if !hasReason(r, CategoryReplica, false) {
		t.Fatalf("no replica reason: %+v", r.Reasons)
	}
}

func TestMissingReplicaProgressIsUnknownAndBlocks(t *testing.T) {
	cases := map[string]func(*Input){
		"no checkpoint": func(in *Input) { dropCheckpoint(in, lifeR2) },
		"two launches":  func(in *Input) { in.Delivery.Replicas = append(in.Delivery.Replicas, oldR2) },
		"lost": func(in *Input) {
			in.Delivery.Reports = []delivery.Report{{Replica: lifeR2, Stream: sO, Lost: true}}
		},
		"conflict": func(in *Input) {
			in.Delivery.Reports = []delivery.Report{{Replica: lifeR2, Stream: sO, Conflict: true}}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := baseInput()
			mutate(&in)
			r := Calculate(in)
			wantReclaim(t, r, 1, 0, true)
			if !hasReason(r, CategoryReplica, true) {
				t.Fatalf("no unknown replica reason: %+v", r.Reasons)
			}
		})
	}
}

func TestEveryPinCategoryRetains(t *testing.T) {
	for _, c := range append([]Category{CategoryRecovery}, PinCategories...) {
		t.Run(c.String(), func(t *testing.T) {
			in := baseInput()
			pin := Pin{Category: c, Stream: sO, From: 5, ID: "holder"}
			if c == CategoryRecovery {
				in.Holds = holds{pins: []Pin{{Stream: sO, From: 5, ID: "closure"}}}
			} else {
				in.Pins = []Pin{pin}
			}
			r := Calculate(in)
			wantReclaim(t, r, 5, 4, false)
			if !hasReason(r, c, false) {
				t.Fatalf("no %v reason: %+v", c, r.Reasons)
			}
		})
	}
}

func TestUnsurveyedPinCategoryBlocks(t *testing.T) {
	for _, c := range PinCategories {
		t.Run(c.String(), func(t *testing.T) {
			in := baseInput()
			in.Surveyed = slices.DeleteFunc(in.Surveyed, func(x Category) bool { return x == c })
			r := Calculate(in)
			wantReclaim(t, r, 1, 0, true)
			if !hasReason(r, c, true) {
				t.Fatalf("no unknown %v reason: %+v", c, r.Reasons)
			}
		})
	}
}

func TestPinWithoutPositionBlocks(t *testing.T) {
	in := baseInput()
	in.Pins = []Pin{{Category: CategorySnapshot, Stream: sO, ID: "zfs-hold"}}
	r := Calculate(in)
	wantReclaim(t, r, 1, 0, true)
	if !hasReason(r, CategorySnapshot, true) {
		t.Fatalf("no unknown snapshot reason: %+v", r.Reasons)
	}
}

func TestRecoveryHoldsUnknownBlocks(t *testing.T) {
	for name, h := range map[string]RecoveryHolds{"absent": nil, "failed": holds{err: errHolds}} {
		t.Run(name, func(t *testing.T) {
			in := baseInput()
			in.Holds = h
			r := Calculate(in)
			wantReclaim(t, r, 1, 0, true)
			if !hasReason(r, CategoryRecovery, true) {
				t.Fatalf("no unknown recovery reason: %+v", r.Reasons)
			}
		})
	}
}

func TestSafetyWindow(t *testing.T) {
	in := baseInput()
	in.Window = Window{Frames: 4}
	wantReclaim(t, Calculate(in), 13, 8, false) // 8+4 < 13
	in.Window = Window{Frames: 5}
	r := Calculate(in)
	wantReclaim(t, r, 13, 4, false)
	if !hasReason(r, CategoryWindow, false) {
		t.Fatalf("no window reason: %+v", r.Reasons)
	}
	// Segment 5-8 closed 58 minutes before Now: a one-hour age keeps it.
	in.Window = Window{Age: 58*time.Minute + time.Second}
	wantReclaim(t, Calculate(in), 13, 4, false)
	// Deletion is a prefix: a young first segment keeps the older second one.
	in.Window = Window{Age: time.Minute}
	in.Segments[0].ClosedAt = in.Now
	wantReclaim(t, Calculate(in), 13, 0, false)
}

func TestInventoryGapOrOverlapBlocks(t *testing.T) {
	gap := baseInput()
	gap.Segments = slices.Delete(gap.Segments, 1, 2)
	overlap := baseInput()
	overlap.Segments[1].First = 4
	for name, in := range map[string]Input{"gap": gap, "overlap": overlap} {
		t.Run(name, func(t *testing.T) {
			r := Calculate(in)
			if sr := streamFor(t, r, sO); !sr.Blocked || sr.ReclaimThrough != 0 || r.ReclaimableBytes != 0 {
				t.Fatalf("stream %+v", sr)
			}
			if !hasReason(r, CategoryInventory, true) {
				t.Fatalf("no unknown inventory reason: %+v", r.Reasons)
			}
		})
	}
}

func TestReportsOldestBacklogAndCauses(t *testing.T) {
	in := baseInput()
	setThrough(&in, lifeR2, 4)
	in.Delivery.Reports = []delivery.Report{{Replica: lifeR2, Stream: sO, CheckpointBlocked: true}}
	r := Calculate(in)
	sr := streamFor(t, r, sO)
	if sr.Oldest != 5 || sr.OldestAge != 59*time.Minute {
		t.Fatalf("oldest %d age %v", sr.Oldest, sr.OldestAge)
	}
	if r.Oldest == nil || r.Oldest.Stream != sO || r.Oldest.Sequence != 5 || r.Oldest.Age != 59*time.Minute {
		t.Fatalf("overall oldest %+v", r.Oldest)
	}
	backlog := map[record.Launch]int64{}
	for _, b := range r.Backlog {
		backlog[b.Replica] = b.BytesBehind
	}
	if backlog[lifeR2] < 8*frameBytes || backlog[lifeR1] != 0 {
		t.Fatalf("backlog %+v", r.Backlog)
	}
	if len(r.Lag) == 0 {
		t.Fatal("lag vector not reported")
	}
	if !slices.ContainsFunc(r.Reasons, func(x Reason) bool {
		return x.Category == CategoryReplica && x.Replica == lifeR2 && !x.Unknown && x.Detail == "CHECKPOINT_BLOCKED"
	}) {
		t.Fatalf("CHECKPOINT_BLOCKED not reported: %+v", r.Reasons)
	}
}

func TestBackpressure(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Input)
		want   Level
	}{
		{"ample", func(*Input) {}, LevelAdmit},
		{"capacity unknown", func(in *Input) { in.Capacity.Total = 0 }, LevelPause},
		{"used above total", func(in *Input) { in.Capacity.Used = in.Capacity.Total + 1 }, LevelPause},
		{"reserve exhausted", func(in *Input) {
			in.Capacity.Used = in.Capacity.Total - in.Capacity.Reserve - frameBytes + 1
		}, LevelPause},
		{"one record left above reserve", func(in *Input) {
			in.Capacity.Used = in.Capacity.Total - in.Capacity.Reserve - frameBytes
		}, LevelThrottle},
		{"within throttle margin", func(in *Input) {
			in.Capacity.Used = in.Capacity.Total - in.Capacity.Reserve - frameBytes - in.Capacity.ThrottleMargin + 1
		}, LevelThrottle},
		{"queue at high water", func(in *Input) { in.Queues[1].HighWater, in.Queues[1].Bytes = 100, 100 }, LevelThrottle},
		{"queue full", func(in *Input) { in.Queues[1].Bytes = in.Queues[1].Limit }, LevelThrottle},
		{"queue missing", func(in *Input) { in.Queues = in.Queues[:1] }, LevelPause},
		{"queue limit unknown", func(in *Input) { in.Queues[0].Limit = 0 }, LevelPause},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := baseInput()
			c.mutate(&in)
			bp := Calculate(in).Backpressure
			if bp.Level != c.want || (c.want != LevelAdmit && len(bp.Reasons) == 0) {
				t.Fatalf("backpressure %v %v, want %v", bp.Level, bp.Reasons, c.want)
			}
		})
	}
}

func TestInputOrderDoesNotChangeReport(t *testing.T) {
	in := baseInput()
	setThrough(&in, lifeR2, 4)
	in.Pins = []Pin{{Category: CategoryBackup, Stream: sO, From: 7, ID: "b"}, {Category: CategoryHome, Stream: sO, From: 6, ID: "h"}}
	want := Calculate(in)
	rng := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		shuffled := in
		shuffled.Segments = slices.Clone(in.Segments)
		shuffled.Pins = slices.Clone(in.Pins)
		shuffled.Surveyed = slices.Clone(in.Surveyed)
		shuffled.Delivery.Frames = slices.Clone(in.Delivery.Frames)
		rng.Shuffle(len(shuffled.Segments), func(i, j int) {
			shuffled.Segments[i], shuffled.Segments[j] = shuffled.Segments[j], shuffled.Segments[i]
		})
		rng.Shuffle(len(shuffled.Pins), func(i, j int) { shuffled.Pins[i], shuffled.Pins[j] = shuffled.Pins[j], shuffled.Pins[i] })
		rng.Shuffle(len(shuffled.Surveyed), func(i, j int) {
			shuffled.Surveyed[i], shuffled.Surveyed[j] = shuffled.Surveyed[j], shuffled.Surveyed[i]
		})
		rng.Shuffle(len(shuffled.Delivery.Frames), func(i, j int) {
			shuffled.Delivery.Frames[i], shuffled.Delivery.Frames[j] = shuffled.Delivery.Frames[j], shuffled.Delivery.Frames[i]
		})
		if got := Calculate(shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("report depends on input order:\n%+v\n%+v", got, want)
		}
	}
}
