//go:build linux

package daemoncli

import (
	"fmt"
	"io"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

func orderedConnection(t *testing.T, m *coord.Memory, as coord.Capability) *coord.Client {
	t.Helper()
	c, err := m.Connect(as)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.Client
}

// The predecessor and manifest are fixture digests. The coordinator computes
// the grant, including the new configuration and both counters.
func registerOrdered(t *testing.T, s *serveCluster, m *coord.Memory) record.NormalAuthority {
	t.Helper()
	revision := livePolicy(t, orderedConnection(t, m, coord.Operator), s)
	var launches [3]record.Launch
	for i, srv := range s.serves {
		id := srv.node.Identity()
		launches[i] = record.Launch{Node: id.Node, Incarnation: id.Incarnation}
	}
	auth := activateOrdered(t, orderedConnection(t, m, coord.Controller), revision, launches)
	source := writeSource(t, auth, nil)
	for _, cfg := range s.configs {
		args := []string{"--config", configName(cfg), "--cluster", auth.Cluster.String(), "--authority", source}
		if err := runAuthorityInstall(t.Context(), args, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	return auth
}

// activateOrdered makes the authority of the launches A, B and C and has the
// coordinator activate it.
func activateOrdered(t *testing.T, ctl *coord.Client, revision int64, launches [3]record.Launch) record.NormalAuthority {
	t.Helper()
	a, b, c := launches[0], launches[1], launches[2]
	ids := sortedIDs(a.Node, b.Node, c.Node)
	members := []coord.MemberRevision{{Volume: uuidN(7)}}
	pred := record.Hash{1}
	r, err := ctl.Reserve(t.Context(), coord.ReserveRequest{Attempt: uuidN(51), Controller: coord.Launch(a),
		Trigger: coord.TriggerSequencer, Members: members, Predecessors: []string{hexHash(pred)}, PolicyRevision: revision})
	if err != nil {
		t.Fatal(err)
	}
	h := r.Attempt.Reserved[0].History
	auth := record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: h.Generation,
		Closure: uuidN(12), ManifestVersion: 1, Admitted: ids, Sequencer: a, OwnerPartner: b, FenceLineage: []record.Hash{pred},
		Volumes: []record.NormalVolume{{Volume: uuidN(7), Generation: uuidN(14), Configuration: h.Configuration, Epoch: h.Epoch, Replicas: ids}}}
	digest, err := record.NormalAuthorityHash(auth)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ctl.Activate(t.Context(), coord.ActivateRequest{Attempt: r.Attempt.Attempt, Authority: hexHash(digest),
		Manifest: hexHash(record.Hash{2}), Sequencer: coord.Launch(a), Partner: coord.Launch(b), Activations: members})
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func checkOrderedFloors(t *testing.T, s *serveCluster, reader *coord.Client) {
	t.Helper()
	l := promise.Lineage{Cluster: uuidN(1), Generation: uuidN(11), Volume: uuidN(7)}
	grant, err := reader.GetGrant(t.Context(), l.Volume)
	if err != nil {
		t.Fatal(err)
	}
	g := grant.Grant
	want := promise.Counter{Lineage: l, Configuration: g.History.Configuration, Epoch: g.History.Epoch, Term: g.History.CoordinatorTerm,
		GrantRevision: uint64(grant.Revision), PolicyRevision: uint64(g.PolicyRevision)}
	for i, srv := range s.serves[:len(s.admitted())] {
		f, err := srv.node.Promises().Floor(l)
		if err != nil || f.Counter == nil || *f.Counter != want {
			t.Fatalf("member %d floor %+v, want %+v: %v", i, f.Counter, want, err)
		}
	}
}

func coordinatedMembers(t *testing.T, requests bool) (*serveCluster, *coord.Memory, serveOptions, record.NormalAuthority) {
	t.Helper()
	return coordinatedMembersWith(t, requests, func(*Config) {})
}

func coordinatedMembersWith(t *testing.T, requests bool, edit func(*Config)) (*serveCluster, *coord.Memory, serveOptions, record.NormalAuthority) {
	t.Helper()
	return coordinatedAs(t, requests, edit, registerOrdered)
}

func coordinatedBy(t *testing.T, requests bool, register func(*testing.T, *serveCluster, *coord.Memory) record.NormalAuthority) (*serveCluster, *coord.Memory, serveOptions, record.NormalAuthority) {
	t.Helper()
	return coordinatedAs(t, requests, func(*Config) {}, register)
}

// testOrderedOptions changes the options of a node's first start.
var testOrderedOptions func(m int, o *serveOptions)

func coordinatedAs(t *testing.T, requests bool, edit func(*Config), register func(*testing.T, *serveCluster, *coord.Memory) record.NormalAuthority) (*serveCluster, *coord.Memory, serveOptions, record.NormalAuthority) {
	t.Helper()
	s := newServeCluster(t)
	m, err := coord.NewMemory(uuidN(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stop)
	o := defaultServeOptions
	o.orderedRequests = requests
	o.tick, o.timeout = 20*time.Millisecond, 4*time.Second
	o.restartPort = freePort(t)
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", 7) }
	for i, c := range s.configs {
		restartKeys(&c)
		c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
		edit(&c)
		s.configs[i] = c
		writeAllOrigin(t, configName(c), c)
		d := orderedConnection(t, m, coord.Daemon)
		o.grants, o.activations, o.formationDir = d, d, freshFormationDir(t)
		o := o
		if testOrderedOptions != nil {
			testOrderedOptions(i, &o)
		}
		s.startOne(i, o)
	}
	a := register(t, s, m)
	carryOrderedRecords(t, s, "attestation")
	carryOrderedRecords(t, s, "receipt")
	s.await("coordinated formation", s.allReady)
	o.orderedRequests, o.formationDir = false, ""
	return s, m, o, a
}

// No separate activation or missing-grant fixture. C reconnects to the
// coordinator through a fresh daemon connection after its modeled reboot.
func TestOrderedFormationCoordinator(t *testing.T) {
	s, m, o, a := coordinatedMembers(t, false)
	checkOrderedGrant(t, s, orderedConnection(t, m, coord.Daemon), a)
	d := orderedConnection(t, m, coord.Daemon)
	checkOrderedFloors(t, s, d)
	old := s.serves[2].node.Identity()
	s.stopOne(2)
	r := s.serves[0].node.Replication()
	s.await("C drained", func() bool { _, ok := r.SessionWith(old.Node); return !ok })
	o.grants, o.activations, o.restart, o.formationDir = d, d, true, ""
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", 8) }
	s.startOne(2, o)
	st, known := s.serves[2].node.Readiness().Status(a.Closure)
	if !known || st.Phase != recovery.Serving {
		t.Fatalf("restart %+v: %s", st, s.logs[2].String())
	}
	s.await("coordinated rejoin", s.allReady)
	next := s.serves[2].node.Identity()
	pin, ok := r.Authorizer().Expected(old.Node)
	_, connected := r.SessionWith(old.Node)
	if !ok || !connected || next.Node != old.Node || old.Incarnation == next.Incarnation || pin.Incarnation != next.Incarnation {
		t.Fatalf("C did not rejoin A under the successor pin: old %+v, next %+v, pin %+v", old, next, pin)
	}
	checkOrderedFloors(t, s, d)
}
