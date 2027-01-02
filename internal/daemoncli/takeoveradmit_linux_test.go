//go:build linux

package daemoncli

// A takeover takes a fourth node in, whose place was prepared from the start (docs/design/Fourth-node.md, slice 5): the lab of
// takeoverwhole_linux_test.go, with an authority of three nodes, and four in the registry, the policy and the allowlist of the fence broker.

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

func ofThreeAndAPlace(t *testing.T) {
	t.Helper()
	ofFour(t)
	labApart = true
	t.Cleanup(func() { labApart = false })
}

// prepared is a lab whose node D is in no authority yet.
func prepared(t *testing.T, more ...func(*serveOptions)) *wholeLab {
	t.Helper()
	ofThreeAndAPlace(t)
	l := newWholeLabWith(t, nil, more...)
	l.p.write(1, 2)
	return l
}

func (l *wholeLab) admits(lost int, more ...string) []string {
	return append([]string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[lost].NodeID, "--authority", hexHash(l.hash), "--admit", l.configs[3].NodeID}, more...)
}

// startsAdmitted brings D, whose disk is empty, what it needs from node from, and starts it. It serves then.
func (l *wholeLab) startsAdmitted(from, files int) {
	l.t.Helper()
	l.bringsNewDisk(from, 3, files)
	_, hash, _ := l.serves[from].node.Replication().InstalledAuthority()
	l.p.starts(3) // its guest was never stopped
	l.p.await("D under the successor", func() bool {
		_, has, ok := l.serves[3].node.Replication().InstalledAuthority()
		return ok && has == hash
	})
}

// admittedAre checks the authority of now at node m.
func (l *wholeLab) admittedAre(m int, want ...int) {
	l.t.Helper()
	var ids []record.UUID
	for _, i := range want {
		ids = append(ids, l.node(i))
	}
	if a := l.p.factsOf(m, m).Authority; !slices.Equal(a.Admitted, sortedIDs(ids...)) || len(a.Volumes[0].Replicas) != 3 {
		l.t.Fatalf("the authority at daemon %d: %+v", m, a)
	}
}

