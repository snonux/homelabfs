package olddir

import (
	"encoding/hex"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The statement over the directories of real daemons is tested in internal/daemoncli (rollbackold_linux_test.go). Here a small directory is
// enough: what is refused, and an end behind each write.

var errCrash = errors.New("the test ends it here")

func id(n byte) record.UUID { return record.UUID{n, 6: 0x40, 8: 0x80, 15: n} }

func authority(t *testing.T, generation byte) (record.NormalAuthority, []byte, record.Hash) {
	t.Helper()
	a := record.NormalAuthority{Cluster: id(1), Registry: id(2), RegistryRevision: 1, RecoveryGeneration: id(generation), Closure: id(4), ManifestVersion: 1, ManifestSHA256: record.Hash{1},
		Admitted: []record.UUID{id(11), id(12), id(13)}, Volumes: []record.NormalVolume{{Volume: id(5), Generation: id(generation), Configuration: id(6), Epoch: 7, Replicas: []record.UUID{id(11), id(12), id(13)}}},
		Sequencer: record.Launch{Node: id(11), Incarnation: id(21)}, OwnerPartner: record.Launch{Node: id(12), Incarnation: id(22)}, FenceLineage: []record.Hash{{1}}}
	raw, err := record.EncodeNormalAuthority(a)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	return a, raw, hash
}

// small is a directory of node 11 that ran once and has an authority, a promise store and no journal yet.
func small(t *testing.T) Dir {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "control")
	birth := filepath.Join(dir, journalName, "birth-v1")
	if err := errors.Join(os.MkdirAll(birth, 0o700), os.WriteFile(filepath.Join(dir, "node.json"), []byte(`{"format_version":1,"node_id":"`+id(11).String()+`"}`), 0o600)); err != nil {
		t.Fatal(err)
	}
	l, err := cluster.Start(t.Context(), dir, id(1), id(11))
	if err != nil {
		t.Fatal(err)
	}
	a, _, _ := authority(t, 3)
	if err := errors.Join(os.WriteFile(filepath.Join(birth, "launch-"+l.Identity().Incarnation.String()), nil, 0o600), l.Close(), normalnode.InstallAuthorityFile(filepath.Join(dir, "authority"), a)); err != nil {
		t.Fatal(err)
	}
	return Dir{Control: dir, Authority: filepath.Join(dir, "authority"), Cluster: id(1), Node: id(11), Volume: id(5)}
}

// at does one thing as one command does. step, if not nil, runs behind each write.
func at[T any](t *testing.T, d Dir, step func(string) error, do func(*Held) (T, error)) (T, error) {
	t.Helper()
	h, err := Hold(t.Context(), d)
	if err != nil {
		var none T
		return none, err
	}
	defer func() { _ = h.Close() }()
	if step != nil {
		h.step = step
	}
	return do(h)
}

func state(t *testing.T, d Dir) (rollback.Statement, error) {
	t.Helper()
	return at(t, d, nil, func(h *Held) (rollback.Statement, error) { return h.State(t.Context(), record.UUID{}) })
}

