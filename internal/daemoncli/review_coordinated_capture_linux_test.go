//go:build linux

package daemoncli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Check both sets after the second publication. C makes the first and
// last mutations so the second cut must advance A's copy of C.
func TestReviewCoordinatedCaptureEvidence(t *testing.T) {
	e, reader := coordinatedCapture(t)
	root, _, err := e.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(t.Context(), e.auth)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range e.serves {
		if s.node.Client() != nil {
			t.Fatalf("client on node %d", i)
		}
	}
	file := fsapi.ObjectID{Home: root.Image.Root.Home, Allocation: uuidN(211)}
	send := func(node int, intent record.Intent) record.NormalRef {
		t.Helper()
		_, st := sendDeliveredIntent(t, e, node, intent)
		if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
			t.Fatalf("origin %d: %+v", node, st)
		}
		return *st.Grant
	}
	create := send(2, record.Intent{Kind: 1, Arguments: record.Create{Parent: root.Image.Root, Name: "staged", Object: file, Exclusive: true, RequestedMode: 0600}})
	write := send(1, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: []byte("before")}})
	first, _ := captureDelivered(t, e, 0x75)
	e.awaitAdmission(0)
	change := send(2, record.Intent{Kind: 8, Arguments: record.Write{Object: file, Data: []byte("after!")}})
	second, _ := captureDelivered(t, e, 0x76)
	if len(first.Slots) != 2 || first.Slots[0].Grant != create || first.Slots[1].Grant != write ||
		len(second.Slots) != 1 || second.Slots[0].Grant != change || second.Slots[0].Choice.Stream != e.streamOf(2) {
		t.Fatal("the captured slots do not name the grants returned to C, B, then C")
	}
	checkOrderedFloors(t, e.serveCluster, reader)
	reviewCaptureRecords(t, reader, e.set(0x75), first)
	reviewCaptureRecords(t, reader, e.set(0x76), second)
	e.stop()
	reviewPublishedChain(t, e, first, second, file)
}

// A and B have the same CUT and hold acknowledgements. A appends
// RELEASED after the joint decision. B may receive that append later.
func reviewCaptureRecords(t *testing.T, reader *coord.Client, set *evidenceSet, m record.ClosureCheckpoint) {
	t.Helper()
	v := set.auth.Volumes[0]
	o, err := reader.Observe(t.Context(), v.Volume)
	if err != nil || o.Grant == nil || o.Activation == nil || o.Activation.Revision != o.Grant.Revision {
		t.Fatalf("unpaired coordinator records: %+v, %v", o, err)
	}
	h, err := record.NormalAuthorityHash(set.auth)
	a, g := o.Activation.Activation, o.Grant.Grant
	if g.Owner != set.auth.Sequencer.Node || g.Incarnation != set.auth.Sequencer.Incarnation ||
		g.History.Generation != set.auth.RecoveryGeneration || g.History.Configuration != v.Configuration || g.History.Epoch != v.Epoch {
		t.Fatal("coordinator grant differs from the installed history")
	}
	if err != nil || a.Authority != hexHash(h) || a.Sequencer != coord.Launch(set.auth.Sequencer) ||
		a.Partner != coord.Launch(set.auth.OwnerPartner) || m.Authority != h || m.Promise != nil {
		t.Fatalf("unexpected activation or checkpoint authority for set %s: %v", set.id, err)
	}
	digest, err := record.ClosureCheckpointDigest(m)
	left, right := set.records(0), set.records(1)
	if err != nil || left.cutRef != right.cutRef || left.cut.Authority != h || left.cut.Checkpoint == nil ||
		*left.cut.Checkpoint != digest || len(left.cut.Cuts) != 1 || left.cut.Cuts[0] != (record.NormalCut{Volume: v.Volume, Selected: m.Cut}) {
		t.Fatalf("CUT differs from checkpoint for set %s: %v", set.id, err)
	}
	n := len(set.e.allow.Entries)
	if left.released.Previous == nil || *left.released.Previous != left.cutRef ||
		len(left.released.Acks) != n || len(left.acks) != n || !reflect.DeepEqual(left.acks, right.acks) {
		t.Fatalf("incomplete hold or release chain for set %s", set.id)
	}
	if len(left.cut.Floors) != len(m.Sources) {
		t.Fatalf("floor count differs for set %s", set.id)
	}
	for _, source := range m.Sources {
		if !slices.Contains(left.cut.Floors, record.SnapshotFloor{Stream: source.Stream, Floor: source.Anchor}) {
			t.Fatalf("missing source floor for %s", source.Stream.Origin)
		}
	}
}

// Open A's store again after all writers have stopped. Read the old
// manifest through the predecessor the new one actually names.
func reviewPublishedChain(t *testing.T, e *evidenceCluster, first, second record.ClosureCheckpoint, file fsapi.ObjectID) {
	t.Helper()
	root := openRoot(t, filepath.Join(e.configs[0].ControlDir, "normal-journal"))
	store, err := closurestore.Open(t.Context(), root, e.auth.Cluster, e.auth.Closure)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	current, ok, err := store.Current()
	if err != nil || !ok || current.Manifest.Predecessor == nil {
		t.Fatalf("missing chain: %v", err)
	}
	previous, err := store.Checkpoint(t.Context(), *current.Manifest.Predecessor)
	if err != nil {
		t.Fatal(err)
	}
	check := func(cp closurestore.Checkpoint, saved record.ClosureCheckpoint, data string) {
		t.Helper()
		want, err := record.ClosureCheckpointDigest(saved)
		if err != nil || cp.Digest != want {
			t.Fatalf("checkpoint at slot %d changed: %v", saved.Cut.Slot.Serial, err)
		}
		raw, err := store.Get(t.Context(), cp.Manifest.Baseline)
		if err != nil {
			t.Fatal(err)
		}
		checkCaptureBytes(t, cp.Manifest, raw, file, []byte(data))
		reviewCaptureCopies(t, e, cp.Manifest)
	}
	check(previous, first, "before")
	check(current, second, "after!")
}

// Check immutable files from both sides of each transfer through the
// published end. This fixture has no trimming or instance rolls.
func reviewCaptureCopies(t *testing.T, e *evidenceCluster, m record.ClosureCheckpoint) {
	t.Helper()
	disks := &catchUpCluster{serveCluster: e.serveCluster}
	for _, s := range m.Sources {
		node := e.daemonOf(s.Stream.Origin.String())
		if node < 0 || s.Through == 0 || s.Anchor != 1 {
			t.Fatalf("unexpected source %+v", s)
		}
		if node == 0 {
			continue
		}
		for n := uint64(1); n <= s.Through; n++ {
			a, aErr := os.ReadFile(disks.framePath(0, "replica-v3", s.Stream, n))
			b, bErr := os.ReadFile(disks.framePath(node, "origin-v3", s.Stream, n))
			if aErr != nil || bErr != nil || !bytes.Equal(a, b) {
				t.Fatalf("node %d frame %d differs on A: %v, %v", node, n, aErr, bErr)
			}
		}
	}
}
