package daemoncli

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Four admitted nodes, of which D (daemon 3) has no copy of the volume (docs/design/Fourth-node.md, slice 1). Its writes are on its own disk, in
// A's memory and on the disk of B or C when they are acknowledged, and go to the three copies. It keeps no copy of anybody's journal.
func TestTheFourthNodeWritesAndReads(t *testing.T) {
	s := newClientClusterOf(t, 4)
	s.run(retentionServeOptions)
	root := s.root(3)
	if root != s.root(1) {
		t.Fatal("two nodes name different roots")
	}
	data := map[int][]byte{}
	file := map[int]fsapi.ObjectID{}
	for m := 1; m < 4; m++ {
		data[m] = bytes.Repeat([]byte("written through "+itoa(m)), 200)
		file[m] = s.must(m, createCommand(root, "f"+itoa(m))).Attr.Object
		s.must(m, fsapi.Command{Operation: fsapi.Write, Object: file[m], Data: data[m]})
	}
	for m := 1; m < 4; m++ {
		for of, want := range data {
			found := s.must(m, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "f" + itoa(of), Unreferenced: true})
			if found.Attr.Object != file[of] {
				t.Fatalf("daemon %d looked up %+v", m, found.Attr)
			}
			if got := s.must(m, fsapi.Command{Operation: fsapi.Read, Object: file[of], Size: 1 << 16}); !bytes.Equal(got.Data, want) {
				t.Fatalf("daemon %d read %d bytes of what %d wrote", m, len(got.Data), of)
			}
		}
	}
	stream, through := s.own(3), s.lastResult(3)
	s.converged(3, stream, through)
	s.stop()
	own := s.framesOf(3, stream)
	for m := range 3 {
		copied := s.framesOf(m, stream)
		if len(copied) < int(through) || len(copied) > len(own) {
			t.Fatalf("daemon %d holds %d of D's %d frames", m, len(copied), len(own))
		}
		for i := range copied {
			if !bytes.Equal(copied[i], own[i]) {
				t.Fatalf("daemon %d: frame %d differs from D's", m, i+1)
			}
		}
	}
	for name := range s.files(3) {
		if strings.Contains(name, "replica-v3") {
			t.Errorf("D keeps %s", name)
		}
	}
}

// D goes away between two writes. The others go on, and its work stays.
func TestTheFourthNodeGoesAway(t *testing.T) {
	s := newClientClusterOf(t, 4)
	s.run(retentionServeOptions)
	root := s.root(3)
	s.must(3, createCommand(root, "of D"))
	s.stopOne(3)
	for i := range 6 {
		s.must(1+i%2, createCommand(root, "g"+itoa(i)))
	}
	s.must(1, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "of D", Unreferenced: true})
	if err := s.serves[0].node.Replication().Ready(); err != nil {
		t.Fatal(err)
	}
}

// B goes away: D goes on as C does, since C's disk holds its writes too.
func TestTheFourthNodeWithoutB(t *testing.T) {
	s := newClientClusterOf(t, 4)
	s.run(retentionServeOptions)
	root := s.root(3)
	s.stopOne(1)
	for i := range 6 {
		s.must(2+i%2, createCommand(root, "g"+itoa(i)))
	}
}

// fourFresh starts four daemons that have nothing yet, and gives the command that makes their first authority.
func fourFresh(t *testing.T) (s *serveCluster, args []string, dst string) {
	t.Helper()
	s = newServeClusterOf(t, 4)
	args = []string{"authority-first", "--disposable-validation"}
	for i, role := range []string{"--a", "--b", "--c", "--d"} {
		c := &s.configs[i]
		withRetention(c)
		c.AllOriginClientIO = true
		writeAllOrigin(t, configName(*c), *c)
		args = append(args, role, configName(*c))
	}
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s.published = true
	s.start(retentionServeOptions)
	dst = filepath.Join(dir, "source")
	return s, append(args, "--output", dst), dst
}

