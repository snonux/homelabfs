//go:build linux

package daemoncli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
)

func rvServing(s *serveCluster, a record.NormalAuthority) (n int) {
	for _, serve := range s.serves {
		st, known := serve.node.Readiness().Status(a.Closure)
		if serve.node.Replication().Ready() == nil || known && st.Phase == recovery.Serving {
			n++
		}
	}
	return n
}

// The steps by hand, over the real sessions. D's vote goes with its session, at every place between its vote and A's.
func TestReviewFourth2LostSessionOfD(t *testing.T) {
	s := newServeClusterOf(t, 4)
	o, pointer := defaultServeOptions, new(orderedPointer)
	o.grants, o.activations = noGrants{}, pointer
	o.tick, o.timeout, o.restartPort = 20*time.Millisecond, 4*time.Second, freePort(t)
	o.replicaBoot = func() string { return fmt.Sprintf("%032x", 7) }
	for i, c := range s.configs {
		restartKeys(&c)
		c.AllOriginPromises, c.AllOriginPromiseGeneration = true, uuidN(11).String()
		s.configs[i] = c
		writeAllOrigin(t, configName(c), c)
	}
	s.start(o)
	a := s.install(0, 1)
	pointer.value.Store(&passPeer{a: a})
	s.await("four installed", func() bool {
		return !slices.ContainsFunc(s.serves, func(x *replicationServe) bool { return !x.node.Replication().Installed() })
	})
	var atts []normalnode.FormationAttestation
	for _, srv := range s.serves {
		att, err := srv.node.FormationAttest(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		atts = append(atts, att)
	}
	m, err := normalnode.NewFormationManifest(uuidN(77), a, atts)
	if err != nil {
		t.Fatal(err)
	}
	c := normalnode.FormationCommit{Manifest: m}
	for _, srv := range s.serves {
		r, err := srv.node.FormationPrepare(t.Context(), m)
		if err != nil {
			t.Fatal(err)
		}
		c.Receipts = append(c.Receipts, r)
	}
	var f []*firstFormation
	for i := range s.serves {
		f = append(f, &firstFormation{local: atts[i], commit: c, id: m.Formation})
	}
	step := func(of ...int) {
		for _, i := range of {
			f[i].step(t.Context(), s.serves[i])
		}
	}
	votes := func(i int) {
		t.Helper()
		s.await("vote of "+itoa(i), func() bool { step(i); return f[i].announced != (normalnode.FormationLinks{}) })
	}
	none := func(why string) {
		t.Helper()
		for range 20 {
			step(0, 1, 2)
			time.Sleep(5 * time.Millisecond)
		}
		if n := rvServing(s, a); n != 0 || f[0].committed {
			t.Fatalf("%s: %d serve, A committed %v", why, n, f[0].committed)
		}
	}
	votes(1)
	votes(2)
	none("without D's vote")
	votes(3)
	time.Sleep(50 * time.Millisecond) // it arrives
	reviewReplaceFirstSession(t, s, f[3].local.Member)
	none("D's vote was on a session that is gone")
	t.Logf("A says: %s", f[0].lacks)

	old := f[3].announced
	s.await("A commits once D voted again", func() bool { step(3, 0); return f[0].committed })
	if f[3].announced == old {
		t.Error("D did not vote again")
	}
	if f[3].committed {
		t.Fatal("D committed already, the test says nothing")
	}
	// A's vote may be lost now, for D and for B.
	reviewReplaceFirstSession(t, s, f[3].local.Member)
	reviewReplaceFirstSession(t, s, f[1].local.Member)
	s.await("all serve", func() bool {
		step(0, 1, 2, 3)
		return f[1].committed && f[2].committed && f[3].committed && s.allReady()
	})
	if n := rvServing(s, a); n != 4 {
		t.Fatalf("%d serve", n)
	}
}

// No attestation of D: no manifest, no receipt, no right.
func TestReviewFourth2NoWordOfD(t *testing.T) {
	x := startFour(t)
	x.must(ordered(x.fromConfigs()))
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	a, err := readAuthority(x.dst)
	if err != nil {
		t.Fatal(err)
	}
	three := *x.serveCluster
	three.serves = three.serves[:3]
	carryOrderedRecords(t, &three, "attestation")
	time.Sleep(500 * time.Millisecond)
	if n := rvServing(x.serveCluster, a); n != 0 {
		t.Fatalf("%d serve", n)
	}
	for m := range 3 {
		st := x.serves[m].formation.status()
		if st.Formed || !strings.Contains(st.Waits, "attestation.json") && !strings.Contains(st.Waits, "attestations of the other") {
			t.Errorf("node %d: %+v", m, st)
		}
		if present(filepath.Join(x.dirs[m], formationFile(nodeOf(t, x.configs[m]), "receipt"))) {
			t.Errorf("node %d gave its receipt", m)
		}
	}
}

// D has data of an earlier life: a formation record, and a journal of the volume.
func TestReviewFourth2EarlierLifeOfD(t *testing.T) {
	x := startFour(t)
	x.must(ordered(x.fromConfigs()))
	x.registers()
	if err := os.MkdirAll(filepath.Join(x.configs[3].ControlDir, "formation-v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	installFirst(t, x.serveCluster, x.dst)
	a, err := readAuthority(x.dst)
	if err != nil {
		t.Fatal(err)
	}
	three := *x.serveCluster
	three.serves = three.serves[:3]
	carryOrderedRecords(t, &three, "attestation")
	x.await("D ends its formation", func() bool { return strings.HasPrefix(x.serves[3].formation.status().Waits, formationEnded) })
	time.Sleep(300 * time.Millisecond)
	if n := rvServing(x.serveCluster, a); n != 0 {
		t.Fatalf("%d serve", n)
	}
	t.Logf("D: %s", x.serves[3].formation.status().Waits)
}

func rvTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(p)
		out[strings.TrimPrefix(p, root)] = string(raw)
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return out
}

// C and D both come back, C twice. A goes on, alone with B too, and what they had is there byte for byte.
func TestReviewFourth2NoReturnOfCAndD(t *testing.T) {
	x := formFour(t)
	x.creates(2)
	x.creates(3)
	pins := map[int]record.Launch{}
	before := map[int]map[string]string{}
	for _, m := range []int{2, 3} {
		id := x.serves[m].node.Identity()
		pins[m] = record.Launch{Node: id.Node, Incarnation: id.Incarnation}
		x.goes(m)
		before[m] = rvTree(t, x.configs[m].ControlDir)
	}
	x.creates(1)
	waits := func(m int) {
		x.again(m)
		x.await("node "+itoa(m)+" waits", func() bool {
			st, known := x.serves[m].node.Readiness().Status(x.e.auth.Closure)
			return known && st.Hold == recovery.Waiting
		})
		st, _ := x.serves[m].node.Readiness().Status(x.e.auth.Closure)
		t.Logf("node %d: %s %q", m, st.Phase, st.Reason)
	}
	waits(2)
	waits(3)
	x.creates(1)
	x.stopOne(2)
	x.again(2) // a third launch: mayReturn refuses it, with three nodes too
	x.await("the third launch is refused", func() bool { return strings.Contains(x.logs[2].String(), "restart driver failed (fail closed)") })
	x.creates(1)
	r := x.serves[0].node.Replication()
	if err := r.Ready(); err != nil {
		t.Fatal(err)
	}
	for m, was := range pins {
		if pin, ok := r.Authorizer().Expected(was.Node); !ok || pin != was {
			t.Errorf("A expects %+v of node %d", pin, m)
		}
		if x.serves[m].node.Replication().Ready() == nil {
			t.Errorf("node %d serves", m)
		}
		now := rvTree(t, x.configs[m].ControlDir)
		for name, raw := range before[m] {
			if now[name] != raw && name != "/journal-ends-v1" { // the note of a clean stop, which each start takes away
				t.Errorf("node %d: %s changed (%d to %d bytes)", m, name, len(raw), len(now[name]))
			}
		}
		for name := range now {
			if _, had := before[m][name]; !had {
				t.Logf("node %d: new %s", m, name)
			}
		}
	}
	if l := x.logs[0].String(); strings.Contains(l, "panic") {
		t.Error(l)
	}
}

func TestReviewFourth2Registry(t *testing.T) {
	ids := []fsapi.UUID{uuidN(2), uuidN(3), uuidN(4), uuidN(5), uuidN(6)}
	nodes := func(n int, retired ...int) (m cluster.Config) {
		m = cluster.Config{Cluster: uuidN(1), Revision: 1}
		for i, id := range ids[:n] {
			a := cluster.Admitted
			if slices.Contains(retired, i) {
				a = cluster.Removed
			}
			m.Nodes = append(m.Nodes, cluster.Node{ID: id, Admission: a})
		}
		return m
	}
	of := func(admitted, copies []fsapi.UUID, a, b int) record.NormalAuthority {
		return record.NormalAuthority{Cluster: uuidN(1), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Admitted: admitted,
			Sequencer: record.Launch{Node: ids[a], Incarnation: uuidN(30)}, OwnerPartner: record.Launch{Node: ids[b], Incarnation: uuidN(31)},
			Volumes: []record.NormalVolume{{Volume: uuidN(7), Configuration: uuidN(15), Epoch: 1, Replicas: copies}}}
	}
	for name, c := range map[string]struct {
		m  cluster.Config
		a  record.NormalAuthority
		ok bool
	}{
		"three":                         {nodes(3), of(ids[:3], ids[:3], 0, 1), true},
		"four":                          {nodes(4), of(ids[:4], ids[:3], 0, 1), true},
		"four, A is the last":           {nodes(4), of(ids[:4], ids[1:4], 3, 1), true},
		"four, one retired, three":      {nodes(4, 3), of(ids[:3], ids[:3], 0, 1), true},
		"five, one retired, four":       {nodes(5, 4), of(ids[:4], ids[:3], 0, 1), true},
		"four, A has no copy":           {nodes(4), of(ids[:4], ids[:3], 3, 1), false},
		"four, B has no copy":           {nodes(4), of(ids[:4], ids[:3], 0, 3), false},
		"a copy at a fifth node":        {nodes(4), of(ids[:4], []fsapi.UUID{ids[0], ids[1], ids[4]}, 0, 1), false},
		"a copy at a retired node":      {nodes(4, 3), of(ids[:3], []fsapi.UUID{ids[0], ids[1], ids[3]}, 0, 1), false},
		"three with two copies":         {nodes(3), of(ids[:3], ids[:2], 0, 1), false},
		"four with two copies":          {nodes(4), of(ids[:4], ids[:2], 0, 1), false},
		"four with four copies":         {nodes(4), of(ids[:4], ids[:4], 0, 1), false},
		"five":                          {nodes(5), of(ids[:5], ids[:3], 0, 1), false},
		"three of a registry of four":   {nodes(4), of(ids[:3], ids[:3], 0, 1), false},
		"four of a registry of three":   {nodes(3), of(ids[:4], ids[:3], 0, 1), false},
		"four, of which one is retired": {nodes(4, 3), of(ids[:4], ids[:3], 0, 1), false},
		"two":                           {nodes(2), of(ids[:2], ids[:2], 0, 1), false},
	} {
		v, err := registryVolume(c.m, c.a, spareNode{})
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if err == nil && len(v.Members) != 3 {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

// --also in four nodes: another volume whose copies are at other nodes, and wrong ones.
func TestReviewFourth2Also(t *testing.T) {
	s := newServeClusterOf(t, 4)
	m, err := (cluster.JSONFile{Path: s.configs[0].AllOriginCluster}).Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var ids []fsapi.UUID
	for _, c := range s.configs {
		ids = append(ids, nodeOf(t, c))
	}
	make := func(n byte, a, b int, copies ...int) record.NormalAuthority {
		var of []fsapi.UUID
		for _, i := range copies {
			of = append(of, ids[i])
		}
		return record.NormalAuthority{Cluster: uuidN(1), Registry: uuidN(10), RegistryRevision: 1, RecoveryGeneration: uuidN(11), Closure: uuidN(n + 100), ManifestVersion: 1,
			Admitted: sortedIDs(slices.Clone(ids)...), FenceLineage: []record.Hash{{1}},
			Sequencer: record.Launch{Node: ids[a], Incarnation: uuidN(n + 110)}, OwnerPartner: record.Launch{Node: ids[b], Incarnation: uuidN(n + 120)},
			Volumes: []record.NormalVolume{{Volume: uuidN(n), Generation: uuidN(n + 130), Configuration: uuidN(n + 140), Epoch: 1, Replicas: sortedIDs(of...)}}}
	}
	first := make(7, 0, 1, 0, 1, 2)
	v, err := registryVolume(m, first, spareNode{})
	if err != nil {
		t.Fatal(err)
	}
	m.Volumes = []cluster.Volume{v}
	got, err := withOthers(m, first, []string{writeSource(t, make(8, 3, 2, 1, 2, 3), nil), writeSource(t, make(9, 1, 3, 0, 1, 3), nil)}, spareNode{})
	if err != nil || len(got.Volumes) != 3 {
		t.Fatalf("%+v, %v", got, err)
	}
	three := make(8, 0, 1, 0, 1, 2)
	three.Admitted = sortedIDs(ids[0], ids[1], ids[2])
	if _, err := withOthers(m, first, []string{writeSource(t, three, nil)}, spareNode{}); err == nil {
		t.Error("an authority of three of the four nodes")
	}
	if _, err := withOthers(m, first, []string{writeSource(t, make(8, 0, 1, 0, 1, 2, 3), nil)}, spareNode{}); err == nil {
		t.Error("four copies")
	}
}

// Every mixture of two formats in the files, and the fourth place filled wrongly.
func TestReviewFourth2Files(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := func(format uint64, m int) string {
		x := firstNode{formation: uuidN(77).String(), firstIdentity: firstIdentity{Version: format, Cluster: uuidN(1).String(), Revision: 3, Registry: strings.Repeat("ab", 32), Volume: uuidN(7).String(), Promise: uuidN(11).String(),
			Port: 7000, Node: uuidN(byte(m + 2)).String(), Incarnation: uuidN(byte(m + 20)).String()}}
		return writeIdentity(t, filepath.Join(dir, fmt.Sprintf("f%d-%d", format, m)), x.file())
	}
	try := func(files []string, ord bool) error {
		dst := filepath.Join(dir, "source")
		args := fromIdentities(files, dst)
		if ord {
			args = ordered(args)
		}
		err := Run(t.Context(), args, io.Discard, io.Discard)
		if (err == nil) != present(dst) {
			t.Errorf("%v, and the file is there: %v", err, present(dst))
		}
		_ = os.Remove(dst)
		return err
	}
	passed := 0
	for n := 3; n <= 4; n++ {
		total := 1
		for range n {
			total *= 4
		}
		for mix := range total {
			var files []string
			var formats []uint64
			for m, rest := 0, mix; m < n; m, rest = m+1, rest/4 {
				formats = append(formats, uint64(rest%4+1))
				files = append(files, file(formats[m], m))
			}
			for _, ord := range []bool{false, true} {
				want := uint64(1)
				if ord {
					want++
				}
				if n == 4 {
					want += 2
				}
				ok := !slices.ContainsFunc(formats, func(f uint64) bool { return f != want })
				if err := try(files, ord); (err == nil) != ok {
					t.Errorf("%v, ordered %v: %v", formats, ord, err)
				} else if ok {
					passed++
				}
			}
		}
	}
	if passed != 4 {
		t.Errorf("%d passed", passed)
	}
	good := []string{file(4, 0), file(4, 1), file(4, 2), file(4, 3)}
	for i := range 3 {
		if err := try([]string{good[0], good[1], good[2], good[i]}, true); err == nil {
			t.Errorf("--d is the file of node %d again", i)
		} else {
			t.Log(err)
		}
	}
	args := ordered(fromIdentities(good, filepath.Join(dir, "source")))
	if err := Run(t.Context(), slices.Insert(args, len(args)-2, "--d", good[3]), io.Discard, io.Discard); err == nil {
		t.Error("--d twice")
	}
}

// A node that returns tries its exchange, while A has the exact evidence of its state: does A's log or latch say anything of it?
func TestReviewFourth2NoLatch(t *testing.T) {
	x := formFour(t)
	x.creates(3)
	x.goes(3)
	x.again(3)
	x.await("D waits", func() bool {
		st, known := x.serves[3].node.Readiness().Status(x.e.auth.Closure)
		return known && st.Hold == recovery.Waiting
	})
	sessions := normalnode.RestartSessions{Node: x.serves[0].node}
	if _, _, ok := sessions.Candidate(); ok {
		t.Error("A offers a return")
	}
	want, err := sessions.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []int{2, 3} {
		id := x.serves[m].node.Identity()
		id.Incarnation = uuidN(200)
		if err := sessions.Negotiate(id, uuidN(201), want); !errors.Is(err, normalnode.ErrNotReady) {
			t.Errorf("node %d: %v", m, err)
		}
	}
	m := x.serves[0].formation.commit.Manifest
	if _, ok := sessions.FormationLinks(m); ok {
		t.Error("links without D")
	}
	x.creates(1)
	x.creates(2)
}
