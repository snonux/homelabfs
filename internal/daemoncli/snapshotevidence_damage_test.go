package daemoncli

// More faults of the barrier with the real checkpoint producer, from the review of
// 9b5 (round 2): torn and lost last writes, foreign evidence, and origins that
// stay gated after the transport's timeout.

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// evidenceWithTimeout is newEvidenceCluster with a transport timeout.
func evidenceWithTimeout(t *testing.T, timeout time.Duration) *evidenceCluster {
	t.Helper()
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: newServeCluster(t)}, data: make([]byte, 5000),
		plans: map[record.UUID]normalnode.Planning{}, replies: map[record.UUID]record.RequestReply{}, copies: map[record.OriginStream]*segment.OriginSource{}}
	e.published, e.patience = true, 3*time.Second
	if _, err := rand.Read(e.data); err != nil {
		t.Fatal(err)
	}
	e.edit = func(o *serveOptions) { o.assemble, o.timeout = e.assemble, timeout }
	e.begin(nil)
	e.awaitAdmission(0)
	return e
}

// No traffic for the transport's timeout: the sessions come back and every node
// is READY, but no origin takes a write until the next install ("Not done" 16 of
// Checkpoints-W3-producer.md). Whoever solves 16 turns this test around.
func TestIdleOriginStaysGated(t *testing.T) {
	e := evidenceWithTimeout(t, 1500*time.Millisecond)
	if err := errors.Join(e.link(0, 1, "b1", "x"), e.link(0, 2, "c1", "x")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second)
	e.await("READY again", e.allReady)
	for m, name := range []string{"A", "B", "C"} {
		err := e.link(0, m, "late-"+name, "x")
		if err == nil || !strings.Contains(err.Error(), "gated") {
			t.Errorf("a write from %s: %v", name, err)
		}
	}
	for _, s := range e.serves {
		if err := s.node.Replication().Install(e.auth); err != nil {
			t.Fatal(err)
		}
	}
	e.awaitAdmission(0)
	if err := errors.Join(e.link(0, 1, "b2", "x"), e.link(0, 2, "c2", "x")); err != nil {
		t.Fatalf("after an install: %v", err)
	}
}

// A barrier that is HELD for longer than the transport's timeout completes, and
// leaves the origins of B and C gated ("Not done" 16).
func TestOriginGatedAfterALongHold(t *testing.T) {
	e := evidenceWithTimeout(t, 1500*time.Millisecond)
	e.write()
	s := e.set(0x51)
	e.hold(s.id, e.auth)
	time.Sleep(4 * time.Second)
	for _, x := range e.allow.Entries {
		if err := s.ack(x); err != nil {
			t.Fatal(err)
		}
	}
	if st := e.awaitPhase(s.id, "RELEASED"); *st.Outcome != "CAPTURED" {
		t.Fatalf("%+v", st)
	}
	e.awaitAdmission(0)
	for m, name := range []string{"B", "C"} {
		if err := e.link(0, m+1, "late-"+name, "x"); err == nil || !strings.Contains(err.Error(), "gated") {
			t.Errorf("a write from %s after the barrier: %v", name, err)
		}
	}
}

