package normalnode

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/transition"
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
// disk is asked on every way to an authority. A node that is refused has none installed.
// The same authority passes, and so does an empty disk.
func TestTransitionOverEarlierData(t *testing.T) {
	c, _, ofC := written(t, 9832)
	successor := another(c.authority)
	look := func(disk segment.Backend) *Replication {
		n := c.hosts[roleC]
		if err := n.takeJournal(&ClientOptions{Journal: disk}); err != nil {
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
	if r.Installed() {
		t.Fatal("an authority is left")
	}
	if err := r.Install(successor); !errors.Is(err, ErrEarlierData) {
		t.Fatalf("over data, without a transition: %v", err)
	}
	if err := look(diskWith(t, nil)).Install(successor); err != nil {
		t.Fatalf("an empty disk: %v", err)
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
