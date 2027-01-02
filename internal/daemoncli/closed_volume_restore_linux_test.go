//go:build linux

package daemoncli

// The last way out of a volume that no takeover opens again (docs/spec/Takeover/24-a-new-disk.md, "What it does not cover"). C led a takeover with B,
// the successor served, and then C's disk is lost and B's launch ends. The set is from before the takeover, and its copy is on a shelf.

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/recovery/diskfill"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/snapshot/setpack"
	"git.buetow.org/homelabfs/internal/snapshot/writeout"
)

// closedVolume is such a volume. A and B run on the disks that they had, under the successor, and serve nobody. C has a new, empty disk. want has the
// names of the set.
type closedVolume struct {
	*keeping
	l    *coldAgain
	lab  *snapshotLab
	kept string // the disk of C as the set has it
	// partner is the launch of C that the successor names, before a rollback
	partner string
}

func newClosedVolume(t *testing.T) *closedVolume {
	t.Helper()
	k := newKeeping(t)
	c := &closedVolume{keeping: k, lab: k.snapshotLab, kept: filepath.Join(privateTemp(t), "kept")}
	node := filepath.Join(k.set, k.configs[2].NodeID)
	copyTree(t, node+"-control", c.kept, false)
	copyTree(t, node+"-journal", filepath.Join(c.kept, "normal-journal"), false)
	inSet := maps.Clone(k.want)
	for i := range 12 { // newPacking made five behind the set
		k.want["file "+itoa(i)] = true
	}
	k.takenOver()
	l := &coldAgain{from: 1, to: 2, coldLab: &coldLab{wholeLab: k.wholeLab, root: k.p.root(2)}}
	c.l, l.lost = l, l.node(1)
	_, l.second, _ = k.serves[2].node.Replication().InstalledAuthority()
	l.pairServes()
	k.makes(4, 2)
	k.want = inSet

	l.endsHere(2)
	l.losesDisk(2)
	if err := os.Mkdir(filepath.Join(c.configs[2].ControlDir, "normal-journal"), 0o700); err != nil {
		t.Fatal(err)
	}
	l.endsHere(1)
	l.rises(0, 59)
	l.rises(1, 51)
	l.settled2(1)
	l.endsHere(0)
	l.joins(0, 1, 60)
	c.partner = c.successorPartner()
	return c
}

// inEtcd are the revisions of all that a takeover or a rollback writes there first.
func (c *closedVolume) inEtcd() string {
	c.t.Helper()
	ctx, volume := c.t.Context(), uuidN(7)
	policy, err := c.p.ctl.GetPolicy(ctx)
	grant, errGrant := c.p.ctl.GetGrant(ctx, volume)
	active, errActive := c.p.ctl.GetActivation(ctx, volume)
	reserved, errReserved := c.p.ctl.GetReservation(ctx, volume)
	if errors.Is(errReserved, coord.ErrNotFound) {
		errReserved = nil
	}
	if err = errors.Join(err, errGrant, errActive, errReserved); err != nil {
		c.t.Fatal(err)
	}
	if active.Activation.Authority != hexHash(c.l.second) {
		c.t.Fatalf("etcd names authority %s", active.Activation.Authority)
	}
	return fmt.Sprint(policy.Revision, policy.Policy.LossHold != nil, grant.Revision, active.Revision, reserved.Revision)
}

// noTakeover: the command at node m, with node lost as the lost one, is refused for want.
func (c *closedVolume) noTakeover(m, lost int, want string, more ...string) {
	c.t.Helper()
	args := append([]string{"--volume", c.configs[m].VolumeID, "--lost-node", c.configs[lost].NodeID, "--authority", hexHash(c.l.second)}, more...)
	said := ""
	defer func() { c.t.Logf("node %d without node %d, %v: %s", m, lost, more, said) }()
	c.p.await("the refusal "+want, func() bool {
		r, _, err := c.l.give(m, "takeover-start", args...)
		if said = fmt.Sprintf("%v %+v", err, r.Refused); err == nil {
			c.t.Fatal("it began")
		}
		time.Sleep(50 * time.Millisecond) // each try is in the audit, which is not endless
		return strings.Contains(said, want)
	})
}

