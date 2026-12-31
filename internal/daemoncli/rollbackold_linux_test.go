//go:build linux

package daemoncli

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/recovery/rollback/olddir"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// unlocked gives daemon m a copy of its stopped directory in the same place: an A that published keeps the lock for as long as this process lives.
func (x *rolling) unlocked(m int) {
	x.t.Helper()
	dir := x.configs[m].ControlDir
	kept := filepath.Join(shortBase(x.t), "kept")
	copyTree(x.t, dir, kept, false)
	if err := errors.Join(os.Rename(dir, filepath.Join(filepath.Dir(kept), "was")), os.Rename(kept, dir)); err != nil {
		x.t.Fatal(err)
	}
}

// at runs one of the commands of a rollback at the control directory of daemon m, and gives what it wrote.
func (x *rolling) at(m int, name string, args ...string) ([]byte, error) {
	x.t.Helper()
	out := filepath.Join(shortBase(x.t), "out")
	var said, logs bytes.Buffer
	err := Run(x.t.Context(), append([]string{name, "--config", configName(x.configs[m]), "--out", out}, args...), &said, &logs)
	raw, readErr := os.ReadFile(out)
	if (err == nil) != (readErr == nil) {
		x.t.Fatalf("%s: %v, and the file: %v", name, err, readErr)
	}
	return raw, err
}

func (x *rolling) state(m int) rollback.Statement {
	x.t.Helper()
	raw, err := x.at(m, "rollback-state", "--set", uuidN(0xc1).String())
	if err != nil {
		x.t.Fatal(err)
	}
	s, err := rollback.DecodeStatement(raw)
	if err != nil {
		x.t.Fatal(err)
	}
	return s
}

func (x *rolling) digest(m int) record.Hash {
	x.t.Helper()
	d, err := x.state(m).Digest()
	if err != nil {
		x.t.Fatal(err)
	}
	return d
}

func (x *rolling) does(m int, name string, o rollback.Order) (rollback.Answer, error) {
	x.t.Helper()
	raw, err := o.Encode()
	if err != nil {
		x.t.Fatal(err)
	}
	file := filepath.Join(shortBase(x.t), "order")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		x.t.Fatal(err)
	}
	if raw, err = x.at(m, name, "--order", file); err != nil {
		return rollback.Answer{}, err
	}
	return rollback.DecodeAnswer(raw)
}

