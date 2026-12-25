package metrics

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/placement/count"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/retention"
)

var update = flag.Bool("update", false, "rewrite golden files")

func uid(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func hashOf(b byte) record.Hash {
	var h record.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

var (
	volume    = uid(0x01)
	otherVol  = uid(0x02)
	nodeA     = uid(0x41)
	nodeB     = uid(0x42)
	nodeC     = uid(0x43)
	launchA   = record.Launch{Node: nodeA, Incarnation: uid(0x51)}
	launchB   = record.Launch{Node: nodeB, Incarnation: uid(0x52)}
	launchB2  = record.Launch{Node: nodeB, Incarnation: uid(0x62)}
	launchC   = record.Launch{Node: nodeC, Incarnation: uid(0x53)}
	authority = hashOf(0xa1)
)

func stream(origin record.UUID, journal byte) record.OriginStream {
	return record.OriginStream{Cluster: uid(0x09), Volume: volume, Generation: uid(0x0a), Configuration: uid(0x0b),
		Epoch: 1, Origin: origin, Journal: uid(journal)}
}

func cut(serial uint64, auth record.Hash, seq record.Launch) *record.SelectedRef {
	return &record.SelectedRef{Slot: record.OrderedSlot{Authority: auth, Sequencer: seq, Serial: serial}}
}

// fullInput exercises every collector once.
func fullInput() VolumeInput {
	snap, phase, operation, frontend := 3*time.Second, 90*time.Second, 2*time.Second, true
	confirm, room := 2, 12
	used, disk, history, age := uint64(5000), uint64(12288), uint64(66048), uint64(17)
	pref := nodeA
	return VolumeInput{
		Volume:      volume,
		Origins:     []record.UUID{nodeA, nodeB, nodeC},
		Build:       BuildInfo{Version: "v0.0.0-test", GoVersion: "go1.26.0"},
		Admin:       &admin.Status{Volumes: []admin.VolumeStatus{{VolumeID: volume.String(), NormalPublication: false, History: historyInput()}}},
		SnapshotAge: &snap, OperationAge: &operation, FrontendServing: &frontend, ServingAdmitted: true,
		Recovery:     &recovery.Status{Closure: uid(0x07), Phase: recovery.Serving, Hold: recovery.Running, RecoveryReady: true},
		PhaseAge:     &phase,
		Usage:        admin.Usage{UsedBytes: &used, DiskBytes: &disk, HistoryDiskBytes: &history, DiskAgeSeconds: &age},
		Frontier:     fullFrontier(),
		Retention:    fullRetention(),
		JournalsLeft: &JournalsLeft{Streams: 4000, CheckpointRoom: &room},
		Placement: &PlacementSource{
			Requests: []RequestTotal{
				{Origin: nodeA, Kind: KindRead, Total: 40}, {Origin: nodeA, Kind: KindMutation, Total: 7},
			},
			Round:         &count.Round{Complete: false, Counts: []count.HostCount{{Node: nodeA, Requests: 12}, {Node: nodeB}}, Causes: map[record.UUID]count.Cause{nodeB: count.CauseMissing}},
			Window:        []count.Summary{summaryFrom(launchA, 5, 7)},
			Incomplete:    map[IncompleteReason]uint64{IncompleteLateReport: 2},
			Rejected:      map[RejectReason]uint64{RejectReplayed: 1},
			Dedup:         &Dedup{Entries: 12, Limit: count.IdentityCredit},
			Confirmations: &confirm,
			Preferred:     &pref,
		},
	}
}

func summaryFrom(l record.Launch, n ...uint32) count.Summary {
	s := count.Summary{Header: record.ControlHeader{Sender: l}, Continuity: count.Complete}
	for i, v := range n {
		s.Buckets = append(s.Buckets, count.Bucket{ID: uint64(i + 1), Volumes: []count.VolumeCount{{Volume: volume, Requests: v}, {Volume: otherVol, Requests: 100}}})
	}
	return s
}

func fullFrontier() *FrontierSource {
	sA, sB := stream(nodeA, 0x71), stream(nodeB, 0x72)
	return &FrontierSource{
		Authority: authority, Sequencer: launchA, AuthorityChanges: 1,
		Open: []record.OriginStream{sA, sB},
		Records: []record.NormalFrontier{
			{Stream: sA, Received: 120, Durable: 100, Selected: cut(50, authority, launchA), Visible: cut(48, authority, launchA),
				Installed: cut(40, authority, launchA), Checkpoint: cut(30, authority, launchA),
				Sources:     []record.SourceCoverage{{Stream: sA, Holder: launchB, Through: 90}, {Stream: sA, Holder: launchC, Through: 80}},
				Acceptances: []record.NormalRef{{Stream: sA, Sequence: 3}}},
			{Stream: sB, Received: 9, Durable: 9, Selected: cut(52, authority, launchA), Visible: cut(49, authority, launchA),
				Installed: nil, Checkpoint: cut(31, hashOf(0xb2), launchA),
				Sources:     []record.SourceCoverage{{Stream: sB, Holder: launchA, Through: 9}},
				Acceptances: []record.NormalRef{{Stream: sA, Sequence: 3}, {Stream: sB, Sequence: 4}}},
		},
	}
}

func fullRetention() *RetentionSource {
	sA, sA2, sB := stream(nodeA, 0x71), stream(nodeA, 0x73), stream(nodeB, 0x72)
	return &RetentionSource{
		Input: retention.Input{
			Pins:     []retention.Pin{{Category: retention.CategoryTransfer, Stream: sA, From: 3, ID: "t1"}},
			Surveyed: []retention.Category{retention.CategoryTransfer, retention.CategorySnapshot},
			Capacity: retention.Capacity{Total: 1000, Used: 400, Reserve: 100, MaxRecord: 10, ThrottleMargin: 50},
			Queues:   []retention.Queue{{Replica: launchB, Bytes: 64, Limit: 1024}, {Replica: launchC, Bytes: 0, Limit: 1024}},
			Delivery: delivery.Input{Survey: &delivery.Survey{}},
		},
		Report: retention.Report{
			Streams: []retention.StreamReport{
				{Stream: sA, Oldest: 5, OldestAge: time.Hour, RetainedBytes: 300, ReclaimableBytes: 20},
				{Stream: sA2, Oldest: 2, OldestAge: 2 * time.Hour, RetainedBytes: 50, Blocked: true},
				{Stream: sB, Oldest: 0, RetainedBytes: 0},
			},
			Lag: []delivery.Lag{
				{Replica: launchB, Stream: sA, FramesBehind: 4, BytesBehind: 400, State: delivery.StateBehind},
				{Replica: launchB, Stream: sA2, FramesBehind: 1, BytesBehind: 10, State: delivery.StateBehind, Causes: []delivery.Cause{delivery.CauseCheckpointBlocked}},
				{Replica: launchC, Stream: sA, State: delivery.StateCurrent},
				{Replica: launchC, Stream: sB, FramesBehind: 3, State: delivery.StateUnknown},
			},
			Backlog:      []retention.ReplicaBacklog{{Replica: launchB, BytesBehind: 410}, {Replica: launchB2, BytesBehind: 5}},
			Reasons:      []retention.Reason{{Category: retention.CategoryReplica, Keep: 3}, {Category: retention.CategoryReplica, Keep: 4}, {Category: retention.CategoryRecovery, Unknown: true}},
			Backpressure: retention.Backpressure{Level: retention.LevelThrottle, Reasons: []string{"free text"}},
		},
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s differs from golden:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// series returns the exposition's sample lines with the given prefix.
func series(text []byte, prefix string) []string {
	var out []string
	for _, l := range strings.Split(string(text), "\n") {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return out
}

func mustExpose(t *testing.T, in VolumeInput, d *Drops, cfg Config) []byte {
	t.Helper()
	b, err := Exposition(in, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