// operator has the set and a statement of each node that is not lost. No daemon of the volume runs any more.
func (c *closedVolume) operator(lost ...int) *operator {
	t := c.t
	t.Helper()
	c.stop()
	signer, err := hex.DecodeString(c.signerHex)
	if err != nil {
		t.Fatal(err)
	}
	limits := serveViewLimits
	limits.Ledger = ledgerLimit
	if c.view, _, err = rollback.CheckSet(t.Context(), rollback.SetInput{Dir: c.set, Signer: ed25519.PublicKey(signer), Content: true, View: limits}); err != nil {
		t.Fatal(err)
	}
	c.received.Signer, c.received.Cut.Set = signer, c.s.id
	o := &operator{rolling: c.rolling, at: privateTemp(t), set: c.set}
	o.cert, o.key = c.e.pki.identity(t, "root", false)
	o.states(lost...)
	return o
}

// Nothing but a person's word opens the volume itself again. The fill and each takeover are refused, and so is the rollback to the set: it wants the
// directory of each launch that the active authority names, and that of C is gone. Neither a new disk nor C's part of the set takes its place. With the
// word that C's disk is gone, and a statement of its new one, the volume goes back to the set.
func TestAClosedVolumeStaysClosed(t *testing.T) {
	for _, x := range []struct {
		name  string
		stand func(*closedVolume) *operator // the third statement is of what stands for C's disk
		says  func(*closedVolume) string    // the refusal of the plan
	}{
		{"disk", func(c *closedVolume) *operator {
			c.l.bringsNewDisk(1, 2, 4)
			c.l.rises(2, 61)
			c.l.settled2(2)
			c.noTakeover(2, 1, takeover.BlockNoSelected, "--cold")
			c.noTakeover(0, 1, takeover.BlockDiscovery, "--cold")
			return c.operator()
		}, func(c *closedVolume) string {
			return "no statement has launch " + c.successorPartner() + " of node " + c.configs[2].NodeID + ", and it stands in the active authority. If its disk is lost, take the volume over first"
		}},
		{"set", func(c *closedVolume) *operator {
			o := c.operator(2)
			d := c.configs[2]
			d.ControlDir, d.AllOriginAuthority = c.kept, filepath.Join(c.kept, filepath.Base(d.AllOriginAuthority))
			writeAllOrigin(c.t, configName(d), d)
			o.old = append(o.old, oldPlace{config: d})
			o.restates()
			return o
		}, func(c *closedVolume) string {
			return "node " + c.configs[2].NodeID + " wrote journal "
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			c := newClosedVolume(t)
			etcd, empty := c.inEtcd(), c.lab.bytesOf(c.configs[2].ControlDir)
			third := c.lab.diskOf(0) // first, as the runbook has it
			sequencer := c.lab.diskOf(1)
			for _, more := range [][]string{{"--new-disk"}, {"--new-disk", "--confirm"}} {
				out, err := c.lab.fills(sequencer, third, more...)
				if !errors.Is(err, diskfill.ErrRefused) || !strings.Contains(err.Error(), "shows that the volume served under the authority of now, and this node is the partner there") {
					t.Fatalf("%v\n%s", err, out)
				}
				if now := c.lab.bytesOf(c.configs[2].ControlDir); !maps.Equal(now, empty) {
					t.Fatalf("the refused fill left %d files, %d before", len(now), len(empty))
				}
			}
			c.noTakeover(0, 1, takeover.BlockPartner, "--cold")
			c.noTakeover(1, 2, takeover.BlockOwnLaunch, "--owner-stays", "--stops-recorded")
			o := x.stand(c)
			says := x.says(c)
			_, err := o.checks("view-of-two", "report-of-two", each("--statement", o.statements[:2])...)
			c.refuses("a check without C", err, "node "+c.configs[2].NodeID+" daemon state is not given")
			o.checked("report")
			c.ordered = true
			c.fresh(0x61, nil)
			_, err = o.plans("report", "plan")
			if c.refuses("the plan", err, says); !errors.Is(err, rollback.ErrNoPlan) {
				t.Errorf("the plan: %v", err)
			}
			t.Log(err)
			if now := c.inEtcd(); now != etcd {
				t.Errorf("etcd has %s, and had %s", now, etcd)
			}
			if x.name == "disk" {
				c.goesBack(o)
			}
		})
	}
}

