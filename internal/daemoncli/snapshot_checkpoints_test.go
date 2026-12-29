package daemoncli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// The key all_origin_snapshot_checkpoints (task 9b5): three daemons that only
// their configuration starts. The requests, the promise grants and the hold
// acknowledgements are the test's; TestCoordinated* has the coordinator's grants.

func withSnapshotCheckpoints(c *Config) {
	withRetention(c)
	c.AllOriginSnapshotHolder, c.AllOriginSnapshotCheckpoints = testHolder, true
}

// checkpointingCluster starts three daemons with the key, whose loop looks every
// interval. edit changes the configuration of one of them.
func checkpointingCluster(t *testing.T, interval time.Duration, edit func(i int, c *Config)) *evidenceCluster {
	t.Helper()
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: newServeCluster(t)}, patience: 20 * time.Second}
	e.published = true
	for i := range e.configs {
		withSnapshotCheckpoints(&e.configs[i])
		edit(i, &e.configs[i])
		writeAllOrigin(t, configName(e.configs[i]), e.configs[i])
	}
	e.start(checkpointingOptions(interval))
	e.auth = e.install(0, 1)
	e.awaitAdmission(0)
	e.await("A's barrier service", func() bool { v, _ := e.serves[0].snapshot.current(); return v != nil })
	return e
}

func checkpointingOptions(interval time.Duration) serveOptions {
	opts := retentionServeOptions
	opts.snapshotCheckpoints = func(o *normalnode.CheckpointOptions) { o.Interval = interval }
	return opts
}

// written creates name through node's origin and writes data into it.
func (e *evidenceCluster) written(node int, name string, id byte, data []byte) {
	e.t.Helper()
	root := e.rootObject()
	object := fsapi.ObjectID{Home: root.Home, Allocation: uuidN(id)}
	e.unlessBusy(node, record.Intent{Kind: 1, Arguments: record.Create{Parent: root, Name: name, Object: object, Exclusive: true, RequestedMode: 0600}})
	e.unlessBusy(node, record.Intent{Kind: 8, Arguments: record.Write{Object: object, Data: bytes.Clone(data)}})
}

// unlessBusy sends intent until no capture of the loop answers it BUSY. Such an
// answer is final and had no effect, so the next try is a new operation.
func (e *evidenceCluster) unlessBusy(node int, intent record.Intent) {
	e.t.Helper()
	e.await("a request beside the loop", func() bool {
		_, st := sendDeliveredIntent(e.t, e, node, intent)
		if st.Denied != nil && st.Denied.State == 6 && st.Grant == nil { // BUSY
			return false
		}
		if st.State != origin.Replied || st.NoEffect || st.Grant == nil {
			e.t.Fatalf("node %d, intent %d: %+v", node, intent.Kind, st)
		}
		return true
	})
}

func (e *evidenceCluster) rootObject() fsapi.ObjectID {
	e.t.Helper()
	root, _, err := e.serves[0].roles.Committed.(normalnode.EmptyBaseline).BaselineFor(e.t.Context(), e.auth)
	if err != nil {
		e.t.Fatal(err)
	}
	return root.Image.Root
}

func (e *evidenceCluster) observed() normalnode.CheckpointObservation {
	e.t.Helper()
	o, ok := e.serves[0].node.CheckpointObservation()
	if !ok {
		e.t.Fatal("no producer runs")
	}
	return o
}