// A is lost, and the takeover at C takes D in. D starts for the first time in its life behind it and writes. Then B is lost: the next takeover
// stops the guest of D, and has each write that a client of D was told of.
func TestATakeoverTakesAFourthNodeIn(t *testing.T) {
	l := prepared(t)
	p := l.p
	l.ownInventory()
	l.stopOne(0)
	r, _, err := l.give(2, "takeover-start", l.admits(0)...)
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approvesEach(r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.ends()
	l.nowStops(1, 0, 0, 0)
	x := &activated{surveying: &surveying{lead: &lead{controller: &controller{t: t, s: l.serveCluster}, p: p}}}
	p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	x.goesOn() // D is not there yet, and nobody waits for it
	second := l.authorityIs(1, 2)
	for _, m := range []int{1, 2} {
		l.admittedAre(m, 0, 1, 2, 3)
	}
	l.startsAdmitted(2, 4)
	l.writesAt(3, "far", 90)
	if got := p.reads(3, "new"); got != "write 19" {
		t.Errorf("D reads %q", got)
	}
	x.writes("beside D")
	l.comesBackFrom(2, 0, second)
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
	l.writesAt(3, "last", 5)
	l.stopOne(3)
	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	l.stopOne(1)
	var attempt string
	p.await("a command that is taken", func() bool {
		r, _, err := l.give(0, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second))
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 1, 0, 1)
	third := l.authorityIs(2, 0)
	l.admittedAre(2, 0, 1, 2, 3)
	p.await("the first write", func() bool { return l.serves[2].node.Replication().FirstWriteWait() == nil })
	l.writesAt(0, "third", 3)
	if got := p.reads(0, "last"); got != "write 4" {
		t.Errorf("the last file of D has %q", got)
	}
	l.comesBackFrom(0, 3, third)
	l.writesAt(3, "again", 3)
}

// All three nodes live. C is given up so that D comes in, and A stays the sequencer in the launch that runs. C comes back behind it and keeps copies.
func TestAnOwnerThatStaysTakesAFourthNodeIn(t *testing.T) {
	l := prepared(t)
	p := l.p
	l.mu.Lock()
	l.at, l.lost = 0, l.node(2)
	l.mu.Unlock()
	was := launchOf(l.serves[0])
	l.stopOne(2)
	r, _, err := l.give(0, "takeover-start", l.admits(2, "--owner-stays")...)
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approvesEach(r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.ends()
	if now := launchOf(l.serves[0]); now != was {
		t.Errorf("A was started again: %v, %v", was, now)
	}
	second := l.authorityIs(0, 1)
	l.admittedAre(0, 0, 1, 2, 3)
	l.writesAt(1, "at B", 3)
	l.startsAdmitted(1, 4)
	l.writesAt(3, "far", 90)
	l.comesBackFrom(1, 2, second)
	l.writesAt(3, "with C", 3)
	for _, m := range []int{0, 1} {
		p.await("the copy of daemon "+itoa(m)+" at C", func() bool { return p.behind(m, 2) == 0 })
	}
	if got := p.reads(1, "with C"); got != "write 2" {
		t.Errorf("B reads %q", got)
	}
	l.nowStops(0, 0, 1, 0)
	r, _, err = l.give(0, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second), "--owner-stays", "--admit", l.configs[3].NodeID)
	if !errors.Is(err, errTakeoverRefused) || r.Attempt != "" || !slices.Contains(planNamesOf(r.Refused), takeover.BlockAdmit) {
		t.Errorf("D is taken in a second time: %+v, %v", r, err)
	}
}

// Each of these is refused before anything is written, and the volume goes on. D's daemon may run before: it has no authority, and nobody
// gives it a session.
func TestWhoIsNotTakenIn(t *testing.T) {
	l := prepared(t)
	p := l.p
	p.starts(3)
	l.stopOne(0)
	for what, c := range map[string]struct{ admit, want string }{
		"a node that nobody knows": {uuidN(99).String(), takeover.BlockAdmit},
		"one that is in already":   {l.configs[1].NodeID, takeover.BlockAdmit},
	} {
		args := l.admits(0)
		args[len(args)-1] = c.admit
		if r, _, err := l.give(2, "takeover-start", args...); !errors.Is(err, errTakeoverRefused) || r.Attempt != "" || !slices.Contains(planNamesOf(r.Refused), c.want) {
			t.Errorf("%s: %+v, %v", what, r, err)
		}
	}
	if got := l.reserved(2); got != "" {
		t.Errorf("an attempt is reserved: %s", got)
	}
	if _, err := p.call(3, clientRoot, createCommand(p.root(2), "too early")); err == nil {
		t.Error("D takes a write before anybody admitted it")
	}
	if _, _, ok := l.serves[3].node.Replication().InstalledAuthority(); ok {
		t.Error("D has an authority")
	}
	if err := l.serves[3].node.Replication().Ready(); err == nil {
		t.Error("D is ready")
	}
	p.ends()
}

// A cluster whose place for a fourth node was not prepared says so, and so does one with a key that does not go with four nodes.
func TestAFourthNodeWithoutAPlace(t *testing.T) {
	l := newWholeLab(t)
	l.stopOne(0)
	r, _, err := l.give(2, "takeover-start", append(l.named(), "--admit", uuidN(99).String())...)
	if !errors.Is(err, errTakeoverRefused) || r.Attempt != "" || !slices.Equal(planNamesOf(r.Refused), []string{takeover.BlockAdmit, takeover.BlockAdmit}) {
		t.Fatalf("%+v, %v", r, err)
	}
	if b := r.Refused[0]; !strings.Contains(b.Needs, "authority-first --spare") {
		t.Errorf("%+v", b)
	}
	l.p.ends()
}

// The way of an operator to a volume of three nodes with a prepared place: each command that is not told of it refuses, and with it the three form
// as ever, with four nodes in the policy of etcd. Without a fence broker no node can be taken in.
func TestAPlaceIsPrepared(t *testing.T) {
	ofThreeAndAPlace(t)
	x := newTakeoverFirst(t, func(_ int, c *Config, _ *serveOptions) { c.AllOriginNamelessEnd = true })
	refuses := func(what, want string, args []string) {
		t.Helper()
		var said bytes.Buffer
		if err := Run(t.Context(), args, &said, &said); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, %s", what, err, said.String())
		}
	}
	for m, c := range x.configs[:3] {
		x.must(ordered(identify(configName(c), x.files[m])))
	}
	byFiles := ordered(fromIdentities(x.files[:3], x.dst))
	with := func(id string) []string { return append(slices.Clone(byFiles), "--spare", id) }
	d := x.configs[3].NodeID
	refuses("files of a registry of four", "unsupported format 4", byFiles)
	refuses("one of the three", "is one of A, B and C", with(x.configs[1].NodeID))
	refuses("two of them", "need one --spare", append(with(d), "--spare", d))
	refuses("four and one more", "--d or --spare", append(with(d), "--d", x.files[2]))
	refuses("no node", "", with("D"))
	all := x.fromConfigs()
	byConfigs := ordered(append(slices.Delete(slices.Clone(all), len(all)-4, len(all)-2), "--spare", uuidN(99).String())) // without --d
	refuses("a node that the registry does not have", "not an admitted node", byConfigs)
	x.must(with(d))
	cert, key := x.etcd.pki.identity(t, "root", false)
	register := []string{"authority-register", "--config", configName(x.configs[0]), "--authority", x.dst, "--cluster", uuidN(1).String(), "--etcd-cert", cert, "--etcd-key", key}
	refuses("a registration without it", "--spare", register)
	refuses("a registration with another one", "not an admitted node", append(slices.Clone(register), "--spare", uuidN(99).String()))
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	carryOrderedRecords(t, x.serveCluster, "attestation")
	carryOrderedRecords(t, x.serveCluster, "receipt")
	x.await("the ordered formation", func() bool { return x.allReady() && len(x.serving()) == 3 })
	checkOrderedFloors(t, x.serveCluster, x.ctl)
	hash, err := record.NormalAuthorityHash(x.auth())
	if err != nil || len(x.auth().Admitted) != 3 {
		t.Fatal(x.auth(), err)
	}
	policy, err := x.ctl.GetPolicy(t.Context())
	if err != nil || len(policy.Policy.Registry.Nodes) != 4 || len(policy.Policy.Registry.Volumes[0].Members) != 3 {
		t.Fatalf("%+v, %v", policy, err)
	}
	l := &commandLab{&planLab{catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster, auth: x.auth()}, e: x.etcd, hash: hash}}
	l.areOpen()
	x.await("the first write", func() bool { return x.serves[0].node.Replication().FirstWriteWait() == nil })
	l.writesUntil(1, 0)
	for _, m := range []int{1, 2} {
		l.copyCheckpoint(m)
	}
	l.writes(2)
	l.becomes("no block", 2)
	l.stopOne(0)
	r, _, err := l.give(2, "takeover-start", append(l.named(), "--admit", d)...)
	if !errors.Is(err, errTakeoverRefused) || r.Attempt != "" || !slices.Equal(planNamesOf(r.Refused), []string{takeover.BlockAdmit, takeover.BlockAdmit}) {
		t.Fatalf("without an allowlist that has its guest: %+v, %v", r, err)
	}
	attempt := l.begins(2)
	if c := l.comesTo(2, "the end behind D5", func(c *admin.TakeoverController) bool { return c.Over && !c.Runs }); c.State != throughD5 || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
}

