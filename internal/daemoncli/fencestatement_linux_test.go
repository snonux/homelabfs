//go:build linux

package daemoncli

// What fence-statement says of three real daemons beside a real etcd, and a whole takeover whose broker has its own inventory from that.

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/collateral"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/fencehost"
)

// states is fence-statement in the guest of node m.
func (l *wholeLab) states(m int, more ...string) ([]byte, error) {
	l.t.Helper()
	var out bytes.Buffer
	err := Run(l.t.Context(), append([]string{"fence-statement", "--config", configName(l.configs[m]), "--by", "tester", "--nothing-else"}, more...), &out, &bytes.Buffer{})
	return out.Bytes(), err
}

// ownFiles is the broker's inventory over files of this user.
func ownFiles(document, cluster string) collateral.Source {
	return collateral.NewForTest(document, cluster, filestore.ReadFileUnprivileged)
}

// ownInventory gives the broker its own inventory, from what each guest says now.
func (l *wholeLab) ownInventory() {
	l.t.Helper()
	s := &fencehost.Statements{Dir: l.t.TempDir(), Source: ownFiles}
	for m := range l.configs {
		said, err := l.states(m, "--etcd-member", uuidN(96+byte(m)).String())
		if err != nil {
			l.t.Fatal(err)
		}
		static, err := os.ReadFile(l.configs[m].AllOriginCluster)
		if err = errors.Join(err, s.Say(said, static)); err != nil {
			l.t.Fatal(err)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rig.Inventory = s
	l.rig.Planned = func(g *exclusiontest.Guest) (out []fencebroker.Role) {
		for m := range l.configs {
			if g == l.rig.Guest(l.node(m)) { // etcd is on the loopback, so it counts as in each guest
				out = append(out, fencebroker.Role{Kind: fencebroker.RoleEtcd, Subject: record.UUID(uuidN(96 + byte(m)))})
			}
		}
		for _, k := range []fencebroker.RoleKind{fencebroker.RoleSequencer, fencebroker.RolePartner, fencebroker.RoleReplica} {
			out = append(out, fencebroker.Role{Kind: k, Subject: l.rig.Volume})
		}
		return out
	}
}

// The guests say what they are while all runs, and then A is lost. The broker stops A's guest by that alone.
func TestAWholeTakeoverByTheStatementsOfTheGuests(t *testing.T) {
	l := newWholeLab(t)
	l.ownInventory()
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.p.ends()
	l.nowStops(1, 0, 0)
}

func TestAStatementIsComparedWithTheDaemonAndEtcd(t *testing.T) {
	l := newWholeLabWith(t, nil)
	raw, err := l.states(0, "--etcd-member", uuidN(90).String())
	if err != nil {
		t.Fatal(err)
	}
	s, err := collateral.DecodeStatement(raw)
	if err != nil {
		t.Fatal(err)
	}
	is, g := l.rig.Guest(l.node(0)).Target, s.Guest
	if s.VM != is.VM.String() || g.Node != is.Launch.Node.String() || g.Launch != is.Launch.Launch.String() || g.Incarnation != is.Launch.Incarnation.String() ||
		!slices.Equal(g.AllOriginVolumes, []string{l.configs[0].VolumeID}) || len(g.OwnVolumes) != 0 || !slices.Equal(g.EtcdMembers, []string{uuidN(90).String()}) || g.ClusterSHA256 != g.LoadedClusterSHA256 {
		t.Fatalf("%+v of %+v", s, is)
	}
	refused := func(says string, more ...string) {
		t.Helper()
		if out, err := l.states(0, append(more, "--etcd-member", uuidN(90).String())...); err == nil || !strings.Contains(err.Error(), says) || len(out) != 0 {
			t.Errorf("want %q: %v\n%s", says, err, out)
		}
	}
	refused("has two configurations here", "--config", configName(l.configs[0]))
	if _, err := l.states(0); err == nil || !strings.Contains(err.Error(), "name that member") {
		t.Error("etcd is here:", err)
	}

	static, guest := l.configs[0].AllOriginCluster, l.configs[0].AllOriginTakeoverGuestLaunch
	kept := map[string][]byte{}
	for _, name := range []string{static, guest} {
		if kept[name], err = os.ReadFile(name); err != nil {
			t.Fatal(err)
		}
	}
	put := func(name string, raw []byte) {
		t.Helper()
		if err := os.WriteFile(name, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(static, append(slices.Clone(kept[static]), '\n'))
	refused("its daemon runs with another static cluster file")
	put(static, kept[static])
	put(guest, bytes.ReplaceAll(kept[guest], []byte(is.Launch.Launch.String()), []byte(uuidN(91).String())))
	refused("its daemon runs with another launch of the guest")
	put(guest, kept[guest])
	second, name := l.configs[0], filepath.Join(t.TempDir(), "second.json")
	second.VolumeID, second.AllOriginTakeoverGuestLaunch = uuidN(95).String(), filepath.Join(t.TempDir(), "launch")
	put(second.AllOriginTakeoverGuestLaunch, bytes.ReplaceAll(kept[guest], []byte(is.VM.String()), []byte(uuidN(91).String())))
	config, err := json.Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	put(name, config)
	refused("another node or launch", "--config", name)

	// A daemon that is off says nothing, and its files count.
	l.stopOne(0)
	put(static, append(slices.Clone(kept[static]), '\n'))
	if raw, err = l.states(0, "--etcd-member", uuidN(90).String()); err != nil {
		t.Fatal(err)
	}
	if s, err := collateral.DecodeStatement(raw); err != nil || s.Guest.ClusterSHA256 == g.ClusterSHA256 || s.Guest.LoadedClusterSHA256 != s.Guest.ClusterSHA256 {
		t.Fatalf("%+v %v", s, err)
	}
	put(static, kept[static])

	// A volume of this node that only etcd knows.
	cert, key := l.e.pki.identity(t, "root", false)
	operator, err := coord.NewEtcd(t.Context(), coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Operator, Endpoints: l.e.endpoints, CAFile: l.e.pki.ca, CertFile: cert, KeyFile: key, DialTimeout: 5 * time.Second, RequestTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = operator.Close() }()
	now, err := operator.GetPolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p := now.Policy
	other := p.Registry.Volumes[0]
	other.ID, other.History.Configuration, other.History.Generation = uuidN(92), uuidN(93), uuidN(94)
	p.Registry.Volumes, p.Registry.Revision = append(slices.Clone(p.Registry.Volumes), other), p.Registry.Revision+1
	if _, err := operator.PutPolicy(t.Context(), now.Revision, p); err != nil {
		t.Fatal(err)
	}
	refused("volume " + uuidN(92).String() + " too")
}

// What no daemon and no etcd is needed for.
func TestAStatementNeedsAPersonAndAGuest(t *testing.T) {
	t.Parallel()
	c, file := fixtureConfig(t)
	if raw, err := json.Marshal(c); err != nil || os.WriteFile(file, raw, 0o600) != nil {
		t.Fatal(err)
	}
	for says, args := range map[string][]string{
		"requires --config":           {"--by", "tester", "--nothing-else"},
		"and --by NAME":               {"--config", file, "--nothing-else"},
		"--nothing-else":              {"--config", file, "--by", "tester"},
		"nothing says which launch":   {"--config", file, "--by", "tester", "--nothing-else"},
		"has two configurations here": {"--config", file, "--config", file, "--by", "tester", "--nothing-else"},
		"no such file or directory":   {"--config", filepath.Join(filepath.Dir(file), "none"), "--by", "tester", "--nothing-else"},
		"no positional arguments":     {"--config", file, "--by", "tester", "--nothing-else", "x"},
	} {
		var out bytes.Buffer
		if err := Run(t.Context(), append([]string{"fence-statement"}, args...), &out, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), says) || out.Len() != 0 {
			t.Errorf("%q: %v", says, err)
		}
	}
	var none *takeoverControl
	if none.loaded() != nil || (&takeoverControl{static: &cluster.Once{}}).loaded() != nil {
		t.Error("a daemon that loaded nothing says what it loaded")
	}
}
