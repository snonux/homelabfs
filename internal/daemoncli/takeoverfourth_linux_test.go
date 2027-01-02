//go:build linux

package daemoncli

// A takeover of four nodes, of which D keeps no copy (docs/design/Fourth-node.md, slice 3b): the lab of takeoverwhole_linux_test.go.

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/transport"
)

func ofFour(t *testing.T) {
	t.Helper()
	was := labNodes
	labNodes = 4
	t.Cleanup(func() { labNodes = was })
}

// A is lost, and D lives with a client that writes. The command at C stops the guests of A and of D, each with an approval of its own, and
// B and C go on with every write that a client of D was told of.
func TestATakeoverOfFourNodes(t *testing.T) {
	ofFour(t)
	l := newWholeLabWith(t, nil)
	l.secondDisk()
	l.p.write(1, 2, 3)
	l.p.goesOnFar(3, 80) // A has room for 63 changes, so its checkpoints and what it forgets go on with D
	if got := planNamesOf(l.plan(3, l.named()...).Blocks); !slices.Contains(got, normalnode.BlockNotInS) {
		t.Errorf("the plan of D has %v", got)
	}
	if _, _, err := l.give(3, "takeover-floors", "--volume", l.configs[3].VolumeID, "--new-guests"); err == nil || !strings.Contains(err.Error(), "keeps no copy") {
		t.Errorf("the floors of D: %v", err)
	}
	l.ownInventory() // the broker knows by what the four guests say of themselves which ones it may stop
	l.stopOne(0)
	if got := planNamesOf(l.plan(2, l.named()...).Blocks); len(got) != 0 {
		t.Errorf("the plan of C has %v", got)
	}
	attempt := l.begins(2)
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.ends()
	l.nowStops(1, 0, 0, 1)
	x := &activated{surveying: &surveying{lead: &lead{controller: &controller{t: t, s: l.serveCluster}, p: l.p}}}
	l.p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	x.goesOn()
	x.kept()
	for i := range 4 { // nor does anybody wait for D's journal now
		x.writes("more" + itoa(i))
	}
	if _, err := l.p.call(3, clientRoot, createCommand(l.p.root(1), "too late")); !errors.Is(err, fsapi.Unavailable) {
		t.Errorf("D takes a write under the authority that ended: %v", err)
	}
}

// cutTo is a network whose node has no connection with the node at the address to while mark is there.
type cutTo struct {
	cutNet
	to netip.Addr
}

type cutToListener struct {
	net.Listener
	n cutTo
}

func (n cutTo) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	if remote.Addr() != n.to {
		return n.Network.Dial(ctx, local, remote)
	}
	return n.cutNet.Dial(ctx, local, remote)
}

func (n cutTo) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	if err != nil {
		return nil, err
	}
	return cutToListener{l, n}, nil
}

func (l cutToListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if from, err := netip.ParseAddrPort(c.RemoteAddr().String()); err != nil || from.Addr() == l.n.to {
		return cutNetConn{c, l.n.mark}, nil
	}
	return c, nil
}

// D has no connection with C, so its last writes are on the disk of B alone, and in the memory of A. Then B and D are lost together. A, which
// stays, brings them to its own disk before it promises, so the new pair of A and C has each one that a client of D was told of. Then D comes back and serves.
func TestAnOwnerThatStaysHasTheWritesOfTheFourthNode(t *testing.T) {
	ofFour(t)
	l, mark := fourthCutFrom(t, 2)
	l.secondDisk()
	l.p.write(1, 2, 3)
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l.p.await("the end of the session of D and C", func() bool { return !l.serves[3].node.Replication().SessionReady(l.session(3, 2)) })
	for range 3 {
		l.p.moves(3)
	}
	l.stopOne(1)
	l.stopOne(3)
	l.losesB()
	attempt := l.ownerStays()
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.nowStops(0, 1, 0, 1)
	l.p.ends()
	l.servesWithout("new")
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	l.comesBackFrom(0, 3, l.authorityIs(0, 2)) // and A, which gave its launch up, takes the writes of the next one
	l.writesAt(3, "back", 5)
	if got := l.p.reads(2, "back"); got != "write 4" {
		t.Errorf("C reads %q", got)
	}
}

