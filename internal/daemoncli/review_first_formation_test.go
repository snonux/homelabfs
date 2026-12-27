package daemoncli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestReviewFirstFormationScope(t *testing.T) {
	dir := freshFormationDir(t)
	o := serveOptions{formationDir: dir, restartPort: 1193}
	c := Config{AllOriginReadiness: true, AllOriginPromises: true}
	if err := checkFormationDir(c, o); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*Config){
		"no promises":  func(c *Config) { c.AllOriginPromises = false },
		"no readiness": func(c *Config) { c.AllOriginReadiness = false },
		"volume":       func(c *Config) { c.VolumeDir = filepath.Dir(dir) },
		"control":      func(c *Config) { c.ControlDir = filepath.Dir(dir) },
		"mount":        func(c *Config) { c.Mountpoint = filepath.Dir(dir) },
		"authority":    func(c *Config) { c.AllOriginAuthority = filepath.Join(dir, "authority") },
	} {
		bad := c
		edit(&bad)
		if checkFormationDir(bad, o) == nil {
			t.Error(name)
		}
	}
	o.formationDir = filepath.Join(t.TempDir(), uuidN(102).String())
	if checkFormationDir(c, o) == nil {
		t.Error("nonexistent directory")
	}
	if err := os.Mkdir(o.formationDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(o.formationDir, 0755); err != nil {
		t.Fatal(err)
	}
	if checkFormationDir(c, o) == nil {
		t.Error("public directory")
	}
}

func TestReviewFirstFormationCarriedRecords(t *testing.T) {
	dir := freshFormationDir(t)
	root, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	f := &firstFormation{dir: root, id: uuidN(101)}
	node := uuidN(12)
	a := record.NormalAuthority{Admitted: []record.UUID{node}}
	path := filepath.Join(dir, formationFile(node, "attestation"))
	read := func() ([]normalnode.FormationAttestation, error) {
		return collectFormation[normalnode.FormationAttestation](t.Context(), f, a, "attestation")
	}
	if got, err := read(); got != nil || err != nil {
		t.Fatalf("missing file %v, %v", got, err)
	}
	att := normalnode.FormationAttestation{Member: record.Launch{Node: node, Incarnation: uuidN(13)}}
	wire := func(id record.UUID, value normalnode.FormationAttestation) []byte {
		data, err := json.Marshal(carriedFormation[normalnode.FormationAttestation]{Formation: id, Record: value})
		if err != nil {
			t.Fatal(err)
		}
		return append(data, '\n')
	}
	other, recovered := att, att
	other.Member.Node = uuidN(23)
	recovered.Supersedes = &normalnode.FormationRef{Formation: uuidN(58)}
	good := wire(f.id, att)
	for _, raw := range [][]byte{wire(uuidN(88), att), wire(f.id, other), wire(f.id, recovered), good[:len(good)-1], append([]byte(" "), good...), good} {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := read()
		if string(raw) == string(good) {
			if err != nil || len(got) != 1 || got[0] != att {
				t.Fatalf("unexpected valid record result %v, %v", got, err)
			}
		} else if err == nil || got != nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}

// Delay one receipt on the final voter only. Even after A has every
// receipt and the first live vote, nobody can serve until that file arrives.
func TestReviewFirstFormationDelayedReceipt(t *testing.T) {
	s, _, a := startOrderedFormation(t)
	carryOrderedRecords(t, s, "attestation")
	ctx := t.Context()
	atts, err := collectFormation[normalnode.FormationAttestation](ctx, s.serves[0].formation, a, "attestation")
	if err != nil {
		t.Fatal(err)
	}
	m, err := normalnode.NewFormationManifest(uuidN(101), a, atts)
	if err != nil {
		t.Fatal(err)
	}
	peers := make([]record.Launch, 0, 2)
	for _, l := range m.Members {
		if l != a.Sequencer {
			peers = append(peers, l)
		}
	}
	release := reviewDelayReceipt(t, s, peers[1])
	receipts, err := collectFormation[normalnode.FormationReceipt](ctx, &firstFormation{dir: s.serves[0].formation.dir, id: m.Formation, commit: normalnode.FormationCommit{Manifest: m}}, a, "receipt")
	if err != nil || len(receipts) != 3 {
		t.Fatalf("receipts %v, %v", receipts, err)
	}
	c := normalnode.FormationCommit{Manifest: m, Receipts: receipts}
	gotFirst := func() bool {
		err := s.serves[0].node.FormationCommit(ctx, c)
		if !errors.Is(err, normalnode.ErrNotFormable) {
			t.Fatalf("premature commit %v", err)
		}
		return strings.Contains(err.Error(), fmt.Sprintf("from %v", peers[1]))
	}
	s.await("only final vote missing", gotFirst)
	reviewFormationHeld(t, s, c)
	reviewReplaceFirstSession(t, s, peers[0])
	s.await("same vote on the replacement session", gotFirst)
	reviewFormationHeld(t, s, c)
	release()
	s.await("all serving after delayed receipt", s.allReady)
}

func reviewDelayReceipt(t *testing.T, s *serveCluster, last record.Launch) func() {
	t.Helper()
	var held string
	for i, src := range s.serves {
		name := formationFile(src.node.Identity().Node, "receipt")
		var data []byte
		s.await("receipt written", func() bool {
			raw, err := os.ReadFile(filepath.Join(src.opts.formationDir, name))
			data = raw
			return err == nil && len(raw) > 0 && raw[len(raw)-1] == '\n'
		})
		for j, dst := range s.serves {
			if i == j {
				continue
			}
			file := filepath.Join(dst.opts.formationDir, name)
			if err := os.WriteFile(file+".part", data, 0600); err != nil {
				t.Fatal(err)
			}
			if i == 0 && dst.node.Identity().Node == last.Node {
				held = file
				continue
			}
			if err := os.Rename(file+".part", file); err != nil {
				t.Fatal(err)
			}
		}
	}
	return func() {
		if err := os.Rename(held+".part", held); err != nil {
			t.Fatal(err)
		}
	}
}

// Preserve the peer's identity, replace both of its sockets and wait for
// the new session. Its predecessor's PREPARED vote is no longer evidence.
func reviewReplaceFirstSession(t *testing.T, s *serveCluster, first record.Launch) {
	t.Helper()
	a := s.serves[0].node
	r := a.Replication()
	old, ok := r.SessionWith(first.Node)
	if !ok {
		t.Fatal("first voter has no session")
	}
	if err := a.Transport().ExpectIncarnation(first.Node, first.Incarnation); err != nil {
		t.Fatal(err)
	}
	s.await("first voter reconnected", func() bool {
		id, ok := r.SessionWith(first.Node)
		return ok && id != old && r.SessionReady(id)
	})
}
