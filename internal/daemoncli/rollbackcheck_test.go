package daemoncli

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/snapshot/restore"
)

// restoredRoot are the names in the root directory of v.
func restoredRoot(v *nextview.View) map[string]bool {
	names := map[string]bool{}
	for _, x := range v.Inherited().Files.Image.Entries {
		if x.Target != nil {
			names[x.Name] = true
		}
	}
	return names
}

// toCheck is what an operator has of the received set: not the checkpoint, nor what it needs beside it.
func (s *evidenceSet) toCheck() (string, restore.Input) {
	s.e.t.Helper()
	target, in, err := s.received(s.e.leads)
	if err != nil {
		s.e.t.Fatal(err)
	}
	in.Checkpoint, in.CheckpointInputs = nil, closure.Inputs{Authority: s.auth}
	return target, in
}

// controls are the received control directories of in.
func (s *evidenceSet) controls(in restore.Input) map[record.UUID]keepstore.Backend {
	s.e.t.Helper()
	out := map[record.UUID]keepstore.Backend{}
	for _, c := range in.Components {
		for _, e := range s.e.allow.Entries {
			if e.Dataset == c.Dataset && e.Role == "control" {
				out[c.Node] = openRoot(s.e.t, c.Target)
			}
		}
	}
	return out
}

// view is what the received set gives a rollback.
func (s *evidenceSet) view(in restore.Input) *nextview.View {
	s.e.t.Helper()
	limits := serveViewLimits
	limits.Ledger = ledgerLimit
	v, _, err := rollback.Check(s.e.t.Context(), in, s.controls(in), limits)
	if err != nil {
		s.e.t.Fatal(err)
	}
	return v
}

// A set of a volume whose claims mostly left the view becomes the view that a rollback begins with: every name from before the set and none
// from after it, every ID, the answer of each write. It is a base for whatever authority comes. What is wrong with the set is refused.
func TestARestoredViewHasTheSetAndNothingAfterIt(t *testing.T) {
	old := evidenceLimits
	evidenceLimits = retentionServeOptions.journals
	defer func() { evidenceLimits = old }()
	s := clientsBesideSnapshotsWith(t, 20*time.Millisecond, true, besideProducer)
	want := map[string]bool{}
	s.fill(want, 3)
	set := s.set(0x91)
	s.hold(set.id, s.auth)
	s.awaitPhase(set.id, "HELD")
	for _, x := range s.allow.Entries {
		if err := set.ack(x); err != nil {
			t.Fatal(err)
		}
	}
	if st := s.awaitPhase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" {
		t.Fatalf("%+v", st)
	}
	s.fill(maps.Clone(want), 2) // left out

	limits := serveViewLimits
	limits.Ledger = ledgerLimit
	target, in := set.toCheck()
	before := readTree(t, target)
	v, out, err := rollback.Check(t.Context(), in, set.controls(in), limits)
	if err != nil {
		t.Fatal(err)
	}
	if out.Route != restore.RouteRollback || out.Set != set.id || out.Checkpoint != *in.Cut.Checkpoint {
		t.Fatalf("%+v", out)
	}
	if got := restoredRoot(v); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("restored %v, before the set %v", got, want)
	}
	after := readTree(t, target)
	for name, raw := range before {
		if !bytes.Equal(after[name], raw) {
			t.Fatalf("the check changed %s", name)
		}
	}
	if len(after) != len(before) {
		t.Fatalf("the check left %d files of %d", len(after), len(before))
	}

	// All IDs and answers of the checkpoint, read by another way.
	m, raw, err := closurestore.ReadCurrent(t.Context(), openRoot(t, set.journalOfA(target)), set.auth.Cluster, set.auth.Closure)
	if err != nil {
		t.Fatal(err)
	}
	b, err := baseline.Decode(m, raw)
	if err != nil {
		t.Fatal(err)
	}
	through, cut := v.Through()
	if through != b.Cut.Slot.Serial || cut == nil || *cut != b.Cut || through < 4 {
		t.Fatalf("through %d, %+v; the checkpoint is at %+v", through, cut, b.Cut)
	}
	if len(v.Inherited().Identities) != len(b.State.Identities) || len(b.State.Identities) == 0 {
		t.Fatalf("%d IDs of %d", len(v.Inherited().Identities), len(b.State.Identities))
	}
	answered := 0
	for _, id := range b.State.Identities {
		a, ok, err := v.Answer(t.Context(), id.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ok && a.Operation == id.ID && a.Slot > 0 && a.Slot <= through {
			answered++
		}
	}
	if uint64(answered) != through {
		t.Fatalf("%d answers of %d slots", answered, through)
	}

	// As a file: first without a successor, then with one.
	var file, bound bytes.Buffer
	if err := v.WriteBase(&file, nextview.Unowned); err != nil {
		t.Fatal(err)
	}
	back, err := nextview.ReadBase(file.Bytes(), nextview.Unowned)
	if err != nil || back.Digest() != v.Digest() {
		t.Fatalf("read back %v", err)
	}
	next := record.Hash{7}
	if _, err := nextview.ReadBase(file.Bytes(), next); !errors.Is(err, nextview.ErrBase) {
		t.Fatalf("a view without a successor was taken for one: %v", err)
	}
	if err := back.WriteBase(&bound, next); err != nil {
		t.Fatal(err)
	}
	if again, err := nextview.ReadBase(bound.Bytes(), next); err != nil || again.Digest() != v.Digest() {
		t.Fatalf("bound: %v", err)
	}

	// Each fault ends with an error and no view.
	for name, damage := range map[string]func(*restore.Input, string){
		"a daemon runs":      func(in *restore.Input, _ string) { in.Nodes[1].Running = true },
		"no state of a node": func(in *restore.Input, _ string) { in.Nodes = in.Nodes[:2] },
		"another authority":  func(in *restore.Input, _ string) { in.CheckpointInputs.Authority.RegistryRevision++ },
		"no pointer": func(in *restore.Input, dir string) {
			if err := os.Remove(filepath.Join(dir, closurestore.Root, in.Cluster.String(), in.Closure.String(), "CURRENT")); err != nil {
				t.Fatal(err)
			}
		},
		"an archive is damaged": func(in *restore.Input, dir string) {
			name := filepath.Join(dir, closurestore.Root, in.Cluster.String(), in.Closure.String(), "artifact-"+fmt.Sprintf("%x", b.Ranges[0].Artifact.SHA256))
			raw, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			raw[len(raw)/2] ^= 1
			if err := os.WriteFile(name, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"the disk of A is missing": func(in *restore.Input, _ string) { delete(in.Journals, in.CheckpointInputs.Authority.Sequencer.Node) },
	} {
		target, in := set.toCheck()
		damage(&in, set.journalOfA(target))
		if v, _, err := rollback.Check(t.Context(), in, nil, limits); err == nil || v != nil {
			t.Errorf("%s: %v", name, err)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
	_, in = set.toCheck()
	small := limits
	small.Ledger = 1
	if _, _, err := rollback.Check(t.Context(), in, nil, small); err == nil {
		t.Error("a ledger for one ID took them all")
	}
}