// fourthCutFrom is a lab of four in which D has no connection with node m while the file mark is there.
func fourthCutFrom(t *testing.T, m int) (l *wholeLab, mark string) {
	mark = filepath.Join(t.TempDir(), "cut")
	var fourth string
	return newWholeLabWith(t, func(m int, c *Config) {
		if m == 3 {
			fourth = c.NodeID
		}
	}, func(o *serveOptions) {
		o.network = func(c Config, below transport.Network) transport.Network {
			if c.NodeID == fourth {
				return cutTo{cutNet{below, mark}, netip.MustParseAddr(serveAddress(m))}
			}
			return below
		}
	}), mark
}

// writesAt has a client at node m make a file with n writes, once that node serves.
func (l *wholeLab) writesAt(m int, name string, n int) {
	l.t.Helper()
	p := l.p
	p.await("a client of "+nameOf(m), func() bool {
		_, err := p.call(m, clientRoot, createCommand(p.root(m), name))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	file := p.must(m, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(m), Name: name, Unreferenced: true}).Attr.Object
	for i := range n {
		p.must(m, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("write " + itoa(i))})
	}
}

// A and D are lost at once, and come back behind the takeover. A keeps copies and serves no client. D serves again, more writes than A has room
// for without its checkpoints, and has the files of before. Its last ones are on the disk of the former A alone. Then B and D are lost at once. The
// next takeover knows both launches, stops the guest of D once more, and has each write of D. Then D comes back and serves again.
func TestTwoTakeoversOfFourNodes(t *testing.T) {
	ofFour(t)
	l, mark := fourthCutFrom(t, 2)
	p := l.p
	l.secondDisk()
	p.write(1, 2, 3)
	l.stopOne(3)
	l.stopOne(0)
	attempt := l.begins(2)
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.ends()
	l.nowStops(1, 0, 0, 1)
	x := &activated{surveying: &surveying{lead: &lead{controller: &controller{t: t, s: l.serveCluster}, p: p}}}
	p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	x.goesOn()
	x.kept()
	second := l.authorityIs(1, 2)
	for _, m := range []int{0, 3} {
		l.comesBackFrom(2, m, second)
	}
	if _, err := p.call(0, clientRoot, createCommand(p.root(2), "at A")); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("a client of A behind the takeover: %v", err)
	}
	l.writesAt(3, "far", 90)
	if got := p.reads(3, "new"); got != "write 19" {
		t.Errorf("D reads %q", got)
	}
	x.writes("beside D")
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.await("the end of the session of D and C", func() bool { return !l.serves[3].node.Replication().SessionReady(l.session(3, 2)) })
	l.writesAt(3, "last", 5)
	l.stopOne(3)

	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	l.stopOne(1)
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second)}
	p.await("a command that is taken", func() bool {
		r, _, err := l.give(0, "takeover-start", named...)
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 1, 0, 2)
	p.await("a write at A", func() bool {
		_, err := p.call(0, clientRoot, createCommand(p.root(0), "of the third authority"))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	for _, name := range []string{"of1", "of2", "of3"} {
		if _, err := p.call(0, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(0), Name: name, Unreferenced: true}); err != nil {
			t.Errorf("%s at A: %v", name, err)
		}
	}
	for name, want := range map[string]string{"far": "write 89", "last": "write 4"} {
		if got := p.reads(0, name); got != want {
			t.Errorf("the file %s of D has %q, and %q was acknowledged", name, got, want)
		}
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	l.comesBackFrom(2, 3, l.authorityIs(2, 0))
	l.writesAt(3, "again", 5)
	if got := p.reads(0, "again"); got != "write 4" {
		t.Errorf("A reads %q", got)
	}
}

// D starts again behind a takeover, with and without writes of the launch before. Only the first one serves. The other one brings what that left, so
// the others write on, more than A has room for without its checkpoints.
func TestTheFourthNodeHasOneLaunch(t *testing.T) {
	for name, writes := range map[string]int{"wrote": 7, "idle": 0} {
		t.Run(name, func(t *testing.T) {
			ofFour(t)
			l := &coldLab{wholeLab: newWholeLabWith(t, nil)}
			p := l.p
			l.secondDisk()
			p.write(1, 2, 3)
			l.stopOne(0)
			l.approvesEach(l.begins(2))
			if c := l.isOver(); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			p.ends()
			l.servesAgain()
			l.stopOne(3)
			l.comesBackFrom(2, 3, l.authorityIs(1, 2))
			if writes > 0 {
				l.writesAt(3, "first", writes)
			}
			p.await("D ready", func() bool { return l.serves[3].node.Replication().Ready() == nil })
			l.stopOne(3)
			l.startsHere(3)
			p.await("D under the successor", func() bool { return l.serves[3].node.Replication().Installed() })
			if _, err := p.call(3, clientRoot, createCommand(p.root(2), "of the second launch")); !errors.Is(err, normalnode.ErrNotFirstLaunch) {
				t.Errorf("a client of D's second launch: %v", err)
			}
			l.writesAt(2, "far", 100)
			if writes > 0 {
				if got, want := p.reads(2, "first"), "write "+itoa(writes-1); got != want {
					t.Errorf("the file of D has %q, want %q", got, want)
				}
			}
		})
	}
}

// All four go down, and D stays down or is there again. The attempt asks nothing of it either way.
func TestAColdStartOfFourNodes(t *testing.T) {
	for name, back := range map[string]bool{"without D": false, "with D": true} {
		t.Run(name, func(t *testing.T) {
			ofFour(t)
			l := &coldLab{wholeLab: newWholeLabWith(t, nil)}
			l.secondDisk()
			l.p.write(1, 2, 3)
			l.root = l.p.root(2)
			for m := range l.configs {
				l.goesDown(m)
			}
			l.p.ends()
			l.rises(1, 41)
			l.rises(2, 42)
			l.settled(1, 2)
			if back {
				l.rises(3, 43)
				l.settled(3)
			}
			attempt := l.cold(2)
			l.approvesEach(attempt)
			if c := l.isOver(); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			want := 1
			if back {
				want = 2
			}
			l.nowStops(1, 1, 1, want)
			l.servesAgain()
		})
	}
}

// D starts again while the others serve. Its new launch gets no right, since the old one could have left a write behind. Its guest does not
// matter: the same one, or the next one behind a stop that the broker recorded. The takeover behind the loss of A excludes every launch of D.
func TestTheFourthNodeStartsAgain(t *testing.T) {
	for name, guest := range map[string]byte{"same guest": 0, "new guest": 44} {
		t.Run(name, func(t *testing.T) {
			ofFour(t)
			l := &coldLab{wholeLab: newWholeLabWith(t, nil)}
			l.secondDisk()
			l.p.write(1, 2, 3)
			l.root = l.p.root(2)
			stops, more := 1, []string(nil)
			if guest == 0 {
				l.stopOne(3)
				l.startsHere(3)
			} else {
				l.goesDown(3)
				l.rises(3, guest)
				stops, more = 2, []string{"--stops-recorded"}
			}
			l.settled(3)
			l.p.moves(2)
			l.stopOne(0)
			var attempt string
			l.p.await("a command that is taken", func() bool {
				r, _, err := l.give(2, "takeover-start", append(l.named(), more...)...)
				if attempt = r.Attempt; err != nil {
					t.Logf("%+v", r.Refused)
				}
				return err == nil && attempt != ""
			})
			l.approvesEach(attempt)
			if c := l.isOver(); c.State != "FINISHED" {
				t.Fatalf("%+v", c)
			}
			l.p.ends()
			l.nowStops(1, 0, 0, stops)
			l.servesAgain()
		})
	}
}

// The way of an operator, with the keys of a takeover at each of the four: identities, the file, etcd, the installs, SERVING, the writes of D's
// clients, and the loss of A. D holds nothing up, and the attempt goes as far as the keys of these daemons let it.
func TestFourTakeoverDaemonsForm(t *testing.T) {
	ofFour(t)
	x := newTakeoverFirst(t, func(_ int, c *Config, _ *serveOptions) { c.AllOriginNamelessEnd = true })
	x.build()
	x.registers()
	installFirst(t, x.serveCluster, x.dst)
	carryOrderedRecords(t, x.serveCluster, "attestation")
	carryOrderedRecords(t, x.serveCluster, "receipt")
	x.await("the ordered formation", func() bool { return x.allReady() && len(x.serving()) == 4 })
	checkOrderedFloors(t, x.serveCluster, x.ctl)
	hash, err := record.NormalAuthorityHash(x.auth())
	if err != nil {
		t.Fatal(err)
	}
	l := &commandLab{&planLab{catchUpCluster: &catchUpCluster{serveCluster: x.serveCluster, auth: x.auth()}, e: x.etcd, hash: hash}}
	l.areOpen()
	x.await("the first write", func() bool { return x.serves[0].node.Replication().FirstWriteWait() == nil })
	l.secondDisk()
	l.must(3, createCommand(l.root(3), "first of D")) // no checkpoint comes before each node wrote once, as with three
	l.writesUntil(1, 0)
	for i := range 5 {
		l.must(3, createCommand(l.root(3), "of D "+itoa(i)))
	}
	for _, m := range []int{1, 2} {
		l.copyCheckpoint(m)
	}
	l.writes(2)
	l.becomes("no block", 2)
	l.stopOne(0)
	attempt := l.begins(2)
	if c := l.comesTo(2, "the end behind D5", func(c *admin.TakeoverController) bool { return c.Over && !c.Runs }); c.State != throughD5 || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
}

// D stays away over two takeovers. Nobody waits for it: the volume takes more changes behind the second one than A has room for without its
// checkpoints. D then keeps no activation that leads to the authority of now. It has nothing that anybody needs, so it comes back with its ID on an
// empty disk, by the files of takeover-base --new-disk.
func TestTheFourthNodeMissesTwoTakeovers(t *testing.T) {
	ofFour(t)
	l := newWholeLabWith(t, nil)
	p := l.p
	l.secondDisk()
	p.write(1, 2, 3)
	l.stopOne(3)
	second, files := l.comesBackBeside(3)
	for _, name := range files {
		l.brings(name)
	}
	p.startsOnCopy(0)
	p.await("A with the base", func() bool { return l.follows(second) })
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return p.behind(m, 0) == 0 })
	}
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
	writes := func(name string, n int) {
		t.Helper()
		p.await("the first write", func() bool { return l.serves[2].node.Replication().FirstWriteWait() == nil })
		var file fsapi.ObjectID
		p.await("a client of A", func() bool {
			r, err := p.call(0, clientRoot, createCommand(p.root(0), name))
			if err == nil {
				file = r.Attr.Object
			}
			return err == nil
		})
		for i := range n {
			p.must(0, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("write " + itoa(i))})
		}
	}
	writes("without D", 100)

	_, third, _ := l.serves[2].node.Replication().InstalledAuthority()
	l.losesDisk(3)
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID, "--new-disk")
	if err != nil {
		t.Fatal(err)
	}
	l.bringsNewDisk(2, 3, len(r.Files))
	l.mu.Lock()
	l.rig.Boot(l.node(3), 66, true)
	l.mu.Unlock()
	l.boots(3, l.configs[3].AllOriginTakeoverGuestLaunch)
	p.startsOnCopy(3)
	p.await("D under the authority of now", func() bool {
		_, has, ok := l.serves[3].node.Replication().InstalledAuthority()
		return ok && has == third
	})
	writes("with D", 10)
	l.writesAt(3, "of D", 10)
	if got := p.reads(0, "of D"); got != "write 9" {
		t.Errorf("A reads %q", got)
	}
}
