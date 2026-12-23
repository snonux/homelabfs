package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6a: no new authority over earlier data. Here the disks are
// simulated; daemoncli/earlierdata_test.go has three daemons.

// diskFiles reads every file of a disk, by name.
func diskFiles(t *testing.T, disk segment.Backend) map[string]string {
	t.Helper()
	files := map[string]string{}
	var walk func(string)
	walk = func(dir string) {
		entries, err := readEntries(t.Context(), disk, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := path.Join(dir, e.Name)
			if e.Info.Mode.IsDir() {
				files[name+"/"] = ""
				walk(name)
				continue
			}
			f, err := disk.Open(t.Context(), name, os.O_RDONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			raw := make([]byte, e.Info.Size)
			if n, err := f.ReadAt(t.Context(), raw, 0); n != len(raw) || err != nil && !errors.Is(err, io.EOF) {
				t.Fatal(n, err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			files[name] = string(raw)
		}
	}
	walk(".")
	return files
}

// diskWith makes a disk that holds files; a name that ends in "/" is a directory.
func diskWith(t *testing.T, files map[string]string) *vfs.Simulator {
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		parts := strings.Split(name, "/")
		for i := 1; i < len(parts); i++ {
			if err := disk.Mkdir(t.Context(), strings.Join(parts[:i], "/"), 0o700); err != nil && !errors.Is(err, os.ErrExist) {
				t.Fatal(err)
			}
		}
		if strings.HasSuffix(name, "/") {
			continue
		}
		f, err := disk.Open(t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(t.Context(), []byte(data), 0); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Sync(t.Context()), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
	return disk
}

// successor is an authority after a: A restarted, so its launch is another one,
// and the volume has the next epoch.
func successor(seed uint64, a record.NormalAuthority) record.NormalAuthority {
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch++
	a.Sequencer.Incarnation = sim.UUID(seed, "the next A")
	return a
}

// wantRefusal checks the refusal of one disk: the status, what it says, and that
// the check changed nothing.
func wantRefusal(t *testing.T, disk segment.Backend, a record.NormalAuthority, says ...string) {
	t.Helper()
	err := CheckEarlierData(t.Context(), disk, a)
	if !errors.Is(err, ErrEarlierData) {
		t.Fatalf("not refused: %v", err)
	}
	for _, s := range append(says, "WAITING(", a.Volumes[0].Volume.String(), "still on the disk", "new, empty directories") {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("%q is not in: %v", s, err)
		}
	}
}

// frameOn returns the name and the bytes of the first frame of one kind.
func frameOn(t *testing.T, files map[string]string, kind uint16) (name, data string) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if ref, err := record.NormalReference([]byte(files[name])); err == nil && ref.Kind == kind {
			return name, files[name]
		}
	}
	t.Fatalf("no frame of kind %d", kind)
	return "", ""
}

// written is a world after one acknowledged write of C, and its disks' files.
func written(t *testing.T, seed uint64) (c *clientWorld, ofA, ofC map[string]string) {
	t.Helper()
	c = newClientWorld(t, seed, time.Second)
	r, err := c.create(roleC, "file")
	if err != nil || c.code(r) != fsapi.OK {
		t.Fatal(err)
	}
	c.net.settle()
	return c, diskFiles(t, c.disks[roleA]), diskFiles(t, c.disks[roleC])
}

func TestEarlierDataRefused(t *testing.T) {
	c, ofA, ofC := written(t, 6100)
	next := successor(6100, c.authority)
	grant, grantBytes := frameOn(t, ofA, record.NormalGrantKind)
	fragment, fragmentBytes := frameOn(t, ofC, record.NormalFragmentKind)
	replica := func(name string) string { return "replica-v3" + strings.TrimPrefix(name, "origin-v3") }
	oldA := fmt.Sprintf("of authority %x", c.nodes[roleA].r.hash[:6])
	for name, test := range map[string]struct {
		files map[string]string
		says  []string
	}{
		"everything of A":                   {ofA, []string{"origin-v3", oldA, "WAITING(sequencer-transition)"}},
		"everything of C":                   {ofC, []string{"origin-v3", oldA}},
		"only a grant":                      {map[string]string{grant: grantBytes}, []string{"found 1 files", oldA, grant}},
		"only a fragment without a COMMIT":  {map[string]string{fragment: fragmentBytes}, []string{"found 1 files", oldA}},
		"only a copy of another's stream":   {map[string]string{replica(fragment): fragmentBytes}, []string{"replica-v3 1", oldA}},
		"a frame cut short":                 {map[string]string{fragment: fragmentBytes[:len(fragmentBytes)/2]}, []string{"Damaged: " + fragment, "no readable frame"}},
		"a frame without a byte":            {map[string]string{fragment: ""}, []string{"Damaged: " + fragment}},
		"a frame with one wrong byte":       {map[string]string{fragment: fragmentBytes[:200] + "\xff\xfe" + fragmentBytes[202:]}, []string{"Damaged: " + fragment}},
		"a torn frame moved away":           {map[string]string{"origin-v3/torn-evidence" + strings.TrimPrefix(fragment, "origin-v3"): fragmentBytes}, []string{oldA}},
		"a file with an unknown name":       {map[string]string{path.Dir(fragment) + "/notes": "x"}, []string{"found 1 files"}},
		"a checkpoint store":                {map[string]string{"closure-v3/x/CURRENT": "x"}, []string{"closure-v3 1"}},
		"a directory that is no volume":     {map[string]string{"origin-v3/x/y/z": "x"}, []string{"origin-v3 1"}},
		"another generation of the volume":  {map[string]string{strings.Replace(fragment, c.authority.Volumes[0].Generation.String(), sim.UUID(6100, "g").String(), 1): fragmentBytes}, []string{oldA}},
		"another configuration of the same": {map[string]string{strings.Replace(fragment, c.authority.Volumes[0].Configuration.String(), sim.UUID(6100, "c").String(), 1): fragmentBytes}, []string{oldA}},
	} {
		t.Run(name, func(t *testing.T) {
			disk := diskWith(t, test.files)
			before := diskFiles(t, disk)
			wantRefusal(t, disk, next, test.says...)
			if !maps.Equal(before, diskFiles(t, disk)) {
				t.Fatal("the check changed the disk")
			}
		})
	}
	partner := c.authority
	partner.OwnerPartner.Incarnation = sim.UUID(6100, "the next B")
	wantRefusal(t, diskWith(t, ofC), partner, "WAITING(partner-transition)")
	wantRefusal(t, diskWith(t, map[string]string{fragment: ""}), c.authority, "Damaged") // not even the same authority, if nothing shows it
}

func TestEarlierDataAccepted(t *testing.T) {
	c, ofA, ofC := written(t, 6101)
	next := successor(6101, c.authority)
	fragment, fragmentBytes := frameOn(t, ofC, record.NormalFragmentKind)
	volume := c.authority.Volumes[0].Volume.String()
	torn := maps.Clone(ofC)
	torn[path.Dir(fragment)+"/s00000000000000000099.hfsn"] = ""
	for name, test := range map[string]struct {
		files map[string]string
		a     record.NormalAuthority
	}{
		"nothing":                             {nil, next},
		"the empty journals of a lifetime":    {map[string]string{path.Dir(fragment) + "/": "", "replica-v3/": ""}, next},
		"another volume":                      {map[string]string{strings.Replace(fragment, volume, sim.UUID(6101, "v").String(), 1): fragmentBytes}, next},
		"A's own data, the same authority":    {ofA, c.authority},
		"C's own data, the same authority":    {ofC, c.authority},
		"the same authority with a torn tail": {torn, c.authority},
	} {
		t.Run(name, func(t *testing.T) {
			if err := CheckEarlierData(t.Context(), diskWith(t, test.files), test.a); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// unreadable fails every open of one name, as a bad disk does.
type unreadable struct {
	segment.Backend
	name string
}

func (u unreadable) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if name == u.name {
		return nil, errors.New("input/output error")
	}
	return u.Backend.OpenDir(ctx, name)
}

func (u unreadable) Open(ctx context.Context, name string, flag int, perm os.FileMode) (vfs.File, error) {
	if name == u.name {
		return nil, errors.New("input/output error")
	}
	return u.Backend.Open(ctx, name, flag, perm)
}

// What cannot be read is never taken for empty: not a directory without a file
// to be seen, not the root, not a frame. A caller that gives up is no finding.
func TestEarlierDataUnreadable(t *testing.T) {
	c, _, ofC := written(t, 6102)
	next := successor(6102, c.authority)
	fragment, _ := frameOn(t, ofC, record.NormalFragmentKind)
	empty := diskWith(t, map[string]string{path.Dir(fragment) + "/": ""})
	for _, name := range []string{".", "origin-v3", path.Dir(fragment)} {
		wantRefusal(t, unreadable{empty, name}, next, "a directory that cannot be read", "Damaged: "+name, "input/output error")
	}
	wantRefusal(t, unreadable{diskWith(t, ofC), fragment}, next, "Damaged: "+fragment, "input/output error")
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := CheckEarlierData(ended, empty, next); !errors.Is(err, context.Canceled) || errors.Is(err, ErrEarlierData) {
		t.Fatal(err)
	}
}

// A grants nothing before every node had a session with it: one that refuses the
// authority over earlier data never has one. A request until then had no effect.
func TestFirstWriteWaitsForEveryNode(t *testing.T) {
	c := newClientWorld(t, 6103, time.Second)
	a := c.nodes[roleA].r
	a.mu.Lock()
	a.confirmed = map[fsapi.UUID]bool{c.nodes[roleC].launch.Node: true} // as if B had none yet
	a.mu.Unlock()
	if err := a.FirstWriteWait(); err == nil || !strings.Contains(err.Error(), "BLOCKED(missing-report)") || !strings.Contains(err.Error(), c.nodes[roleB].launch.Node.String()) {
		t.Fatal(err)
	}
	r, err := c.create(roleC, "early")
	if err != nil || c.code(r) != fsapi.Unavailable || c.published() != 0 {
		t.Fatalf("a write before B's session: %v, %d slots", err, c.published())
	}
	for name := range diskFiles(t, c.disks[roleA]) {
		if !strings.HasSuffix(name, "/") {
			t.Fatalf("A wrote %s", name)
		}
	}
	c.net.open(roleA, roleB)
	if err := a.FirstWriteWait(); err != nil {
		t.Fatal(err)
	}
	c.nodes[roleB].r.CloseSession(c.sessionOf(roleB)) // B may go away again
	if r, err = c.create(roleC, "late"); err != nil || c.code(r) != fsapi.OK {
		t.Fatal(err)
	}
	for _, i := range []int{roleB, roleC} {
		if err := c.nodes[i].r.FirstWriteWait(); err != nil {
			t.Fatalf("a node that is not A: %v", err)
		}
	}
}

// A node with the client path does not start without its journal root: it could not
// tell a fresh volume from one with data.
func TestStartClientNeedsTheJournal(t *testing.T) {
	cfg, _ := setup(t)
	roles := roleConfig(t)
	cfg.Transport.Normal = true
	cfg.Transport.Limits.Message, cfg.Transport.Limits.Bytes = 1<<16, 1<<20
	cfg.Replication = ReplicationConfig{Enabled: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600), Roles: &roles, Carrier: &CarrierOptions{}, Client: &ClientOptions{}}
	n, err := Start(t.Context(), cfg)
	if err == nil {
		_ = n.Close()
		t.Fatal("started")
	}
	if !strings.Contains(err.Error(), "journal root") {
		t.Fatal(err)
	}
}

// newAuthority restarts the whole model under a new authority, wherever the fate
// left the write: every node that holds a file refuses, with its bytes unchanged,
// and one that holds none does not. Under the old authority none refuses.
func (m *model) newAuthority(tally *modelTally) {
	m.t.Helper()
	next := successor(m.seed, m.authority)
	for i, disk := range m.disks {
		disk.(*vfs.Simulator).Crash()
		before := diskFiles(m.t, disk)
		holds := slices.ContainsFunc(slices.Collect(maps.Keys(before)), func(name string) bool { return !strings.HasSuffix(name, "/") })
		err := CheckEarlierData(m.t.Context(), disk, next)
		if errors.Is(err, ErrEarlierData) != holds || !holds && err != nil {
			m.t.Errorf("node %d, data %v: %v", i, holds, err)
		}
		if err := CheckEarlierData(m.t.Context(), disk, m.authority); err != nil {
			m.t.Errorf("node %d, the same authority: %v", i, err)
		}
		if !maps.Equal(before, diskFiles(m.t, disk)) {
			m.t.Errorf("node %d: the check changed the disk", i)
		}
		if holds {
			tally.kept.Add(1)
		} else {
			tally.empty.Add(1)
		}
	}
}
