package normalnode

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// Transactions part 6, item 8, D1: a node whose journals may hold phase slots says so in
// cluster.json before its first install, so that an older build will not start there, and to
// A, which grants no run before every node said it.

// allSaidTheMark gives an A with runs the word of every node, in the worlds without the
// client path: their nodes have no journal root to look at and so say nothing. The worlds with
// it say it themselves, or their tests do.
func allSaidTheMark(r *Replication) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil || r.local != r.authority.Sequencer || r.roles == nil || r.roles.cfg.runs == nil || r.roles.cfg.planner != nil || r.earlier != nil {
		return
	}
	r.checked, r.confirmed = r.hash, map[fsapi.UUID]bool{}
	for _, node := range r.authority.Admitted {
		r.confirmed[node] = true
	}
}

func bindingOf(t *testing.T, dir string) (version uint64) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "cluster.json"))
	var m struct {
		FormatVersion uint64 `json:"format_version"`
	}
	if err := errors.Join(err, json.Unmarshal(raw, &m)); err != nil {
		t.Fatal(err)
	}
	return m.FormatVersion
}

// A start with the option marks the directory, and one without it does not. After that no
// start takes an authority that has neither runs nor a look, also without the option.
func TestAMarkedNodeWithoutALookTakesNoAuthority(t *testing.T) {
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600)}
	for i, marks := range []bool{false, true, false} {
		cfg.Replication.phaseSlots = marks
		cfg.Transport.Network = transport.TCP{} // the other one knows a first start only
		n, err := Start(t.Context(), cfg)
		if err != nil {
			t.Fatal(i, err)
		}
		marked := i > 0
		_, err = n.InstallAuthority()
		refused := errors.Is(err, ErrEarlierData) && strings.Contains(err.Error(), "neither the key for runs")
		if v := bindingOf(t, cfg.ControlDir); v == 2 != marked || n.Replication().Installed() == marked || refused != marked {
			t.Errorf("start %d: version %d, installed %v, %v", i, v, n.Replication().Installed(), err)
		}
		if marked { // no other way to install goes around it
			a, ok, err := LoadAuthorityFile(cfg.Replication.AuthorityFile)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if err := n.Replication().Install(a); !errors.Is(err, errNoPhaseLook) {
				t.Errorf("start %d, straight at the replication: %v", i, err)
			}
		}
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// If the mark cannot be written, the node does not start, and nothing was installed before.
func TestANodeThatCannotMarkDoesNotStart(t *testing.T) {
	cfg, network := setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), phaseSlots: true}
	life, err := cluster.Start(t.Context(), cfg.ControlDir, id(1), id(2)) // it ran before
	if err != nil {
		t.Fatal(err)
	}
	if err := life.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg.ControlDir, "cluster.json.tmp", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	n, err := Start(t.Context(), cfg)
	if err == nil {
		_ = n.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "phase slots") || network.listened || bindingOf(t, cfg.ControlDir) != 1 {
		t.Fatal(err, network.listened)
	}
}

// The mark alone lets a later launch without any key for it read the whole disk: the
// chain of the installed authority itself is refused for its phase slot (the first half of
// D1), and one without a phase slot is not.
func TestAMarkedNodeLooksAtItsWholeDisk(t *testing.T) {
	w, same, _ := phaseDisks(t, 437)
	c := &clientWorld{simWorld: w.simWorld}
	for _, marked := range []bool{false, true} {
		for _, role := range []int{roleA, roleC} { // only A's disk holds the phase slots here
			n := wholeNode(t, c, w.disks[role], same)
			n.phaseLook = false
			if marked {
				if err := n.lifetime.MarkPhaseSlots(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if err := n.markPhaseSlots(t.Context(), ReplicationConfig{}); err != nil {
				t.Fatal(err)
			}
			ok, err := n.InstallAuthority()
			if want := marked && role == roleA; isPhaseRefusal(err) != want || ok == want || !want && err != nil {
				t.Errorf("marked %v, disk of node %d: installed %v, %v", marked, role, ok, err)
			}
			if rule := n.repl.earlierRule(); rule&earlierRulePhaseSlots != 0 != marked {
				t.Errorf("marked %v: the node says rule %d", marked, rule)
			}
		}
	}
}

// With runs the node marks itself too, and does not look for what it can read.
func TestANodeWithRunsMarksItself(t *testing.T) {
	c, ofA, _ := written(t, 6411)
	n := wholeNode(t, c, diskWith(t, ofA), c.authority)
	n.phaseLook = false
	if err := n.markPhaseSlots(t.Context(), ReplicationConfig{Roles: &RoleConfig{runs: &runsConfig{}}}); err != nil {
		t.Fatal(err)
	}
	if n.phaseLook || !n.lifetime.PhaseSlots() || bindingOf(t, n.answered.controlDir) != 2 {
		t.Fatal(n.phaseLook, n.lifetime.PhaseSlots())
	}
}

// An A with runs grants nothing to anybody before every node said that it is marked; the
// word without the mark, of a node without the option or of an older build, does not count.
// An A without runs takes both, and neither counts under another key.
func TestAWithRunsWaitsForEveryMark(t *testing.T) {
	r := newRunWorldWith(t, 438, func(_ int, c *RoleConfig) {
		c.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner { return p }
	})
	a := r.nodes[roleA].r
	a.selfChecked(a.hash)
	say := func(role int, rule uint8) {
		t.Helper()
		if err := a.peerChecked(r.net.open(roleA, role), rule); err != nil {
			t.Fatal(err)
		}
	}
	waits := func(when string, want bool) {
		t.Helper()
		if err := a.everyNodeLooked(a.hash); (err != nil) != want || want && !strings.Contains(err.Error(), "missing-report") {
			t.Errorf("%s: %v", when, err)
		}
	}
	a.confirmed = nil
	say(roleB, earlierRuleClients|earlierRulePhaseSlots)
	say(roleC, earlierRuleClients)
	waits("C is not marked", true)
	say(roleC, earlierRuleSnapshots|earlierRulePhaseSlots)
	waits("C has another key", true)
	say(roleC, earlierRuleClients|earlierRulePhaseSlots)
	waits("all are marked", false)

	runs := a.roles.cfg.runs
	a.roles.cfg.runs = nil
	defer func() { a.roles.cfg.runs = runs }()
	for _, rule := range []uint8{earlierRuleClients, earlierRuleClients | earlierRulePhaseSlots} {
		a.confirmed = nil
		say(roleB, rule)
		waits("without runs, B only", true)
		say(roleC, rule)
		waits("without runs", false)
	}
}