// The way of three old directories of real daemons: stated, shut, and retired for the record of the new A.
func TestOldDirectoriesAreStatedShutAndRetired(t *testing.T) {
	x := newRolling(t)
	for m := range x.configs {
		x.unlocked(m)
	}
	before := readTree(t, x.configs[0].ControlDir)
	var stated [3]rollback.Statement
	for m := range stated {
		s := x.state(m)
		stated[m] = s
		own := 0
		for _, j := range s.Streams {
			if j.Last == nil || j.Last.Sequence == 0 {
				t.Errorf("node %d: a journal without a last frame: %+v", m, j)
			}
			if !j.Copy {
				own++
			}
		}
		if s.Node.String() != x.configs[m].NodeID || own != len(s.Launches) || len(s.Streams) < 2 || s.Epoch != x.before.Volumes[0].Epoch ||
			len(s.Authorities) != 1 || !slices.Contains(s.Generations, x.before.RecoveryGeneration) || s.Emergency || len(s.Shut)+len(s.Losses) != 0 {
			t.Fatalf("node %d: %+v", m, s)
		}
		if m < 2 && len(s.Set.Records) == 0 {
			t.Errorf("node %d has no record of the set", m)
		}
	}
	highest, under := uint64(0), hashOfAuthority(t, x.before)
	for m, s := range stated {
		if len(s.Slots) != 1 || s.Slots[0].Authority != under {
			t.Fatalf("node %d: %+v", m, s.Slots)
		}
		highest = max(highest, s.Slots[0].Slot)
	}
	if highest < 12 { // C may have been stopped before it had the last of them
		t.Fatalf("the highest slot is %d", highest)
	}
	if after := readTree(t, x.configs[0].ControlDir); !maps.EqualFunc(before, after, bytes.Equal) {
		t.Fatal("a statement changed the directory")
	}

	x.startOne(0, x.opts())
	if _, err := x.at(0, "rollback-state"); err == nil || !strings.Contains(err.Error(), "a daemon of this node runs") {
		t.Fatalf("beside a daemon: %v", err)
	}
	x.stopOne(0)
	x.unlocked(0)
	order := rollback.Order{Step: rollback.StepShut, Transition: uuidN(0x71), Plan: record.Hash{7}, Node: stated[0].Node}
	var err error
	if order.Statement, err = stated[0].Digest(); err != nil {
		t.Fatal(err)
	}
	if _, err := x.does(0, "rollback-shut", order); !errors.Is(err, olddir.ErrOrder) || present(filepath.Join(x.configs[0].ControlDir, cluster.ShutMarkName)) {
		t.Fatalf("a daemon ran since the statement: %v", err)
	}

	old := slices.Clone(x.configs[:])
	x.fresh(0x61, nil)
	x.made()
	x.stop()
	copy(x.configs[:], old)
	order.Transition, order.Plan = x.terms.Transition, record.Hash{0x50, byte(x.terms.Epoch)}
	for m, c := range old {
		o := order
		if o.Node, err = fsapi.ParseUUID(c.NodeID); err != nil {
			t.Fatal(err)
		}
		o.Statement = x.digest(m)
		retire := o
		retire.Step = rollback.StepRetire
		if retire.Start, err = x.frames.Encode(); err != nil {
			t.Fatal(err)
		}
		if _, err := x.does(m, "rollback-retire", retire); !errors.Is(err, olddir.ErrOrder) {
			t.Fatalf("a retirement before the shut: %v", err)
		}
		for range 2 {
			if a, err := x.does(m, "rollback-shut", o); err != nil || a.By != o.Transition || a.Node != o.Node || a.What == (record.Hash{}) {
				t.Fatalf("%+v, %v", a, err)
			}
			if a, err := x.does(m, "rollback-retire", retire); err != nil || a.By != o.Transition || a.What == (record.Hash{}) {
				t.Fatalf("%+v, %v", a, err)
			}
			if got := x.digest(m); got != o.Statement {
				t.Fatalf("the statement is %x behind the shut and %x before", got, o.Statement)
			}
		}
		if s := x.state(m); !slices.Equal(s.Shut, []record.UUID{o.Transition}) || !slices.Contains(s.Generations, x.terms.Generation) {
			t.Fatalf("%+v", s)
		}
	}
	x.refusesAll(0)
	x.retired(0)
}