func digest(t *testing.T, d Dir) record.Hash {
	t.Helper()
	s, err := state(t, d)
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// order is the one of transition n, with a kind 19 over the authority of the directory.
func order(t *testing.T, d Dir, n byte, supersedes ...record.UUID) rollback.Order {
	t.Helper()
	_, old, hash := authority(t, 3)
	plan := record.Hash{n}
	stream := record.OriginStream{Cluster: id(1), Volume: id(5), Generation: id(n + 1), Configuration: id(n + 2), Epoch: 8 + uint64(n), Origin: id(11), Journal: id(n + 3)}
	was := stream
	was.Generation, was.Configuration, was.Epoch = id(3), id(6), 7
	a := record.Launch{Node: id(11), Incarnation: id(n + 4)}
	cut := record.SelectedRef{Slot: record.OrderedSlot{Authority: hash, Sequencer: record.Launch{Node: id(11), Incarnation: id(21)}, Serial: 90},
		Certificate: record.NormalRef{Stream: was, Sequence: 5, Creator: record.Launch{Node: id(11), Incarnation: id(21)}, Kind: record.NormalSelectionKind, SHA256: record.Hash{5}}}
	open, errOpen := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: id(31), Creator: a, Payload: record.OriginOpen{Segment: id(32), MaximumBytes: 1 << 20}})
	loss, errLoss := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 2, Operation: id(33), Creator: a, Payload: record.NormalLossRecovery{Transition: id(n), Closure: id(4), NewGeneration: id(n + 1),
		Predecessors: []record.Hash{hash}, Cuts: []record.NormalCut{{Volume: id(5), Selected: cut}}, Excluded: []record.LossSuffix{{Stream: was, After: 9}}, UnknownOutcomes: 1,
		Namespace: record.NormalNamespace{Registry: id(2), Generation: id(n + 1), Serial: uint64(n)}, Preserved: []record.PreservedCopy{{Holder: record.Launch{Node: id(11), Incarnation: id(21)}, Stream: was, Manifest: record.Hash{1}}},
		Exclusions: []record.Hash{{2}}, Evidence: record.Hash{3}, Plan: plan, Approval: record.Hash{4}, Reservation: record.Hash{5}}})
	if err := errors.Join(errOpen, errLoss); err != nil {
		t.Fatal(err)
	}
	start, err := rollback.Start{Open: open, Loss: loss, Predecessors: [][]byte{old}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return rollback.Order{Step: rollback.StepShut, Transition: id(n), Node: id(11), Plan: plan, Statement: digest(t, d), Supersedes: supersedes, Start: start}
}

func do(t *testing.T, d Dir, o rollback.Order, step func(string) error) (rollback.Answer, error) {
	t.Helper()
	return at(t, d, step, func(h *Held) (rollback.Answer, error) {
		if o.Step == rollback.StepRetire {
			return h.Retire(t.Context(), o)
		}
		return h.Shut(t.Context(), o)
	})
}

// Each write of a shut and of a retirement is the last one once. The next call goes on, and gives the answer that an undisturbed one gives.
func TestAnEndBehindEachWriteGoesOn(t *testing.T) {
	writes := 0
	for end := 1; ; end++ {
		d := small(t)
		o := order(t, d, 40)
		n := 0
		step := func(string) error {
			if n++; n == end {
				return errCrash
			}
			return nil
		}
		for _, kind := range []rollback.Step{rollback.StepShut, rollback.StepRetire} {
			o.Step = kind
			a, err := do(t, d, o, step)
			if errors.Is(err, errCrash) {
				if got := digest(t, d); got != o.Statement {
					t.Fatalf("write %d: another statement", end)
				}
				a, err = do(t, d, o, nil)
			}
			if err != nil {
				t.Fatalf("write %d, %s: %v", end, kind, err)
			}
			again, err := do(t, d, o, nil)
			if err != nil || a != again || a.By != id(40) || a.Step != kind || a.What == (record.Hash{}) {
				t.Fatalf("write %d: %+v, then %+v, %v", end, a, again, err)
			}
		}
		if got := digest(t, d); got != o.Statement {
			t.Fatalf("write %d: another statement behind it all", end)
		}
		if n < end {
			writes = n
			break
		}
	}
	if writes != 10 { // the mark: 4, node.json: 2, the kept record: 3, the retirement: 1
		t.Errorf("%d writes were cut", writes)
	}
}

// What the retirement brings is in the statement and not in its digest: whoever makes the next generation, epoch or serial has to know it.
func TestARetirementRaisesTheStatement(t *testing.T) {
	d := small(t)
	before, err := state(t, d)
	if err != nil {
		t.Fatal(err)
	}
	o := order(t, d, 40)
	for _, o.Step = range []rollback.Step{rollback.StepShut, rollback.StepRetire} {
		if _, err := do(t, d, o, nil); err != nil {
			t.Fatal(err)
		}
	}
	s, err := state(t, d)
	if err != nil {
		t.Fatal(err)
	}
	if before.Epoch != 7 || s.Epoch != 48 || s.Serial != 40 || len(s.Slots) != 0 || !slices.Contains(s.Generations, id(41)) || !slices.Equal(s.Shut, []record.UUID{id(40)}) || len(s.Losses) != 0 {
		t.Fatalf("%+v", s)
	}
}