// The commands make the authority of four nodes, from the configurations and from the files of four hosts, and D writes under it.
func TestAuthorityFirstOfFourNodes(t *testing.T) {
	s, args, dst := fourFresh(t)
	dir := filepath.Dir(dst)
	byFile := []string{"authority-first", "--disposable-validation", "--from-identities"}
	for m, role := range []string{"--a", "--b", "--c", "--d"} {
		name := filepath.Join(dir, "node"+itoa(m))
		if err := Run(t.Context(), identify(configName(s.configs[m]), name), io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		byFile = append(byFile, role, name)
	}
	refuse := func(what, want string, args []string) {
		t.Helper()
		var nothing = dst + ".no"
		err := Run(t.Context(), append(slices.Clone(args), "--output", nothing), io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), want) || present(nothing) {
			t.Errorf("%s: %v", what, err)
		}
	}
	all := args[:len(args)-2]
	refuse("three configurations of four", "one static registry", all[:len(all)-2])
	refuse("three files of four", "unsupported format 3", byFile[:len(byFile)-2])
	refuse("daemons that wait for no formation", "begins no ordered formation", append(slices.Clone(all), "--ordered"))
	refuse("their files for an ordered formation", "unsupported format 3", append(slices.Clone(byFile), "--ordered"))
	refuse("a node twice", "distinct nodes", append(slices.Clone(all[:len(all)-1]), all[3]))

	if err := Run(t.Context(), args, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), append(byFile, "--output", dst+".files"), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	a, err := readAuthority(dst)
	if err != nil {
		t.Fatal(err)
	}
	b, err := readAuthority(dst + ".files")
	if err != nil || !slices.Equal(a.Admitted, b.Admitted) || !slices.Equal(a.Volumes[0].Replicas, b.Volumes[0].Replicas) || !slices.Equal(a.FenceLineage, b.FenceLineage) {
		t.Fatalf("%+v\n%+v, %v", a, b, err)
	}
	d := s.serves[3].node.Identity().Node
	if len(a.Admitted) != 4 || !slices.Contains(a.Admitted, d) || len(a.Volumes[0].Replicas) != 3 || slices.Contains(a.Volumes[0].Replicas, d) {
		t.Fatalf("%+v", a)
	}
	installFirst(t, s, dst)
	s.await("four daemons ready", s.allReady)
	s.await("A has every report", func() bool { return s.serves[0].node.Replication().FirstWriteWait() == nil })
	c := &catchUpCluster{serveCluster: s}
	c.secondDisk()
	c.must(3, createCommand(c.root(3), "of D"))
}

// What does not know a fourth node is refused with its key.
func TestTheKeysThatFourNodesCannotHave(t *testing.T) {
	for _, c := range []Config{
		{AllOriginClientIO: true, AllOriginRetention: true},
		{AllOriginTakeover: true, AllOriginRetirement: true, AllOriginCheckpoints: true, AllOriginNamelessEnd: true},
		{AllOriginTakeover: true, AllOriginRetirement: true, AllOriginCheckpoints: true, AllOriginNFSLab: true, AllOriginNFSLabMount: true, AllOriginNFSLabTakeover: true, AllOriginNFSLabPartner: true},
	} {
		if err := checkFourthKeys(c); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]Config{
		"all_origin_snapshot_holder ": {AllOriginSnapshotHolder: "b"},
		"all_origin_nfs_lab ":         {AllOriginNFSLab: true},
		"all_origin_nfs_lab_mount ":   {AllOriginNFSLab: true, AllOriginNFSLabMount: true, AllOriginTakeover: true},
		"all_origin_retirement ":      {AllOriginRetirement: true},
		"all_origin_checkpoints ":     {AllOriginCheckpoints: true},
		"all_origin_transactions ":    {AllOriginTransactions: true, AllOriginTakeover: true},
		"all_origin_restored ":        {AllOriginRestored: true, AllOriginTakeover: true},
		"all_origin_replica_resync ":  {AllOriginReplicaResync: true, AllOriginTakeover: true},
	} {
		if err := checkFourthKeys(c); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A write of D is acknowledged only once B or C has it on its disk: then no takeover needs D's disk for it (normalnode, second_disk.go).
func TestTheFourthNodeWaitsForASecondDisk(t *testing.T) {
	s := newClientClusterOf(t, 4)
	opts := retentionServeOptions
	opts.tick = time.Second // a write that waits for a tick shows in the time
	s.run(opts)
	root := s.root(3)
	s.must(3, createCommand(root, "first"))
	choices := func(m int) (n int) {
		for _, raw := range s.framesOf(m, s.own(3)) {
			if ref, err := record.NormalReference(raw); err != nil {
				t.Fatal(err)
			} else if ref.Kind == record.NormalChoiceKind {
				n++
			}
		}
		return n
	}
	var took time.Duration
	for i := range 10 {
		began := time.Now()
		s.must(3, createCommand(root, "f"+itoa(i)))
		took += time.Since(began)
		if has := max(choices(1), choices(2)); has != i+2 {
			t.Fatalf("write %d of D was acknowledged, and B and C have %d choices", i+2, has)
		}
	}
	t.Logf("ten writes of D took %v", took)
	if took > 10*opts.tick/2 {
		t.Error("each waited for a tick")
	}
	s.stopOne(1)
	s.must(3, createCommand(root, "without B"))
	s.stopOne(2)
	// It asks for no slot then, which would stop the others.
	s.await("the end of the sessions with B and C", func() bool {
		r := s.serves[3].node.Replication()
		return !r.SessionReady(s.session(3, 1)) && !r.SessionReady(s.session(3, 2))
	})
	if _, err := s.call(3, clientRoot, createCommand(root, "without both")); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("without a second disk: %v", err)
	}
	if w := s.serves[0].node.Replication().SlotWait(); w != nil {
		t.Errorf("A waits for %v", w)
	}
}