// refusesAll: nothing starts on the shut directory of daemon m, or changes it.
func (x *rolling) refusesAll(m int) {
	t, c := x.t, x.configs[m]
	t.Helper()
	source := filepath.Join(shortBase(t), "authority")
	raw, err := record.EncodeNormalAuthority(x.before)
	if err = errors.Join(err, os.WriteFile(source, raw, 0o600)); err != nil {
		t.Fatal(err)
	}
	before := readTree(t, c.ControlDir)
	config, id := []string{"--config", configName(c)}, x.before.Cluster.String()
	for name, args := range map[string][]string{
		"replication-serve": config, "node-init": {"--control", c.ControlDir}, "journal-repair-tail": append(slices.Clone(config), "--disposable-validation"), "volume-init": append(slices.Clone(config), "--disposable-validation"),
		"authority-install":  append(slices.Clone(config), "--authority", source, "--cluster", id),
		"authority-register": append(slices.Clone(config), "--authority", source, "--cluster", id, "--etcd-cert", source, "--etcd-key", source),
	} {
		var out, logs bytes.Buffer
		if err := Run(t.Context(), append([]string{name}, args...), &out, &logs); !errors.Is(err, cluster.ErrShut) || !strings.Contains(err.Error(), cluster.ShutMarkName) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if s, err := startReplicationServe(t.Context(), c, slog.New(slog.DiscardHandler), x.opts()); !errors.Is(err, cluster.ErrShut) {
		t.Errorf("a start: %v, %v", s, err)
	}
	if after := readTree(t, c.ControlDir); !maps.EqualFunc(before, after, bytes.Equal) {
		t.Error("one of them changed the directory")
	}
}

// retired: the store of the old daemon closes the authority that it had.
func (x *rolling) retired(m int) {
	x.t.Helper()
	root, err := vfs.NewOS(x.t.Context(), x.configs[m].ControlDir)
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	s, err := promise.Open(x.t.Context(), root, promise.Config{Cluster: x.before.Cluster, Generation: x.before.RecoveryGeneration})
	if err != nil {
		x.t.Fatal(err)
	}
	if err := s.Closed(x.before); !errors.Is(err, promise.ErrRetired) {
		x.t.Fatalf("the old authority: %v", err)
	}
}

// A volume that was rolled back, formed and was taken over has every kind of file. Its statement knows the record of the loss, the formation,
// the epoch of the takeover and the last slot.
func TestAStatementAfterARollbackAndATakeover(t *testing.T) {
	x := newRolling(t)
	x.ordered = true
	x.ready(0x61)
	x.makes(4, 1, 2)
	x.takes(0xc2)
	x.takenOver()
	x.makes(3, 2)
	x.stop()
	loss := rollback.StatedLoss{Transition: x.terms.Transition, Generation: x.terms.Generation, Frame: sha256.Sum256(x.frames.Loss)}
	for m := range x.configs {
		x.unlocked(m)
		s := x.state(m)
		if !slices.Equal(s.Losses, []rollback.StatedLoss{loss}) || !slices.Equal(s.Committed, []record.Hash{x.hash}) || s.Serial != 1 || len(s.Shut) != 0 || s.Set == nil {
			t.Errorf("node %d: %+v", m, s)
		}
		if m > 0 && (s.Kept == nil || !slices.Contains(s.Kept.Lineage, x.hash)) {
			t.Errorf("node %d keeps %+v of the takeover, want the authority before it", m, s.Kept)
		}
		want := x.next.Volumes[0].Epoch
		if m > 0 {
			want++ // A was away
		}
		if s.Epoch < want || !slices.Contains(s.Generations, x.before.RecoveryGeneration) || !slices.Contains(s.Generations, x.next.RecoveryGeneration) || m > 0 && len(s.Authorities) < 2 {
			t.Errorf("node %d: epoch %d, want %d; generations %v, %d authorities", m, s.Epoch, want, s.Generations, len(s.Authorities))
		}
	}
}

// The second rollback supersedes one that ended between L3 and L7. The marks and the retirements of the first count, and the new
// directories that it leaves behind are stated, shut and retired as the old ones.
func TestASecondRollbackTakesTheShutOfTheFirst(t *testing.T) {
	x := newRolling(t)
	old := slices.Clone(x.configs[:])
	x.fresh(0x61, nil)
	x.made()
	for m := range x.configs {
		x.installs(m, nil)
	}
	x.waits(normalnode.ErrRestoredWaits, 0, 1, 2)
	x.stop()
	abandoned := slices.Clone(x.configs[:])
	node, err := fsapi.ParseUUID(old[0].NodeID)
	if err != nil {
		t.Fatal(err)
	}
	first := rollback.Order{Step: rollback.StepShut, Node: node, Transition: x.terms.Transition, Plan: record.Hash{0x50, byte(x.terms.Epoch)}}
	if first.Start, err = x.frames.Encode(); err != nil {
		t.Fatal(err)
	}
	x.configs[0] = old[0]
	x.unlocked(0)
	first.Statement = x.digest(0)
	if _, err := x.does(0, "rollback-shut", first); err != nil {
		t.Fatal(err)
	}
	first.Step = rollback.StepRetire
	if _, err := x.does(0, "rollback-retire", first); err != nil {
		t.Fatal(err)
	}

	x.fresh(0x71, nil)
	x.made()
	x.stop()
	second := rollback.Order{Step: rollback.StepShut, Node: node, Transition: x.terms.Transition, Plan: record.Hash{0x50, byte(x.terms.Epoch)}}
	if second.Start, err = x.frames.Encode(); err != nil {
		t.Fatal(err)
	}
	for i, c := range []Config{old[0], abandoned[0]} {
		x.configs[0] = c
		by := first.Transition
		if i == 1 {
			x.unlocked(0)
			by = second.Transition
			if s := x.state(0); len(s.Losses) != 1 || s.Losses[0].Transition != first.Transition || len(s.Launches) != 1 {
				t.Fatalf("the abandoned directory: %+v", s)
			}
		}
		o := second
		o.Statement = x.digest(0)
		if i == 0 {
			if _, err := x.does(0, "rollback-shut", o); !errors.Is(err, olddir.ErrOrder) {
				t.Fatalf("a mark of a transition that is not superseded: %v", err)
			}
		}
		o.Supersedes = []record.UUID{first.Transition}
		for _, step := range []rollback.Step{rollback.StepShut, rollback.StepRetire} {
			o.Step = step
			if a, err := x.does(0, "rollback-"+string(step), o); err != nil || a.By != by {
				t.Fatalf("%s: %+v, %v", step, a, err)
			}
		}
		x.retired(0)
	}
}

// A journal is read from its first frame to its last. Damage and a hole give no statement; the cut last frame of a daemon that was killed
// does, and then the frame before it is the last one. A journal that ends before the note of the last clean stop was set back.
func TestNoStatementOverADamagedJournal(t *testing.T) {
	x := newRolling(t)
	x.unlocked(1)
	dir := x.configs[1].ControlDir
	last := func(isCopy bool) (string, uint64) {
		for _, s := range x.state(1).Streams {
			if s.Copy == isCopy && s.Last.Sequence > 3 {
				if isCopy {
					return filepath.Join(dir, "normal-journal", receiver.CopyDirectory(s.Stream)), s.Last.Sequence
				}
				return filepath.Join(dir, "normal-journal", segment.OriginDirectory(s.Stream)), s.Last.Sequence
			}
		}
		t.Fatal("no such journal")
		return "", 0
	}
	stated := func() error { _, err := x.at(1, "rollback-state"); return err }
	for _, isCopy := range []bool{false, true} {
		journal, end := last(isCopy)
		file := func(n uint64) string { return filepath.Join(journal, segment.FrameName(n)) }
		for name, change := range map[string]func(raw []byte) []byte{
			"damage in the middle": func(raw []byte) []byte { raw[len(raw)/2] ^= 1; return raw },
			"a cut in the middle":  func(raw []byte) []byte { return raw[:len(raw)/2] },
			"a hole":               func([]byte) []byte { return nil },
			"set back":             func([]byte) []byte { return nil },
		} {
			n := end - 1
			if name == "set back" {
				n = end
			}
			whole, err := os.ReadFile(file(n))
			if err != nil {
				t.Fatal(err)
			}
			if raw := change(bytes.Clone(whole)); raw == nil {
				err = os.Remove(file(n))
			} else {
				err = os.WriteFile(file(n), raw, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := stated(); !errors.Is(err, olddir.ErrUnread) {
				t.Errorf("%s, copy %t: %v", name, isCopy, err)
			}
			if err := os.WriteFile(file(n), whole, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	journal, end := last(false)
	if err := errors.Join(os.Truncate(filepath.Join(journal, segment.FrameName(end)), 40), os.Remove(filepath.Join(dir, endsFile))); err != nil {
		t.Fatal(err)
	}
	if _, now := last(false); now != end-1 {
		t.Errorf("the last whole frame is %d, want %d", now, end-1)
	}
}