func TestOrdersThatDoNotFit(t *testing.T) {
	d := small(t)
	good := order(t, d, 40)
	for name, change := range map[string]func(*rollback.Order){
		"another step":           func(o *rollback.Order) { o.Step = rollback.StepRecord },
		"another node":           func(o *rollback.Order) { o.Node = id(12) },
		"of a new daemon":        func(o *rollback.Order) { o.Incarnation = id(21) },
		"no transition":          func(o *rollback.Order) { o.Transition = record.UUID{} },
		"no plan":                func(o *rollback.Order) { o.Plan = record.Hash{} },
		"no statement":           func(o *rollback.Order) { o.Statement = record.Hash{} },
		"another statement":      func(o *rollback.Order) { o.Statement[0] ^= 1 },
		"it supersedes itself":   func(o *rollback.Order) { o.Supersedes = []record.UUID{o.Transition} },
		"a retirement too early": func(o *rollback.Order) { o.Step = rollback.StepRetire },
	} {
		o := good
		change(&o)
		want := o.Step
		if want == rollback.StepRecord {
			want = rollback.StepShut
		}
		if _, err := at(t, d, nil, func(h *Held) (rollback.Answer, error) {
			if want == rollback.StepRetire {
				return h.Retire(t.Context(), o)
			}
			return h.Shut(t.Context(), o)
		}); !errors.Is(err, ErrOrder) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := cluster.CheckNotShut(d.Control); err != nil {
		t.Fatalf("one of them shut it: %v", err)
	}
	if _, err := do(t, d, good, nil); err != nil {
		t.Fatal(err)
	}
	other := good
	other.Plan[1] = 1
	if _, err := do(t, d, other, nil); !errors.Is(err, ErrOrder) {
		t.Errorf("another plan of the same transition: %v", err)
	}
	good.Step = rollback.StepRetire
	for name, start := range map[string][]byte{"nothing": nil, "the record of another transition": order(t, d, 60).Start} {
		o := good
		o.Start = start
		if _, err := do(t, d, o, nil); !errors.Is(err, ErrOrder) {
			t.Errorf("a retirement by %s: %v", name, err)
		}
	}
}

// A mark and a retirement of a superseded transition count, and nothing is written. Those of any other are refused.
func TestWhatASupersededTransitionDid(t *testing.T) {
	d := small(t)
	first, second := order(t, d, 40), order(t, d, 60, id(40))
	stranger := second
	stranger.Supersedes = []record.UUID{id(50)}
	for _, step := range []rollback.Step{rollback.StepShut, rollback.StepRetire} {
		first.Step, second.Step, stranger.Step = step, step, step
		if _, err := do(t, d, first, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := do(t, d, stranger, nil); !errors.Is(err, ErrOrder) {
			t.Fatalf("%s by a stranger: %v", step, err)
		}
		if a, err := do(t, d, second, nil); err != nil || a.By != id(40) {
			t.Fatalf("%s: %+v, %v", step, a, err)
		}
	}
	if present(filepath.Join(d.Control, keptName(id(60)))) {
		t.Error("the second kept its record, and retired nothing")
	}
	// Without the record of the loss nobody can say whose the retirement is.
	if err := os.Remove(filepath.Join(d.Control, keptName(id(40)))); err != nil {
		t.Fatal(err)
	}
	if _, err := do(t, d, second, nil); !errors.Is(err, ErrUnread) {
		t.Errorf("a retirement of nobody: %v", err)
	}
	if _, err := state(t, d); !errors.Is(err, ErrUnread) {
		t.Errorf("and its statement: %v", err)
	}
}

func present(name string) bool { _, err := os.Lstat(name); return err == nil }

// What is damaged, unknown or missing gives no statement. What a crash leaves does, and a dead socket is told.
func TestWhatGivesNoStatement(t *testing.T) {
	write := func(name, text string) func(*testing.T, Dir) error {
		return func(_ *testing.T, d Dir) error {
			name := filepath.Join(d.Control, name)
			return errors.Join(os.MkdirAll(filepath.Dir(name), 0o700), os.WriteFile(name, []byte(text), 0o600))
		}
	}
	lineage := "promise-v1/" + id(1).String() + "/" + id(3).String() + "/" + id(5).String() + "/"
	for name, damage := range map[string]func(*testing.T, Dir) error{
		"an unknown file":            write("notes", "x"),
		"an unknown tree":            write(journalName+"/origin-v4/x", "x"),
		"a damaged authority":        write("authority", "x"),
		"a damaged successor":        write("authority.successor-"+strings.Repeat("a", 64), "x"),
		"a copy of the authority":    write("authority.bak", "x"),
		"a damaged promise":          write(lineage+"p00000000000000000009-00000000000000000001.hfsp", "x"),
		"a damaged retirement":       write(lineage+"retired.hfsr", "x"),
		"a damaged answer":           write("participant-v1/"+id(1).String()+"/"+id(9).String()+"/s00001.hfsntpa", "x"),
		"a damaged join":             write("fence-join-v1/"+id(1).String()+"/"+strings.Repeat("a", 64)+"/x.hfsnjoi", "x"),
		"a damaged formation":        write("formation-v1/"+id(1).String()+"/committed.json", "{}"),
		"a damaged record of a book": write(bookName, "\x00\x00\x00\x3c"+strings.Repeat("x", 99)),
		"the book of before":         write(oldBook, "x"),
		"a frame that was set aside": write(journalName+"/replica-quarantine-v3/s1.frame", "x"),
		"a damaged artifact":         write(journalName+"/closure-v3/"+id(1).String()+"/"+id(4).String()+"/artifact-"+strings.Repeat("a", 64), "x"),
		"a launch of nobody":         write(journalName+"/birth-v1/launch-"+id(99).String(), ""),
		"a link": func(_ *testing.T, d Dir) error {
			return os.Symlink("/dev/null", filepath.Join(d.Control, "journal-ends-v1"))
		},
		"no launches": func(_ *testing.T, d Dir) error { return os.RemoveAll(filepath.Join(d.Control, "incarnations")) },
		"journals not mounted": func(_ *testing.T, d Dir) error {
			return os.RemoveAll(filepath.Join(d.Control, journalName, "birth-v1"))
		},
		"no journals": func(_ *testing.T, d Dir) error { return os.RemoveAll(filepath.Join(d.Control, journalName)) },
	} {
		d := small(t)
		if err := damage(t, d); err != nil {
			t.Fatal(err)
		}
		if s, err := state(t, d); !errors.Is(err, ErrUnread) {
			t.Errorf("%s: %+v, %v", name, s, err)
		}
	}
	d := small(t)
	d.Shorter = func() (string, error) { return "it ended with frame 9", nil }
	if _, err := state(t, d); !errors.Is(err, ErrUnread) {
		t.Errorf("journals that were set back: %v", err)
	}

	d = small(t)
	before := digest(t, d)
	for name, leave := range map[string]func(*testing.T, Dir) error{
		"a mark that never got its name":  write(cluster.ShutMarkName+".tmp", "{"),
		"a retirement that never got its": write(lineage+"retired.hfsr.tmp", "x"),
		"an empty directory of a stream": func(_ *testing.T, d Dir) error {
			return os.MkdirAll(filepath.Join(d.Control, journalName, "origin-v3"), 0o700)
		},
		"the socket of a daemon that died":  deadSocket,
		"a file that the configuration has": write("etcd.key", "x"),
	} {
		if err := leave(t, d); err != nil {
			t.Fatal(err)
		}
		d.Named = []string{filepath.Join(d.Control, "etcd.key")}
		if got := digest(t, d); got != before {
			t.Errorf("%s changes the digest", name)
		}
	}
	if s, err := state(t, d); err != nil || !slices.Equal(s.LeftOut, []string{"replication-admin.sock"}) {
		t.Errorf("%v, %v", s.LeftOut, err)
	}
	if err := write("journal-ends-v1.tmp", "HFSJREC\x00")(t, d); err != nil {
		t.Fatal(err)
	}
	if s, err := state(t, d); err != nil || !s.Emergency || digest(t, d) == before {
		t.Errorf("an emergency frame and a new file: %t, %v", s.Emergency, err)
	}
}

func deadSocket(t *testing.T, d Dir) error {
	t.Chdir(d.Control) // the name of a socket is short
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: "replication-admin.sock", Net: "unix"})
	if err != nil {
		return err
	}
	l.SetUnlinkOnClose(false)
	return l.Close()
}

