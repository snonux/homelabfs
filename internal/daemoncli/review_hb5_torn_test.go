package daemoncli

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of hb5-torn-earlier (REVIEW-hb5-torn.md on hb5-review-torn). A test that is
// red names its finding; it is green once that is cured.

// reviewTorn runs three daemons over an earlier journal of daemon 1 with 5 frames, stops
// them, and leaves half of frame 6. It returns the whole frame too.
func reviewTorn(t *testing.T) (*catchUpCluster, record.OriginStream, []byte) {
	t.Helper()
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.stop()
	raw := nextFrame(t, earlier, 6)
	s.tear(1, earlier, 6, raw, len(raw)-20)
	return s, earlier, raw
}

func (s *catchUpCluster) witnesses(stream record.OriginStream, n uint64) (args []string) {
	s.t.Helper()
	for _, m := range []int{0, 2} {
		file, w := s.witness(m, stream, n)
		if !w.Disk.Clear() {
			s.t.Fatalf("daemon %d names frame %d: %+v", m, n, w)
		}
		args = append(args, "--witness", file)
	}
	return args
}

func (s *catchUpCluster) dryRun(args []string) string {
	s.t.Helper()
	out, err := s.command(1, "journal-repair-tail", args...)
	digest := confirmPattern.FindStringSubmatch(out)
	if err != nil || digest == nil {
		s.t.Fatalf("the dry run: %v\n%s", err, out)
	}
	return digest[1]
}

func (s *catchUpCluster) hasFrame(m int, stream record.OriginStream, n uint64) bool {
	_, err := os.Stat(s.framePath(m, "replica-v3", stream, n))
	return err == nil
}

// Claim e: the witnesses are made, then replication runs again although it should not, and
// both other nodes get frame 6. The old witnesses must not count any more.
func TestReviewHb5StaleWitness(t *testing.T) {
	s, earlier, raw := reviewTorn(t)
	args := s.witnesses(earlier, 6)
	s.dryRun(args)

	s.tear(1, earlier, 6, raw, len(raw)) // the disk gives the whole frame again
	s.restart(retentionServeOptions)
	s.await("frame 6 on both other nodes", func() bool { return s.hasFrame(0, earlier, 6) && s.hasFrame(2, earlier, 6) })
	s.stopOne(1)
	s.stop()
	s.tear(1, earlier, 6, raw, len(raw)-20)

	out, err := s.command(1, "journal-repair-tail", args...)
	digest := confirmPattern.FindStringSubmatch(out)
	if digest == nil {
		if strings.Contains(fmt.Sprint(err), "node "+s.configs[1].NodeID) {
			t.Skipf("this time a confirmation of the others had come back to the origin's own disk, which refuses: %v", err)
		}
		return
	}
	out, err = s.command(1, "journal-repair-tail", append(args, "--confirm", digest[1])...)
	t.Errorf("the stale witnesses were taken (%v), and frame 6 is set aside while nodes 0 and 2 have it: %v, %v\n%s", err, s.hasFrame(0, earlier, 6), s.hasFrame(2, earlier, 6), out)
}

// The origin's own disk knows how far each other node confirmed the journal. A witness
// that has less comes from a disk that was emptied, replaced or set back.
func TestReviewHb5WitnessOfAnEmptiedDisk(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	other := s.own(2)
	s.append(2, 1) // so that its journal is delivered, with its word on the other one
	s.await("daemon 2's word on the origin's disk", func() bool {
		for n := uint64(1); s.hasFrame(1, other, n); n++ {
			raw, err := os.ReadFile(s.framePath(1, "replica-v3", other, n))
			if err != nil {
				return false
			}
			r, err := record.DecodeNormal(raw)
			if f, ok := r.Payload.(record.NormalFrontier); err == nil && ok && f.Stream == earlier && f.Durable == 5 {
				return true
			}
		}
		return false
	})
	s.stop()
	raw := nextFrame(t, earlier, 6)
	s.tear(1, earlier, 6, raw, 150)
	emptied(t, filepath.Join(s.configs[2].ControlDir, "normal-journal"), "origin-v3", "replica-v3")
	args := s.witnesses(earlier, 6)
	if out, err := s.command(1, "journal-repair-tail", args...); err == nil {
		t.Errorf("daemon 2 confirmed frame 5 and its witness has nothing; the plan is made all the same:\n%s", out)
	}
}

// A node that is no more in the cluster file, and whose journals lie on the origin's disk,
// had the volume. It must be asked too.
func TestReviewHb5ReplacedNodeIsAsked(t *testing.T) {
	s := newCatchUpCluster(t)
	earlier := s.writeEarlier(1, uuidN(201), 5)
	s.run(retentionServeOptions)
	s.converged(1, earlier, 5)
	other := s.own(2)
	s.await("a journal of daemon 2 on the origin's disk", func() bool { return s.hasFrame(1, other, 1) })
	s.stop()
	raw := nextFrame(t, earlier, 6)
	s.tear(1, earlier, 6, raw, 150)
	if err := os.WriteFile(s.framePath(2, "replica-v3", earlier, 6), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.configs[1].AllOriginAuthority); err != nil { // as before each new authority
		t.Fatal(err)
	}
	old := s.configs[2].NodeID
	s.replaceC()
	if err := s.disk(2).Close(); err != nil {
		t.Fatal(err)
	}
	out, _ := s.command(1, "journal-repair-tail", s.witnesses(earlier, 6)...)
	digest := confirmPattern.FindStringSubmatch(out)
	if digest == nil {
		return
	}
	out, err := s.command(1, "journal-repair-tail", append(s.witnesses(earlier, 6), "--confirm", digest[1])...)
	t.Errorf("node %s has frame 6 whole and was not asked; the repair: %v\n%s", old, err, out)
}

