package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c5a: what must be refused before the view may retire (conditions 1 and
// 7 of docs/design/Core-client-retirement.md). The retirements here are the tests' own.

// withoutClaims is a world whose A published three slots and then retired every claim, so
// that nothing in the view keeps it open any more.
func withoutClaims(t *testing.T, seed uint64) (*claimWorld, *Replication) {
	t.Helper()
	w := newClaimWorld(t, seed, 256)
	w.more(3)
	w.retire(1, 3)
	if n := len(w.claims()); n != 0 {
		t.Fatalf("%d claims are left", n)
	}
	return w, w.nodes[roleA].r
}

// another is a with a higher manifest version: another authority with the same launches.
func another(a record.NormalAuthority) record.NormalAuthority {
	a.ManifestVersion++
	return a
}

// overTransition installs a on r as I3 of a transition does. A is not replaced.
func overTransition(t *testing.T, r *Replication, a, before record.NormalAuthority) error {
	t.Helper()
	if err := r.AttachReadiness(NewReadinessGate()); err != nil {
		t.Fatal(err)
	}
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	inst := ptInstallation(id(90), a, before)
	inst.Expected = []record.Launch{a.Sequencer, a.OwnerPartner}
	if !slices.Contains(inst.Expected, r.local) {
		inst.Expected = append(inst.Expected, r.local)
	}
	_, err = p.Send(t.Context(), i3(id(90), r.local.Node), r.local, transition.InstallRequest{Installation: &inst})
	return err
}

// Condition 1. With every claim retired the released view closes, and nothing but the
// memory that it published keeps A from an empty one over the same data: after a failed
// install, for the same authority, for another one and over a transition.
func TestNoSecondViewOverPublishedData(t *testing.T) {
	for name, install := range map[string]func(t *testing.T, w *claimWorld, a *Replication) error{
		"the same after a failed install": func(t *testing.T, w *claimWorld, a *Replication) error {
			journals := &failingJournals{Journals: a.roles.cfg.Journals, fail: true}
			a.roles.cfg.Journals = journals
			if err := a.Install(another(w.authority)); err == nil {
				t.Error("installed without a journal")
			}
			journals.fail = false
			return a.Install(w.authority)
		},
		"another": func(t *testing.T, w *claimWorld, a *Replication) error { return a.Install(another(w.authority)) },
		"over a transition": func(t *testing.T, w *claimWorld, a *Replication) error {
			return overTransition(t, a, another(w.authority), w.authority)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, a := withoutClaims(t, 9830)
			old := w.closureOfA()
			for range 2 {
				err := install(t, w, a)
				if err == nil || !strings.Contains(err.Error(), errGone.Error()) {
					t.Fatalf("a second view: %v", err)
				}
				if a.roles.closure != nil || len(a.roles.held) != 0 || !old.source.fenced.Load() || a.Installed() {
					t.Fatal("a role, a held view or an authority is left")
				}
				if name == "over a transition" {
					break // one participant for each lifetime
				}
			}
			if err := a.Close(); err != nil {
				t.Fatalf("the exit: %v", err)
			}
		})
	}
}