// The loop publishes by itself, and what it published is a whole checkpoint of
// all three origins' streams. A second one, and the barrier's, follow it. While
// the barrier is held the current checkpoint stays the set's.
func TestSnapshotCheckpointsFromTheKey(t *testing.T) {
	e := checkpointingCluster(t, 20*time.Millisecond, func(int, *Config) {})
	e.buildAllowlist()
	e.written(1, "from-b", 0xb1, []byte("written by B"))
	e.written(2, "from-c", 0xc1, []byte("written by C"))
	e.await("the loop's checkpoint", func() bool { return e.observed().Published > 0 })
	first, raw, err := closurestore.ReadCurrent(t.Context(), e.serves[0].journal, e.auth.Cluster, e.auth.Closure)
	if err != nil || len(raw) == 0 || len(first.Sources) != 3 || first.Predecessor != nil {
		t.Fatalf("the loop's checkpoint: %d sources, predecessor %v: %v", len(first.Sources), first.Predecessor, err)
	}
	for i := range e.serves { // only A has a producer that finds something to do
		if o, ok := e.serves[i].node.CheckpointObservation(); !ok || i > 0 && o.Published != 0 {
			t.Fatalf("daemon %d: %+v, %v", i, o, ok)
		}
	}

	deliveredEnd(t, e, 1)
	deliveredEnd(t, e, 2)
	set := e.set(0x71)
	e.hold(set.id, e.auth)
	held := e.awaitPhase(set.id, "HELD")
	passes := e.observed().Passes
	e.await("more passes while the barrier is held", func() bool { return e.observed().Passes > passes+5 })
	if got := e.currentDigest(); held.CheckpointSHA256 == nil || got != *held.CheckpointSHA256 {
		t.Fatalf("the current checkpoint is %s, the set's is %v", got, held.CheckpointSHA256)
	}
	for _, entry := range e.allow.Entries {
		if _, err := e.ack(set.id, entry); err != nil {
			t.Fatal(err)
		}
	}
	if st := e.awaitPhase(set.id, "RELEASED"); st.Outcome == nil || *st.Outcome != "CAPTURED" {
		t.Fatalf("capture %+v", st)
	}
	e.awaitAdmission(0)
	e.written(1, "after", 0xb2, []byte("after the barrier"))
	// Before the copies were at A a pass may have failed. That ended.
	e.await("a good pass", func() bool { return e.observed().Err == nil })
}

func (e *evidenceCluster) currentDigest() string {
	e.t.Helper()
	m, _, err := closurestore.ReadCurrent(e.t.Context(), e.serves[0].journal, e.auth.Cluster, e.auth.Closure)
	if err != nil {
		e.t.Fatal(err)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		e.t.Fatal(err)
	}
	return hexHash(d)
}

// A barrier over a volume that nobody wrote is refused before any effect: there is
// no cut to capture, and admission would stay closed until the time for it ends.
func TestSnapshotCheckpointsNothingWritten(t *testing.T) {
	e := checkpointingCluster(t, time.Hour, func(int, *Config) {})
	e.buildAllowlist()
	set := uuidN(0x72)
	if r, err := e.request(0, set, e.auth); err == nil || r.Refusal != barrier.RefuseConflict || !strings.Contains(err.Error(), "nothing is published") {
		t.Fatalf("%+v: %v", r, err)
	}
	if holds := e.serves[0].node.Replication().SnapshotHolds(); len(holds) != 0 {
		t.Fatalf("admission is held by %v", holds)
	}
	e.written(1, "later", 0xb3, []byte("x"))
}

// A checkpoint of an empty view would certify a volume without what the disks
// hold. So after a restart no node takes a new authority over the data, and
// authority-install does not write one.
func TestSnapshotCheckpointsRefuseEarlierData(t *testing.T) {
	e := checkpointingCluster(t, 20*time.Millisecond, func(int, *Config) {})
	e.written(1, "kept", 0xb4, []byte("acknowledged"))
	e.await("the checkpoint", func() bool { return e.observed().Published > 0 })
	deliveredEnd(t, e, 1)
	s := &catchUpCluster{serveCluster: e.serveCluster}
	s.reboot(func(int, string) {})
	var before [3]map[string]string
	for i := range before {
		before[i] = s.journalFiles(i)
	}
	next := e.auth
	next.ManifestVersion++
	for i, c := range s.configs {
		args := []string{"--config", configName(c), "--cluster", next.Cluster.String(), "--authority", writeSource(t, next, nil)}
		if err := runAuthorityInstall(t.Context(), args, io.Discard, io.Discard); !errors.Is(err, normalnode.ErrEarlierData) {
			t.Fatalf("authority-install on daemon %d: %v", i, err)
		}
		if _, err := os.Lstat(c.AllOriginAuthority); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("daemon %d has an authority file: %v", i, err)
		}
	}
	s.start(checkpointingOptions(20 * time.Millisecond))
	s.install(0, 1)
	for i := range s.serves {
		s.refuses(i, "origin-v3")
		if s.serves[i].node.Replication().Installed() {
			t.Fatalf("daemon %d installed an authority over data", i)
		}
	}
	for i := range before {
		if !reflect.DeepEqual(before[i], s.journalFiles(i)) {
			t.Fatalf("daemon %d changed what its disk held", i)
		}
	}
}

