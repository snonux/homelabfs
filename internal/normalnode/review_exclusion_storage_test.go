package normalnode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

func reviewProofBeforeVerify(t *testing.T, n *Node, a record.NormalAuthority) (*recovery.Machine, string, string, []byte) {
	t.Helper()
	ctx := t.Context()
	old, known, err := n.PreviousLaunch(ctx)
	if err != nil || !known {
		t.Fatalf("previous %v %v", known, err)
	}
	self := n.Identity()
	now := record.Launch{Node: self.Node, Incarnation: self.Incarnation}
	c := (&fakeRestart{}).config()
	c.Store, c.ListAfterExclusion, c.RecordExclusion = nil, true, true
	c.Excluder = restartProof{a.Sequencer}
	c.Streams = func(context.Context, record.NormalAuthority, record.Launch) ([]record.OriginStream, error) {
		t.Fatal("listed journal despite damaged control evidence")
		return nil, nil
	}
	m, err := n.restartMachine(ctx, c, a, old, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, phase := range []recovery.Phase{recovery.Excluding, recovery.LocalVerify} {
		if s, err := m.Step(ctx); err != nil || s.Phase != phase {
			t.Fatalf("phase %v, %v", s, err)
		}
	}
	intent := filepath.Join(n.formation.control, "restart-excluding-v1-"+now.Incarnation.String()+"-"+a.Closure.String()+".json")
	b, err := os.ReadFile(intent)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]string
	if err := json.Unmarshal(b, &fields); err != nil || fields["attempt"] == "" {
		t.Fatalf("attempt %v %v", fields, err)
	}
	raw, err := segment.EncodeExclusionAttestation(segment.ExclusionAttestation{
		Cluster: a.Cluster, Old: old, Successor: now, Boot: id(91), LocalCache: segment.CacheUnmounted, Clients: segment.ClientsNone, Revocations: []record.Launch{a.Sequencer},
	})
	if err != nil {
		t.Fatal(err)
	}
	proof := filepath.Join(n.formation.control, fmt.Sprintf("restart-proof-v1-%s-%s-%x", a.Closure.String(), fields["attempt"], sha256.Sum256(raw)))
	return m, intent, proof, raw
}

func TestReviewExclusionRevalidatesBothFiles(t *testing.T) {
	for _, fault := range []string{"intent moved", "intent altered", "linked proof", "wrong bytes", "wrong mode", "closed"} {
		t.Run(fault, func(t *testing.T) {
			a := restartAuthority()
			n := proofNode(t, a)
			m, intent, proof, raw := reviewProofBeforeVerify(t, n, a)
			if fault == "wrong bytes" {
				raw[0] ^= 1
			}
			if err := os.WriteFile(proof, raw, 0600); err != nil {
				t.Fatal(err)
			}
			var err error
			switch fault {
			case "intent moved":
				err = os.Rename(intent, intent+".moved")
			case "intent altered":
				err = os.WriteFile(intent, []byte("{}\n"), 0600)
			case "linked proof":
				err = os.Link(proof, proof+".other")
			case "wrong mode":
				err = os.Chmod(proof, 0644)
			case "closed":
				err = n.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				s, err := m.Step(t.Context())
				if err == nil || s.Phase != recovery.LocalVerify || s.RecoveryReady {
					t.Fatalf("advanced %v %v", s, err)
				}
				if got, err := os.ReadFile(proof); err != nil || !bytes.Equal(got, raw) {
					t.Fatalf("proof changed %x %v", got, err)
				}
			}
			if fault == "intent moved" {
				if _, err := os.Stat(intent); !os.IsNotExist(err) {
					t.Fatalf("missing intent returned %v", err)
				}
			}
		})
	}
}