// goesBack is the rollback of o on the word of a person: of the node whose disk is gone and no other, and not by habit.
func (c *closedVolume) goesBack(o *operator) {
	t := c.t
	t.Helper()
	gone := c.configs[2].NodeID
	for m := range 2 {
		_, err := o.plans("report", "plan", "--gone", c.configs[m].NodeID)
		c.refuses("the plan without the disk of node "+itoa(m), err, "so nothing of it is gone")
	}
	says, err := o.plans("report", "plan", "--gone", gone)
	if err != nil {
		t.Fatal(err)
	}
	lost, _ := json.Marshal(says["directories_that_are_gone_by_your_word"])
	if !strings.Contains(string(lost), gone) || !strings.Contains(string(lost), c.partner) || !strings.HasSuffix(says["confirm"].(string), " and the disk of "+gone+" is gone") {
		t.Errorf("%s, %s", lost, says["confirm"])
	}
	usual, _ := strings.CutSuffix(says["confirm"].(string), " and the disk of "+gone+" is gone")
	_, err = o.ran("rollback-approve", "--plan", o.file("plan"), "--confirm", usual)
	c.refuses("the usual words", err, "gives up a directory without a proof")
	o.approves("plan")
	o.goes("plan", "run", "")
	c.forms()
	c.makes(1, 2)
	c.has(1, 2)
}

// successorPartner is the launch of C that the successor names.
func (c *closedVolume) successorPartner() string {
	c.t.Helper()
	got, err := c.p.ctl.GetActivation(c.t.Context(), uuidN(7))
	if err != nil {
		c.t.Fatal(err)
	}
	return got.Activation.Partner.Incarnation.String()
}

// The files of the set come back in a new volume: "snapshot files" writes them into a directory, and a client of three new daemons with an etcd of their
// own copies them in. It has exactly those, and takes writes. A and B of the closed volume run beside it on their old disks. They serve nobody, and the
// new volume takes none of the two disks.
func TestTheFilesOfAClosedVolumeGoIntoANewOne(t *testing.T) {
	c := newClosedVolume(t)
	c.needsEachPart()
	out := filepath.Join(c.shelf, "out")
	c.says("snapshot", "files", "--set-dir", c.set, "--signer", c.signerHex, "--out", out)

	n := newSnapshotLab(t)
	files := n.copiesIn(out)
	if !maps.Equal(n.want, c.want) {
		t.Fatalf("the directory has %v, the set %v", n.want, c.want)
	}
	n.hasExactly(files)
	n.makes(5, 1, 2) // they have names of files that are lost
	for name := range n.want {
		if _, old := files[name]; !old {
			files[name] = ""
		}
	}
	n.hasExactly(files)
	n.takes(0xc2)

	c.l.settled2(0, 1)
	c.noTakeover(0, 1, takeover.BlockPartner, "--cold")
	for m := range 2 {
		old := c.lab.diskOf(m)
		for as, want := range map[string]string{n.configs[2].NodeID: "node identity mismatch", c.configs[m].NodeID: "is not an admitted registry node"} {
			d := n.configs[2]
			d.NodeID, d.ControlDir, d.AllOriginAuthority = as, old, filepath.Join(old, filepath.Base(d.AllOriginAuthority))
			writeAllOrigin(t, configName(d), d)
			loaded, err := loadConfig(t.Context(), configName(d))
			if err == nil {
				_, err = startReplicationServe(t.Context(), loaded, slog.New(slog.DiscardHandler), n.opts())
			}
			c.refuses("the old disk of node "+itoa(m)+" in the new volume", err, want)
		}
	}
	n.hasExactly(files)
}