// newestFrames is the newest data file below live, relative to m's control
// directory.
func (e *evidenceCluster) newestFrames(m int, live string) string {
	e.t.Helper()
	var name string
	var at time.Time
	err := filepath.WalkDir(live, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		i, err := d.Info()
		if err == nil && filepath.Ext(p) == ".hfsn" && !i.ModTime().Before(at) {
			name, at = p, i.ModTime()
		}
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
	rel, err := filepath.Rel(e.configs[m].ControlDir, name)
	if err != nil {
		e.t.Fatal(err)
	}
	return rel
}

// refused fails unless the restore refuses the set for this reason.
func (s *evidenceSet) refused(reason string) {
	s.e.t.Helper()
	if _, _, err := s.restored(0); err == nil || !strings.Contains(err.Error(), reason) {
		s.e.t.Errorf("%v, want %q", err, reason)
	}
}

// The last barrier record of A or B before the stop is torn, in the log, in A's
// stream or in both. The next start drops it: a set that was not released ends,
// one that was stays so, from the other copy.
func TestSnapshotEvidenceTornRecord(t *testing.T) {
	for _, point := range []string{"HELD", "half", "RELEASED"} {
		for victim, name := range []string{"A", "B"} {
			for _, what := range []string{"book", "stream", "both"} {
				if victim == 1 && what != "book" {
					continue // B's own stream holds no barrier record
				}
				t.Run(point+"/"+name+"/"+what, func(t *testing.T) {
					e := newEvidenceCluster(t, 0)
					e.write()
					s := e.set(0x51)
					if point == "RELEASED" {
						s.captured()
					} else {
						e.hold(s.id, e.auth)
						if point == "half" {
							for _, x := range e.allow.Entries[:4] {
								if err := s.ack(x); err != nil {
									t.Fatal(err)
								}
							}
						}
					}
					rel := e.newestFrames(victim, filepath.Join(e.configs[victim].ControlDir, "normal-journal", "origin-v3"))
					e.kill(victim, func() {})
					image := e.configs[victim].ControlDir + ".killed"
					cut := func(p string) {
						st, err := os.Stat(p)
						if err != nil {
							t.Fatal(err)
						}
						if err := os.Truncate(p, st.Size()-7); err != nil {
							t.Fatal(err)
						}
					}
					if what != "stream" {
						cut(filepath.Join(image, snapshotBookName))
					}
					if what != "book" {
						cut(filepath.Join(image, rel))
					}
					e.again(0, 1)
					r, err := e.status(0, s.id)
					if err != nil {
						t.Fatalf("%v; log %s", err, e.logs[0])
					}
					if point != "RELEASED" {
						s.aborted(0, "restart")
						s.unusable(0)
						s.refused("want CUT and RELEASED")
						return
					}
					if r.Status.Phase != "RELEASED" || *r.Status.Outcome != "CAPTURED" || !r.Status.Pinned {
						t.Fatalf("%+v", r.Status)
					}
					if _, _, err := s.restored(0); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}

// The restore refuses a captured set with evidence of another authority or epoch,
// or without one dataset, each for its reason.
func TestSnapshotEvidenceForeign(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	s := e.set(0x51)
	s.captured()
	if _, _, err := s.restored(0); err != nil {
		t.Fatal(err)
	}
	auth, streams := s.auth, s.streams
	s.auth.ManifestVersion++
	s.refused("capture authority is not the CUT record's")
	s.auth = auth
	s.streams = slices.Clone(streams)
	s.streams[2].Epoch++
	s.refused("is not listed")
	s.streams = streams
	for _, x := range e.allow.Entries {
		if x.Role == "journal" && x.Node == s.auth.Sequencer.Node.String() {
			continue // restored opens the checkpoint there itself
		}
		got := s.entries[x.Dataset]
		delete(s.entries, x.Dataset)
		s.refused("8 storage entries for 9 allowlist entries")
		s.entries[x.Dataset] = got
	}
}

// The pointer or the manifest of the checkpoint is torn or lost on A's disk. A set
// that was not released ends; one that was restores from its snapshots.
func TestSnapshotEvidenceTornCheckpoint(t *testing.T) {
	for _, point := range []string{"HELD", "RELEASED"} {
		for _, how := range []string{"pointer torn", "pointer lost", "manifest torn", "manifest lost"} {
			t.Run(point+"/"+how, func(t *testing.T) {
				e := newEvidenceCluster(t, 0)
				e.write()
				s := e.set(0x51)
				if point == "RELEASED" {
					s.captured()
				} else {
					e.hold(s.id, e.auth)
				}
				digest := hex.EncodeToString(s.records(0).cut.Checkpoint[:])
				e.kill(0, func() {})
				var hit []string
				for name, raw := range readTree(t, filepath.Join(e.configs[0].ControlDir+".killed", "normal-journal", closurestore.Root)) {
					if strings.HasPrefix(how, "pointer") != (filepath.Base(name) == "CURRENT") || filepath.Base(name) != "CURRENT" && !strings.Contains(name, digest) {
						continue
					}
					hit = append(hit, filepath.Base(name))
					var err error
					if strings.HasSuffix(how, "torn") {
						err = os.WriteFile(name, raw[:len(raw)-7], 0o600)
					} else {
						err = os.Remove(name)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				if len(hit) != 1 {
					t.Fatalf("hit %v", hit)
				}
				e.again(0, 1)
				if point != "RELEASED" {
					s.aborted(0, "restart")
					return
				}
				if r, err := e.status(0, s.id); err != nil || r.Status.Phase != "RELEASED" || *r.Status.Outcome != "CAPTURED" {
					t.Fatalf("%+v %v", r.Status, err)
				}
				if _, _, err := s.restored(0); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
