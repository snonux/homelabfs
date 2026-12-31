package normalnode

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The node that came back behind a takeover with transactions gets its base as a file (r15 slice 7e).

// followsWithRuns is a node that was not of the pair and follows the successor, with an empty store.
func followsWithRuns(t *testing.T, a record.NormalAuthority, node record.UUID) (*Node, *keepstore.Takeovers) {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	store, err := keepstore.OpenTakeovers(t.Context(), disk, "takeovers", keepstore.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "authority")
	writeRaw(t, name, string(raw), 0o600)
	files, err := NewSuccessorFiles(name, node)
	if err != nil {
		t.Fatal(err)
	}
	return &Node{takeover: &takeoverStart{successors: files}, repl: &Replication{roles: &roleState{cfg: RoleConfig{runs: &runsConfig{takeovers: store}}}}}, store
}

// Either node of the pair writes the same file, and the node that came back takes it into its store. Then it has what a next pair needs, also
// as a new process and without the file.
func TestTheNodeThatCameBackTakesItsBaseWithTransactions(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{})
	if x == nil {
		t.Fatal("nothing selected")
	}
	x.closesOld()
	var raw [2][]byte
	for i, m := range n {
		if _, err := m.SaveBase(t.Context()); !errors.Is(err, ErrNoBase) {
			t.Fatalf("before V1: %v", err)
		}
		if _, err := m.v.ServeSuccessor(t.Context(), m.ask); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			names, err := m.SaveBase(t.Context())
			if err != nil || len(names) != 2 || names[1] != m.takeover.successors.BasePath(m.ask.Hash) {
				t.Fatal(names, err)
			}
		}
		var err error
		if raw[i], err = os.ReadFile(m.takeover.successors.BasePath(m.ask.Hash)); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(raw[0], raw[1]) {
		t.Fatal("the two nodes write other bytes")
	}
	next, hash := n[0].ask.Authority, n[0].ask.Hash
	back, store := followsWithRuns(t, x.old, x.old.Sequencer.Node)
	takes := func(node *Node) error { return node.takesBase(t.Context(), next, hash) }
	lacks := func(what string, node *Node) {
		t.Helper()
		if _, ok, err := store.Load(t.Context(), hash); ok || err != nil || node.repl.roles.hasBaseOf(next, hash) {
			t.Fatalf("%s: it has a base: %v", what, err)
		}
	}
	if err := takes(back); err != nil {
		t.Fatal(err)
	}
	lacks("no file", back)
	path := back.takeover.successors.BasePath(hash)
	puts := func(raw []byte, mode os.FileMode) {
		t.Helper()
		_ = os.Remove(path)
		writeRaw(t, path, string(raw), mode)
	}
	rng := rand.New(rand.NewPCG(7, 7))
	for range 40 {
		puts(raw[0][:rng.IntN(len(raw[0]))], 0o600)
		if err := takes(back); !errors.Is(err, ErrBaseFile) {
			t.Fatalf("cut: %v", err)
		}
		puts(flipped(raw[0], rng.IntN(len(raw[0]))), 0o600)
		if err := takes(back); !errors.Is(err, ErrBaseFile) {
			t.Fatalf("damaged: %v", err)
		}
		lacks("damaged", back)
	}
	puts(raw[0], 0o644)
	if err := takes(back); !errors.Is(err, ErrBaseFile) {
		t.Fatalf("a file that others read: %v", err)
	}
	other := record.Hash{9}
	writeRaw(t, back.takeover.successors.BasePath(other), string(raw[0]), 0o600)
	if err := back.takesBase(t.Context(), next, other); !errors.Is(err, ErrBaseFile) {
		t.Fatalf("the base of another authority: %v", err)
	}
	lacks("another one", back)

	puts(raw[0], 0o600)
	if err := takes(back); err != nil {
		t.Fatal(err)
	}
	k := back.repl.roles.succeeds(hash)
	if digest, ok := store.Digest(hash); !ok || digest != x.q.Agreed.Ledger || !back.repl.roles.hasBaseOf(next, hash) || !k.began() || k.runs.start != nil {
		t.Fatalf("%v, %+v", ok, k)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	again, _ := followsWithRuns(t, x.old, x.old.Sequencer.Node)
	again.repl.roles.cfg.runs.takeovers = store
	if err := takes(again); err != nil || !again.repl.roles.hasBaseOf(next, hash) {
		t.Fatal(err)
	}
	again.repl.roles.cfg.runs.takeovers = oneTakeover{} // of the tests: it is no store of this node
	if _, err := again.saveRuns(t.Context(), hash); !errors.Is(err, fsapi.Unsupported) {
		t.Fatal(err)
	}
}
