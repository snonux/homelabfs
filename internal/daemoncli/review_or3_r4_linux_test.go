//go:build linux

package daemoncli

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

func (x *rolling) rvOperator() *coord.Client {
	cert, key := x.e.pki.identity(x.t, "root", false)
	c, err := coord.NewEtcd(x.t.Context(), coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Operator, Endpoints: x.e.endpoints, CAFile: x.e.pki.ca, CertFile: cert, KeyFile: key, DialTimeout: 5 * time.Second, RequestTimeout: 5 * time.Second})
	if err != nil {
		x.t.Fatal(err)
	}
	x.t.Cleanup(func() { _ = c.Close() })
	return c
}

func (x *rolling) rvL2(op *coord.Client) coord.Rollback {
	t := x.t
	t.Helper()
	ctx, v := t.Context(), x.next.Volumes[0]
	s, err := op.GetPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	look, err := op.GateLook(ctx, v.Volume, x.next.Sequencer.Node)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := record.NormalAuthorityHash(x.before)
	plan := record.Hash{0x50, byte(x.terms.Epoch)}
	q := coord.RollbackRequest{Transition: x.terms.Transition, Closure: x.next.Closure, Volume: v.Volume, Plan: hex.EncodeToString(plan[:]),
		History:   cluster.History{Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, CoordinatorTerm: 1},
		Sequencer: coord.Launch(x.next.Sequencer), Partner: coord.Launch(x.next.OwnerPartner), Predecessors: []string{hexHash(old)}, Ended: []fsapi.UUID{x.before.RecoveryGeneration},
		Registry: x.next.RegistryRevision, PolicyRevision: s.Revision, GrantRevision: look.Grant.Revision, ActivationRevision: look.Activation.Revision}
	if look.Reservation != nil {
		q.ReservationRevision = look.Reservation.Revision
	}
	r, err := op.BeginRollback(ctx, q)
	if err != nil {
		t.Fatal("L2: ", err)
	}
	return r
}

func (x *rolling) rvL7(op *coord.Client) {
	x.t.Helper()
	var lineage []string
	for _, h := range x.next.FenceLineage {
		lineage = append(lineage, hexHash(h))
	}
	r, err := op.CommitRollback(x.t.Context(), coord.RollbackCommit{Transition: x.terms.Transition, Authority: hexHash(x.hash), Lineage: lineage})
	if err != nil {
		x.t.Fatal("L7: ", err)
	}
	x.p.revision, x.p.granted = r.Committed.Revision, r.Committed.Revision
}

// The real L2 and L7 under real daemons, a takeover behind them, and a second real rollback behind that takeover.
func TestRvRealTransactions(t *testing.T) {
	x := newRolling(t)
	op := x.rvOperator()
	x.fresh(0x61, nil)
	x.made()
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.rvL2(op)
	time.Sleep(time.Second)
	for m := range x.configs {
		if x.serves[m].node.Replication().Installed() {
			t.Fatal("installed under a hold")
		}
	}
	x.rvL7(op)
	x.forms()
	x.floors()
	x.makes(3, 1, 2)
	x.takenOver()
	x.makes(3, 2)
	x.has(2)
	y := rv3Rolls(x.snapshotLab, 0xc4, 2)
	y.fresh(0x65, nil)
	y.made()
	for m := range y.configs {
		y.installs(m, nil)
	}
	y.rvL2(op)
	y.rvL7(op)
	y.forms()
	y.makes(3, 2)
	y.has(1, 2)
}

// The first launch of C dies between the directory of its own journal and the first frame in it. Its second launch starts, then A is lost.
func TestRvCDiesBeforeItsOwnFirstFrame(t *testing.T) {
	x := newRolling(t)
	x.fresh(0x61, nil)
	x.made()
	x.stopOne(2)
	v := x.next.Volumes[0]
	c := x.next.Admitted[0]
	for _, n := range x.next.Admitted {
		if n != x.next.Sequencer.Node && n != x.next.OwnerPartner.Node {
			c = n
		}
	}
	dir := filepath.Join(x.configs[2].ControlDir, "normal-journal", "origin-v3", x.next.Cluster.String(), v.Volume.String(), v.Generation.String(), v.Configuration.String(), "e"+pad20(v.Epoch), c.String(), uuidN(0x77).String())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.startOne(2, x.opts())
	x.commits()
	x.forms()
	x.floors()
	_ = filepath.WalkDir(filepath.Join(x.configs[2].ControlDir, "normal-journal"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			t.Log(p)
		}
		return nil
	})
	x.stopOne(0)
	time.Sleep(time.Second)
	for _, m := range []int{1, 2} {
		for _, b := range x.plan(m, x.named()...).Blocks {
			t.Errorf("daemon %d: %s: %s", m, b.Name, b.Reason)
		}
	}
}

func pad20(e uint64) string {
	s := itoa(int(e))
	for len(s) < 20 {
		s = "0" + s
	}
	return s
}

// An ID that was used before the set: under the restored authority nobody knows, and behind the next takeover "nothing was done".
func TestRvTheAnswerBehindARollbackAndATakeover(t *testing.T) {
	x := newRolling(t)
	x.ready(0x61)
	x.makes(2, 1, 2)
	_, ok, err := x.serves[2].node.EarlierAnswer(t.Context(), uuidN(0x99))
	t.Logf("under the restored authority: %v, %v", ok, err)
	x.takenOver()
	_, ok, err = x.serves[2].node.EarlierAnswer(t.Context(), uuidN(0x99))
	t.Logf("behind the takeover: %v, %v", ok, err)
	if !ok && err == nil {
		t.Error("the same question now says that nothing was done")
	}
	// A launch that starts again knows it from the base on its disk.
	x.stopOne(2)
	x.p.startsOnCopy(2)
	x.p.await("the answer of the next launch", func() bool {
		_, ok, err = x.serves[2].node.EarlierAnswer(t.Context(), uuidN(0x99))
		return !errors.Is(err, normalnode.ErrNotReady)
	})
	if t.Logf("the next launch: %v, %v", ok, err); ok || err == nil || !strings.Contains(err.Error(), "the snapshot set of the rollback") {
		t.Error("the next launch says something else")
	}
}