// The place stays over a takeover that takes nobody in, and the next one takes D in. Its daemon ran meanwhile, with nothing to do: it is
// stopped, gets the files and serves in its next start.
func TestALaterTakeoverTakesTheFourthNodeIn(t *testing.T) {
	l := prepared(t)
	p := l.p
	p.starts(3)
	second, files := l.comesBackBeside(3)
	for _, name := range files {
		l.brings(name)
	}
	p.startsOnCopy(0)
	p.await("A with the base", func() bool { return l.follows(second) })
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
		l.admittedAre(m, 0, 1, 2)
	}
	if _, _, ok := l.serves[3].node.Replication().InstalledAuthority(); ok {
		t.Fatal("D has an authority")
	}
	l.stopOne(3)
	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	l.stopOne(1)
	var attempt string
	p.await("a command that is taken", func() bool {
		r, _, err := l.give(0, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second), "--admit", l.configs[3].NodeID)
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 1, 0, 0)
	l.authorityIs(2, 0)
	l.admittedAre(0, 0, 1, 2, 3)
	p.await("the first write", func() bool { return l.serves[2].node.Replication().FirstWriteWait() == nil })
	l.writesAt(0, "third", 3)
	l.startsAdmitted(0, 5)
	l.writesAt(3, "of D", 5)
	if got := p.reads(0, "of D"); got != "write 4" {
		t.Errorf("A reads %q", got)
	}
}

// A daemon whose registry has four nodes does not start with a key that a volume of four cannot have: once D is in it would be too late.
func TestAPlaceKeepsTheKeysOut(t *testing.T) {
	ofThreeAndAPlace(t)
	s := newServeClusterOf(t, 4)
	for _, x := range []struct {
		nodes int
		want  bool
	}{{4, true}, {3, false}} {
		s.configs = s.configs[:x.nodes]
		name := filepath.Join(t.TempDir(), "cluster.json")
		if err := os.WriteFile(name, s.clusterJSON(serveAddress), 0o600); err != nil {
			t.Fatal(err)
		}
		err := checkFourthRegistry(t.Context(), Config{AllOriginTransactions: true, AllOriginTakeover: true}, cluster.JSONFile{Path: name})
		if (err != nil) != x.want || err != nil && !strings.Contains(err.Error(), "all_origin_transactions") {
			t.Errorf("%d: %v", x.nodes, err)
		}
		if err := checkFourthRegistry(t.Context(), Config{AllOriginTakeover: true}, cluster.JSONFile{Path: name}); err != nil {
			t.Errorf("%d: %v", x.nodes, err)
		}
	}
}
