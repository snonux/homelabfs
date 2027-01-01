package daemoncli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// noGrants answers that no volume has a grant: every startup floor completes.
type noGrants struct{}

func (noGrants) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	return coord.Allocation{}, coord.ErrNotFound
}

func withRetention(c *Config) {
	c.AllOriginPromises, c.AllOriginPromiseGeneration, c.AllOriginAdmin, c.AllOriginRetention = true, uuidN(11).String(), true, true
}

var retentionServeOptions = serveOptions{timeout: 20 * time.Second, tick: 20 * time.Millisecond, maxBackoff: 200 * time.Millisecond, grants: noGrants{},
	journals: segment.OriginLimits{Instance: segment.Limits{Segments: 512, Bytes: 8 << 20}}}

// catchUpCluster is three daemons with all_origin_retention on.
type catchUpCluster struct {
	*serveCluster
	auth record.NormalAuthority
	// behindInstall is called once the authority is on each disk, before anybody is waited for.
	behindInstall func()
}

func newCatchUpCluster(t *testing.T) *catchUpCluster { return newCatchUpClusterOf(t, 3) }

func newCatchUpClusterOf(t *testing.T, n int) *catchUpCluster {
	t.Helper()
	s := &catchUpCluster{serveCluster: newServeClusterOf(t, n)}
	for m := range s.configs {
		withRetention(&s.configs[m])
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
		s.born(m)
	}
	return s
}

// born gives node m's journal root its birth record, as the first start on a new root does
// (birth.go). The fixtures of these tests write journals before a daemon runs, and without the
// record no disk is in a repair. TestCl5TheFirstStartMakesTheBirthRecord asks the start itself.
func (s *catchUpCluster) born(m int) {
	s.t.Helper()
	root := filepath.Join(s.configs[m].ControlDir, "normal-journal")
	node, err := fsapi.ParseUUID(s.configs[m].NodeID)
	if err == nil {
		err = os.MkdirAll(root, 0o700)
	}
	if err == nil {
		err = giveBirth(root, uuidN(1), node)
	}
	if err != nil {
		s.t.Fatal(err)
	}
}

