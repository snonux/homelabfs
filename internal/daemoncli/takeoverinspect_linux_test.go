//go:build linux

package daemoncli

// The inspection of a replica over takeovers (hb5, part 7a; docs/design/Lab-mount.md, "Behind a takeover").

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
)

const notPublishedYet = "A has not published this slot"

// newestSlot is the last one that daemon m, the sequencer, tells of. Before its checkpoint it shows 63 slots of an authority, as a
// replica does that never fetched one.
func (p *proof) newestSlot(m int) (slot uint64) {
	p.t.Helper()
	for slot = p.checkpoints(m).ProvenCut; ; slot++ {
		if err := p.settled(m, slot+1); err != nil {
			if strings.Contains(err.Error(), "behind the start of the view") { // a newer checkpoint is on the disk, and it is told of soon
				p.await("the newer checkpoint", func() bool { return p.checkpoints(m).ProvenCut > slot })
			}
			if at := p.checkpoints(m).ProvenCut; at > slot { // it published meanwhile, and begins later now
				slot = at - 1
				continue
			}
			if !strings.Contains(err.Error(), notPublishedYet) {
				p.t.Fatalf("daemon %d, slot %d: %v", m, slot+1, err)
			}
			return slot
		}
	}
}

// settled is what daemon m says of slot once the origin's result is there: a client has its answer some moments before the sequencer has that.
func (p *proof) settled(m int, slot uint64) (err error) {
	p.t.Helper()
	p.await(fmt.Sprintf("the result of slot %d at daemon %d", slot, m), func() bool {
		_, err = p.inspectOnce(m, slot)
		return err == nil || !strings.Contains(err.Error(), "this node does not hold the re") // the result, or its receipt
	})
	return err
}

// showsItsCheckpoint: the sequencer m has published more than a view takes. It begins at its checkpoint, and has what a client at node 2
// sees. Older slots it shows from what the authority began with, as the replicas in who do.
func (p *proof) showsItsCheckpoint(m int, who ...int) {
	p.t.Helper()
	slot := p.newestSlot(m)
	want := p.treeAt(2, slot)
	if got, err := p.inspectOnce(m, slot); err != nil || got.Digest != want || got.Checkpoint.Slot == 0 {
		p.t.Errorf("slot %d: %+v, %v; a client sees %s", slot, got, err, want)
	}
	if got := p.sameAt(60, append([]int{m}, who...)...); got.Checkpoint.Slot != 0 {
		p.t.Errorf("slot 60 begins at %+v", got.Checkpoint)
	}
}

// sameAt wants one digest of slot from each of the daemons, and gives it.
func (p *proof) sameAt(slot uint64, who ...int) (one admin.ReplicaInspection) {
	p.t.Helper()
	for i, m := range who {
		var got admin.ReplicaInspection
		told := ""
		p.await(fmt.Sprintf("daemon %d's view of slot %d", m, slot), func() (ok bool) {
			var err error
			if got, err = p.inspectOnce(m, slot); err != nil && err.Error() != told {
				told = err.Error()
				p.t.Logf("daemon %d, slot %d: %v", m, slot, err)
			}
			return err == nil
		})
		if i == 0 {
			one = got
		}
		if got.Digest != one.Digest || got.Certificate != one.Certificate || got.Base != one.Base || got.Node != p.configs[m].NodeID {
			p.t.Fatalf("daemon %d: %+v, daemon %d: %+v", m, got, who[0], one)
		}
	}
	return one
}