// A node without the key says nothing about its disk, so A grants nothing and
// names it.
func TestSnapshotCheckpointsOnTwoNodes(t *testing.T) {
	e := checkpointingCluster(t, 20*time.Millisecond, func(i int, c *Config) {
		if i == 2 {
			c.AllOriginSnapshotCheckpoints = false
		}
	})
	e.await("the report", func() bool {
		log := e.logs[0].String()
		return strings.Contains(log, "BLOCKED(missing-report)") && strings.Contains(log, "all_origin_snapshot_checkpoints")
	})
	root := e.rootObject()
	_, st := sendDeliveredIntent(t, e, 1, record.Intent{Kind: 1, Arguments: record.Create{Parent: root, Name: "early", Exclusive: true, RequestedMode: 0600,
		Object: fsapi.ObjectID{Home: root.Home, Allocation: uuidN(0xb5)}}})
	if st.Grant != nil || st.Denied == nil || st.Denied.Code != uint16(fsapi.Unavailable) {
		t.Fatalf("a request before every node looked: %+v", st)
	}
	if o := e.observed(); o.Published != 0 {
		t.Fatalf("published %+v", o)
	}
}

// Without the key a daemon with the barrier and the copies has no producer, no
// store and no second handle on the journal root.
func TestSnapshotCheckpointsKeyAbsent(t *testing.T) {
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, retentionServeOptions, func(c *Config) { withRetention(c); c.AllOriginSnapshotHolder = testHolder })
	defer closeSolo(t, serve)
	if _, ok := serve.node.CheckpointObservation(); ok || serve.store != nil || serve.roles.ExactRequests {
		t.Fatalf("producer %v, store %v, exact %v without the key", ok, serve.store, serve.roles.ExactRequests)
	}
	names, err := filepath.Glob(filepath.Join(s.configs[0].ControlDir, "normal-journal", "closure*"))
	if err != nil || slices.ContainsFunc(names, func(string) bool { return true }) {
		t.Fatalf("a store without the key: %v %v", names, err)
	}
}

// C stops cleanly between its grant and its result: it ends its write first, so no slot
// stays open. It could never end it later, since no authority takes a disk with data.
func TestSnapshotCheckpointsCleanStopEndsTheWrite(t *testing.T) {
	for range 4 { // a write may also end by itself before the stop
		e := checkpointingCluster(t, time.Hour, func(int, *Config) {})
		e.buildAllowlist()
		e.written(1, "kept", 0xb1, []byte("acknowledged"))
		o, op := e.reviewSubmit(2, "from-c", 0xc1)
		untilGranted(e, o, op)
		e.stopOne(2)
		e.written(1, "next", 0xb2, []byte("C's write had ended"))
	}
}

func untilGranted(e *evidenceCluster, o *origin.Origin, op record.UUID) {
	for end := time.Now().Add(e.patience); time.Now().Before(end); { // the slot is open for a moment only
		if st, _ := o.Status(op); st.Grant != nil {
			return
		}
	}
	e.t.Fatal("no grant")
}

// C loses its sockets for good between its grant and its result, as in a crash. Its slot stays, as no clock proves that
// the write did not happen, but A says who has it, and refuses the others instead of letting
// them wait. No barrier gets a cut then.
func TestSnapshotCheckpointsHolderStopsForGood(t *testing.T) {
	for range 5 { // until C stops inside a write
		e := checkpointingCluster(t, time.Hour, func(int, *Config) {})
		e.buildAllowlist()
		e.written(1, "kept", 0xb1, []byte("acknowledged"))
		o, op := e.reviewSubmit(2, "from-c", 0xc1)
		untilGranted(e, o, op)
		if err := e.serves[2].node.Transport().Close(); err != nil {
			t.Fatal(err)
		}
		e.stopOne(2)
		time.Sleep(6 * time.Second) // longer than slotHolderWait and one look
		err := e.serves[0].node.Replication().SlotWait()
		if err == nil {
			e.written(1, "next", 0xb2, []byte("C's write had ended"))
			continue
		}
		if !strings.Contains(err.Error(), "WAITING(slot-holder)") || !strings.Contains(err.Error(), e.configs[2].NodeID) {
			t.Fatal(err)
		}
		b, op := e.reviewSubmit(1, "other", 0xb3)
		if st, err := e.reviewEnd(b, op, 5*time.Second); err != nil || st.Denied == nil || st.Grant != nil {
			t.Fatalf("B's write behind it: %+v, %v", st, err)
		}
		if phase := e.reviewHeld(0x76, 3*time.Second); phase == "HELD" {
			t.Fatal("a barrier passed an open slot")
		}
		return
	}
	t.Fatal("C never stopped inside a write")
}