// The promise store lies beside the journal root and keeps references to frames.
func TestReviewHb5PromiseNamesTheFrame(t *testing.T) {
	s, earlier, raw := reviewTorn(t)
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(s.auth)
	if err != nil {
		t.Fatal(err)
	}
	root, err := vfs.NewOS(t.Context(), s.configs[0].ControlDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	store, err := promise.Open(t.Context(), root, promise.Config{Cluster: s.auth.Cluster, Generation: s.auth.RecoveryGeneration})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range s.auth.Volumes {
		if _, err := store.Startup(t.Context(), promise.Lineage{Cluster: s.auth.Cluster, Generation: s.auth.RecoveryGeneration, Volume: v.Volume}, nil, noGrants{}); err != nil {
			t.Fatal(err)
		}
	}
	p := record.TransitionPromise{Transition: uuidN(140), PredecessorAuthority: hash, RegistryRevision: s.auth.RegistryRevision, Epoch: 50, Term: 50, Exclusions: []record.NormalRef{ref}}
	if r, err := store.Promise(t.Context(), s.auth, p, noGrants{}); err != nil || r.Outcome != promise.Accepted {
		t.Fatalf("%+v, %v", r, err)
	}
	if _, w := s.witness(0, earlier, 6); w.Disk.Clear() {
		t.Error("a promise on this node's disk has the reference of frame 6, and the witness is clear")
	}
}

// Whatever changes between the dry run and the confirmation refuses, and so does a link
// in the place of the evidence. Nothing moves.
func TestReviewHb5ChangedBetweenPlanAndConfirm(t *testing.T) {
	s, earlier, raw := reviewTorn(t)
	args := s.witnesses(earlier, 6)
	confirm := append(args, "--confirm", s.dryRun(args))
	name := s.framePath(1, "origin-v3", earlier, 6)
	refused := func(why string) {
		t.Helper()
		before := s.journalFiles(1)
		if out, err := s.command(1, "journal-repair-tail", confirm...); err == nil {
			t.Errorf("%s: done\n%s", why, out)
		}
		if !maps.Equal(before, s.journalFiles(1)) {
			t.Errorf("%s: something moved", why)
		}
	}
	s.tear(1, earlier, 6, raw, len(raw)-21)
	refused("a shorter end")
	s.tear(1, earlier, 6, raw, len(raw)-20)
	if err := os.Link(name, filepath.Join(t.TempDir(), "second")); err == nil {
		refused("a second name of the cut file")
	}
	if err := errors.Join(os.Remove(name), os.WriteFile(name, raw[:len(raw)-20], 0o600)); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(s.configs[1].ControlDir, "normal-journal")
	evidence := filepath.Join(journal, "origin-v3", "torn-evidence")
	if err := os.Symlink(t.TempDir(), evidence); err != nil {
		t.Fatal(err)
	}
	if out, err := s.command(1, "journal-repair-tail", confirm...); err == nil {
		t.Errorf("a link in the place of the evidence: done\n%s", out)
	}
	if err := os.Remove(evidence); err != nil {
		t.Fatal(err)
	}
	if out, err := s.command(1, "journal-repair-tail", confirm...); err != nil {
		t.Errorf("the same plan over the same disk: %v\n%s", err, out)
	}
}

// After the repair the journal takes a frame in the place of the cut one, as a trim writes
// its release there, and both other nodes take it.
func TestReviewHb5NextFrameIsAccepted(t *testing.T) {
	s, earlier, _ := reviewTorn(t)
	args := s.witnesses(earlier, 6)
	if out, err := s.command(1, "journal-repair-tail", append(args, "--confirm", s.dryRun(args))...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s.restart(retentionServeOptions)
	s.converged(1, earlier, 5)
	s.reviewAppend(earlier)
	s.converged(1, earlier, 6)
	s.restart(retentionServeOptions)
	s.converged(1, earlier, 6)
	if _, err := os.Stat(filepath.Join(s.configs[1].ControlDir, "normal-journal", segment.TornEvidenceDirectory(earlier))); err != nil {
		t.Errorf("the evidence: %v", err)
	}
}

func (s *catchUpCluster) reviewAppend(stream record.OriginStream) {
	s.t.Helper()
	j, err := s.serves[1].roles.Journals.(*normalnode.SharedJournals).Journal(s.t.Context(), stream)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := j.Exclusive(s.t.Context(), func() error { return appendFrame(s.t.Context(), j, uuidN(98)) }); err != nil {
		s.t.Fatal(err)
	}
}

// What a wrong repair does: the origin writes another frame 6 while the others keep the
// first. Both of them must say so, and neither may take it.
func TestReviewHb5AfterAWrongRepair(t *testing.T) {
	s, earlier, raw := reviewTorn(t)
	args := s.witnesses(earlier, 6)
	digest := s.dryRun(args)
	for _, m := range []int{0, 2} { // both have it since
		if err := os.WriteFile(s.framePath(m, "replica-v3", earlier, 6), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := s.command(1, "journal-repair-tail", append(args, "--confirm", digest)...); err != nil {
		t.Skipf("no wrong repair any more: %v\n%s", err, out)
	}
	s.restart(retentionServeOptions)
	s.reviewAppend(earlier)
	s.await("a word about the two frames 6", func() bool {
		for m := range s.logs {
			if m != 1 && !strings.Contains(s.logs[m].String(), "frame 6 not taken after 6") {
				return false
			}
		}
		return true
	})
}
