package daemoncli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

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
}

func newCatchUpCluster(t *testing.T) *catchUpCluster {
	t.Helper()
	s := &catchUpCluster{serveCluster: newServeCluster(t)}
	for m := range s.configs {
		withRetention(&s.configs[m])
		writeAllOrigin(t, configName(s.configs[m]), s.configs[m])
	}
	return s
}

// run starts the daemons and installs an authority over them; daemon 0 is A.
func (s *catchUpCluster) run(opts serveOptions) {
	s.t.Helper()
	s.start(opts)
	s.auth = s.install(0, 1)
	s.await("three daemons READY", s.allReady)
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
		return ok && o.Converged && n == 2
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