// needsEachPart: no set is sealed of the parts of A and B alone, so a set that was never taken off the nodes is lost with C's disk. Of a sealed one the
// files need C's own journal. Of its two other parts only the directory has to be there.
func (c *closedVolume) needsEachPart() {
	t := c.t
	t.Helper()
	roles := []string{"control", "data", "journal"}
	for _, role := range roles {
		if err := errors.Join(os.Remove(c.file(2, setpack.ArchiveName, role)), os.Remove(c.file(2, setpack.SlipName, role))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.seals(filepath.Join(privateTemp(t), "set")); !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), c.configs[2].NodeID) {
		t.Fatalf("a set without the part of C: %v", err)
	}
	less := filepath.Join(privateTemp(t), "less")
	copyTree(t, c.set, less, false)
	for _, role := range roles {
		name := filepath.Join(less, c.configs[2].NodeID+"-"+role)
		files := func(what string) error {
			return c.ranErr("snapshot", "files", "--set-dir", less, "--signer", c.signerHex, "--out", filepath.Join(c.shelf, what+"-"+role))
		}
		if err := os.RemoveAll(name); err != nil {
			t.Fatal(err)
		}
		c.refuses("without "+role, files("without"), name+" has to be a directory")
		if err := os.Mkdir(name, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := files("empty"); role == "journal" {
			c.refuses("an empty journal", err, "no restored journal holds stream "+c.configs[2].NodeID)
		} else if err != nil {
			t.Errorf("an empty %s: %v", role, err)
		}
	}
}

// copiesIn is a person who copies the directory that "snapshot files" wrote into the volume, at daemon 2. It gives each file with its content.
func (l *snapshotLab) copiesIn(out string) map[string]string {
	t := l.t
	t.Helper()
	listing, err := os.ReadFile(filepath.Join(out, keptListing))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for s := bufio.NewScanner(bytes.NewReader(listing)); s.Scan(); {
		var x writeout.Line
		if err := json.Unmarshal(s.Bytes(), &x); err != nil {
			t.Fatal(err)
		}
		if x.Path == "." {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(out, keptFiles, x.Path))
		if sum := sha256.Sum256(raw); err != nil || x.Kind != "file" || hexHash(sum) != x.SHA256 {
			t.Fatalf("%s: %v", s.Text(), err)
		}
		file := l.s.c.must(2, createCommand(l.s.c.root(2), x.Path)).Attr.Object
		if len(raw) > 0 {
			l.s.c.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: raw})
		}
		files[x.Path], l.want[x.Path] = string(raw), true
	}
	return files
}

// hasExactly: clients of B and of C see these files with their contents, and no other name.
func (l *snapshotLab) hasExactly(files map[string]string) {
	l.t.Helper()
	for _, m := range []int{1, 2} {
		page := l.s.c.must(m, fsapi.Command{Operation: fsapi.Readdir, Object: l.s.c.root(m), Limit: 1024})
		var names []string
		for _, e := range page.Entries {
			names = append(names, e.Name)
		}
		if slices.Sort(names); !slices.Equal(names, slices.Sorted(maps.Keys(files))) {
			l.t.Fatalf("daemon %d lists %v, want %v", m, names, slices.Sorted(maps.Keys(files)))
		}
		for name, want := range files {
			if got := l.p.reads(m, name); got != want {
				l.t.Fatalf("daemon %d: %s has %q, want %q", m, name, got, want)
			}
		}
	}
}