// run starts the daemons and installs an authority over them; daemon 0 is A.
func (s *catchUpCluster) run(opts serveOptions) {
	s.t.Helper()
	s.start(opts)
	s.auth = s.install(0, 1)
	s.await("three daemons READY", s.allReady)
	// With the client path A grants only once every node had a session with it.
	s.await("the first write", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	s.secondDisk()
}

// secondDisk waits until a node without a copy may write: it needs a session with B or C too.
func (s *catchUpCluster) secondDisk() {
	s.t.Helper()
	for m := s.copies; m < len(s.serves); m++ {
		s.await("a session of D with B", func() bool { return s.serves[m].node.Replication().SessionReady(s.session(m, 1)) })
	}
}

// restart stops every daemon and runs new lifetimes under a new authority.
func (s *catchUpCluster) restart(opts serveOptions) {
	s.t.Helper()
	s.stop()
	for _, c := range s.configs {
		if err := os.Remove(c.AllOriginAuthority); err != nil {
			s.t.Fatal(err)
		}
	}
	s.run(opts)
}

func (s *catchUpCluster) stream(m int, journal record.UUID) record.OriginStream {
	node, err := fsapi.ParseUUID(s.configs[m].NodeID)
	if err != nil {
		s.t.Fatal(err)
	}
	return record.OriginStream{Cluster: uuidN(1), Volume: uuidN(7), Generation: uuidN(14), Configuration: uuidN(15), Epoch: 1, Origin: node, Journal: journal}
}

// own is daemon m's current own stream.
func (s *catchUpCluster) own(m int) record.OriginStream {
	return s.stream(m, s.serves[m].roles.Journal)
}

// append writes k owed frames into daemon m's own stream beside its roles.
func (s *catchUpCluster) append(m, k int) {
	s.t.Helper()
	j, err := s.serves[m].roles.Journals.(*normalnode.SharedJournals).Journal(s.t.Context(), s.own(m))
	if err != nil {
		s.t.Fatal(err)
	}
	id := s.serves[m].node.Identity()
	for range k {
		if err := j.Exclusive(s.t.Context(), func() error { return appendFrame(s.t.Context(), j, id.Incarnation) }); err != nil {
			s.t.Fatal(err)
		}
	}
}

func appendFrame(ctx context.Context, j *normalnode.SharedJournal, incarnation record.UUID) error {
	n := j.Next()
	r := record.NormalRecord{Stream: j.Stream(), Sequence: n, Operation: uuidN(byte(100 + n)), Creator: record.Launch{Node: j.Stream().Origin, Incarnation: incarnation},
		Payload: record.OriginOpen{Segment: uuidN(70), MaximumBytes: 1024}}
	if n > 1 {
		r.Payload = record.OriginSeal{Segment: uuidN(70), First: n - 1, Last: n - 1, Bytes: 1, SHA256: record.Hash{1}}
	}
	raw, err := record.EncodeNormal(r)
	if err != nil {
		return err
	}
	_, err = j.Append(ctx, raw)
	return err
}

// writeEarlier leaves frames frames of an earlier lifetime of daemon m on its
// disk. The daemon must be stopped.
func (s *catchUpCluster) writeEarlier(m int, journal record.UUID, frames int) record.OriginStream {
	s.t.Helper()
	disk := s.disk(m)
	defer func() { _ = disk.Close() }()
	stream := s.stream(m, journal)
	j, err := normalnode.NewSharedJournals(disk, retentionServeOptions.journals).Journal(s.t.Context(), stream)
	if err != nil {
		s.t.Fatal(err)
	}
	for range frames {
		if err := appendFrame(s.t.Context(), j, uuidN(99)); err != nil {
			s.t.Fatal(err)
		}
	}
	return stream
}

func (s *catchUpCluster) disk(m int) *vfs.OS {
	s.t.Helper()
	disk, err := openJournalRoot(s.t.Context(), filepath.Join(s.configs[m].ControlDir, "normal-journal"))
	if err != nil {
		s.t.Fatal(err)
	}
	return disk
}

// converged waits until every daemon's last pass owes nothing and lists stream
// CURRENT at both replicas through frame through.
func (s *catchUpCluster) converged(m int, stream record.OriginStream, through uint64) {
	s.t.Helper()
	var o normalnode.DeliveryObservation
	others := s.copies // with a copy, beside m
	if m < s.copies {
		others--
	}
	defer func() {
		if s.t.Failed() {
			s.t.Logf("daemon %d: %+v", m, o)
		}
	}()
	s.await("convergence", func() bool {
		var ok bool
		o, ok = s.serves[m].catchUp.DeliveryObservation()
		if o.Stopped != nil {
			s.t.Fatalf("daemon %d stopped delivering: %v", m, o.Stopped)
		}
		n := 0
		for _, l := range o.Lag {
			if l.Stream == stream && l.Through >= through {
				n++
			}
		}
		return ok && o.Converged && n == others
	})
}

// Three daemons deliver their own streams to each other, those of an earlier
// lifetime included, and go on after all of them restarted.
func TestRetentionServeThreeDaemonsConverge(t *testing.T) {
	s := newCatchUpCluster(t)
	var earlier [3]record.OriginStream
	for m := range earlier {
		earlier[m] = s.writeEarlier(m, uuidN(byte(200+m)), 5+m)
	}
	s.run(retentionServeOptions)
	first := [3]record.OriginStream{}
	for m := range s.serves {
		s.append(m, 20)
		first[m] = s.own(m)
	}
	for m := range s.serves {
		s.converged(m, first[m], 20)
		s.converged(m, earlier[m], uint64(5+m))
	}
	s.restart(retentionServeOptions)
	for m := range s.serves {
		s.append(m, 3)
		s.converged(m, s.own(m), 3)
		s.converged(m, first[m], 20)
		s.converged(m, earlier[m], uint64(5+m))
	}
}

// A daemon that is down while the others write gets the frames in its next
// lifetime.
func TestRetentionServeCatchesUpAfterDowntime(t *testing.T) {
	s := newCatchUpCluster(t)
	s.run(retentionServeOptions)
	s.append(0, 1)
	s.converged(0, s.own(0), 1)
	s.stopOne(2)
	s.append(0, 30)
	s.append(1, 30)
	a, b := s.own(0), s.own(1)
	s.await("B's copy of A's frames", func() bool {
		o, _ := s.serves[0].catchUp.DeliveryObservation()
		for _, l := range o.Lag {
			if l.Stream == a && l.Replica.Node == b.Origin && l.Through >= 30 {
				return !o.Converged
			}
		}
		return false
	})
	s.restart(retentionServeOptions)
	s.converged(0, a, 30)
	s.converged(1, b, 30)
}

// files lists what daemon m has in its journal directory.
func (s *catchUpCluster) files(m int) map[string]bool {
	s.t.Helper()
	out := map[string]bool{}
	root := filepath.Join(s.configs[m].ControlDir, "normal-journal")
	err := filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		// A spool file is renamed to its frame.
		if err == nil && !d.IsDir() && !strings.Contains(name, segment.OriginSpool) {
			out[name] = true
		}
		return err
	})
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