// showsAll: a client at daemon at sees exactly what daemon leads tells of its newest slot, and so do the others in who. Nobody
// writes meanwhile. What only keeps copies learns of a slot from the next one, so one more file is made then.
func (p *proof) showsAll(leads, at int, more string, who ...int) {
	p.t.Helper()
	slot := p.newestSlot(leads)
	want := p.treeAt(at, slot)
	if got := p.sameAt(slot, leads); got.Digest != want {
		p.t.Fatalf("slot %d: %+v, and a client at daemon %d sees %s", slot, got, at, want)
	}
	p.await("another file", func() bool {
		_, err := p.call(at, clientRoot, createCommand(p.root(at), more))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
	if got := p.sameAt(slot, append([]int{leads}, who...)...); got.Digest != want {
		p.t.Fatalf("slot %d: %+v, and a client saw %s", slot, got, want)
	}
}

// treeAt is the digest of what a client at daemon m sees: files in the root.
func (p *proof) treeAt(m int, slot uint64) string {
	p.t.Helper()
	root := p.root(m)
	object := func(name string, a *fsapi.Attr) treedigest.Object {
		return treedigest.Object{Names: []string{name}, Kind: a.Kind, Mode: a.Mode, UID: a.UID, GID: a.GID}
	}
	all := []treedigest.Object{object("", p.must(m, fsapi.Command{Operation: fsapi.Getattr, Object: root}).Attr)}
	for _, e := range p.must(m, fsapi.Command{Operation: fsapi.Readdir, Object: root, Limit: 1024}).Entries {
		a := p.must(m, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: e.Name, Unreferenced: true}).Attr
		o := object(e.Name, a)
		data := p.must(m, fsapi.Command{Operation: fsapi.Read, Object: a.Object, Size: 4096}).Data
		if int64(len(data)) != a.Size {
			p.t.Fatalf("%s: %d of %d bytes", e.Name, len(data), a.Size)
		}
		o.Size, o.SHA256 = uint64(a.Size), sha256.Sum256(data) //nolint:gosec // of a file
		all = append(all, o)
	}
	digest, err := treedigest.Digest(uuidN(7), slot, all)
	if err != nil {
		p.t.Fatal(err)
	}
	return digest
}

// refusesAll: none of the daemons gives a digest of slot, and each says why.
func (p *proof) refusesAll(slot uint64, why string, who ...int) {
	p.t.Helper()
	for _, m := range who {
		if got, err := p.inspectOnce(m, slot); err == nil || !strings.Contains(err.Error(), why) {
			p.t.Errorf("daemon %d, slot %d: %+v, %v; want %q", m, slot, got, err, why)
		}
	}
}

// Every node shows the same data: under the first authority, behind a takeover, with the lost node back, and behind a second one that
// the node which came back wins. While a takeover runs none shows any.
func TestAllNodesShowTheSameDataOverTwoTakeovers(t *testing.T) {
	if labHolder != "" {
		t.Skip("no node with the snapshot barrier has an inspection")
	}
	l := newWholeLab(t)
	p := l.p
	p.ends()
	p.sameAt(3, 0, 1, 2)

	l.stopOne(0)
	attempt := l.begins(2)
	ask := l.waitsForAPerson() // C3: the authority is closed at both
	p.refusesAll(3, "a takeover of this authority began", 1, 2)
	l.approves(ask, attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	p.await("the gate of C", func() bool { return l.serves[2].etcdGate.keeper.Status().State == etcdgate.Open })
	p.firstRead(2)
	p.showsAll(1, 2, "behind it", 2)

	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil || len(r.Files) != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	l.mu.Lock()
	l.rig.Boot(l.node(0), 9, true)
	l.mu.Unlock()
	l.boots(0, l.configs[0].AllOriginTakeoverGuestLaunch)
	_, second, _ := l.serves[2].node.Replication().InstalledAuthority()
	l.brings(r.Files[0])
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	p.await("A's word that it lacks the base", func() bool {
		_, err := p.inspectOnce(0, 1)
		return err != nil && strings.Contains(err.Error(), normalnode.ErrNoBase.Error())
	})
	l.brings(r.Files[1])
	p.showsAll(1, 2, "with A back", 2, 0)
	p.sameAt(1, 0, 1, 2) // and what is before all that
	p.refusesAll(p.newestSlot(1), "from A's next one", 0)

	l.takesOverFromB(hexHash(second))
	p.firstRead(0)
	p.showsAll(2, 0, "behind the second", 0)
	p.sameAt(1, 2, 0)
}

// takesOverFromB loses B's node behind the first takeover. A leads the attempt.
func (l *wholeLab) takesOverFromB(authority string) {
	l.t.Helper()
	for _, m := range []int{1, 2} {
		l.p.await("the copy of daemon "+itoa(m)+" at A", func() bool { return l.p.behind(m, 0) == 0 })
	}
	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	l.stopOne(1)
	r, _, err := l.give(0, "takeover-start", "--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", authority)
	if err != nil || r.Attempt == "" {
		l.t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
	l.p.await("the gate of A", func() bool { return l.serves[0].etcdGate.keeper.Status().State == etcdgate.Open })
}
