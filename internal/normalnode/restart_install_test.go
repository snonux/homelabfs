package normalnode

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

type planningPeer struct {
	authority record.NormalAuthority
	before    func(recovery.Submission, []byte)
}

func (p planningPeer) Reconcile(_ context.Context, s recovery.Submission) (recovery.Sealed, error) {
	r := recovery.Reconcile(recovery.Ledger{Old: s.Old, Authority: p.authority, Continuous: true}, s)
	if r.Hold != recovery.Running {
		return recovery.Sealed{}, errors.New(r.Reason)
	}
	stream := s.Reports[0].Stream
	stream.Origin = p.authority.Sequencer.Node
	stream.Journal = id(63)
	raw, _, err := recovery.SealFrame(r.Seal, stream, 1, p.authority.Sequencer, record.Time{})
	if err == nil {
		p.before(s, raw)
	}
	return recovery.Sealed{Seal: raw, Durable: true}, err
}

func TestRestartInstallPlan(t *testing.T) {
	a := restartAuthority()
	n := proofNode(t, a)
	_, c := orderedDiscovery(t, a, n)
	var path, sealSum, reportSum string
	c.Sequencer = planningPeer{a, func(s recovery.Submission, raw []byte) {
		path = filepath.Join(n.formation.control, "restart-install-plan-v1-"+s.Attempt.String()+"-"+a.Closure.String()+".json")
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("already planned: %v", err)
		}
		sealSum = planSum(raw)
		reportSum = planSum(s.Reports[0].Raw)
	}}
	st, err := n.RunRestart(t.Context(), c)
	if err == nil || !strings.Contains(err.Error(), "unsupported restart intent") || st.Phase != recovery.Installing || st.Readiness().ServingReady {
		t.Fatalf("plan must not authorize installation: %+v %v", st, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]string
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"phase": "INSTALLING", "digest": reportSum, "seals": "1", "seal_digest": sealSum, "resend": "0", "declines": "0"} {
		if fields[key] != want {
			t.Errorf("%s = %s want %s", key, fields[key], want)
		}
	}
}

func planSum(raw []byte) string {
	h := sha256.Sum256(raw)
	d := sha256.Sum256(h[:])
	return hex.EncodeToString(d[:])
}

func TestRestartInstallRequiresPriorEvidence(t *testing.T) {
	for _, prefix := range []string{"restart-excluding-", "restart-proof-", "restart-reconciling-"} {
		t.Run(prefix, func(t *testing.T) {
			a := restartAuthority()
			n := proofNode(t, a)
			_, c := orderedDiscovery(t, a, n)
			var moved string
			c.Sequencer = planningPeer{a, func(recovery.Submission, []byte) {
				paths, err := filepath.Glob(filepath.Join(n.formation.control, prefix+"*"))
				if err != nil || len(paths) != 1 {
					t.Fatalf("prior evidence: %v %v", paths, err)
				}
				moved = paths[0]
				if err := os.Rename(moved, moved+".aside"); err != nil {
					t.Fatal(err)
				}
			}}
			st, err := n.RunRestart(t.Context(), c)
			if moved == "" || !errors.Is(err, os.ErrNotExist) || st.Phase != recovery.Installing || st.Readiness().ServingReady {
				t.Fatalf("missing evidence: %+v %v", st, err)
			}
			if _, err := os.Stat(moved); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("missing evidence replaced: %v", err)
			}
			if paths, err := filepath.Glob(filepath.Join(n.formation.control, "restart-install-plan-*")); err != nil || len(paths) != 0 {
				t.Fatalf("unexpected plan: %v %v", paths, err)
			}
		})
	}
}