func (s *catchUpCluster) keptAll(m int, before map[string]bool) {
	s.t.Helper()
	now := s.files(m)
	for name := range before {
		if !now[name] {
			s.t.Fatalf("daemon %d lost %s", m, name)
		}
	}
}

// lagOf asks daemon m for its replication-lag.
func (s *catchUpCluster) lagOf(m int) (admin.Response, error) {
	s.t.Helper()
	return admin.Call(s.t.Context(), filepath.Join(s.configs[m].ControlDir, serveAdminSocket), admin.Request{Version: 1, Operation: "replication-lag"})
}

// retention is what the admin socket of daemon m answers.
func (s *catchUpCluster) retention(m int) admin.Retention {
	s.t.Helper()
	response, err := s.lagOf(m)
	// A daemon is READY a moment before its catch-up has the authority; until then the socket
	// says "unavailable" (AdminReplicationLag).
	s.await("the status", func() bool {
		if response.Error == "replication lag unavailable" {
			response, err = s.lagOf(m)
		}
		return response.Error != "replication lag unavailable"
	})
	if err != nil || response.ReplicationLag == nil || response.ReplicationLag.Retention == nil {
		s.t.Fatalf("daemon %d: %+v %v", m, response, err)
	}
	return *response.ReplicationLag.Retention
}

// sealedFrames fill one instance of retentionServeOptions and begin a second.
const sealedFrames = 600

// slowTick keeps the replicas, which write nothing else, far below the 64
// checkpoints that one of their instances takes, however slow the machine is.
const slowTick = 200 * time.Millisecond

// The key alone unlinks nothing, says why, and prepares no trim: the daemon has
// no lease holder. A restart keeps the files too.
func TestRetentionServeKeyAloneKeepsEverything(t *testing.T) {
	opts := retentionServeOptions
	opts.tick = slowTick
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(0, uuidN(200), sealedFrames)
	s.run(opts)
	s.converged(0, earlier, sealedFrames)
	before := [3]map[string]bool{}
	for m := range before {
		before[m] = s.files(m)
		r := s.retention(m)
		if len(r.Refused) != 1 || !strings.Contains(r.Refused[0], "no lease holder") || len(r.Streams) != 0 {
			t.Fatalf("daemon %d: %+v", m, r)
		}
	}
	s.restart(opts)
	for m := range before {
		s.keptAll(m, before[m])
		if _, err := os.Lstat(filepath.Join(s.configs[m].ControlDir, "normal-journal", "origin-reclaim-v3")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("daemon %d prepared a trim: %v", m, err)
		}
	}
}

// refusingLeases is a lease holder that cannot survey.
type refusingLeases struct{ asked atomic.Int64 }

var errNoSurvey = errors.New("no survey")

func (l *refusingLeases) Acquire(context.Context, record.UUID) (normalnode.RetentionLease, error) {
	l.asked.Add(1)
	return nil, errNoSurvey
}

// With a lease holder the daemon's loop runs passes over all its streams; one
// that refuses keeps every file, and the admin socket names the refusal.
func TestRetentionServeRefusedLease(t *testing.T) {
	leases := &refusingLeases{}
	opts := retentionServeOptions
	opts.tick = slowTick
	opts.retention = &normalnode.CatchUpRetention{Leases: leases, Interval: 20 * time.Millisecond}
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(0, uuidN(200), sealedFrames)
	s.run(opts)
	s.converged(0, earlier, sealedFrames)
	before := s.files(1)
	asked := leases.asked.Load()
	s.await("more passes", func() bool { return leases.asked.Load() > asked+20 })
	s.keptAll(1, before)
	r := s.retention(1)
	if len(r.Refused) != 0 || len(r.Streams) < 2 {
		t.Fatalf("retention: %+v", r)
	}
	for _, o := range r.Streams {
		if o.Trims != 0 || !strings.Contains(o.Error, errNoSurvey.Error()) {
			t.Fatalf("stream: %+v", o)
		}
	}
}

// The admin socket says whether the disk of the journals has room for an archive, as that disk
// answers. How full it is depends on the machine.
func TestRetentionServeTellsTheArchiveRoom(t *testing.T) {
	opts := retentionServeOptions
	opts.tick = slowTick
	s := newCatchUpCluster(t)
	s.run(opts)
	var got *admin.ArchiveRoom
	s.await("the free space", func() bool { got = s.retention(1).Archive; return got != nil })
	if got.Total == 0 || got.Limit < min(got.Total/10, 16<<30) || got.Limit < 32<<20 || got.Error != "" || (got.State == "FULL") != (got.Free < got.Limit) {
		t.Errorf("%+v", *got)
	}
}