// The identical authority again keeps the view, with or without claims.
func TestTheSameViewAgainAfterRetirement(t *testing.T) {
	w, a := withoutClaims(t, 9831)
	old := w.closureOfA()
	if err := a.Install(w.authority); err != nil || w.closureOfA() != old {
		t.Fatalf("not the view that was there: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
}

// Condition 1 for a node that never published in this lifetime: with the client path the
// disk is asked on every way to an authority. A refusal leaves the installed one alone (V2).
// The same authority passes, and so does an empty disk.
func TestTransitionOverEarlierData(t *testing.T) {
	c, _, ofC := written(t, 9832)
	successor := another(c.authority)
	look := func(disk segment.Backend) *Replication {
		n := c.hosts[roleC]
		n.earlier = earlierFinding{} // another disk: another daemon
		if err := n.takeJournal(ReplicationConfig{Client: &ClientOptions{Journal: disk}}); err != nil {
			t.Fatal(err)
		}
		return n.repl
	}
	r := look(diskWith(t, ofC))
	if err := r.Install(c.authority); err != nil {
		t.Fatalf("the same authority: %v", err)
	}
	if err := overTransition(t, r, successor, c.authority); err == nil || !strings.Contains(err.Error(), ErrEarlierData.Error()) {
		t.Fatalf("over data: %v", err)
	}
	if err := r.Install(successor); !errors.Is(err, ErrEarlierData) {
		t.Fatalf("over data, without a transition: %v", err)
	}
	if a, _, _, _ := r.installedAt(); a.ManifestVersion != c.authority.ManifestVersion || !r.Installed() {
		t.Fatal("the installed authority is gone")
	}
	if err := look(diskWith(t, nil)).Install(successor); err != nil {
		t.Fatalf("an empty disk: %v", err)
	}
}

// V2: the refusal is known before anything is touched, so A goes on with its view, its
// sessions and its writers.
func TestRefusedInstallLeavesTheRunningOne(t *testing.T) {
	c, _, _ := written(t, 9833)
	n := c.hosts[roleA]
	if err := n.takeJournal(ReplicationConfig{Client: &ClientOptions{Journal: c.disks[roleA]}}); err != nil {
		t.Fatal(err)
	}
	view := n.repl.clientClosure()
	_, _, before, _ := n.repl.installedAt()
	for range 2 {
		if err := n.repl.Install(another(c.authority)); !errors.Is(err, ErrEarlierData) {
			t.Fatal(err)
		}
	}
	if _, _, now, _ := n.repl.installedAt(); now != before || n.repl.clientClosure() != view || n.repl.Ready() != nil {
		t.Fatal("something of the running authority changed")
	}
	r, err := c.create(roleC, "after the refusal")
	if err != nil || c.code(r) != fsapi.OK {
		t.Fatalf("a write after the refusal: %v", err)
	}
}

// looks counts the scans of a disk and fails that of number bad.
type looks struct {
	segment.Backend
	n, bad int
}

func (l *looks) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if name == "." {
		if l.n++; l.n == l.bad {
			return nil, errors.New("input/output error")
		}
	}
	return l.Backend.OpenDir(ctx, name)
}

// V1: whoever asks, a finding is kept for its authority, and a pass of another authority
// does not take it away.
func TestEverySecondLookIsKept(t *testing.T) {
	c, _, ofC := written(t, 9834)
	disk := &looks{Backend: diskWith(t, ofC)}
	n := c.hosts[roleC]
	if err := n.takeJournal(ReplicationConfig{Client: &ClientOptions{Journal: disk}}); err != nil {
		t.Fatal(err)
	}
	next := another(c.authority)
	want := func(scans int, a record.NormalAuthority, refused bool, ask func(record.NormalAuthority) error) {
		t.Helper()
		if err := ask(a); errors.Is(err, ErrEarlierData) != refused || !refused && err != nil {
			t.Fatal(err)
		}
		if disk.n != scans {
			t.Fatalf("%d scans, not %d", disk.n, scans)
		}
	}
	node := func(a record.NormalAuthority) error { return n.refuseEarlierData(t.Context(), a) }
	want(1, next, true, n.repl.Install)
	want(1, next, true, n.repl.Install)
	want(1, next, true, node)
	want(2, c.authority, false, n.repl.Install)
	want(2, next, true, n.repl.Install)
	other := another(next)
	want(3, other, true, node)
	want(3, other, true, n.repl.Install)
}

// V1: a disk that fails only the look of the install itself does not stop the daemon. It
// starts unready, says why, and looks again after the pause.
func TestStartWithAReadErrorInTheSecondLook(t *testing.T) {
	c, _, _ := written(t, 9835)
	r, err := NewReplication(c.nodes[roleC].r.local, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeNormalAuthority(c.authority)
	if err != nil {
		t.Fatal(err)
	}
	disk := &looks{Backend: diskWith(t, nil), bad: 2}
	dir := t.TempDir()
	if err := errors.Join(os.Chmod(dir, 0o700), os.WriteFile(filepath.Join(dir, "node.json"), fmt.Appendf(nil, `{"format_version":1,"node_id":%q}`, r.local.Node.String()), 0o600)); err != nil {
		t.Fatal(err)
	}
	life, err := cluster.Start(t.Context(), dir, c.authority.Cluster, r.local.Node)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = life.Close() }()
	n := &Node{repl: r, lifetime: life, authorityFile: filepath.Join(dir, "authority")}
	n.answered.controlDir = dir
	if err := errors.Join(os.WriteFile(n.authorityFile, raw, 0o600), n.takeJournal(ReplicationConfig{Client: &ClientOptions{Journal: disk}})); err != nil {
		t.Fatal(err)
	}
	start := func() {
		t.Helper()
		if err := n.installAtStart(t.Context(), c.authority.Cluster); err != nil {
			t.Fatalf("the daemon does not start: %v", err)
		}
	}
	start()
	if disk.n != 2 || r.Installed() {
		t.Fatalf("%d looks, installed %v", disk.n, r.Installed())
	}
	if err := n.refuseEarlierData(t.Context(), c.authority); !errors.Is(err, ErrEarlierData) || !strings.Contains(err.Error(), "the daemon looks again") || disk.n != 2 {
		t.Fatalf("what the next tick reports, after %d looks: %v", disk.n, err)
	}
	n.earlier.next = time.Time{} // the pause ends
	start()
	if disk.n != 4 || !r.Installed() {
		t.Fatalf("%d looks, installed %v", disk.n, r.Installed())
	}
}

// Condition 7: neither way to a trim starts on a node that retires, and each does without
// the retirement.
func TestRetirementRefusesTheTrim(t *testing.T) {
	w := newTrimWorld(t, 368)
	r, o := w.w.nodes[roleB].r, w.svc[roleB].o
	if _, err := newCatchUp(r, w.carriers[roleB], o); err != nil {
		t.Fatalf("a trim alone: %v", err)
	}
	r.roles.cfg.holds = func(context.Context, []record.NormalRef) error { return fsapi.Unavailable }
	if _, err := newCatchUp(r, w.carriers[roleB], o); !errors.Is(err, errTrimAndRetirement) {
		t.Errorf("the catch-up trims beside a retirement: %v", err)
	}
	o.Retention = nil
	if _, err := newCatchUp(r, w.carriers[roleB], o); err != nil {
		t.Errorf("a retirement alone: %v", err)
	}

	f := newGCFixture(t, 1, 1)
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	cfg.Replication.Retention = nil
	n, err := Start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.Close() }()
	both := f.config(t)
	both.Client = &ClientOptions{Retirement: true}
	if err := n.startRetention(both); !errors.Is(err, errTrimAndRetirement) {
		t.Errorf("the loop trims beside a retirement: %v", err)
	}
	both.Client.Retirement = false
	if err := n.startRetention(both); err != nil {
		t.Errorf("the loop alone: %v", err)
	}
}