// Only a new daemon of a rollback may have no authority, and only while it did nothing that needs one.
func TestADirectoryWithoutAnAuthority(t *testing.T) {
	d := small(t)
	d.Waits = true
	a, raw, hash := authority(t, 3)
	if err := os.Remove(d.Authority); err != nil {
		t.Fatal(err)
	}
	if s, err := state(t, d); err != nil || len(s.Authorities) != 0 {
		t.Fatalf("%+v, %v", s, err)
	}
	if err := os.WriteFile(d.Authority+".replaced-"+hex.EncodeToString(hash[:8]), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := state(t, d); !errors.Is(err, ErrUnread) {
		t.Errorf("an earlier authority and none now: %v", err)
	}
	if err := os.Remove(d.Authority + ".replaced-" + hex.EncodeToString(hash[:8])); err != nil {
		t.Fatal(err)
	}
	v := a.Volumes[0]
	stream := record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: id(12), Journal: id(77)}
	if err := os.MkdirAll(filepath.Join(d.Control, journalName, receiver.CopyDirectory(stream)), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := state(t, d); !errors.Is(err, ErrUnread) || !strings.Contains(err.Error(), "had one") {
		t.Errorf("a copy of a journal and no authority: %v", err)
	}
}

// Each record says in its own way whose slots it counts. One that does not say it makes no statement.
func TestWhoseASlotIs(t *testing.T) {
	a, _, own := authority(t, 3)
	b, _, _ := authority(t, 3)
	b.Volumes = slices.Clone(b.Volumes)
	b.Volumes[0].Epoch = 9
	next, err := record.NormalAuthorityHash(b)
	if err != nil {
		t.Fatal(err)
	}
	slot := func(h record.Hash, n uint64) record.OrderedSlot { return record.OrderedSlot{Authority: h, Serial: n} }
	promise := record.TransitionPromise{PredecessorAuthority: own}
	for name, x := range map[string]struct {
		v    any
		want map[record.Hash]uint64
	}{
		"a slot":                     {record.OriginChoice{Slot: slot(own, 4)}, map[record.Hash]uint64{own: 4}},
		"two authorities":            {[]record.OrderedSlot{slot(own, 9), slot(next, 2), slot(own, 3)}, map[record.Hash]uint64{own: 9, next: 2}},
		"a checkpoint":               {record.ClosureCheckpoint{Authority: next, Cut: record.SelectedRef{Slot: slot(own, 5)}, Slots: []record.SlotMapping{{Serial: 5}}, IssuedThrough: 7}, map[record.Hash]uint64{own: 7}},
		"a seal":                     {record.LifetimeSeal{Authority: own, IssuedThrough: 6}, map[record.Hash]uint64{own: 6}},
		"a report with a floor":      {record.LifetimeReport{Authority: own, Floor: &record.ReportFloor{Slot: 8}}, map[record.Hash]uint64{own: 8}},
		"a report of a takeover":     {record.OriginCloseReport{Promise: promise, IssuedThrough: 11}, map[record.Hash]uint64{own: 11}},
		"a recovery of a takeover":   {record.NormalRecovery{Authority: b, Predecessors: []record.NormalAuthority{a}, IssuedThrough: 12}, map[record.Hash]uint64{own: 12}},
		"a recovery with a cut":      {record.NormalRecovery{Authority: b, Selected: &record.SelectedRef{Slot: slot(own, 3)}, IssuedThrough: 12}, map[record.Hash]uint64{own: 12}},
		"a recovery of a lifetime":   {record.NormalRecovery{Authority: b, IssuedThrough: 12}, map[record.Hash]uint64{next: 12}},
		"a serial that is no slot":   {record.ReplicaPolicy{Authority: own, Serial: 40}, map[record.Hash]uint64{}},
		"the last of each authority": {[]record.AuthoritySerial{{Authority: own, Serial: 13}}, map[record.Hash]uint64{own: 13}},
	} {
		n := newNamed()
		if n.value(x.v); !maps.Equal(n.slots, x.want) || n.stray != nil {
			t.Errorf("%s: %v, want %v; %v", name, n.slots, x.want, n.stray)
		}
	}
	n := newNamed()
	if n.value(record.OrderStart{Serial: 4}); n.stray == nil {
		t.Error("a slot of nobody was left out without a word")
	}
}

// A promise names the first frame of a journal of a launch of this node, and the journal is not here. On a new disk that disk-fill made for a lost one
// that is so for good: nobody ever had a copy. Without the mark of that fill, or if the fill brought something of the journal, it was lost here.
func TestANewDiskLacksAJournalOfTheLostOne(t *testing.T) {
	for name, x := range map[string]struct {
		mark string // LAUNCH is the launch that wrote it
		gone bool
	}{
		"no mark":                {"", true},
		"an older disk":          {`{"launches":["LAUNCH"]}`, true},
		"a new one":              {`{"new_disk":true,"launches":["LAUNCH"]}`, false},
		"a new one, given twice": {`{"new_disk":true,"launches_without_a_frame":["LAUNCH"]}`, false},
		"of another launch":      {`{"new_disk":true,"launches":["` + id(50).String() + `"]}`, true},
		"it was brought":         {`{"authority":"AUTHORITY","new_disk":true,"launches":["LAUNCH"],"journals":[{"journal":"` + id(46).String() + `","ends":1}]}`, true},
		"another authority":      {`{"authority":"OTHER","new_disk":true,"launches":["LAUNCH"],"journals":[{"journal":"` + id(46).String() + `","ends":1}]}`, false},
		"of one nobody has":      {`{"authority":"` + strings.Repeat("77", 32) + `","new_disk":true,"launches_of_the_lost_disk":["LAUNCH"],"journals":[{"journal":"` + id(46).String() + `","ends":1}]}`, true},
		"recorded before":        {`{"new_disk":true,"launches_of_the_lost_disk":["LAUNCH"]}`, false},
		"nothing of it":          {`{"new_disk":true,"launches":["LAUNCH"],"journals":[{"journal":"` + id(46).String() + `","ends":0}]}`, false},
	} {
		d := small(t)
		s, err := state(t, d)
		if err != nil || len(s.Launches) != 1 {
			t.Fatal(s, err)
		}
		a, _, _ := authority(t, 3)
		a.Sequencer.Incarnation = s.Launches[0]
		hash, err := record.NormalAuthorityHash(a)
		if err != nil {
			t.Fatal(err)
		}
		promised(t, d, a, hash, 1)
		if x.mark != "" {
			_, _, here := authority(t, 3)
			_, raw, other := authority(t, 4)
			mark := strings.NewReplacer("LAUNCH", s.Launches[0].String(), "AUTHORITY", hex.EncodeToString(here[:]), "OTHER", hex.EncodeToString(other[:])).Replace(x.mark)
			if err := errors.Join(os.WriteFile(filepath.Join(d.Control, cluster.FillDoneName), []byte(mark), 0o600),
				os.WriteFile(d.Authority+".successor-"+hex.EncodeToString(other[:]), raw, 0o600)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err = state(t, d); (err != nil) != x.gone || x.gone && !strings.Contains(err.Error(), "and it is gone") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
